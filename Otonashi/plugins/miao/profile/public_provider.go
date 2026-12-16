package profile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	publicProfileBodyLimit = 8 << 20
	publicProfileTimeout   = 9 * time.Second
	// publicFetchTotalBudget caps all serial source attempts together. The
	// dispatch handler chain has 30s; keeping failover at 11s leaves clear room
	// for the native conversion and render after a successful fetch.
	publicFetchTotalBudget = 11 * time.Second
	publicSourceCooldown   = 45 * time.Second
)

var publicUIDPattern = regexp.MustCompile(`^(?:18|[1-9])[0-9]{8}$`)

var publicSourceGames = map[string]string{
	"mgg": "gs", "enka": "gs", "homo": "sr", "enkaHSR": "sr",
}

type PublicProviderOptions struct {
	HTTPClient   *http.Client
	ResourceRoot string
	Source       string
	Now          func() time.Time
}

type publicProvider struct {
	client       *http.Client
	resourceRoot string
	source       string
	now          func() time.Time
	characters   *characterResolver
	// fetchBudget overrides publicFetchTotalBudget in tests; zero keeps the
	// production total budget.
	fetchBudget time.Duration

	cooldownMu sync.Mutex
	cooldowns  map[string]time.Time
}

// publicSourceError keeps the source and HTTP status available to the
// failover/cooldown decision without putting a player name or UID in an error.
type publicSourceError struct {
	source    string
	status    int
	retryable bool
	err       error
}

func (e *publicSourceError) Error() string {
	if e == nil {
		return ""
	}
	if e.status != 0 {
		return fmt.Sprintf("public profile source %s returned HTTP %d", e.source, e.status)
	}
	// Do not print the wrapped net/HTTP error: it may contain the request URL
	// (and therefore the queried UID), while the caller only needs the source
	// and a retryable/non-retryable classification.
	return fmt.Sprintf("public profile source %s request failed", e.source)
}

func (e *publicSourceError) Unwrap() error { return e.err }

func (p *publicProvider) fetchPublicRaw(ctx context.Context, source, uid string) ([]byte, error) {
	if !publicUIDPattern.MatchString(uid) {
		return nil, errors.New("invalid game UID")
	}
	endpoint := ""
	userAgent := ""
	switch source {
	case "enka":
		endpoint = "https://enka.network/api/uid/" + uid
		userAgent = "Miao-Plugin/3.1"
	case "mgg":
		endpoint = "https://profile.microgg.cn/api/uid/" + uid
		userAgent = "Miao-Plugin/3.1"
	case "homo":
		endpoint = "https://api.mihomo.me/sr_info/" + uid
		userAgent = "Miao-Plugin/3.1"
	case "enkaHSR":
		endpoint = "https://enka.network/api/hsr/uid/" + uid
		userAgent = "Miao-Plugin/3.1"
	default:
		return nil, fmt.Errorf("unsupported public profile source %q", source)
	}
	requestCtx, cancel := context.WithTimeout(ctx, publicProfileTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if userAgent != "" {
		request.Header.Set("User-Agent", userAgent)
	}
	client := p.client
	if client == nil {
		client = defaultPublicProfileClient()
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, &publicSourceError{source: source, retryable: publicSourceRetryableError(ctx, err), err: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &publicSourceError{
			source: source, status: response.StatusCode,
			retryable: response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500,
			err:       fmt.Errorf("unexpected HTTP status %d", response.StatusCode),
		}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, publicProfileBodyLimit+1))
	if err != nil {
		return nil, &publicSourceError{source: source, retryable: publicSourceRetryableError(ctx, err), err: err}
	}
	if len(raw) > publicProfileBodyLimit {
		return nil, &publicSourceError{source: source, err: fmt.Errorf("response exceeds 8 MiB")}
	}
	return raw, nil
}

func publicSourceRetryableError(parent context.Context, err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || parent.Err() != nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return true
}

// defaultPublicProfileClient is the shared public-profile transport: a pooled
// client with the five-hop redirect guard (http/https only, credentials
// stripped across hosts) plus the profile-specific whole-request timeout.
// Tests inject Options.HTTPClient and keep full control.
func defaultPublicProfileClient() *http.Client {
	client := pluginkit.NewHTTPClient(pluginkit.DefaultMaxRedirects)
	client.Timeout = publicProfileTimeout
	return client
}

func NewPublicProvider(options PublicProviderOptions) Provider {
	client := options.HTTPClient
	if client == nil {
		client = defaultPublicProfileClient()
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	source := strings.TrimSpace(options.Source)
	return &publicProvider{
		client: client, resourceRoot: options.ResourceRoot, source: source, now: now,
		characters: newCharacterResolver(options.ResourceRoot), cooldowns: map[string]time.Time{},
	}
}

func (p *publicProvider) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *publicProvider) Profile(ctx context.Context, request Request) (map[string]any, error) {
	payload, err := p.FetchProfileRaw(ctx, request)
	if err != nil {
		return nil, err
	}
	return p.RenderProfileRaw(ctx, request, payload)
}

func (p *publicProvider) ProfileList(ctx context.Context, request Request) (map[string]any, error) {
	payload, err := p.FetchProfileListRaw(ctx, request)
	if err != nil {
		return nil, err
	}
	return p.RenderProfileListRaw(ctx, request, payload)
}

func (p *publicProvider) FetchProfileRaw(ctx context.Context, request Request) (rawProfilePayload, error) {
	if request.Mode == "" {
		request.Mode = "profile"
	}
	if request.Mode != "profile" && request.Mode != "dmg" && request.Mode != "artis" {
		return rawProfilePayload{}, fmt.Errorf("native profile mode %q is not migrated", request.Mode)
	}
	request, err := p.canonicalProfileRequest(request)
	if err != nil {
		return rawProfilePayload{}, err
	}
	sources, err := p.profileSources(request)
	if err != nil {
		return rawProfilePayload{}, err
	}
	source, raw, err := p.fetchPublicRawCandidates(ctx, sources, request.UID)
	if err != nil {
		return rawProfilePayload{}, err
	}
	return rawProfilePayload{Source: source, Game: publicSourceGames[source], Raw: raw}, nil
}

func (p *publicProvider) RenderProfileRaw(_ context.Context, request Request, payload rawProfilePayload) (map[string]any, error) {
	if err := validateRawProfilePayload(payload); err != nil {
		return nil, err
	}
	request, err := p.canonicalProfileRequest(request)
	if err != nil {
		return nil, err
	}
	if request.Game != "" && request.Game != payload.Game {
		return nil, fmt.Errorf("public profile source %s cannot serve game %s", payload.Source, request.Game)
	}
	request.Game = payload.Game
	if payload.Game == "sr" {
		data, err := renderNativeStarRail(payload.Raw, payload.Source, request, p.resourceRoot, p.clock())
		if err != nil {
			return nil, fmt.Errorf("convert %s profile: %w", payload.Source, err)
		}
		return data, nil
	}
	data, err := renderNativeGenshin(payload.Raw, payload.Source, request, p.resourceRoot, p.clock())
	if err != nil {
		return nil, fmt.Errorf("convert %s profile: %w", payload.Source, err)
	}
	return data, nil
}

func (p *publicProvider) FetchProfileListRaw(ctx context.Context, request Request) (rawProfilePayload, error) {
	if err := checkPublicUID(request.UID); err != nil {
		return rawProfilePayload{}, err
	}
	sources, err := p.profileSources(request)
	if err != nil {
		return rawProfilePayload{}, err
	}
	source, raw, err := p.fetchPublicRawCandidates(ctx, sources, request.UID)
	if err != nil {
		return rawProfilePayload{}, err
	}
	return rawProfilePayload{Source: source, Game: publicSourceGames[source], Raw: raw}, nil
}

func (p *publicProvider) RenderProfileListRaw(_ context.Context, request Request, payload rawProfilePayload) (map[string]any, error) {
	if err := validateRawProfilePayload(payload); err != nil {
		return nil, err
	}
	if request.Game != "" && request.Game != payload.Game {
		return nil, fmt.Errorf("public profile source %s cannot serve game %s", payload.Source, request.Game)
	}
	request.Game = payload.Game
	if payload.Game == "gs" {
		data, err := renderNativeGenshinProfileList(payload.Raw, payload.Source, request, p.resourceRoot, p.clock())
		if err != nil {
			return nil, fmt.Errorf("convert %s profile list: %w", payload.Source, err)
		}
		if info, infoErr := nativeGenshinPlayerInfo(payload.Raw, p.resourceRoot); infoErr == nil {
			data["_player"] = info
		}
		return data, nil
	}
	data, err := renderNativeStarRailProfileList(payload.Raw, payload.Source, request, p.resourceRoot, p.clock())
	if err != nil {
		return nil, fmt.Errorf("convert %s profile list: %w", payload.Source, err)
	}
	if info, infoErr := nativeStarRailPlayerInfo(payload.Raw, p.resourceRoot); infoErr == nil {
		data["_player"] = info
	}
	return data, nil
}

func (p *publicProvider) canonicalProfileRequest(request Request) (Request, error) {
	if request.Name == "" || request.Name == "." || request.Name == ".." || strings.ContainsAny(request.Name, `/\\`) {
		return Request{}, fmt.Errorf("invalid character name %q", request.Name)
	}
	match, err := p.characters.Resolve(request.Name, request.Game)
	if err != nil {
		return Request{}, err
	}
	request.Name = match.Name
	request.Game = match.Game
	return request, nil
}

// profileSources returns the fixed primary/fallback list for this request.
// An explicit PublicProviderOptions.Source always collapses to one entry: the
// operator asked for that source, so a failure must not silently drift.
func (p *publicProvider) profileSources(request Request) ([]string, error) {
	if err := checkPublicUID(request.UID); err != nil {
		return nil, err
	}
	game := request.Game
	if game == "" {
		match, err := p.characters.Resolve(request.Name, "")
		if err != nil {
			return nil, err
		}
		game = match.Game
	}
	if game != "gs" && game != "sr" {
		return nil, fmt.Errorf("unsupported game %q", game)
	}
	if p.source != "" {
		if publicSourceGames[p.source] != game {
			return nil, fmt.Errorf("public profile source %s cannot serve game %s", p.source, game)
		}
		return []string{p.source}, nil
	}
	if game == "sr" {
		return []string{"homo", "enkaHSR"}, nil
	}
	primary := "mgg"
	prefix := request.UID[:len(request.UID)-8]
	switch prefix {
	case "6", "7", "8", "18", "9":
		primary = "enka"
	}
	if primary == "enka" {
		return []string{"enka", "mgg"}, nil
	}
	return []string{"mgg", "enka"}, nil
}

func (p *publicProvider) fetchPublicRawCandidates(ctx context.Context, sources []string, uid string) (string, []byte, error) {
	budget := p.fetchBudget
	if budget <= 0 {
		budget = publicFetchTotalBudget
	}
	fetchCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var failures []error
	for _, source := range sources {
		if p.sourceCooling(source) {
			continue
		}
		raw, err := p.fetchPublicRaw(fetchCtx, source, uid)
		if err == nil {
			p.clearSourceCooldown(source)
			return source, raw, nil
		}
		if publicSourceErrorRetryable(err) {
			p.markSourceCooldown(source)
		}
		failures = append(failures, err)
	}
	if len(failures) == 0 {
		return "", nil, errors.New("all public profile sources are cooling down; retry shortly")
	}
	return "", nil, errors.Join(failures...)
}

func publicSourceErrorRetryable(err error) bool {
	var sourceErr *publicSourceError
	if !errors.As(err, &sourceErr) {
		return false
	}
	return sourceErr.retryable
}

func (p *publicProvider) sourceCooling(source string) bool {
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	until, ok := p.cooldowns[source]
	return ok && p.clock().Before(until)
}

func (p *publicProvider) markSourceCooldown(source string) {
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	if p.cooldowns == nil {
		p.cooldowns = map[string]time.Time{}
	}
	p.cooldowns[source] = p.clock().Add(publicSourceCooldown)
}

func (p *publicProvider) clearSourceCooldown(source string) {
	p.cooldownMu.Lock()
	defer p.cooldownMu.Unlock()
	delete(p.cooldowns, source)
}

func checkPublicUID(uid string) error {
	if !publicUIDPattern.MatchString(uid) {
		return errors.New("invalid game UID")
	}
	return nil
}

func validateRawProfilePayload(payload rawProfilePayload) error {
	if _, ok := publicSourceGames[payload.Source]; !ok {
		return fmt.Errorf("unsupported public profile source %q", payload.Source)
	}
	if payload.Game != publicSourceGames[payload.Source] {
		return fmt.Errorf("public profile source %s cannot serve game %s", payload.Source, payload.Game)
	}
	if len(payload.Raw) == 0 {
		return errors.New("public profile response is empty")
	}
	if len(payload.Raw) > publicProfileBodyLimit {
		return errors.New("public profile response exceeds 8 MiB")
	}
	return nil
}

package gamecalendar

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	defaultRequestTimeout = 8 * time.Second
	maxResponseBytes      = 2 << 20 // 2 MiB
	maxRedirects          = 3
	apiUserAgent          = "Otonashi/1.0 (gamecalendar; github.com/nianyuechan/otonashi)"
)

const (
	defaultGenshinEndpoint  = "https://hk4e-ann-api.mihoyo.com/common/hk4e_cn/announcement/api/getAnnList?game=hk4e&game_biz=hk4e_cn&lang=zh-cn&bundle_id=hk4e_cn&platform=pc&region=cn_gf01&level=55&uid=100000000"
	defaultStarRailEndpoint = "https://hkrpg-ann-api.mihoyo.com/common/hkrpg_cn/announcement/api/getAnnList?game=hkrpg&game_biz=hkrpg_cn&lang=zh-cn&bundle_id=hkrpg_cn&platform=pc&region=prod_gf_cn&level=60&uid=100000000"
	defaultZZZEndpoint      = "https://announcement-api.mihoyo.com/common/nap_cn/announcement/api/getAnnList?game=nap&game_biz=nap_cn&lang=zh-cn&bundle_id=nap_cn&platform=pc&region=prod_gf_cn&level=50&uid=100000000"
)

var (
	errURLNotAllowed = errors.New("gamecalendar: URL is not allowlisted")
	errURLInsecure   = errors.New("gamecalendar: URL must use https")
	errURLPrivate    = errors.New("gamecalendar: URL host is private or loopback")
	errTooManyHops   = errors.New("gamecalendar: too many redirects")
	errHTTPStatus    = errors.New("gamecalendar: upstream returned non-200 status")
	errBodyTooLarge  = errors.New("gamecalendar: response exceeds 2 MiB limit")
	errNotJSON       = errors.New("gamecalendar: response is not valid JSON")
	errBadRetcode    = errors.New("gamecalendar: upstream returned non-zero retcode")
)

func defaultEndpoints() map[Game]string {
	return map[Game]string{
		GameGenshin:  defaultGenshinEndpoint,
		GameStarRail: defaultStarRailEndpoint,
		GameZZZ:      defaultZZZEndpoint,
	}
}

type cacheEntry struct {
	items   []annItemWithCategory
	expires time.Time
}

type flightCall struct {
	wg    sync.WaitGroup
	items []annItemWithCategory
	err   error
}

type annClient struct {
	client    *http.Client
	endpoints map[Game]string
	testMode  bool
	timeout   time.Duration
	now       func() time.Time
	logger    *slog.Logger

	cacheMu sync.Mutex
	cache   map[Game]cacheEntry

	flightMu sync.Mutex
	flights  map[Game]*flightCall
}

func newAnnClient(options Options, logger *slog.Logger, now func() time.Time) *annClient {
	if logger == nil {
		logger = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	endpoints := defaultEndpoints()
	for game, raw := range options.Endpoints {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			endpoints[game] = trimmed
		}
	}
	testMode := options.HTTPClient != nil && len(options.Endpoints) > 0
	var client *http.Client
	if options.HTTPClient != nil {
		client = &http.Client{
			Transport: options.HTTPClient.Transport,
			Timeout:   timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if testMode {
					if len(via) > maxRedirects {
						return errTooManyHops
					}
					return nil
				}
				return strictCheckRedirect(req, via)
			},
		}
	} else {
		client = &http.Client{
			Transport:     newSecureTransport(),
			Timeout:       timeout,
			CheckRedirect: strictCheckRedirect,
		}
	}
	return &annClient{
		client:    client,
		endpoints: endpoints,
		testMode:  testMode,
		timeout:   timeout,
		now:       now,
		logger:    logger,
		cache:     make(map[Game]cacheEntry, len(allGames)),
		flights:   make(map[Game]*flightCall, len(allGames)),
	}
}

func (c *annClient) clearCache() {
	if c == nil {
		return
	}
	c.cacheMu.Lock()
	clear(c.cache)
	c.cacheMu.Unlock()
}

func (c *annClient) closeIdle() {
	if c == nil || c.client == nil {
		return
	}
	if closer, ok := c.client.Transport.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (c *annClient) warn(game Game, err error) {
	if c == nil || c.logger == nil || err == nil || errors.Is(err, context.Canceled) {
		return
	}
	c.logger.Warn("gamecalendar upstream failed",
		"plugin", PluginID,
		"game", string(game),
		"reason", failureReason(err),
	)
}

func failureReason(err error) string {
	switch {
	case err == nil:
		return "unknown"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errURLNotAllowed), errors.Is(err, errURLInsecure), errors.Is(err, errURLPrivate):
		return "policy"
	case errors.Is(err, errTooManyHops):
		return "redirect_limit"
	case errors.Is(err, errHTTPStatus):
		return "http_status"
	case errors.Is(err, errBodyTooLarge):
		return "body_limit"
	case errors.Is(err, errNotJSON), errors.Is(err, errBadRetcode):
		return "decode"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "network"
}

func validateOfficialURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, " \t\r\n\x00") {
		return nil, errURLNotAllowed
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errURLNotAllowed
	}
	if parsed.Scheme != "https" {
		return nil, errURLInsecure
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return nil, errURLNotAllowed
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !pluginkit.IsMiyousheOfficialHost(host) {
		return nil, errURLNotAllowed
	}
	if ip := net.ParseIP(host); ip != nil && !pluginkit.MiyoushePublicIP(ip) {
		return nil, errURLPrivate
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return nil, errURLPrivate
	}
	return parsed, nil
}

func strictCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errTooManyHops
	}
	if req == nil || req.URL == nil {
		return errURLNotAllowed
	}
	if _, err := validateOfficialURL(req.URL.String()); err != nil {
		return err
	}
	return pluginkit.MiyousheCheckRedirect(req, via)
}

func newSecureTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   2,
		MaxConnsPerHost:       2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if parsed := net.ParseIP(host); parsed != nil {
		if !pluginkit.MiyoushePublicIP(parsed) {
			return nil, errURLPrivate
		}
		ips = []net.IP{parsed}
	} else {
		addresses, lookupErr := net.DefaultResolver.LookupIPAddr(ctx, host)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if len(addresses) == 0 {
			return nil, errURLPrivate
		}
		for _, entry := range addresses {
			if !pluginkit.MiyoushePublicIP(entry.IP) {
				return nil, errURLPrivate
			}
			ips = append(ips, entry.IP)
		}
	}
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, target string, _ syscall.RawConn) error {
			targetHost, _, splitErr := net.SplitHostPort(target)
			if splitErr != nil {
				return splitErr
			}
			ip := net.ParseIP(targetHost)
			if ip == nil || !pluginkit.MiyoushePublicIP(ip) {
				return errURLPrivate
			}
			return nil
		},
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = errURLPrivate
	}
	return nil, lastErr
}

// fetchGameItems returns flattened announcements using TTL cache and singleflight deduplication.
func (c *annClient) fetchGameItems(ctx context.Context, game Game, ttl time.Duration) ([]annItemWithCategory, error) {
	now := c.now()
	if ttl > 0 {
		c.cacheMu.Lock()
		entry, ok := c.cache[game]
		c.cacheMu.Unlock()
		if ok && now.Before(entry.expires) {
			return entry.items, nil
		}
	}

	c.flightMu.Lock()
	if call, inflight := c.flights[game]; inflight {
		c.flightMu.Unlock()
		call.wg.Wait()
		return call.items, call.err
	}
	call := &flightCall{}
	call.wg.Add(1)
	c.flights[game] = call
	c.flightMu.Unlock()

	items, err := c.doFetch(ctx, game)
	call.items = items
	call.err = err
	call.wg.Done()

	c.flightMu.Lock()
	delete(c.flights, game)
	c.flightMu.Unlock()

	if err == nil && ttl > 0 {
		c.cacheMu.Lock()
		c.cache[game] = cacheEntry{
			items:   items,
			expires: c.now().Add(ttl),
		}
		c.cacheMu.Unlock()
	}
	return items, err
}

func (c *annClient) doFetch(ctx context.Context, game Game) ([]annItemWithCategory, error) {
	endpoint := strings.TrimSpace(c.endpoints[game])
	if endpoint == "" {
		return nil, errURLNotAllowed
	}
	var targetURL string
	if c.testMode {
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed.Host == "" {
			return nil, errURLNotAllowed
		}
		targetURL = parsed.String()
	} else {
		parsed, err := validateOfficialURL(endpoint)
		if err != nil {
			return nil, err
		}
		targetURL = parsed.String()
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var payload annListResponse
	if err := getJSON(reqCtx, c.client, targetURL, "", &payload); err != nil {
		return nil, err
	}
	if payload.Retcode != 0 {
		return nil, errBadRetcode
	}
	return flattenAnnouncements(payload), nil
}

// getJSON applies the same bounded response policy to both public feeds.
func getJSON(ctx context.Context, client *http.Client, targetURL, actID string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return errURLNotAllowed
	}
	if actID != "" {
		req.Header.Set("x-rpc-act_id", actID)
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	req.Header.Set("User-Agent", apiUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errHTTPStatus
	}
	if resp.ContentLength > maxResponseBytes {
		return errBodyTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxResponseBytes {
		return errBodyTooLarge
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errNotJSON
	}
	return nil
}

// fetchGame fetches and classifies a single game's calendar.
func (c *annClient) fetchGame(ctx context.Context, game Game, cfg Config) GameCalendar {
	ttl := time.Duration(cfg.CacheMinutes) * time.Minute
	items, err := c.fetchGameItems(ctx, game, ttl)
	if err != nil {
		c.warn(game, err)
		return GameCalendar{
			Game:      game,
			Degraded:  true,
			ErrReason: "暂时无法获取公告数据",
		}
	}
	return buildGameCalendar(game, items, c.now(), cfg)
}

// fetchAll fetches all three games concurrently; a single game failure degrades only that game.
func (c *annClient) fetchAll(ctx context.Context, cfg Config) AggregateCalendar {
	results := make([]GameCalendar, len(allGames))
	var wg sync.WaitGroup
	for idx, game := range allGames {
		wg.Add(1)
		go func(i int, g Game) {
			defer wg.Done()
			results[i] = c.fetchGame(ctx, g, cfg)
		}(idx, game)
	}
	wg.Wait()

	agg := AggregateCalendar{
		GeneratedAt: c.now().In(shanghaiZone),
		Games:       results,
	}
	for _, cal := range results {
		agg.BannerCount += cal.BannerCount
		agg.EventCount += cal.EventCount
		agg.EndingSoon += cal.EndingSoon
		if cal.Degraded {
			agg.AnyDegraded = true
		}
	}
	return agg
}

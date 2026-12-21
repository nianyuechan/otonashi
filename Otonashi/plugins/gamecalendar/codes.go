package gamecalendar

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const codeTTL = 3 * time.Minute

// CodeEndpoints overrides the three complete URLs together for loopback tests.
// It requires an injected HTTP client and never falls back to a public endpoint.
type CodeEndpoints struct{ Home, Index, Refresh string }

var officialCodes = CodeEndpoints{
	Home:    "https://bbs-api.miyoushe.com/apihub/api/home/new",
	Index:   "https://api-takumi.mihoyo.com/event/miyolive/index",
	Refresh: "https://api-takumi-static.mihoyo.com/event/miyolive/refreshCode",
}

var codeRules = []struct {
	id, desc string
	pattern  *regexp.Regexp
	games    []Game
}{
	{"all", "查询三游前瞻兑换码", regexp.MustCompile(`(?i)^[#/]?(?:前瞻兑换码|二游兑换码|兑换码)\s*$`), allGames},
	{"genshin", "查询原神前瞻兑换码", regexp.MustCompile(`(?i)^[#/]?(?:原神兑换码|原神前瞻兑换码)\s*$`), []Game{GameGenshin}},
	{"starrail", "查询星铁前瞻兑换码", regexp.MustCompile(`(?i)^[#/]?(?:星铁兑换码|星铁前瞻兑换码)\s*$`), []Game{GameStarRail}},
	{"zzz", "查询绝区零前瞻兑换码", regexp.MustCompile(`(?i)^[#/]?(?:绝区零兑换码|绝区零前瞻兑换码|zzz兑换码|zzz前瞻兑换码)\s*$`), []Game{GameZZZ}},
}

var gids = map[Game]string{GameGenshin: "2", GameStarRail: "6", GameZZZ: "8"}
var actPattern = regexp.MustCompile(`(?:^|[?&#])act_id=([A-Za-z0-9_-]{1,128})(?:[&#]|$)`)
var codePattern = regexp.MustCompile(`^[\pL\pN_-]{1,64}$`)

type reward struct{ Code, Title string }
type codeStatus string

const (
	available   codeStatus = "已出码"
	pending     codeStatus = "等待发码"
	inactive    codeStatus = "暂无前瞻"
	unavailable codeStatus = "暂不可用"
)

type codeResult struct {
	Game         Game
	Status       codeStatus
	Title, Start string
	Codes        []reward
}

// A slot is either in flight or an immutable result. Closing ready publishes
// the result to waiters, including on failure. Only the three game keys exist.
type codeSlot struct {
	ready   chan struct{}
	result  codeResult
	expires time.Time
}

type codeClient struct {
	base      *annClient
	http      *http.Client
	endpoints CodeEndpoints
	local     bool
	mu        sync.Mutex
	slots     map[Game]*codeSlot
}

func newCodeClient(base *annClient, opts Options) *codeClient {
	c := &codeClient{base: base, endpoints: officialCodes, slots: make(map[Game]*codeSlot)}
	c.http = &http.Client{Transport: base.client.Transport, Timeout: base.timeout, CheckRedirect: c.redirect}
	if opts.CodeEndpoints != nil {
		c.endpoints = *opts.CodeEndpoints
		c.local = opts.HTTPClient != nil
	}
	return c
}

func (c *codeClient) clear() {
	c.mu.Lock()
	clear(c.slots)
	c.mu.Unlock()
}

func (c *codeClient) validate(raw string) error {
	if c.local {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || !net.ParseIP(u.Hostname()).IsLoopback() {
			return errURLNotAllowed
		}
		return nil
	}
	u, err := validateOfficialURL(raw)
	if err != nil {
		return err
	}
	switch strings.ToLower(u.Hostname()) {
	case "bbs-api.miyoushe.com", "api-takumi.mihoyo.com", "api-takumi-static.mihoyo.com":
		return nil
	}
	return errURLNotAllowed
}

func (c *codeClient) redirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errTooManyHops
	}
	if req == nil || req.URL == nil {
		return errURLNotAllowed
	}
	if err := c.validate(req.URL.String()); err != nil {
		return err
	}
	if c.local {
		return nil
	}
	return strictCheckRedirect(req, via)
}

// One timeout covers all three steps. A cancelled waiter need not wait for
// the leader, and an upstream failure never replaces a subsequent retry.
func (c *codeClient) game(ctx context.Context, g Game) codeResult {
	failure := codeResult{Game: g, Status: unavailable}
	if gids[g] == "" || ctx.Err() != nil {
		return failure
	}
	c.mu.Lock()
	if slot := c.slots[g]; slot != nil && (slot.expires.IsZero() || c.base.now().Before(slot.expires)) {
		c.mu.Unlock()
		select {
		case <-slot.ready:
			return slot.result
		case <-ctx.Done():
			return failure
		}
	}
	slot := &codeSlot{ready: make(chan struct{})}
	c.slots[g] = slot
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, c.base.timeout)
	defer cancel()
	result, err := c.lookup(ctx, g)
	if err != nil {
		result = failure
		c.base.warn(g, err)
	}
	c.mu.Lock()
	slot.result = result
	slot.expires = c.base.now().Add(codeTTL)
	if err != nil && c.slots[g] == slot {
		delete(c.slots, g)
	}
	close(slot.ready)
	c.mu.Unlock()
	return result
}

func (c *codeClient) fetch(ctx context.Context, games []Game) []codeResult {
	if len(games) == 1 {
		return []codeResult{c.game(ctx, games[0])}
	}
	out := make([]codeResult, len(games))
	var wg sync.WaitGroup
	for i, g := range games {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c.game(ctx, g)
		}()
	}
	wg.Wait()
	return out
}

func (c *codeClient) get(ctx context.Context, endpoint, act string, query url.Values, dst any) error {
	if err := c.validate(endpoint); err != nil {
		return err
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return errURLNotAllowed
	}
	u.RawQuery = query.Encode()
	var envelope struct {
		Retcode *int
		Data    json.RawMessage
	}
	if err := getJSON(ctx, c.http, u.String(), act, &envelope); err != nil {
		return err
	}
	if envelope.Retcode == nil {
		return errNotJSON
	}
	if *envelope.Retcode != 0 {
		return errBadRetcode
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" || json.Unmarshal(envelope.Data, dst) != nil {
		return errNotJSON
	}
	return nil
}

type navigator struct {
	Name    string
	AppPath string `json:"app_path"`
}

func previewID(entries []navigator) string {
	for _, entry := range entries {
		if !strings.Contains(entry.Name, "前瞻") && !strings.Contains(entry.Name, "特别节目") {
			continue
		}
		path := strings.ReplaceAll(entry.AppPath, "&amp;", "&")
		// App deep links may wrap the event URL as an encoded query value.
		for i := 0; i < 3; i++ {
			if m := actPattern.FindStringSubmatch(path); m != nil {
				return m[1]
			}
			next, err := url.PathUnescape(path)
			if err != nil || next == path {
				break
			}
			path = next
		}
	}
	return ""
}

type liveInfo struct {
	Title   string
	Version json.RawMessage `json:"code_ver"`
	Start   json.RawMessage
	End     json.RawMessage `json:"is_end"`
}

// The public feed uses both JSON numbers and strings for version and time.
func scalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var s string
		_ = json.Unmarshal(raw, &s)
		return strings.TrimSpace(s)
	}
	return string(raw)
}

func liveTime(raw string) time.Time {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
		if n >= 1e12 {
			n /= 1000
		}
		return time.Unix(n, 0).In(shanghaiZone)
	}
	t, _ := parseShanghaiTime(raw)
	return t
}

func shortLabel(raw string, limit int) string {
	text := []rune(cleanText(raw))
	if len(text) > limit {
		return string(text[:limit-1]) + "…"
	}
	return string(text)
}

func (c *codeClient) lookup(ctx context.Context, g Game) (codeResult, error) {
	r := codeResult{Game: g, Status: inactive}
	var home struct{ Navigator []navigator }
	if err := c.get(ctx, c.endpoints.Home, "", url.Values{"gids": {gids[g]}}, &home); err != nil {
		return r, err
	}
	act := previewID(home.Navigator)
	if act == "" {
		return r, nil
	}
	var index struct{ Live *liveInfo }
	if err := c.get(ctx, c.endpoints.Index, act, nil, &index); err != nil {
		return r, err
	}
	live := index.Live
	if live == nil {
		return r, errNotJSON
	}
	r.Title = shortLabel(live.Title, 64)
	r.Status = pending
	start := liveTime(scalar(live.Start))
	if !start.IsZero() {
		r.Start = start.Format("2006-01-02 15:04")
		if start.After(c.base.now()) {
			return r, nil
		}
	}
	// Codes may remain redeemable after the livestream ends. Prefer a
	// published list over is_end, which describes the show, not code expiry.
	version := scalar(live.Version)
	if len(version) > 128 {
		return r, errNotJSON
	}
	if version != "" {
		var list struct {
			Codes []reward `json:"code_list"`
		}
		q := url.Values{"version": {version}, "time": {strconv.FormatInt(c.base.now().Unix(), 10)}}
		if err := c.get(ctx, c.endpoints.Refresh, act, q, &list); err != nil {
			return r, err
		}
		for _, item := range list.Codes {
			item.Code = strings.TrimSpace(item.Code)
			if !codePattern.MatchString(item.Code) {
				continue
			}
			item.Title = shortLabel(item.Title, 32)
			r.Codes = append(r.Codes, item)
			// Bound both the outgoing message and the render viewport.
			if len(r.Codes) == 10 {
				break
			}
		}
	}
	if len(r.Codes) > 0 {
		r.Status = available
	} else if end := scalar(live.End); end == "1" || end == "true" {
		r.Status = inactive
	}
	return r, nil
}

package zzzpanel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
)

const (
	endpoint = "https://enka.network/api/zzz/uid/"
	ua       = "Otonashi/1.0 (zzzpanel; github.com/nianyuechan/otonashi)"
	limit    = 4 << 20
	busy     = "请求频繁，请稍后再试。"
	failed   = "Enka 上游暂时异常，请稍后重试。"
)

var blocked = errors.New("zzzpanel: invalid destination")

func allowed(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && (u.Host == "enka.network" || u.Host == "enka.network:443")
}

func checkSocket(_, addr string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	if err != nil || !pluginkit.MiyoushePublicIP(ip) {
		return blocked
	}
	if v := ip.To4(); v != nil && v[0] == 100 && v[1] >= 64 && v[1] <= 127 {
		return blocked
	}
	return nil
}

type entry struct {
	ready   chan struct{}
	view    panel
	msg     string
	expires time.Time
}

type client struct {
	http  *http.Client
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]*entry
}

func newClient() *client {
	dial := net.Dialer{Timeout: 5 * time.Second, Control: checkSocket}
	transport := &http.Transport{DialContext: dial.DialContext, IdleConnTimeout: 60 * time.Second, MaxConnsPerHost: 8, ForceAttemptHTTP2: true}
	h := &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !allowed(r.URL) {
			return blocked
		}
		return nil
	}}
	return &client{http: h, now: time.Now, cache: make(map[string]*entry)}
}

func (c *client) clear() {
	c.mu.Lock()
	clear(c.cache)
	c.mu.Unlock()
	c.http.CloseIdleConnections()
}

// Never evict a live TTL to make room for another UID. In-flight entries
// publish an immutable snapshot to concurrent readers by closing ready.
func (c *client) get(ctx context.Context, uid string) (panel, string) {
	if !uidRE.MatchString(uid) {
		return panel{}, statusMessage(400)
	}
	c.mu.Lock()
	now := c.now()
	for key, e := range c.cache {
		if !e.expires.IsZero() && !now.Before(e.expires) {
			delete(c.cache, key)
		}
	}
	if e := c.cache[uid]; e != nil {
		c.mu.Unlock()
		select {
		case <-e.ready:
			return e.view, e.msg
		case <-ctx.Done():
			return panel{}, failed
		}
	}
	if len(c.cache) >= 256 {
		c.mu.Unlock()
		return panel{}, busy
	}
	e := &entry{ready: make(chan struct{})}
	c.cache[uid] = e
	c.mu.Unlock()

	raw, msg := c.fetch(ctx, uid)
	now = c.now()
	if msg == "" {
		e.view = build(raw, uid, now)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e.msg = msg
	if msg != "" {
		if c.cache[uid] == e {
			delete(c.cache, uid)
		}
	} else {
		ttl := raw.TTL
		if ttl <= 0 {
			ttl = 120
		}
		e.expires = now.Add(time.Duration(min(max(ttl, 60), int64((1<<63-1)/time.Second))) * time.Second)
	}
	close(e.ready)
	return e.view, e.msg
}

func statusMessage(code int) string {
	switch code {
	case 400:
		return "UID 格式错误，请使用 8 至 10 位数字。"
	case 404:
		return "玩家不存在或未公开展柜。"
	case 424:
		return "游戏维护中，请稍后再试。"
	case 429:
		return busy
	}
	return failed
}

func (c *client) fetch(ctx context.Context, uid string) (response, string) {
	var out response
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+uid, nil)
	if err != nil || !allowed(req.URL) {
		return out, failed
	}
	req.Header.Set("User-Agent", ua)
	resp, err := c.http.Do(req)
	if err != nil {
		return out, failed
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return out, statusMessage(resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &out) != nil || out.PlayerInfo == nil {
		return response{}, failed
	}
	return out, ""
}

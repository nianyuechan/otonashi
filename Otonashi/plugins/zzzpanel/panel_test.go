package zzzpanel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testUID = "10000001"

var at = time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)

// Assemble wire-format JSON independently of the production struct tags.
func sample(ttl int) string {
	var agents []string
	for i, id := range []int{1091, 1191, 1241, 1251, 1221, 1311} {
		var rows []string
		for j, p := range []int{11103, 12103, 13103, 20103, 31703, 12102} {
			set := []int{327, 325, 323, 312, 318, 328}[i]
			if j >= 4 {
				set = []int{310, 310, 314, 316, 313, 316}[i]
			}
			if j == 4 && i != 0 {
				p = 12102
			}
			rows = append(rows, fmt.Sprintf(`{"Slot":%d,"Equipment":{"Id":%d,"Level":15,
 "MainStatList":[{"PropertyId":%d,"PropertyValue":%d}],
 "RandomPropertyList":[{"PropertyId":21103,"PropertyValue":480,"PropertyLevel":2},
 {"PropertyId":31203,"PropertyValue":9,"PropertyLevel":1},
 {"PropertyId":23203,"PropertyValue":9,"PropertyLevel":1},
 {"PropertyId":%d,"PropertyValue":%d,"PropertyLevel":2}]}}`, j+1, set*100+41+j, p, []int{550, 79, 46, 600, 750, 750}[j], []int{20103, 20103, 20103, 12102, 20103, 20103}[j], []int{240, 240, 240, 300, 240, 240}[j]))
		}
		agents = append(agents, fmt.Sprintf(`{"Id":%d,"Level":60,"PromotionLevel":6,"TalentLevel":%d,"CoreSkillEnhancement":6,
 "SkillLevelList":{"0":12,"1":11,"2":9,"3":12,"6":8},
 "Weapon":{"Id":%d,"Level":60,"BreakLevel":5,"UpgradeLevel":1},"EquippedList":[%s]}`, id, []int{2, 1, 0, 0, 3, 5}[i], 14000+id/10, strings.Join(rows, ",")))
	}
	return fmt.Sprintf(`{"uid":%q,"ttl":%d,"PlayerInfo":{"SocialDetail":{"ProfileDetail":{"Nickname":"星灯事务所","Level":60}},"ShowcaseDetail":{"AvatarList":[%s]}}}`, testUID, ttl, strings.Join(agents, ","))
}

func fixture(t *testing.T) panel {
	t.Helper()
	var r response
	if err := json.Unmarshal([]byte(sample(120)), &r); err != nil {
		t.Fatal(err)
	}
	return build(r, testUID, at)
}

func TestStatsAndCards(t *testing.T) {
	v := fixture(t)
	if len(v.Agents) != 6 || v.Level != 60 || v.Name != "星灯事务所" {
		t.Fatal(v.Name)
	}
	a := v.Agents[0]
	if !a.matches("雅") || !a.matches("星见雅") || !a.matches("MIYABI") || a.matches("雅雅") || a.Engine != "霰落星殿" || a.Sets != "4 折枝剑歌 + 2 啄木鸟电音" {
		t.Fatal(a)
	}
	// Crit rate: base 5 + engine 24 + slot 4 main 24 + five subs 24 + two-piece 8.
	if a.Stats[0].Value != "9873" || a.Stats[4].Value != "85%" || a.Stats[5].Value != "123.6%" || a.EngineStats[1].Value != "24%" {
		t.Fatal(a.Stats, a.EngineStats)
	}
	if v.Agents[5].Skills[0].Value != "16" || v.Agents[4].Skills[0].Value != "14" {
		t.Fatal("mindscape")
	}
	for i, d := range a.Discs {
		if d.Slot != i+1 || d.Name == "" || len(d.Subs) != 4 || d.Subs[0].Value != "9.6%" {
			t.Fatal(d)
		}
	}
	v.Name = "<script>alert(1)</script>"
	for _, detail := range []*agent{nil, &a} {
		v.Detail = detail
		html, err := tmpl.Render(v)
		if err != nil || strings.Contains(html, "<script") || strings.Contains(html, "http") || !strings.Contains(html, `id="ready"`) || !strings.Contains(html, "&lt;script") || strings.Contains(html, testUID) {
			t.Fatalf("unsafe template: %v", err)
		}
	}
}

func TestUnknownAndHidden(t *testing.T) {
	var r response
	if err := json.Unmarshal([]byte(`{"PlayerInfo":{"ShowcaseDetail":{"AvatarList":[{"Id":1091,"IsHidden":true},{"Id":9999,"Weapon":{"Id":99998},"EquippedList":[{"Slot":3,"Equipment":{"Id":99943,"RandomPropertyList":[{"PropertyId":77777,"PropertyValue":42}]}}]}]}}}`), &r); err != nil {
		t.Fatal(err)
	}
	v := build(r, testUID, at)
	if len(v.Agents) != 1 || !v.Agents[0].matches("#9999") {
		t.Fatal(v)
	}
	v.Detail = &v.Agents[0]
	for _, part := range []string{"#9999", "#99998", "#99943", "#77777 42"} {
		if !strings.Contains(v.text(), part) {
			t.Fatal(v.text())
		}
	}
}

// Redirect the transport only after the production request has been built.
type localTransport struct {
	target *url.URL
	inner  http.RoundTripper
}

func (l localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme = l.target.Scheme
	clone.URL.Host = l.target.Host
	return l.inner.RoundTrip(clone)
}

func server(t *testing.T, h http.HandlerFunc) *client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	c := newClient()
	c.http.Transport = localTransport{u, srv.Client().Transport}
	return c
}

func TestTTLFlight(t *testing.T) {
	for ttl, want := range map[int]int{0: 120, 5: 60, 201: 201} {
		var calls atomic.Int32
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/api/zzz/uid/"+testUID || r.UserAgent() != ua || r.Header.Get("Cookie") != "" {
				t.Error("unexpected request")
			}
			time.Sleep(12 * time.Millisecond)
			fmt.Fprint(w, sample(ttl))
		})
		now := at
		c.now = func() time.Time { return now }
		var wg sync.WaitGroup
		for range 32 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, msg := c.get(t.Context(), testUID)
				if msg != "" || len(v.Agents) != 6 {
					t.Error(msg)
				}
			}()
		}
		wg.Wait()
		now = now.Add(time.Duration(want-1) * time.Second)
		c.get(t.Context(), testUID)
		if calls.Load() != 1 {
			t.Fatal("early refresh")
		}
		now = now.Add(time.Second)
		c.get(t.Context(), testUID)
		if calls.Load() != 2 {
			t.Fatal("stale cache")
		}
	}
}

func TestStatusAndTransport(t *testing.T) {
	for code, hint := range map[int]string{400: "格式", 404: "未公开", 424: "维护", 429: "频繁", 500: "异常", 503: "异常", 200: "异常", 302: "异常"} {
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			if code == 302 {
				http.Redirect(w, r, "https://invalid.example", 302)
				return
			}
			w.WriteHeader(code)
			if code == 200 {
				fmt.Fprint(w, strings.Repeat(" ", limit)+sample(120))
				return
			}
			fmt.Fprint(w, testUID)
		})
		_, msg := c.get(t.Context(), testUID)
		if !strings.Contains(msg, hint) || strings.Contains(msg, testUID) || strings.Contains(msg, "http") {
			t.Fatal(msg)
		}
	}
	for _, s := range []string{"http://enka.network", "https://enka.network.invalid", "https://enka.network:80", "https://localhost", "https://user@enka.network"} {
		u, _ := url.Parse(s)
		if allowed(u) {
			t.Fatal(s)
		}
	}
	for _, addr := range []string{"127.0.0.1:443", "[::1]:443", "192.168.0.1:443", "10.0.0.1:443", "169.254.1.1:443", "100.64.0.1:443"} {
		if checkSocket("", addr, nil) == nil {
			t.Fatal(addr)
		}
	}
	req, _ := http.NewRequest("GET", endpoint+testUID, nil)
	if newClient().http.CheckRedirect(req, make([]*http.Request, 4)) == nil {
		t.Fatal("redirect limit")
	}
}

type memory struct {
	sdk.KVStore
	sync.Mutex
	data     map[string][]byte
	conflict bool
}

func (m *memory) Get(_ context.Context, k string) ([]byte, error) {
	m.Lock()
	defer m.Unlock()
	if v, ok := m.data[k]; ok {
		return bytes.Clone(v), nil
	}
	return nil, sdk.ErrKeyNotFound
}

func (m *memory) CompareAndSwap(_ context.Context, k string, old, next []byte, _ time.Duration) (bool, error) {
	m.Lock()
	defer m.Unlock()
	if m.conflict {
		m.conflict = false
		return false, nil
	}
	if !bytes.Equal(old, m.data[k]) {
		return false, nil
	}
	m.data[k] = bytes.Clone(next)
	return true, nil
}

func (m *memory) Delete(_ context.Context, k string) error {
	m.Lock()
	defer m.Unlock()
	delete(m.data, k)
	return nil
}

func TestConcurrentBinding(t *testing.T) {
	m := &memory{data: map[string][]byte{}, conflict: true}
	c := &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Event: &sdk.Event{UserID: 2}}
	key := bindingKey(c)
	c.Runtime.AccountID++
	if key == bindingKey(c) {
		t.Fatal("account isolation")
	}
	c.Runtime.AccountID--
	c.Event.UserID++
	if key == bindingKey(c) {
		t.Fatal("user isolation")
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			uid := testUID
			if i%2 == 0 {
				uid = ""
			}
			if err := bind(t.Context(), m, key, uid); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if bind(t.Context(), m, key, "") != nil || len(m.data) > 0 {
		t.Fatal("unbind")
	}
}

type sender struct {
	sdk.Sender
	last sdk.Segment
}

func (s *sender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.last = out.Message[0]
	return sdk.SendResult{}, nil
}

type renderer struct {
	sdk.Renderer
	data []byte
}

func (r renderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	return sdk.RenderOutcome{Image: &sdk.RenderImage{Data: r.data}}
}

type claimed struct{ sdk.CommandArbiter }

func (claimed) ClaimsHigherPriority(string) bool { return true }

func TestCommands(t *testing.T) {
	p := &plugin{api: server(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, sample(120)) })}
	s := &sender{}
	c := &sdk.Context{Sender: s, Store: &memory{data: map[string][]byte{}}, Render: renderer{}, Event: &sdk.Event{PostType: "message", SelfID: 1, MessageType: "private", UserID: 2}}
	for _, tc := range []struct{ cmd, want string }{
		{"#zzz绑定1234567", ""}, {"/zzz绑定12345678901", ""}, {"#zzz绑定10000001", "已绑定"}, {"#绝区零展柜", "星见雅"}, {"/ZZZ面板 雅", "6 号位"}, {"#zzz面板 未知", "找不到"}, {"#zzz解除绑定", "已解除"}, {"zzz展柜", "请先"}, {"zzz面板列表 1000000001", "星见雅"}, {"#zzz面板帮助", "公开展柜"},
	} {
		c.Event.Message = []sdk.Segment{sdk.Text(tc.cmd)}
		result, err := p.handle(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" {
			if result != sdk.Next {
				t.Fatal("invalid UID")
			}
			continue
		}
		msg, _ := s.last.Data["text"].(string)
		if result != sdk.Stop || !strings.Contains(msg, tc.want) || strings.Contains(msg, testUID) || strings.Contains(msg, "1000000001") {
			t.Errorf("%s %q", tc.want, msg)
		}
	}
	c.Commands = claimed{}
	if res, _ := p.handle(t.Context(), c); res != sdk.Next {
		t.Fatal("priority")
	}
	c.Commands = nil
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	c.Render = renderer{data: buf.Bytes()}
	c.Event.Message = []sdk.Segment{sdk.Text("#zzz面板 雅 " + testUID)}
	if _, err := p.handle(t.Context(), c); err != nil || s.last.Type != "image" {
		t.Fatal(err, s.last.Type)
	}
}

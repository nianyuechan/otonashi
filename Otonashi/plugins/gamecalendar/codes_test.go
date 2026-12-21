package gamecalendar

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const homeJSON = `{"retcode":0,"data":{"navigator":[{"name":"活动","app_path":"?act_id=ignore"},{"name":"特别节目","app_path":"app://live?url=live%3Fact_id%3Dshow%26a%3D1"}]}}`
const liveJSON = `{"retcode":0,"data":{"live":{"title":"<b>版本前瞻</b>","start":"2026-12-18 10:00:00","is_end":false,"code_ver":7}}}`
const codesJSON = `{"retcode":0,"data":{"code_list":[{"code":" FIRST ","title":"<b>奖励</b> × 100"},{"code":"  "},{"code":"SECOND","title":"&lt;i&gt;摩拉&lt;/i&gt;"}]}}`

func codeFixture(t *testing.T, h http.HandlerFunc) Options {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return Options{Now: fixedNow, HTTPClient: s.Client(), CodeEndpoints: &CodeEndpoints{s.URL + "/home", s.URL + "/index", s.URL + "/refresh"}}
}

func TestThreeGameCodes(t *testing.T) {
	var homes atomic.Int32
	allStarted := make(chan struct{})
	opts := codeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Cookie") != "" {
			t.Error("expected cookie-free GET")
		}
		act := r.Header.Get("x-rpc-act_id")
		switch r.URL.Path {
		case "/home":
			if act != "" {
				t.Error("unexpected act header")
			}
			if homes.Add(1) == 3 {
				close(allStarted)
			}
			select {
			case <-allStarted:
			case <-time.After(time.Second):
				t.Error("queries did not overlap")
				return
			}
			fmt.Fprint(w, strings.Replace(homeJSON, "show", "show"+r.URL.Query().Get("gids"), 1))
		case "/index":
			fmt.Fprint(w, strings.Replace(liveJSON, ":7", `:"`+act+`"`, 1))
		case "/refresh":
			q := r.URL.Query()
			if q.Get("version") != act || q.Get("time") != strconv.FormatInt(fixedNow().Unix(), 10) {
				t.Error("incorrect refresh parameters")
			}
			fmt.Fprint(w, strings.Replace(codesJSON, "FIRST", act, 1))
		default:
			t.Error("unexpected route")
		}
	})
	p := NewWithOptions(opts).(*plugin)
	results := p.codes.fetch(t.Context(), allGames)
	for i, want := range []string{"show2", "show6", "show8"} {
		r := results[i]
		if r.Game != allGames[i] || r.Status != available || r.Title != "版本前瞻" || r.Start != "2026-12-18 10:00" || len(r.Codes) != 2 || r.Codes[0] != (reward{want, "奖励 × 100"}) || r.Codes[1] != (reward{"SECOND", "摩拉"}) {
			t.Fatalf("%+v", r)
		}
	}
}

func TestCodeStates(t *testing.T) {
	const empty = `{"retcode":0,"data":{"code_list":[]}}`
	const bad = `{"retcode":-1,"message":"opaque"}`
	ended := strings.Replace(liveJSON, "false", "true", 1)
	for _, tc := range []struct {
		name, home, index, refresh string
		status                     codeStatus
	}{
		{"no id", strings.Replace(homeJSON, "act_id%", "other%", 1), "", "", inactive},
		{"future", homeJSON, strings.Replace(liveJSON, "10:00", "20:00", 1), "", pending},
		{"waiting", homeJSON, liveJSON, empty, pending},
		{"ended", homeJSON, ended, empty, inactive},
		{"after show", homeJSON, ended, codesJSON, available},
		{"home error", bad, "", "", unavailable},
		{"index error", homeJSON, bad, "", unavailable},
		{"refresh error", homeJSON, liveJSON, bad, unavailable},
		{"malformed", homeJSON, liveJSON, "{", unavailable},
		{"timeout", "timeout", "", "", unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := codeFixture(t, func(w http.ResponseWriter, r *http.Request) {
				body := map[string]string{"/home": tc.home, "/index": tc.index, "/refresh": tc.refresh}[r.URL.Path]
				if body == "" {
					t.Errorf("unexpected %s", r.URL.Path)
				}
				if body == "timeout" {
					<-r.Context().Done()
					return
				}
				fmt.Fprint(w, body)
			})
			if tc.name == "timeout" {
				opts.Timeout = 60 * time.Millisecond
			}
			result := NewWithOptions(opts).(*plugin).codes.game(t.Context(), GameZZZ)
			_, msg, _ := codeMessages([]codeResult{result})
			if result.Status != tc.status || strings.Contains(msg, "opaque") || tc.name == "future" && (!strings.Contains(msg, "版本前瞻") || !strings.Contains(msg, "20:00")) {
				t.Fatal(msg)
			}
		})
	}
}

func TestCodeCacheAndFlight(t *testing.T) {
	var calls atomic.Int32
	opts := codeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		fmt.Fprint(w, map[string]string{"/home": homeJSON, "/index": liveJSON, "/refresh": codesJSON}[r.URL.Path])
	})
	now := fixedNow()
	opts.Now = func() time.Time { return now }
	p := NewWithOptions(opts).(*plugin)
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if p.codes.game(t.Context(), GameGenshin).Status != available {
				t.Error("missing codes")
			}
		}()
	}
	wg.Wait()
	now = now.Add(179 * time.Second)
	p.codes.game(t.Context(), GameGenshin)
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	now = now.Add(time.Second)
	p.codes.game(t.Context(), GameGenshin)
	if calls.Load() != 6 {
		t.Fatal(calls.Load())
	}
}

func TestCodeHosts(t *testing.T) {
	c := New().(*plugin).codes
	for _, endpoint := range []string{officialCodes.Home, officialCodes.Index, officialCodes.Refresh} {
		if err := c.validate(endpoint); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{"https://other.mihoyo.com", "https://bbs-api.miyoushe.com.invalid", "http://api-takumi.mihoyo.com", "https://127.0.0.1", "https://api-takumi.mihoyo.com:1234"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if c.validate(raw) == nil || c.redirect(req, nil) == nil {
			t.Fatal(raw)
		}
	}
	opts := codeFixture(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://invalid.example", 302) })
	if NewWithOptions(opts).(*plugin).codes.game(t.Context(), GameZZZ).Status != unavailable {
		t.Error("unexpected redirect")
	}
}

type claimedCodes struct{ sdk.CommandArbiter }

func (claimedCodes) ClaimsHigherPriority(string) bool { return true }

func TestCodeReplies(t *testing.T) {
	opts := codeFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("gids") == "2" {
			fmt.Fprint(w, `{"retcode":0,"data":{"navigator":[]}}`)
			return
		}
		fmt.Fprint(w, map[string]string{"/home": homeJSON, "/index": liveJSON, "/refresh": codesJSON}[r.URL.Path])
	})
	p := NewWithOptions(opts).(*plugin)
	good := fakeRenderer{img: &sdk.RenderImage{Data: makeTinyPNG()}}
	for _, tc := range []struct {
		cmd      string
		render   fakeRenderer
		want     int
		contains string
	}{
		{"/ZzZ前瞻兑换码 ", good, 2, "FIRST  奖励 × 100\nSECOND  摩拉"},
		{"#兑换码", good, 2, "崩坏：星穹铁道"},
		{"星铁兑换码", fakeRenderer{err: context.DeadlineExceeded}, 1, "SECOND"},
		{"#二游兑换码", fakeRenderer{}, 1, "当前暂无进行中的前瞻活动"},
		{"原神前瞻兑换码", good, 1, "当前暂无进行中的前瞻活动"},
		{"#前瞻兑换码", good, 0, ""},
	} {
		s := &fakeSender{}
		c := &sdk.Context{Event: &sdk.Event{PostType: "message", MessageType: "group", GroupID: 123, UserID: 456, Message: []sdk.Segment{sdk.Text(tc.cmd)}}, Sender: s, Render: tc.render}
		if tc.want == 0 {
			c.Commands = claimedCodes{}
		}
		res, err := p.handleMessage(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == 0 {
			if res != sdk.Next || len(s.messages) != 0 {
				t.Fatal("claimed command")
			}
			continue
		}
		if res != sdk.Stop || len(s.messages) != 1 {
			t.Fatal(tc.cmd)
		}
		m := s.messages[0].Message
		if len(m) != tc.want || tc.want == 2 && m[0].Type != "image" || m[len(m)-1].Type != "text" || !strings.Contains(fmt.Sprint(m[len(m)-1].Data["text"]), tc.contains) {
			t.Errorf("%s: wrong segments %v", tc.cmd, m)
		}
	}
}

func TestCodeTemplate(t *testing.T) {
	view, _, _ := codeMessages([]codeResult{{Game: GameZZZ, Title: "<script>fake</script>", Status: available, Codes: []reward{{"ABC", "<b>reward</b>"}}}, {Game: GameGenshin, Status: pending}})
	page, err := codeTemplate.Render(view)
	if err != nil || strings.Contains(page, "http") || strings.Contains(page, "<script") || !strings.Contains(page, "&lt;b&gt;") || !strings.Contains(page, `id="ready"`) {
		t.Fatalf("invalid card: %v", err)
	}
}

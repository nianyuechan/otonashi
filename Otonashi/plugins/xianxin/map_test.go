package xianxin

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMapCommandTreeCacheAndExpiry(t *testing.T) {
	clock := &testClock{now: time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)}
	var calls int
	var mu sync.Mutex
	var lastHeader http.Header
	var lastQuery map[string]string
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/common/map_user/ys_obc/v1/map/label/tree" {
			http.NotFound(writer, request)
			return
		}
		mu.Lock()
		calls++
		lastHeader = request.Header.Clone()
		lastQuery = map[string]string{
			"map_id": request.URL.Query().Get("map_id"),
			"app_sn": request.URL.Query().Get("app_sn"),
			"lang":   request.URL.Query().Get("lang"),
		}
		mu.Unlock()
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"tree": []any{
			map[string]any{"id": 1, "name": "神瞳", "children": []any{
				map[string]any{"id": 11, "name": "风神瞳"},
				map[string]any{"id": 12, "name": "岩神瞳"},
			}},
			map[string]any{"id": 2, "name": "宝箱", "children": []any{
				map[string]any{"id": 21, "name": "普通宝箱"},
			}},
			map[string]any{"id": 3, "name": "任务"},
		}}})
	}
	instance, _, _ := newTestPlugin(t, handler, func(options *Options) {
		options.Now = clock.Now
	})

	call := func(text string) string {
		t.Helper()
		sender := &captureSender{}
		ctx := groupContext(sender, text, map[string]any{"cooldown_seconds": 0})
		result, err := instance.handleCommand(context.Background(), ctx)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q = %v, %v", text, result, err)
		}
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("%q reply = %#v", text, sent)
		}
		return messageText(t, sent[0])
	}

	overview := call("#大地图")
	for _, want := range []string{"【原神官方互动地图】", "主入口：" + officialMapURL, "热门分类：神瞳、宝箱、任务", "#大地图 神瞳"} {
		if !strings.Contains(overview, want) {
			t.Fatalf("overview missing %q: %q", want, overview)
		}
	}
	mu.Lock()
	if calls != 1 {
		t.Fatalf("map calls = %d, want 1", calls)
	}
	if got := lastQuery; got["map_id"] != "2" || got["app_sn"] != "ys_obc" || got["lang"] != "zh-cn" {
		t.Fatalf("map query = %v", got)
	}
	if lastHeader.Get("User-Agent") != pluginkit.MiyousheUserAgent || lastHeader.Get("Referer") != "https://bbs.mihoyo.com/" {
		t.Fatalf("map headers = UA %q Referer %q", lastHeader.Get("User-Agent"), lastHeader.Get("Referer"))
	}
	mu.Unlock()

	matched := call("#大地图 风神瞳")
	for _, want := range []string{"匹配分类：", "神瞳 / 风神瞳", "地图入口：" + officialMapURL} {
		if !strings.Contains(matched, want) {
			t.Fatalf("matched missing %q: %q", want, matched)
		}
	}
	mu.Lock()
	if calls != 1 {
		t.Fatalf("cache hit calls = %d, want 1", calls)
	}
	mu.Unlock()

	missed := call("#大地图 不存在")
	if !strings.Contains(missed, "没有找到") || !strings.Contains(missed, officialMapURL) {
		t.Fatalf("miss reply = %q", missed)
	}
	mu.Lock()
	if calls != 1 {
		t.Fatalf("cache hit miss calls = %d, want 1", calls)
	}
	mu.Unlock()

	clock.advance(31 * time.Minute)
	_ = call("#大地图 宝箱")
	mu.Lock()
	if calls != 2 {
		t.Fatalf("expired cache calls = %d, want 2", calls)
	}
	mu.Unlock()
}

func TestMapCommandErrorFallback(t *testing.T) {
	handler := func(writer http.ResponseWriter, request *http.Request) {
		writeJSON(t, writer, map[string]any{"retcode": -1, "message": "busy"})
	}
	instance, _, _ := newTestPlugin(t, handler, nil)
	sender := &captureSender{}
	ctx := groupContext(sender, "#大地图", map[string]any{"cooldown_seconds": 0})
	result, err := instance.handleCommand(context.Background(), ctx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("map error = %v, %v", result, err)
	}
	sent := sender.sent()
	if len(sent) != 1 || !strings.Contains(messageText(t, sent[0]), "暂时不可用") {
		t.Fatalf("map error reply = %#v", sent)
	}
}

func TestMapConcurrentCacheSafety(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/common/map_user/ys_obc/v1/map/label/tree" {
			http.NotFound(writer, request)
			return
		}
		mu.Lock()
		calls++
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		writeJSON(t, writer, map[string]any{"retcode": 0, "data": map[string]any{"tree": []any{
			map[string]any{"id": 1, "name": "神瞳"},
			map[string]any{"id": 2, "name": "宝箱"},
		}}})
	}
	instance, _, _ := newTestPlugin(t, handler, nil)
	const workers = 16
	var wait sync.WaitGroup
	senders := make([]*captureSender, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			sender := &captureSender{}
			senders[index] = sender
			ctx := groupContext(sender, "#大地图 神瞳", map[string]any{"cooldown_seconds": 0})
			result, err := instance.handleCommand(context.Background(), ctx)
			if err != nil {
				errs <- fmt.Errorf("worker %d: %w", index, err)
				return
			}
			if result != sdk.Stop {
				errs <- fmt.Errorf("worker %d did not stop", index)
			}
		}(i)
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for i, sender := range senders {
		sent := sender.sent()
		if len(sent) != 1 || sent[0].Message[0].Type != "text" {
			t.Fatalf("worker %d reply = %#v", i, sent)
		}
		if text := messageText(t, sent[0]); !strings.Contains(text, officialMapURL) || !strings.Contains(text, "神瞳") {
			t.Fatalf("worker %d text = %q", i, text)
		}
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("concurrent map fetches = %d, want 1", gotCalls)
	}
}

func TestParseMapTreeAlternativeShape(t *testing.T) {
	labels, hot := parseMapTree(map[string]any{"label_list": []any{
		map[string]any{"label_name": "探索度", "list": []any{map[string]any{"title": "蒙德探索度"}}},
	}})
	if len(labels) != 2 || labels[0].Path != "探索度" || labels[1].Path != "探索度 / 蒙德探索度" {
		t.Fatalf("labels = %+v", labels)
	}
	if len(hot) != 1 || hot[0] != "探索度" {
		t.Fatalf("hot = %v", hot)
	}
}

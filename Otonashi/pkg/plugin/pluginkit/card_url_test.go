package pluginkit

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestExtractCardURLsPriorityAndDecoding(t *testing.T) {
	payload := `{"app":"com.tencent.structmsg","meta":{"detail_1":{` +
		`"title":"标题里的 https://evil.example/ignored",` +
		`"url":"https:\/\/example.com\/preview",` +
		`"jumpUrl":"https:\/\/github.com\/owner\/repo?tab=readme&amp;x=1",` +
		`"qqdocurl":"https:\/\/b23.tv\/abc123?p=2&amp;t=1"}}}`
	candidates := ExtractCardURLsFromData(map[string]any{"data": payload})
	if len(candidates) != 3 {
		t.Fatalf("candidates = %#v, want three keyed URLs", candidates)
	}
	if candidates[0].Priority != 0 || candidates[0].Field != "qqdocurl" ||
		candidates[0].URL != "https://b23.tv/abc123?p=2&t=1" {
		t.Fatalf("qqdocurl candidate = %#v", candidates[0])
	}
	if candidates[1].Priority != 1 || candidates[1].Field != "jumpurl" ||
		candidates[1].URL != "https://github.com/owner/repo?tab=readme&x=1" {
		t.Fatalf("jumpUrl candidate = %#v", candidates[1])
	}
	if candidates[2].Priority != 2 || candidates[2].Field != "url" ||
		candidates[2].URL != "https://example.com/preview" {
		t.Fatalf("url candidate = %#v", candidates[2])
	}
	for _, candidate := range candidates {
		if strings.Contains(candidate.URL, "evil.example") {
			t.Fatalf("non-URL title leaked into candidates: %#v", candidate)
		}
	}
}

func TestExtractCardURLsPayloadForms(t *testing.T) {
	payload := `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`
	percentEncoded := url.QueryEscape(payload)
	doubleEscaped := strconv.Quote(payload)
	cases := []struct {
		name string
		data map[string]any
	}{
		{"data string", map[string]any{"data": payload}},
		{"data percent encoded", map[string]any{"data": percentEncoded}},
		{"data double escaped string", map[string]any{"data": doubleEscaped}},
		{"content string", map[string]any{"content": payload}},
		{"json string", map[string]any{"json": payload}},
		{"data map", map[string]any{"data": map[string]any{
			"app": "com.tencent.miniapp_01", "meta": map[string]any{
				"detail_1": map[string]any{"qqdocurl": "https://b23.tv/abc123"},
			},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidates := ExtractCardURLsFromData(tc.data)
			if len(candidates) != 1 || candidates[0].URL != "https://b23.tv/abc123" || candidates[0].Priority != 0 {
				t.Fatalf("candidates = %#v", candidates)
			}
		})
	}
}

func TestExtractCardURLsScalarFallback(t *testing.T) {
	candidates := ExtractCardURLsFromData(map[string]any{
		"app": "com.tencent.structmsg",
		"meta": map[string]any{
			"news": map[string]any{"preview": "点这里看 https://example.com/article。"},
		},
	})
	if len(candidates) != 1 {
		t.Fatalf("fallback candidates = %#v", candidates)
	}
	if candidates[0].URL != "https://example.com/article" || candidates[0].Priority != 3 ||
		candidates[0].Field != "preview" || candidates[0].Path != "meta.news.preview" {
		t.Fatalf("fallback candidate = %#v", candidates[0])
	}

	keyedInvalid := ExtractCardURLsFromData(map[string]any{
		"url":  "file:///etc/passwd",
		"meta": map[string]any{"description": "备用 https://example.com/b"},
	})
	if len(keyedInvalid) != 1 || keyedInvalid[0].URL != "https://example.com/b" || keyedInvalid[0].Priority != 3 {
		t.Fatalf("invalid keyed field did not fall back cleanly: %#v", keyedInvalid)
	}
}

func TestExtractCardURLsRejectsDangerousValues(t *testing.T) {
	cases := []string{
		"https://user:pass@example.com/secret",
		"https://example.com:8443/secret",
		"file:///etc/passwd",
		"mqqapi://forward?url=https://example.com/a",
		"evilhttps://example.com/a",
		"https://example.com/a b",
	}
	for _, value := range cases {
		t.Run(value, func(t *testing.T) {
			if candidates := ExtractCardURLsFromData(map[string]any{"url": value}); len(candidates) != 0 {
				t.Fatalf("dangerous URL accepted: %#v", candidates)
			}
		})
	}
}

func TestExtractCardURLsDeduplicatesByBestPriority(t *testing.T) {
	candidates := ExtractCardURLsFromData(map[string]any{
		"url": "https://example.com/same#fragment",
		"meta": map[string]any{
			"detail_1": map[string]any{"qqdocurl": "https://EXAMPLE.com/same"},
		},
	})
	if len(candidates) != 1 {
		t.Fatalf("dedup candidates = %#v", candidates)
	}
	if candidates[0].Priority != 0 || candidates[0].Field != "qqdocurl" || candidates[0].URL != "https://example.com/same" {
		t.Fatalf("dedup winner = %#v", candidates[0])
	}
}

func TestExtractCardURLsBoundsDepthPayloadAndNodes(t *testing.T) {
	t.Run("payload over 64 KiB", func(t *testing.T) {
		payload := strings.Repeat("a", maxCardPayloadBytes) + "https://example.com/oversize"
		if candidates := ExtractCardURLsFromData(map[string]any{"data": payload}); len(candidates) != 0 {
			t.Fatalf("oversize payload accepted: %#v", candidates)
		}
	})
	t.Run("depth over 16", func(t *testing.T) {
		var nested any = map[string]any{"url": "https://example.com/deep"}
		for index := 0; index < maxCardJSONDepth+3; index++ {
			nested = map[string]any{"nested": nested}
		}
		if candidates := ExtractCardURLsFromData(map[string]any{"root": nested}); len(candidates) != 0 {
			t.Fatalf("deep payload accepted: %#v", candidates)
		}
	})
	t.Run("node budget", func(t *testing.T) {
		data := make(map[string]any, maxCardJSONNodes+100)
		for index := 0; index < maxCardJSONNodes; index++ {
			data[fmt.Sprintf("key%04d", index)] = fmt.Sprintf("value%04d", index)
		}
		data["zzzz-last"] = "https://example.com/beyond-budget"
		if candidates := ExtractCardURLsFromData(data); len(candidates) != 0 {
			t.Fatalf("node budget did not stop walk: %#v", candidates)
		}
	})
}

func TestExtractJSONCardURLsIgnoresTextAndPrefixesPaths(t *testing.T) {
	segments := []sdk.Segment{
		sdk.Text("https://example.com/from-text"),
		{Type: "json", Data: map[string]any{"data": `{"url":"https://example.com/first"}`}},
		{Type: "JSON", Data: map[string]any{"data": `{"url":"https://example.com/second"}`}},
	}
	candidates := ExtractJSONCardURLs(segments)
	if len(candidates) != 2 {
		t.Fatalf("candidates = %#v, want two json-only URLs", candidates)
	}
	if candidates[0].URL != "https://example.com/first" || !strings.HasPrefix(candidates[0].Path, "json[1]") {
		t.Fatalf("first candidate = %#v", candidates[0])
	}
	if candidates[1].URL != "https://example.com/second" || !strings.HasPrefix(candidates[1].Path, "json[2]") {
		t.Fatalf("second candidate = %#v", candidates[1])
	}
}

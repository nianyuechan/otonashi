package rconsole

import (
	"net/url"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func jsonCardSegment(payload string) sdk.Segment {
	return sdk.Segment{Type: "json", Data: map[string]any{"data": payload}}
}

func TestParseVideoRefsFromJSONCards(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    []videoRef
	}{
		{
			name:    "miniapp qqdocurl short link",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/b23.tv\/abc123"}}}`,
			want:    []videoRef{{URL: "https://b23.tv/abc123"}},
		},
		{
			name:    "miniapp escaped slash and entity",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/www.bilibili.com\/video\/BV1xx411c7mD?p=2&amp;t=1"}}}`,
			want:    []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD?p=2", Page: 2}},
		},
		{
			name:    "structmsg news jumpUrl",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://www.bilibili.com/video/BV1xx411c7mD?p=3"}}}`,
			want:    []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD?p=3", Page: 3}},
		},
		{
			name:    "generic url short link",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"url":"https://b23.tv\/abc123"}}}`,
			want:    []videoRef{{URL: "https://b23.tv/abc123"}},
		},
		{
			name:    "percent encoded payload",
			payload: url.QueryEscape(`{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/www.bilibili.com\/video\/BV1xx411c7mD"}}}`),
			want:    []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"}},
		},
		{
			name:    "non-target title is ignored",
			payload: `{"app":"com.tencent.structmsg","meta":{"detail_1":{"title":"https://b23.tv\/evil","qqdocurl":"https://b23.tv\/good"}}}`,
			want:    []videoRef{{URL: "https://b23.tv/good"}},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := parseVideoRefsFromSegments([]sdk.Segment{jsonCardSegment(test.payload)})
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseVideoRefsFromSegments() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestParseJSONCardsRejectForgedHosts(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{
			name:    "evil host carrying a BV id",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https://evil.example/video/BV1xx411c7mD"}}}`,
		},
		{
			name:    "lookalike short host suffix",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https://b23.tv.evil.example/abc123"}}}`,
		},
		{
			name:    "lookalike bilibili prefix",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://evilbilibili.com/video/BV1xx411c7mD"}}}`,
		},
		{
			name:    "credentials",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://user:pass@b23.tv/abc123"}}}`,
		},
		{
			name:    "explicit port",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://b23.tv:8443/abc123"}}}`,
		},
		{
			name:    "www short host is not in the card allowlist",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://www.b23.tv/abc123"}}}`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := parseVideoRefsFromSegments([]sdk.Segment{jsonCardSegment(test.payload)}); len(got) != 0 {
				t.Fatalf("forged card link accepted: %#v", got)
			}
		})
	}
}

func TestParseTextAndJSONSegmentsTogether(t *testing.T) {
	segments := []sdk.Segment{
		sdk.Text("先看 BV1xx411c7mD"),
		jsonCardSegment(`{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://www.bilibili.com/video/BV1xx411c7mD"}}}`),
	}
	got := parseVideoRefsFromSegments(segments)
	want := []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("text + json refs = %#v, want %#v", got, want)
	}
}

func TestParseVideoRefs(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []videoRef
	}{
		{
			name: "bare bv",
			text: "看看 BV1xx411c7mD",
			want: []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"}},
		},
		{
			name: "bare av",
			text: "av170001 这个",
			want: []videoRef{{ID: "av170001", URL: "https://www.bilibili.com/video/av170001"}},
		},
		{
			name: "direct url with page",
			text: "https://www.bilibili.com/video/BV1xx411c7mD?p=2",
			want: []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD?p=2", Page: 2}},
		},
		{
			name: "direct url with page and extra query",
			text: "https://www.bilibili.com/video/BV1xx411c7mD?p=3&t=42",
			want: []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD?p=3", Page: 3}},
		},
		{
			name: "short link",
			text: "https://b23.tv/abc123",
			want: []videoRef{{URL: "https://b23.tv/abc123"}},
		},
		{
			name: "short link without scheme",
			text: "bili2233.cn/xyz",
			want: []videoRef{{URL: "https://bili2233.cn/xyz"}},
		},
		{
			name: "dedupe",
			text: "BV1xx411c7mD 和 https://www.bilibili.com/video/BV1xx411c7mD",
			want: []videoRef{{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"}},
		},
		{
			name: "multiple",
			text: "BV1xx411c7mD av170001",
			want: []videoRef{
				{ID: "BV1xx411c7mD", URL: "https://www.bilibili.com/video/BV1xx411c7mD"},
				{ID: "av170001", URL: "https://www.bilibili.com/video/av170001"},
			},
		},
		{
			name: "unrelated",
			text: "今天没有视频",
			want: nil,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := parseVideoRefs(test.text)
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseVideoRefs(%q) = %#v, want %#v", test.text, got, test.want)
			}
		})
	}
}

func TestExtractVideoIDAndCoverNormalization(t *testing.T) {
	if id := extractVideoID("https://www.bilibili.com/video/av170001?p=3"); id != "av170001" {
		t.Fatalf("extractVideoID = %q", id)
	}
	cover := normalizeCoverURL("https://i0.hdslb.com/bfs/archive/cover.jpg@672w_378h_1c.webp")
	if cover != "https://i0.hdslb.com/bfs/archive/cover.jpg" {
		t.Fatalf("normalized cover = %q", cover)
	}
	for _, test := range []struct {
		name string
		raw  string
		want string
	}{
		{"http scheme", "http://i1.hdslb.com/bfs/archive/cover.png", "https://i1.hdslb.com/bfs/archive/cover.png"},
		{"protocol relative", "//i2.hdslb.com/bfs/archive/cover.jpg", "https://i2.hdslb.com/bfs/archive/cover.jpg"},
		{"protocol relative derivative", "//i0.hdslb.com/bfs/archive/cover.jpg@320w.webp", "https://i0.hdslb.com/bfs/archive/cover.jpg"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeCoverURL(test.raw); got != test.want {
				t.Fatalf("normalizeCoverURL(%q) = %q, want %q", test.raw, got, test.want)
			}
		})
	}
	if cover := normalizeCoverURL("https://evil.example/cover.jpg"); cover != "" {
		t.Fatalf("non-Bilibili cover accepted: %q", cover)
	}
	if short := normalizeShortURL("https://user:pass@b23.tv/abc"); short != "" {
		t.Fatalf("short link with credentials accepted: %q", short)
	}
	if cover := normalizeCoverURL("https://user:pass@i0.hdslb.com/cover.jpg"); cover != "" {
		t.Fatalf("cover with credentials accepted: %q", cover)
	}
}

func TestParseXiaoheiheRefsFromText(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []xhhRef
	}{
		{
			name: "plain official post",
			text: "看看 https://www.xiaoheihe.cn/bbs/link/197821301 这个帖子",
			want: []xhhRef{{ID: "197821301", URL: "https://www.xiaoheihe.cn/app/bbs/link/197821301"}},
		},
		{
			name: "app path with share token",
			text: "https://www.xiaoheihe.cn/app/bbs/link/771c72e03652",
			want: []xhhRef{{ID: "771c72e03652", URL: "https://www.xiaoheihe.cn/app/bbs/link/771c72e03652"}},
		},
		{
			name: "api web share query",
			text: "https://api.xiaoheihe.cn/v3/bbs/app/api/web/share?h_camp=link&link_id=771c72e03652",
			want: []xhhRef{{ID: "771c72e03652", URL: "https://www.xiaoheihe.cn/app/bbs/link/771c72e03652"}},
		},
		{
			name: "heybox domain without scheme",
			text: "heybox.cn/bbs/link/ABC123",
			want: []xhhRef{{ID: "ABC123", URL: "https://www.xiaoheihe.cn/app/bbs/link/ABC123"}},
		},
		{
			name: "duplicate links deduplicated",
			text: "https://xiaoheihe.cn/bbs/link/abc https://www.xiaoheihe.cn/bbs/link/abc",
			want: []xhhRef{{ID: "abc", URL: "https://www.xiaoheihe.cn/app/bbs/link/abc"}},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := parseXiaoheiheRefs(test.text); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseXiaoheiheRefs(%q) = %#v, want %#v", test.text, got, test.want)
			}
		})
	}
}

func TestParseXiaoheiheRejectsForgedAndUnsafeLinks(t *testing.T) {
	cases := []string{
		"https://evilxiaoheihe.cn/bbs/link/197821301",
		"https://xiaoheihe.cn.evil.example/bbs/link/197821301",
		"https://user:pass@www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.xiaoheihe.cn:8443/bbs/link/197821301",
		"ftp://www.xiaoheihe.cn/bbs/link/197821301",
		"https://www.xiaoheihe.cn/bbs/link/",
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			if refs := parseXiaoheiheRefs(raw); len(refs) != 0 {
				t.Fatalf("unsafe link accepted: %q -> %#v", raw, refs)
			}
			if ref, ok := parseXiaoheiheURL(raw); ok || ref.ID != "" {
				t.Fatalf("parseXiaoheiheURL(%q) = %#v, true", raw, ref)
			}
		})
	}
}

func TestParseXiaoheiheJSONCards(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    []xhhRef
	}{
		{
			name:    "miniapp escaped qqdocurl",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/www.xiaoheihe.cn\/bbs\/link\/197821301?share=1&amp;from=qq"}}}`,
			want:    []xhhRef{{ID: "197821301", URL: "https://www.xiaoheihe.cn/app/bbs/link/197821301"}},
		},
		{
			name:    "structmsg news jumpUrl",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https:\/\/api.xiaoheihe.cn\/v3\/bbs\/app\/api\/web\/share?link_id=771c72e03652"}}}`,
			want:    []xhhRef{{ID: "771c72e03652", URL: "https://www.xiaoheihe.cn/app/bbs/link/771c72e03652"}},
		},
		{
			name:    "generic url field",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{"url":"https://heybox.cn/bbs/link/ABC123"}}}`,
			want:    []xhhRef{{ID: "ABC123", URL: "https://www.xiaoheihe.cn/app/bbs/link/ABC123"}},
		},
		{
			name:    "percent encoded payload",
			payload: url.QueryEscape(`{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https:\/\/www.xiaoheihe.cn\/bbs\/link\/abc987"}}}`),
			want:    []xhhRef{{ID: "abc987", URL: "https://www.xiaoheihe.cn/app/bbs/link/abc987"}},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := parseXiaoheiheRefsFromSegments([]sdk.Segment{jsonCardSegment(test.payload)})
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("XHH card refs = %#v, want %#v", got, test.want)
			}
			if bili := parseVideoRefsFromSegments([]sdk.Segment{jsonCardSegment(test.payload)}); len(bili) != 0 {
				t.Fatalf("Heybox card was claimed by Bilibili parser: %#v", bili)
			}
		})
	}
}

func TestXiaoheiheCardIgnoresForgedHostsAndTitleText(t *testing.T) {
	payloads := []string{
		`{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https://evilxiaoheihe.cn/bbs/link/197821301","title":"https://www.xiaoheihe.cn/bbs/link/197821301"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https://user:pass@www.xiaoheihe.cn/bbs/link/197821301"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"news":{"url":"https://www.xiaoheihe.cn:9443/bbs/link/197821301"}}}`,
	}
	for _, payload := range payloads {
		if refs := parseXiaoheiheRefsFromSegments([]sdk.Segment{jsonCardSegment(payload)}); len(refs) != 0 {
			t.Fatalf("forged JSON card accepted: %#v", refs)
		}
	}
}

func TestXiaoheiheImageAllowlist(t *testing.T) {
	allowed := []string{
		"https://imgheybox1.max-c.com/bbs/2026/11/26/a.jpg",
		"//imgheybox.max-c.com/bbs/2026/11/26/b.png",
		"http://cdn.max-c.com/bbs/2026/11/26/c.webp",
	}
	for _, raw := range allowed {
		if !isAllowedXhhImageURL(raw) {
			t.Fatalf("official image host rejected: %q", raw)
		}
	}
	rejected := []string{
		"https://evilxiaoheihe.cn/a.jpg",
		"https://max-c.com.evil.example/a.jpg",
		"https://imgheybox1.max-c.com:8443/a.jpg",
		"https://user:pass@imgheybox1.max-c.com/a.jpg",
		"file:///etc/passwd",
		"data:image/png;base64,AAAA",
	}
	for _, raw := range rejected {
		if isAllowedXhhImageURL(raw) {
			t.Fatalf("non-official image host accepted: %q", raw)
		}
	}
	if got := normalizeXhhImageURL("//imgheybox1.max-c.com/a.jpg#frag"); got != "https://imgheybox1.max-c.com/a.jpg" {
		t.Fatalf("normalized image = %q", got)
	}
}

func TestCleanXiaoheiheHTMLAndTruncation(t *testing.T) {
	raw := `<p>第一段&nbsp;&amp;&nbsp;第二段</p><p>第三段 &quot;引号&quot; &#34;双引号&#34;</p><br>尾巴<script>bad()</script>`
	want := `第一段 & 第二段 第三段 "引号" "双引号" 尾巴bad()`
	if got := cleanXhhText(raw); got != want {
		t.Fatalf("cleanXhhText() = %q, want %q", got, want)
	}
	emojiRaw := `<p>甲<span data-emoji="cube_笑cry"><img src="https://imgheybox.max-c.com/heybox/emoji/cube_32.png"></span>乙</p>`
	if got := cleanXhhText(emojiRaw); got != "甲[cube_笑cry]乙" {
		t.Fatalf("cleanXhhText() emoji = %q", got)
	}
	long := strings.Repeat("测", 200)
	got := truncateXhhText(long, xhhSummaryLimit)
	if utf8.RuneCountInString(got) != xhhSummaryLimit+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated runes = %d, suffix = %q", utf8.RuneCountInString(got), got[len(got)-3:])
	}
	emojiLong := strings.Repeat("[cube_笑cry]这是一段很长的正文", 30)
	got = truncateXhhText(emojiLong, 10)
	if strings.Count(got, "[") != strings.Count(got, "]") {
		t.Fatalf("truncated emoji tags split: %q", got)
	}
	if !strings.Contains(got, "[cube_笑cry]") || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated emoji output = %q", got)
	}
}

func TestParseXiaoheiheRichTextSegments(t *testing.T) {
	raw := `[{"type":"html","text":"<p>正文&nbsp;第一段</p><img data-original=\"https://imgheybox1.max-c.com/a.jpg\">"},{"type":"img","url":"https://imgheybox.max-c.com/b.jpg"},{"type":"img","url":"https://evil.example/c.jpg"}]`
	text, images := parseXhhRichText(raw)
	if text != "正文 第一段" {
		t.Fatalf("summary = %q", text)
	}
	want := []string{"https://imgheybox1.max-c.com/a.jpg", "https://imgheybox.max-c.com/b.jpg"}
	if !reflect.DeepEqual(images, want) {
		t.Fatalf("images = %#v, want %#v", images, want)
	}
}

func TestXiaoheiheSignatureFixedVector(t *testing.T) {
	cases := []struct {
		timestamp int64
		nonce     string
		want      string
	}{
		{1700000000, "ABCDEF0123456789ABCDEF0123456789", "V2V1Z67"},
		{1795622173, "0123456789abcdef0123456789ABCDEF", "2I7DP11"},
	}
	for _, test := range cases {
		if got := xhhHkey("/bbs/app/link/tree", test.timestamp, test.nonce); got != test.want {
			t.Fatalf("xhhHkey(%d, %q) = %q, want %q", test.timestamp, test.nonce, got, test.want)
		}
	}
}

package musiccard

import (
	"net/url"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestParseMusicRefsFromJSONCards(t *testing.T) {
	cases := []struct {
		name     string
		payload  string
		platform string
		id       string
		mid      string
		short    bool
		url      string
		title    string
		artist   string
		cover    string
	}{
		{
			name: "netease meta music escaped slashes",
			payload: `{"app":"com.tencent.structmsg","meta":{"music":{` +
				`"jumpUrl":"https:\/\/music.163.com\/song?id=186016&amp;userid=1",` +
				`"title":"U.N.オーエンは彼女なのか？","desc":"上海アリス幻樂団",` +
				`"preview":"https:\/\/p1.music.126.net\/cover.jpg?param=200y200"}}}`,
			platform: PlatformNetEase,
			id:       "186016",
			url:      "https://music.163.com/song?id=186016",
			title:    "U.N.オーエンは彼女なのか？",
			artist:   "上海アリス幻樂団",
			cover:    "https://p1.music.126.net/cover.jpg",
		},
		{
			name: "netease detail_1 miniapp y.music",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"detail_1":{` +
				`"qqdocurl":"https:\/\/y.music.163.com\/m\/song?id=1974443814&uct2=1",` +
				`"title":"测试歌名","desc":"测试歌手","preview":"https:\/\/p2.music.126.net\/a.jpg"}}}`,
			platform: PlatformNetEase,
			id:       "1974443814",
			url:      "https://music.163.com/song?id=1974443814",
			title:    "测试歌名",
			artist:   "测试歌手",
			cover:    "https://p2.music.126.net/a.jpg",
		},
		{
			name: "netease short link meta news",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{` +
				`"jumpUrl":"https:\/\/163cn.tv\/abc123","title":"短链歌曲"}}}`,
			platform: PlatformNetEase,
			short:    true,
			url:      "https://163cn.tv/abc123",
			title:    "短链歌曲",
		},
		{
			name: "qq music meta news direct",
			payload: `{"app":"com.tencent.structmsg","meta":{"news":{` +
				`"jumpUrl":"https:\/\/y.qq.com\/n\/ryqq\/songDetail\/0039MnYb0qxYhV",` +
				`"title":"晴天","desc":"周杰伦","preview":"https:\/\/y.gtimg.cn\/music\/photo_new\/a.jpg?max_age=1"}}}`,
			platform: PlatformQQ,
			mid:      "0039MnYb0qxYhV",
			url:      "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
			title:    "晴天",
			artist:   "周杰伦",
			cover:    "https://y.gtimg.cn/music/photo_new/a.jpg",
		},
		{
			name: "qq music meta music short c6",
			payload: `{"app":"com.tencent.miniapp_01","meta":{"music":{` +
				`"musicUrl":"https:\/\/c6.y.qq.com\/base\/fcgi-bin\/u?__=abc123",` +
				`"title":"QQ短链歌曲","desc":"测试歌手"}}}`,
			platform: PlatformQQ,
			short:    true,
			url:      "https://c6.y.qq.com/base/fcgi-bin/u?__=abc123",
			title:    "QQ短链歌曲",
			artist:   "测试歌手",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			segments := []sdk.Segment{{Type: "json", Data: map[string]any{"data": tc.payload}}}
			refs := parseMusicRefsFromJSONSegments(segments)
			if len(refs) != 1 {
				t.Fatalf("refs = %#v, want one ref", refs)
			}
			ref := refs[0]
			if ref.Platform != tc.platform || ref.ID != tc.id || ref.Mid != tc.mid || ref.Short != tc.short || ref.URL != tc.url {
				t.Fatalf("ref = %#v, want platform=%s id=%s mid=%s short=%v url=%s", ref, tc.platform, tc.id, tc.mid, tc.short, tc.url)
			}
			if ref.CardTitle != tc.title || ref.CardArtist != tc.artist || ref.CardCover != tc.cover {
				t.Fatalf("card fields = title=%q artist=%q cover=%q, want %q/%q/%q",
					ref.CardTitle, ref.CardArtist, ref.CardCover, tc.title, tc.artist, tc.cover)
			}
		})
	}
}

func TestParseMusicCardPayloadForms(t *testing.T) {
	payload := `{"app":"com.tencent.structmsg","meta":{"news":{"jumpUrl":"https:\/\/y.qq.com\/n\/ryqq\/songDetail\/0039MnYb0qxYhV","title":"编码载荷"}}}`
	forms := []struct {
		name string
		data map[string]any
	}{
		{"data string", map[string]any{"data": payload}},
		{"data percent encoded", map[string]any{"data": url.QueryEscape(payload)}},
		{"content string", map[string]any{"content": payload}},
		{"json string", map[string]any{"json": payload}},
		{"data map", map[string]any{"data": map[string]any{
			"app": "com.tencent.structmsg", "meta": map[string]any{
				"news": map[string]any{
					"jumpUrl": "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
					"title":   "编码载荷",
				},
			},
		}}},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			refs := parseMusicCardRefs(form.data)
			if len(refs) != 1 || refs[0].Platform != PlatformQQ || refs[0].Mid != "0039MnYb0qxYhV" || refs[0].CardTitle != "编码载荷" {
				t.Fatalf("refs = %#v", refs)
			}
		})
	}
}

func TestParseTextMusicRefs(t *testing.T) {
	text := "先看 https://music.163.com/#/song?id=186016，再看 y.music.163.com/m/song?id=1974443814 和 https://163cn.tv/abc123，" +
		"还有 https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV 以及 https://c6.y.qq.com/base/fcgi-bin/u?__=abc123。"
	refs := parseTextMusicRefs(text)
	if len(refs) != 5 {
		t.Fatalf("refs = %#v, want 5", refs)
	}
	if refs[0].Platform != PlatformNetEase || refs[0].ID != "186016" {
		t.Fatalf("hash route ref = %#v", refs[0])
	}
	if refs[1].Platform != PlatformNetEase || refs[1].ID != "1974443814" || refs[1].URL != "https://music.163.com/song?id=1974443814" {
		t.Fatalf("y.music ref = %#v", refs[1])
	}
	if refs[2].Platform != PlatformNetEase || !refs[2].Short || refs[2].URL != "https://163cn.tv/abc123" {
		t.Fatalf("163cn ref = %#v", refs[2])
	}
	if refs[3].Platform != PlatformQQ || refs[3].Mid != "0039MnYb0qxYhV" {
		t.Fatalf("qq direct ref = %#v", refs[3])
	}
	if refs[4].Platform != PlatformQQ || !refs[4].Short || refs[4].URL != "https://c6.y.qq.com/base/fcgi-bin/u?__=abc123" {
		t.Fatalf("c6 short ref = %#v", refs[4])
	}

	bare := parseTextMusicRefs("music.163.com/song?id=42 和 https://163cn.tv/xyz")
	if len(bare) != 2 || bare[0].ID != "42" || bare[1].URL != "https://163cn.tv/xyz" {
		t.Fatalf("bare refs = %#v", bare)
	}
}

func TestParseMusicRejectsForgedAndUnsafeLinks(t *testing.T) {
	unsafe := []string{
		"https://evil.example/song?id=186016",
		"https://music.163.com.evil.example/song?id=186016",
		"https://evilmusic.163.com/song?id=186016",
		"https://music.163.com@evil.example/song?id=186016",
		"https://user:pass@music.163.com/song?id=186016",
		"https://music.163.com:8443/song?id=186016",
		"ftp://music.163.com/song?id=186016",
		"https://music.163.com/playlist?id=186016",
		"https://y.qq.com.evil.example/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://evil-y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://y.qq.com:9443/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://163cn.tv/",
		"https://163cn.tv/a/b",
	}
	for _, raw := range unsafe {
		if ref, ok := parseMusicRefFromURL(raw); ok {
			t.Fatalf("unsafe URL accepted: %q -> %#v", raw, ref)
		}
		if refs := parseTextMusicRefs(raw); len(refs) != 0 {
			t.Fatalf("unsafe text URL accepted: %q -> %#v", raw, refs)
		}
	}
	forgedCards := []string{
		`{"app":"com.tencent.miniapp_01","meta":{"detail_1":{"qqdocurl":"https://evil.example/song?id=1"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"music":{"jumpUrl":"https://y.qq.com.evil.example/n/ryqq/songDetail/0039MnYb0qxYhV"}}}`,
		`{"app":"com.tencent.structmsg","meta":{"music":{"jumpUrl":"https://user:pass@music.163.com/song?id=1"}}}`,
	}
	for _, payload := range forgedCards {
		if refs := parseMusicCardRefs(map[string]any{"data": payload}); len(refs) != 0 {
			t.Fatalf("forged card accepted: %s -> %#v", payload, refs)
		}
	}
}

func TestNormalizeImageURL(t *testing.T) {
	allowed := []struct {
		raw  string
		want string
	}{
		{"http://p1.music.126.net/a.jpg?param=200y200", "https://p1.music.126.net/a.jpg"},
		{"https://p2.music.126.net/b.png", "https://p2.music.126.net/b.png"},
		{"//p3.music.126.net/c.webp#frag", "https://p3.music.126.net/c.webp"},
		{"https://y.gtimg.cn/music/photo_new/T002.jpg?max_age=2592000", "https://y.gtimg.cn/music/photo_new/T002.jpg"},
	}
	for _, tc := range allowed {
		got, ok := normalizeImageURL(tc.raw)
		if !ok || got != tc.want {
			t.Fatalf("normalizeImageURL(%q) = %q, %v; want %q", tc.raw, got, ok, tc.want)
		}
	}
	rejected := []string{
		"https://evil.example/a.jpg",
		"https://p1.music.126.net.evil.example/a.jpg",
		"https://p5.music.126.net/a.jpg",
		"https://user:pass@p1.music.126.net/a.jpg",
		"https://p1.music.126.net:8443/a.jpg",
		"https://127.0.0.1/a.jpg",
		"data:image/png;base64,AAAA",
		"https://p1.music.126.net/",
	}
	for _, raw := range rejected {
		if got, ok := normalizeImageURL(raw); ok || got != "" {
			t.Fatalf("unsafe image URL accepted: %q -> %q", raw, got)
		}
	}
}

func TestMergeTextAndCardCardFields(t *testing.T) {
	segments := []sdk.Segment{
		sdk.Text("https://music.163.com/song?id=186016"),
		{Type: "json", Data: map[string]any{"data": `{"app":"com.tencent.structmsg","meta":{"music":{` +
			`"jumpUrl":"https:\/\/music.163.com\/song?id=186016","title":"合并标题","desc":"合并歌手"}}}`}},
	}
	refs := parseMusicRefsFromSegments(segments)
	if len(refs) != 1 || refs[0].ID != "186016" || refs[0].CardTitle != "合并标题" || refs[0].CardArtist != "合并歌手" {
		t.Fatalf("merged refs = %#v", refs)
	}
}

func TestCleanLyricLines(t *testing.T) {
	raw := "[00:00.00] 作词 : 测试词人\n[00:01.00]第一行歌词\n[00:05.50][00:09.20]第二行歌词\n[00:10.00] 作曲 : 测试曲人\n[00:12.00]第一行歌词\n[00:15.00]Line three in English\n[00:19.00]第四行歌词\n[00:25.00]第五行不应出现"
	lines := cleanLyricLines(raw, maxLyricLines)
	want := []string{"第一行歌词", "第二行歌词", "Line three in English", "第四行歌词"}
	if len(lines) != len(want) {
		t.Fatalf("lines = %#v, want %#v", lines, want)
	}
	for index := range want {
		if lines[index] != want[index] {
			t.Fatalf("lines = %#v, want %#v", lines, want)
		}
	}
	if strings.Contains(strings.Join(lines, ""), "作词") || strings.Contains(strings.Join(lines, ""), "作曲") {
		t.Fatalf("credit lines leaked: %#v", lines)
	}
}

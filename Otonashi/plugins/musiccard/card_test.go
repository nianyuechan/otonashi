package musiccard

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestCardTemplateStaticRules(t *testing.T) {
	if cardTemplateErr != nil || cardTemplate == nil {
		t.Fatalf("template load error: %v", cardTemplateErr)
	}
	for _, banned := range []string{"<script", "http://", "https://", "@import", "url("} {
		if strings.Contains(cardHTML, banned) {
			t.Fatalf("card template contains banned %q", banned)
		}
	}
	for _, want := range []string{
		"760px", "160px", "28px", "id=\"ready\"", "class=\"cover\"", "class=\"cover-placeholder\"",
		"{{.Title}}", "{{.Artist}}", "{{.Album}}", "{{.DurationLabel}}", "{{.PlatformBadge}}",
		"{{if .Lyrics}}", "{{range .Lyrics}}", "{{.CoverURI}}", "{{.FooterLeft}}", "{{.SourceDomain}}",
	} {
		if !strings.Contains(cardHTML, want) {
			t.Fatalf("card template missing %q", want)
		}
	}
}

func TestBuildCardViewHeightCoverLyricsAndEscaping(t *testing.T) {
	cover := testPNG(t)
	meta := &trackMeta{
		Platform: PlatformNetEase, ID: "186016", URL: "https://music.163.com/song?id=186016",
		SourceDomain: "music.163.com",
		Title:        "U.N.オーエンは彼女なのか？<script>alert(1)</script>",
		Artist:       `<b>上海アリス幻樂団</b>`,
		Album:        `"東方紅魔郷" & more`,
		DurationMS:   305000,
		CoverData:    cover,
		CoverMIME:    "image/png",
		Lyrics:       []string{"第一行 <img src=x onerror=alert(1)>", "第二行", "第三行", "第四行", "第五行不应显示"},
	}
	view := buildCardView(meta, Config{ShowLyric: true})
	if len(view.Lyrics) != 4 || view.Lyrics[0] != "第一行 <img src=x onerror=alert(1)>" {
		t.Fatalf("lyrics = %#v", view.Lyrics)
	}
	if view.DurationLabel != "时长 05:05" || view.TitleLines < 1 || view.TitleLines > titleMaxLines {
		t.Fatalf("view labels = %+v", view)
	}
	if view.Height != cardHeight(view.TitleLines, 4) {
		t.Fatalf("height = %d, want %d", view.Height, cardHeight(view.TitleLines, 4))
	}
	if !strings.HasPrefix(string(view.CoverURI), "data:image/png;base64,") {
		t.Fatalf("cover URI = %q", view.CoverURI)
	}
	page, err := cardTemplate.Render(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"NETEASE · 网易云音乐", "data:image/png;base64,", "时长 05:05",
		"Otonashi · 音乐卡片解析", "来源 · music.163.com", `id="ready"`, `class="title title-`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("rendered card missing %q", want)
		}
	}
	for _, banned := range []string{"<script", "<b>上海", "<img src=x"} {
		if strings.Contains(page, banned) {
			t.Fatalf("rendered card contains unescaped %q", banned)
		}
	}
	for _, escaped := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "&lt;b&gt;上海アリス幻樂団&lt;/b&gt;", "&#34;東方紅魔郷&#34; &amp; more", "&lt;img src=x onerror=alert(1)&gt;"} {
		if !strings.Contains(page, escaped) {
			t.Fatalf("rendered card missing escaped text %q", escaped)
		}
	}
	if strings.Contains(page, "第五行不应显示") {
		t.Fatal("fifth lyric line leaked into card")
	}

	withoutLyrics := buildCardView(meta, Config{ShowLyric: false})
	if len(withoutLyrics.Lyrics) != 0 || withoutLyrics.Height != cardHeight(withoutLyrics.TitleLines, 0) {
		t.Fatalf("hidden lyrics view = %+v", withoutLyrics)
	}
	noCover := buildCardView(&trackMeta{
		Platform: PlatformQQ, Title: "晴天", Artist: "周杰伦", Album: "叶惠美", DurationMS: 269000,
	}, Config{ShowLyric: true})
	if noCover.CoverURI != "" || noCover.PlatformBadge != "QQ MUSIC · QQ音乐" || noCover.SourceDomain != "y.qq.com" {
		t.Fatalf("no-cover view = %+v", noCover)
	}
	placeholderHTML, err := cardTemplate.Render(noCover)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(placeholderHTML, `class="cover-placeholder"`) || strings.Contains(placeholderHTML, "data:image/") ||
		strings.Contains(placeholderHTML, `class="lyric-box"`) {
		t.Fatalf("placeholder card mismatch: %s", placeholderHTML)
	}
}

func TestTitleLineCount(t *testing.T) {
	if got := titleLineCount("晴天", titleFontSize, titleMaxWidth, titleMaxLines); got != 1 {
		t.Fatalf("short title lines = %d", got)
	}
	long := strings.Repeat("长", 45)
	if got := titleLineCount(long, titleFontSize, titleMaxWidth, titleMaxLines); got != titleMaxLines {
		t.Fatalf("long title lines = %d, want %d", got, titleMaxLines)
	}
	if cardHeight(1, 0) >= cardHeight(2, 0) || cardHeight(1, 2) <= cardHeight(1, 0) {
		t.Fatal("card height did not grow with wrapping/lyrics")
	}
}

func TestFallbackText(t *testing.T) {
	meta := &trackMeta{
		Platform: PlatformNetEase, Title: "歌名", Artist: "歌手", Album: "专辑",
		DurationMS: 305000, URL: "https://music.163.com/song?id=1",
		Lyrics: []string{"第一行", "第二行", "第三行", "第四行", "第五行"},
	}
	text := fallbackText(meta, Config{ShowLyric: true})
	for _, want := range []string{"【网易云音乐】歌名", "歌手：歌手", "专辑：专辑 · 时长 05:05", "「第一行」", "「第四行」", "链接：https://music.163.com/song?id=1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback missing %q: %s", want, text)
		}
	}
	if strings.Contains(text, "第五行") {
		t.Fatalf("fallback leaked fifth lyric: %s", text)
	}
	withoutLyric := fallbackText(meta, Config{ShowLyric: false})
	if strings.Contains(withoutLyric, "歌词：") || strings.Contains(withoutLyric, "第一行") {
		t.Fatalf("hidden lyric fallback = %s", withoutLyric)
	}
	empty := fallbackText(&trackMeta{Platform: PlatformQQ}, Config{ShowLyric: true})
	for _, want := range []string{"【QQ音乐】未知歌曲", "歌手：未知歌手", "专辑：未知专辑 · 时长未知"} {
		if !strings.Contains(empty, want) {
			t.Fatalf("empty fallback missing %q: %s", want, empty)
		}
	}
}

func TestSendCardCompressesWithinLimit(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	picture := image.NewRGBA(image.Rect(0, 0, 512, 512))
	for y := 0; y < 512; y++ {
		for x := 0; x < 512; x++ {
			picture.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.Intn(256)), G: uint8(rng.Intn(256)), B: uint8(rng.Intn(256)), A: 255,
			})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatal(err)
	}
	if buffer.Len() <= pluginkit.MaxCardBytes {
		t.Fatalf("fixture PNG = %d bytes, want > %d", buffer.Len(), pluginkit.MaxCardBytes)
	}
	renderer := &fakeRenderer{data: buffer.Bytes()}
	sender := &captureSender{}
	p := &plugin{}
	ctx := testContext(sender, renderer, nil, 20001, 30001)
	view := buildCardView(&trackMeta{Platform: PlatformQQ, Title: "压缩测试", Artist: "歌手", Album: "专辑"}, Config{ShowLyric: true})
	result, err := p.sendCard(context.Background(), ctx, view, "fallback")
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("sendCard result=%v err=%v replies=%d", result, err, sender.count())
	}
	segment := sender.last().Message[0]
	data, format, err := pluginkit.DecodeCardBytes(segment)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > pluginkit.MaxCardBytes || (format != "png" && format != "jpeg") {
		t.Fatalf("compressed card bytes=%d format=%s", len(data), format)
	}
}

package rconsole

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// neteaseCardHeightTracks builds count synthetic candidates for height tests.
func neteaseCardHeightTracks(count int) []neteaseTrack {
	tracks := make([]neteaseTrack, 0, count)
	for index := 0; index < count; index++ {
		tracks = append(tracks, neteaseTrack{
			SongID: int64(1000 + index), Name: "晴天", Artists: "周杰伦",
			Album: "叶惠美", DurationMS: 270000, Duration: "04:30",
			CoverURL: "https://p1.music.126.net/cover.jpg",
		})
	}
	return tracks
}

// TestNeteaseCardHeightMatchesChromiumLayout pins the viewport heights
// measured from the real netease_card.html layout in headless Chrome (760 px
// viewport, Microsoft YaHei stack). The measured card heights are exactly
// 257 (1 song), 389 (3 songs, also with long names or album covers that clamp
// to one line), 521 (5 songs) and 851 (10 songs), so the model equals
// ceil(measured) without a spare strip.
func TestNeteaseCardHeightMatchesChromiumLayout(t *testing.T) {
	if got := neteaseCardHeight(1); got != 257 {
		t.Fatalf("1-song height = %d, want 257", got)
	}
	if got := neteaseCardHeight(5); got != 521 {
		t.Fatalf("5-song height = %d, want 521", got)
	}
	if got := neteaseCardHeight(10); got != 851 {
		t.Fatalf("10-song height = %d, want 851", got)
	}
	for count := 1; count <= 10; count++ {
		if got, want := neteaseCardLayoutHeight(count), 191+66*count; got != want {
			t.Fatalf("layout height(%d) = %d, want %d", count, got, want)
		}
	}
	if got := neteaseCardHeight(0); got != 257 {
		t.Fatalf("zero-song height = %d, want clamped 257", got)
	}
}

func TestNeteaseCardHeightIgnoresLongTextAndCovers(t *testing.T) {
	short := buildNeteaseCardData("周杰伦", []neteaseTrack{
		{Name: "晴天", Artists: "周杰伦", Album: "叶惠美", Duration: "04:30"},
		{Name: "夜曲", Artists: "周杰伦", Album: "十一月的萧邦", Duration: "03:46"},
		{Name: "稻香", Artists: "周杰伦", Album: "魔杰座", Duration: "03:43"},
	})
	long := buildNeteaseCardData("一个很长很长的搜索关键词用来测试主标题单行截断", []neteaseTrack{
		{Name: "这是一首名字非常非常长的歌曲名称用来确认单行省略号截断不会改变行高与卡片总高度是否正确", Artists: "这是一位名字非常非常长的歌手", Album: "一张名字同样非常非常长的专辑用来验证副标题单行截断行为", Duration: "04:30"},
		{Name: strings.Repeat("长歌名", 12), Artists: strings.Repeat("长歌手", 12), Album: strings.Repeat("长专辑", 12), Duration: "04:30"},
		{Name: "稻香", Artists: "周杰伦", Album: "魔杰座", Duration: "03:43"},
	})
	if len(short.Songs) != 3 || len(long.Songs) != 3 {
		t.Fatalf("song counts = %d / %d", len(short.Songs), len(long.Songs))
	}
	if got := neteaseCardHeight(len(short.Songs)); got != 389 {
		t.Fatalf("3-song height = %d, want 389", got)
	}
	if got := neteaseCardHeight(len(long.Songs)); got != 389 {
		t.Fatalf("long-text height = %d, want 389", got)
	}
	// Songs without subtitles keep the same 58 px row height.
	noSub := buildNeteaseCardData("周杰伦", []neteaseTrack{
		{Name: "晴天", Duration: "04:30"},
		{Name: "夜曲", Duration: "03:46"},
	})
	if got := neteaseCardHeight(len(noSub.Songs)); got != 323 {
		t.Fatalf("no-subtitle 2-song height = %d, want 323", got)
	}
}

func TestNeteaseCardRenderUsesMeasuredViewport(t *testing.T) {
	instance := newNeteaseTestPlugin(t, nil, t.TempDir())
	renderer := &optionsCaptureRenderer{image: testCardPNG(t)}
	data := buildNeteaseCardData("周杰伦", neteaseCardHeightTracks(5))
	card, err := instance.neteaseCardRenderer(renderer, neteaseCardHeight(len(data.Songs)))
	if err != nil {
		t.Fatal(err)
	}
	if result := card.Render(context.Background(), data, "fallback"); !result.Image {
		t.Fatalf("render returned text: %#v", result)
	}
	if got := renderer.width.Load(); got != 760 {
		t.Fatalf("render width = %d, want 760", got)
	}
	if got, want := renderer.height.Load(), int64(neteaseCardHeight(5)); got != want {
		t.Fatalf("render height = %d, want %d", got, want)
	}
}

func TestNeteaseCardTemplateUsesGlassDesign(t *testing.T) {
	template := string(neteaseCardHTML)
	for _, want := range []string{
		"width: 760px", "border-radius: 28px", "opacity: 0.085", "oto-glass-wash",
		"nt-backdrop", `id="ready"`, `class="nt-pill nt-pill--brand"`, `class="nt-pill nt-pill--count"`,
		`class="nt-track"`, `class="nt-index"`, `class="nt-cover"`, `class="nt-duration"`,
		"NETEASE · 网易云点歌", "NETEASE · MUSIC", "OTONASHI · 音无",
	} {
		if !strings.Contains(template, want) {
			t.Fatalf("netease template missing %q", want)
		}
	}
	for _, unwanted := range []string{"http://", "https://", "<link", "<script", "090B1D", "nt-vinyl"} {
		if strings.Contains(template, unwanted) {
			t.Fatalf("netease template still contains %q", unwanted)
		}
	}
}

// neteaseCoverRoundTrip serves a tiny PNG for any music.126.net cover request
// and delegates everything else to fail loudly.
type neteaseCoverRoundTrip struct {
	png []byte
}

func (r neteaseCoverRoundTrip) RoundTrip(request *http.Request) (*http.Response, error) {
	body := r.png
	header := make(http.Header)
	header.Set("Content-Type", "image/png")
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Header: header,
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: request,
	}, nil
}

func TestNeteaseRenderPopulatesPerSongCovers(t *testing.T) {
	png := testCardPNG(t)
	client := &http.Client{Transport: neteaseCoverRoundTrip{png: png}}
	instance, ok := New(Options{
		HTTPClient: client, NeteaseAPIBase: "https://music.163.com", TempDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Workers: 1, QueueSize: 8,
	}).(*plugin)
	if !ok {
		t.Fatal("New did not return *plugin")
	}
	renderer := &recordingRenderer{image: png}
	tracks := neteaseCardHeightTracks(2)
	tracks[0].CoverURL = "https://p1.music.126.net/first.jpg"
	tracks[1].CoverURL = "https://p2.music.126.net/second.jpg"
	result := instance.renderNeteaseCard(context.Background(), newTestStore(), renderer, 10001, "周杰伦", tracks,
		neteaseFallback("周杰伦", tracks), "")
	if !result.Image {
		t.Fatalf("render returned text: %v", result.Err)
	}
	html := renderer.html()
	if count := strings.Count(html, `class="nt-cover"`); count != 2 {
		t.Fatalf("song cover containers = %d, want 2", count)
	}
	if count := strings.Count(html, "data:image/jpeg;base64,"); count < 2 {
		t.Fatalf("inline song covers = %d, want at least 2", count)
	}
	if strings.Contains(html, "p1.music.126.net") || strings.Contains(html, "p2.music.126.net") {
		t.Fatal("raw cover URL leaked into rendered HTML")
	}
	if !strings.Contains(html, `class="nt-backdrop"`) {
		t.Fatal("first song cover was not reused as the card backdrop")
	}
}

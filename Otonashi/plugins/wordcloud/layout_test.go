package wordcloud

import (
	"fmt"
	"image"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMessageTerms(t *testing.T) {
	for _, s := range []string{"12345 !!!", "。！？", "  #绝区零", "/群词云", "我的词云", "群聊周报", "https://example.invalid/Go?x=Secret", "www.example.org", "@测试"} {
		if _, ok := messageTerms(&sdk.Event{Message: []sdk.Segment{sdk.Text(s)}}, nil); ok {
			t.Errorf("accepted %q", s)
		}
	}
	e := &sdk.Event{Message: []sdk.Segment{
		{Type: "at", Data: map[string]any{"text": "提及"}},
		sdk.Text("哈哈哈确实 这个那个怎么什么 the and a 12345 ！ 我在玩绝区零，绝区零抽卡 星穹铁道"),
		{Type: "json", Data: map[string]any{"text": "卡片"}},
		{Type: "image", Data: map[string]any{"text": "图片"}},
		{Type: "record", Data: map[string]any{"text": "语音"}},
		sdk.Text(" Go go Rust FPS Steam PS5 https://example.invalid/path @昵称 自定义 猫爪饼 冰蓝星河"),
	}}
	got, ok := messageTerms(e, wordSet("自定义"))
	want := counts{"绝区零": 2, "抽卡": 1, "星穹铁道": 1, "go": 2, "rust": 1, "fps": 1, "steam": 1, "ps5": 1, "猫爪饼": 1, "冰蓝星河": 1}
	if !ok || !maps.Equal(want, got) {
		t.Fatalf("tokens = %v", got)
	}
	gotRank := ranked(counts{"绝区零": 10, "绝区": 9, "区零": 11, "星穹": 20, "星穹铁道": 8, "go": 5, "golang": 6, "自定义": 12}, wordSet("自定义"))
	if !slices.Equal(gotRank, []term{{"星穹", 20}, {"绝区零", 10}, {"星穹铁道", 8}, {"golang", 6}, {"go", 5}}) {
		t.Errorf("rank = %v", gotRank)
	}
}

func sample(n int) []term {
	topics := strings.Fields("绝区零 星穹铁道 steam 原神 开黑 周末 鸣潮 机器人 游戏 音无 咖啡 rust 显卡 奶茶 开源 干饭 二次元 旅行 更新 动漫 吃瓜 摸鱼 表情包 加班 代码 服务器 音乐 golang 赛博朋克 电影 组队 直播 旅行者 好玩 词云 比赛 联机 手游 烧烤 火锅 fps 剧情 任务 下班 编程 插件 机器学习 排位 地图 抽卡 天气 角色 优化 版本 上分 视频 动画 游戏机 夜宵 电脑")
	terms := make([]term, n)
	for i := range terms {
		w := fmt.Sprintf("topic%d", i)
		if i < len(topics) {
			w = topics[i]
		}
		terms[i] = term{w, 1 + 240/(i+2)}
	}
	return terms
}

func TestSpiralGeometry(t *testing.T) {
	for _, n := range []int{5, 60, 100} {
		words := sample(n)
		for _, seed := range []int64{0, 42, 731} {
			a := layout(words, seed)
			if !slices.Equal(a, layout(words, seed)) {
				t.Fatal("layout changed")
			}
			if len(a) != n {
				t.Fatalf("placed %d of %d", len(a), n)
			}
			if a[0].X() != 340 || a[0].Y() != 180 || a[0].Size <= a[1].Size {
				t.Error("core word must be centered and prominent")
			}
			for i, p := range a {
				if p.Box.Empty() || !p.Box.In(image.Rect(0, 0, 680, 360)) {
					t.Fatalf("outside: %v", p)
				}
				width, height := p.Box.Dx(), p.Box.Dy()
				if p.Vertical {
					width, height = height, width
				}
				if width < p.Length+6 || height < 4*p.Size/3+4 {
					t.Fatal("missing padding")
				}
				for _, q := range a[:i] {
					if p.Box.Overlaps(q.Box) {
						t.Fatalf("overlap %v and %v", p, q)
					}
				}
			}
		}
	}
}

func TestEscapedTemplate(t *testing.T) {
	words := sample(8)
	words[0].Text = `</text><script>alert(1)</script>`
	v := makeCard(summary{Words: words}, "测试", time.Unix(0, 0), 7, true, false, 60, 42)
	html, err := cardTemplate.Render(v)
	if err != nil || strings.Contains(html, "<script") || !strings.Contains(html, "&lt;script&gt;") || strings.Contains(html, "ZgotmplZ") || strings.Contains(html, "style=") || strings.Contains(html, "https://") {
		t.Fatalf("unsafe template or failed render: %v", err)
	}
}

func BenchmarkLayout60(b *testing.B) {
	words := sample(60)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		layout(words, 42)
	}
}

func BenchmarkWeeklyHTML(b *testing.B) {
	data := summary{Words: sample(60), Messages: 1234, People: 78}
	now := time.Unix(0, 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := cardTemplate.Render(makeCard(data, "音无群聊周报", now, 7, true, false, 60, 42))
		if err != nil {
			b.Fatal(err)
		}
	}
}

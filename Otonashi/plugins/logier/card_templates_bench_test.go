package logier

// card_templates_bench_test.go measures the parse that every one-shot
// RenderHTMLTemplate call repeated. Run with:
//
//	go test ./plugins/logier -run '^$' -bench 'BenchmarkRenderHelpTemplate' -benchtime 10x
//
// The parsed variant is what the plugins now use; the one-shot variant remains
// in the SDK for ad-hoc pages.

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func BenchmarkRenderHelpTemplateOneShot(b *testing.B) {
	data := helpCardData{Title: "鸢尾花帮助", Subtitle: "IRIS HELP", Notice: "notice", Footer: "footer", Version: "0.1.0", PageLabel: "1/1", Height: 1278}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := sdk.RenderHTMLTemplate("logier.help.card", helpTemplate, data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderHelpTemplateParsed(b *testing.B) {
	data := helpCardData{Title: "鸢尾花帮助", Subtitle: "IRIS HELP", Notice: "notice", Footer: "footer", Version: "0.1.0", PageLabel: "1/1", Height: 1278}
	parsed := helpCardHTML()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := parsed.Render(data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderSignTemplateOneShot(b *testing.B) {
	data := signCardData{Name: "测试用户", Greeting: "上午好", Date: "2026/11/18", Status: "签到成功", Favor: 12, Days: 3, Quote: "keep going"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := sdk.RenderHTMLTemplate("logier.sign.card", signCardTemplate, data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRenderSignTemplateParsed(b *testing.B) {
	data := signCardData{Name: "测试用户", Greeting: "上午好", Date: "2026/11/18", Status: "签到成功", Favor: 12, Days: 3, Quote: "keep going"}
	parsed := signCardHTML()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := parsed.Render(data); err != nil {
			b.Fatal(err)
		}
	}
}

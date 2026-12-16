package pluginkit

import (
	"html/template"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestPosterBackgroundCSSValidatesInlineImages(t *testing.T) {
	valid := []string{
		"data:image/png;base64,AAAA",
		"data:image/jpeg;base64,AA==",
		"data:image/gif;base64,AAAA+/==",
		"data:image/webp;base64,AAAA",
		"  \n\tdata:image/png;base64,AAAA\t  ",
	}
	for _, uri := range valid {
		trimmed := strings.TrimSpace(uri)
		want := template.CSS("url(\"" + trimmed + "\")")
		if got := PosterBackgroundCSS(uri); got != want {
			t.Fatalf("PosterBackgroundCSS(%q) = %q, want %q", uri, got, want)
		}
	}

	maxURI := "data:image/png;base64," + strings.Repeat("A", (12<<20)-len("data:image/png;base64,"))
	if got := PosterBackgroundCSS(maxURI); got != template.CSS("url(\""+maxURI+"\")") {
		t.Fatal("maximum-length valid data URI was rejected")
	}

	invalid := []string{
		"",
		"   \t\n",
		"javascript:alert(1)",
		"data:image/svg+xml;base64,AAAA",
		"data:image/png,AAAA",
		"data:image/png;base64,",
		"data:image/png;base64,AAAA\") ; background:url(https://evil.example/x)",
		"data:image/png;base64,AA\"BB",
		"data:image/png;base64,AA)BB",
		"data:image/png;base64,AA BB",
		"data:image/png;base64,AA\nBB",
		"data:image/png;base64,AA;base64,BB",
		"DATA:IMAGE/PNG;base64,AAAA",
		maxURI + "A",
	}
	for _, uri := range invalid {
		if got := PosterBackgroundCSS(uri); got != template.CSS("none") {
			t.Fatalf("PosterBackgroundCSS(%q) = %q, want none", uri, got)
		}
	}
}

func TestPosterHelpTemplatesParse(t *testing.T) {
	for _, testCase := range []struct {
		name string
		body string
	}{
		{name: "pluginkit.command-help", body: PosterCommandHelpHTML},
		{name: "pluginkit.glass-help", body: GlassHelpHTML},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := sdk.ParseHTMLTemplate(testCase.name, testCase.body); err != nil {
				t.Fatalf("ParseHTMLTemplate(%s): %v", testCase.name, err)
			}
		})
	}
	if !strings.Contains(PosterCommandHelpHTML, "{{.PosterCSS}}") || !strings.Contains(PosterCommandHelpHTML, "{{.BackgroundCSS}}") {
		t.Fatal("PosterCommandHelpHTML lost the shared poster placeholders")
	}
	if !strings.Contains(GlassHelpHTML, "<title>{{.Title}}</title>") {
		t.Fatal("GlassHelpHTML did not unify the title placeholder")
	}
}

package notecard

import (
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"strings"
	"testing"
)

type router struct {
	sdk.Router
	rule sdk.Rule
}

func (r *router) Rule(rule sdk.Rule, _ sdk.HandlerFunc) error { r.rule = rule; return nil }
func TestOfflineMarkup(t *testing.T) {
	r := &router{}
	if err := New().Register(r); err != nil || r.rule.Permission != sdk.PermissionMaster {
		t.Fatal("owner gate", err)
	}
	lines, h, ok := compose("# 行程\n- 书店\n> 晴天\n<script>run()</script>\n![](https://example.invalid)")
	if !ok || h > 1460 || len(lines) != 5 || lines[0].Kind != "heading" || lines[1].Kind != "bullet" || lines[2].Kind != "quote" {
		t.Fatal(lines, h)
	}
	html, err := layout.Render(lines)
	if err != nil || strings.Contains(html, "<script>") || strings.Contains(html, "<img") || !strings.Contains(html, "&lt;script&gt;") {
		t.Fatal("unsafe document", err)
	}
}
func TestLimit(t *testing.T) {
	for _, v := range []string{"", strings.Repeat("字", 601), strings.Repeat("# 标题\n", 19), "\x00a"} {
		if _, _, ok := compose(v); ok {
			t.Error("unexpected acceptance")
		}
	}
}

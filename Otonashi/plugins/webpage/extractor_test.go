package webpage

import (
	"strings"
	"testing"
)

func TestExtractHTMLGitHubRepositoryPage(t *testing.T) {
	document := []byte(`<!doctype html><html><head>
<title>GitHub - ccch1mneyyy/dsh-go</title>
<meta property="og:description" content="dsh-go repository README">
<meta name="keywords" content="go,github,readme">
</head><body>
<div class="sr-only">Skip to content</div>
<header><nav><a href="/">Navigation Menu</a><a href="/login">Sign in</a></nav></header>
<main>
  <div>ccch1mneyyy / dsh-go</div>
  <ul><li>README.md</li><li>go.mod</li><li>cmd/dsh</li></ul>
  <article class="markdown-body">
    <h1>dsh-go</h1>
    <p>README 正文：这是一个用于验证 GitHub 仓库页面正文提取的 Go 项目说明，内容必须足够长以超过八十个字符阈值。</p>
    <p>第二段：README 还包含安装步骤、配置示例和运行说明，确保提取器直接选中 markdown-body，而不是页面顶栏导航。</p>
  </article>
</main>
<footer>GitHub footer links</footer>
</body></html>`)
	got := extractHTML(document, 1500)
	if got.Title != "GitHub - ccch1mneyyy/dsh-go" {
		t.Fatalf("title = %q", got.Title)
	}
	if got.Description != "dsh-go repository README" || got.Keywords != "go,github,readme" {
		t.Fatalf("meta = %+v", got)
	}
	if !strings.HasPrefix(got.Text, "dsh-go") {
		t.Fatalf("text should start with README heading, got %q", got.Text)
	}
	for _, noise := range []string{"Skip to content", "Navigation Menu", "Sign in", "README.md", "go.mod", "GitHub footer links"} {
		if strings.Contains(got.Text, noise) {
			t.Fatalf("noise %q leaked into text: %q", noise, got.Text)
		}
	}
	if strings.HasPrefix(got.Text, got.Title) {
		t.Fatalf("title duplicated at the beginning of text: %q", got.Text)
	}
}

func TestExtractHTMLSkipsNestedNavigationContainer(t *testing.T) {
	document := []byte(`<html><body>
<div role="navigation"><div class="inner">导航菜单不应出现在正文</div></div>
<main><p>真实正文内容足够超过四十个字符用来验证主内容抽取正确工作，这段文字必须超过四十个字符才能被选中。</p></main>
</body></html>`)
	got := extractHTML(document, 1500)
	if strings.Contains(got.Text, "导航菜单") {
		t.Fatalf("nested navigation leaked into text: %q", got.Text)
	}
	if !strings.Contains(got.Text, "真实正文内容足够超过四十个字符") {
		t.Fatalf("main content missing: %q", got.Text)
	}
}

func TestExtractHTMLFallsBackForHeaderOnlyPage(t *testing.T) {
	document := []byte(`<html><body><header><p>唯一通知内容</p></header></body></html>`)
	got := extractHTML(document, 1500)
	if !strings.Contains(got.Text, "唯一通知内容") {
		t.Fatalf("short page fallback lost content: %q", got.Text)
	}
}

func TestExtractHTMLPrefersMainOverShortArticleCards(t *testing.T) {
	document := []byte(`<html><body>
<article><p>短卡片一</p></article>
<article><p>短卡片二</p></article>
<main><p>完整文章内容足够超过四十个字符，说明主区域优先级高于未达到八十字符阈值的次要区域。</p></main>
</body></html>`)
	got := extractHTML(document, 1500)
	if strings.Contains(got.Text, "短卡片") {
		t.Fatalf("short article cards leaked into selected main text: %q", got.Text)
	}
	if !strings.Contains(got.Text, "完整文章内容") {
		t.Fatalf("main article missing: %q", got.Text)
	}
}

func TestExtractHTMLFlagsSPAWithStaticNavigation(t *testing.T) {
	navigation := strings.Repeat("静态顶栏菜单项 ", 20)
	document := []byte(`<html><body><nav>` + navigation + `</nav><main><div id="root"></div></main><script src="/app.js"></script></body></html>`)
	got := extractHTML(document, 1500)
	if !got.SPAHint {
		t.Fatalf("SPA with static navigation was not detected: %+v", got)
	}
}

func TestExtractHTMLKeepsQuotedGreaterThanInAttributes(t *testing.T) {
	document := []byte(`<html><body><main><p title="a > b">正文内容足够超过四十个字符用来验证属性引号解析不会提前结束标签，这段文字长于阈值。</p></main></body></html>`)
	got := extractHTML(document, 1500)
	if strings.Contains(got.Text, "a > b") {
		t.Fatalf("attribute value leaked into text: %q", got.Text)
	}
	if !strings.Contains(got.Text, "正文内容足够超过四十个字符") {
		t.Fatalf("text after quoted attribute missing: %q", got.Text)
	}
}

func TestExtractHTMLIgnoresSVGTitle(t *testing.T) {
	document := []byte(`<html><head><svg><title>SVG 图标标题</title></svg><title>真实页面标题</title></head><body><main><p>正文内容足够超过四十个字符用来验证 SVG 内嵌标题不会污染页面标题，这段文字长于阈值。</p></main></body></html>`)
	got := extractHTML(document, 1500)
	if got.Title != "真实页面标题" {
		t.Fatalf("title = %q, want real page title", got.Title)
	}
}

func TestExtractHTMLDoesNotTreatHiddenAttributeValueAsHidden(t *testing.T) {
	document := []byte(`<html><body><main><p title=" hidden note">正文内容足够超过四十个字符用来验证属性值中的 hidden 不会触发整段过滤，这段文字长于阈值。</p></main></body></html>`)
	got := extractHTML(document, 1500)
	if !strings.Contains(got.Text, "正文内容足够超过四十个字符") {
		t.Fatalf("visible paragraph was filtered as hidden: %q", got.Text)
	}
}

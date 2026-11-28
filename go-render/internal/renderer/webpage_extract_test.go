package renderer

import (
	"strings"
	"testing"
)

func TestWebpageExtractExpressionIsReadOnly(t *testing.T) {
	forbidden := []string{
		".remove(", ".removeChild(", ".replaceChildren(", ".appendChild(",
		".innerHTML =", ".outerHTML =", "removeAttribute(", "setAttribute(", ".style.",
		"fetch(", "XMLHttpRequest", "document.write(",
	}
	for _, token := range forbidden {
		if strings.Contains(webpageExtractExpression, token) {
			t.Fatalf("webpageExtractExpression contains destructive or network token %q", token)
		}
	}
	if !strings.Contains(webpageExtractExpression, "getComputedStyle") {
		t.Fatal("webpageExtractExpression should filter invisible nodes via computed style")
	}
}

func TestWebpageExtractExpressionMetadataSupportsProperty(t *testing.T) {
	for _, token := range []string{
		"getAttribute('name')", "getAttribute('property')",
		"'og:description'", "meta('description')", "meta('keywords')",
	} {
		if !strings.Contains(webpageExtractExpression, token) {
			t.Fatalf("webpageExtractExpression missing metadata token %q", token)
		}
	}
}

func TestWebpageExtractExpressionPrioritizesMainContent(t *testing.T) {
	for _, token := range []string{
		"querySelectorAll('article')", "querySelector('main')",
		"const chromeTags", "const chromeRoles", "skipChrome",
		"'HEADER'", "'NAV'", "'FOOTER'", "'ASIDE'", "'FORM'", "'MENU'", "'DIALOG'",
		"'sr-only'", "'visually-hidden'", ">= 80", ">= 40",
		"collect(article, true)", "collect(mainElement, true)",
		"collect(body, true)", "collect(body, false)", "body.innerText",
	} {
		if !strings.Contains(webpageExtractExpression, token) {
			t.Fatalf("webpageExtractExpression missing priority token %q", token)
		}
	}
}

func TestWebpageExtractExpressionKeepsResultShape(t *testing.T) {
	expression := strings.ReplaceAll(webpageExtractExpression, "MAX_TEXT_RUNES", "1200")
	if strings.Contains(expression, "MAX_TEXT_RUNES") {
		t.Fatal("MAX_TEXT_RUNES placeholder was not fully replaced")
	}
	for _, token := range []string{
		"title:", "description:", "keywords:", "text:", "truncated:",
		"truncated = runes.length > 1200",
	} {
		if !strings.Contains(expression, token) {
			t.Fatalf("expanded webpageExtractExpression missing result token %q", token)
		}
	}
}

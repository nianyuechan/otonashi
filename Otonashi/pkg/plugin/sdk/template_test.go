package sdk

import (
	"strings"
	"testing"
)

// html/template must escape script markup in text context. A plugin that
// concatenates strings instead would emit executable HTML here.
func TestRenderHTMLTemplateEscapesScriptInTextContext(t *testing.T) {
	output, err := RenderHTMLTemplate("page", `<p>{{.Text}}</p>`, map[string]string{
		"Text": `<script>alert(1)</script>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, `&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Fatalf("escaped output = %q", output)
	}
	if strings.Contains(output, "<script>") {
		t.Fatalf("output contains executable script: %q", output)
	}
}

// Attribute context must escape quotes so data cannot break out of title="...".
func TestRenderHTMLTemplateEscapesAttributeContext(t *testing.T) {
	output, err := RenderHTMLTemplate("page", `<a title="{{.Value}}">x</a>`, map[string]string{
		"Value": `" onmouseover="alert(1)`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, `onmouseover="alert(1)"`) {
		t.Fatalf("attribute injection survived: %q", output)
	}
	if !strings.Contains(output, "&#34;") {
		t.Fatalf("quotes were not escaped: %q", output)
	}
}

func TestRenderHTMLTemplateEscapesPlainTextAndKeepsMarkup(t *testing.T) {
	output, err := RenderHTMLTemplate("page", `<h1>{{.Title}}</h1><p>{{.Body}}</p>`, map[string]string{
		"Title": "A & B <admin>",
		"Body":  "hello & goodbye",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "<h1>A &amp; B &lt;admin&gt;</h1>") {
		t.Fatalf("title escaping = %q", output)
	}
	if !strings.Contains(output, "<p>hello &amp; goodbye</p>") {
		t.Fatalf("body escaping = %q", output)
	}
}

func TestRenderHTMLTemplateRejectsEmptyInput(t *testing.T) {
	if _, err := RenderHTMLTemplate("", "<p>x</p>", nil); err == nil {
		t.Fatal("empty template name accepted")
	}
	if _, err := RenderHTMLTemplate("page", "   \n", nil); err == nil {
		t.Fatal("empty template content accepted")
	}
}

func TestRenderHTMLTemplateRejectsParseAndMissingKey(t *testing.T) {
	if _, err := RenderHTMLTemplate("broken", "<p>{{.Title", nil); err == nil {
		t.Fatal("unclosed action accepted")
	}
	if _, err := RenderHTMLTemplate("missing", "<p>{{.Missing}}</p>", map[string]string{}); err == nil {
		t.Fatal("missing map key rendered silently")
	}
}

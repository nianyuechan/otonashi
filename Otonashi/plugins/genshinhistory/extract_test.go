package genshinhistory

import (
	"strings"
	"testing"
)

func TestExtractContentCleaning(t *testing.T) {
	raw := `<!-- comment --><div class="top"><script>alert(1)</script><style>.a{}</style>` +
		`<svg><circle r="1"/></svg><p>  第一段&nbsp;正文  </p>` +
		`<div class="wiki-map-card"><div class="inner"><p>地图内容</p></div></div>` +
		`<h2> 标题 </h2><p>第二段<strong>加粗</strong>和&amp;实体<br>换行后</p>` +
		`<ul><li>列表项一</li><li>列表项二</li></ul>` +
		`<p>展开</p><p>折叠</p>` +
		`<img src="//uploadstatic.mihoyo.com/obc/icon.png" alt="">` +
		`<img src="https://uploadstatic.mihoyo.com/other.png" alt="">` +
		`<noscript>被忽略</noscript></div>`
	blocks, firstImage := extractContent(raw)
	if firstImage != "//uploadstatic.mihoyo.com/obc/icon.png" {
		t.Fatalf("firstImage = %q", firstImage)
	}
	var headings []string
	var texts []string
	for _, block := range blocks {
		if block.heading {
			headings = append(headings, block.text)
		} else {
			texts = append(texts, block.text)
		}
	}
	if len(headings) != 1 || headings[0] != "标题" {
		t.Fatalf("headings = %v", headings)
	}
	joined := strings.Join(texts, "|")
	for _, want := range []string{"第一段 正文", "第二段加粗和&实体", "换行后", "列表项一", "列表项二"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("texts %q missing %q", joined, want)
		}
	}
	for _, banned := range []string{"comment", "alert(1)", ".a{}", "地图内容", "被忽略", "展开", "折叠", "图片"} {
		if strings.Contains(joined, banned) || strings.Contains(strings.Join(headings, "|"), banned) {
			t.Fatalf("cleaned text leaked %q: %q", banned, joined)
		}
	}
}

func TestExtractContentNestedMapCardAndSiblings(t *testing.T) {
	raw := `<div class="x wiki-map-card"><div>嵌套<div>更深</div>内容</div></div>` +
		`<p>地图之后的第一段。</p>` +
		`<div class="wiki-map-card"><span>span 地图</span></div>` +
		`<p>第二段。</p>`
	blocks, _ := extractContent(raw)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v, want 2 paragraphs", blocks)
	}
	if blocks[0].text != "地图之后的第一段。" || blocks[1].text != "第二段。" {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestExtractContentImageVariants(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`<img src='https://uploadstatic.mihoyo.com/a.png'>`, "https://uploadstatic.mihoyo.com/a.png"},
		{`<img src=https://uploadstatic.mihoyo.com/b.png alt=x>`, "https://uploadstatic.mihoyo.com/b.png"},
		{`<img data-src="https://x/y.png" src="https://uploadstatic.mihoyo.com/c.png" alt="">`, "https://uploadstatic.mihoyo.com/c.png"},
		{`<img src="https://x/y.png?a=1&amp;b=2">`, "https://x/y.png?a=1&b=2"},
		{`<img src="data:image/png;base64,AAAA">`, ""},
		{`<p>没有图片</p>`, ""},
	}
	for _, test := range cases {
		_, image := extractContent(test.raw)
		if image != test.want {
			t.Fatalf("extractContent(%q) image = %q, want %q", test.raw, image, test.want)
		}
	}
}

func TestExtractContentLongHeadingBecomesParagraph(t *testing.T) {
	longHeading := strings.Repeat("标", 41)
	blocks, _ := extractContent("<h3>" + longHeading + "</h3><p>正文</p>")
	if len(blocks) != 2 || blocks[0].heading || blocks[0].text != longHeading {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func TestCleanTextNormalization(t *testing.T) {
	got := cleanText("  甲​乙　丙\n\t丁 ‍ ")
	if got != "甲乙 丙 丁" {
		t.Fatalf("cleanText = %q", got)
	}
	// Newlines and tabs collapse to single spaces; leading/trailing spaces drop.
	if cleanText("   ") != "" {
		t.Fatal("blank text not cleaned")
	}
}

func TestValidDataURI(t *testing.T) {
	valid := []string{
		"data:image/jpeg;base64,QUJD",
		"data:image/png;base64,QUJD+/==",
		"data:image/gif;base64,QUJD",
		"data:image/webp;base64,QUJD",
	}
	for _, uri := range valid {
		if !validDataURI(uri) {
			t.Fatalf("validDataURI(%q) = false", uri)
		}
	}
	invalid := []string{
		"",
		"https://uploadstatic.mihoyo.com/icon.png",
		"data:text/html;base64,QUJD",
		"data:image/png,QUJD",
		"data:image/png;base64,",
		"data:image/png;base64,QUJD!!!",
		"data:image/png;base64,QUJD\n",
	}
	for _, uri := range invalid {
		if validDataURI(uri) {
			t.Fatalf("validDataURI(%q) = true", uri)
		}
	}
	if validDataURI("data:image/png;base64," + strings.Repeat("A", 2<<20)) {
		t.Fatal("oversized data URI accepted")
	}
}

func TestBuildCardViewValidationAndDefaults(t *testing.T) {
	item := &entry{
		Keyword:   "钟离",
		Title:     " ",
		Category:  "",
		ContentID: "",
		IconURI:   "https://uploadstatic.mihoyo.com/icon.png",
		Sections:  []section{{Heading: "人物介绍", Paragraphs: []string{" 正文 ", "  "}}},
	}
	view := buildCardView(item)
	if view.Title != "钟离" || view.Category != "词条" || view.HasIcon || view.IconURI != "" {
		t.Fatalf("view defaults = %+v", view)
	}
	if view.SourceMeta != "OBC" || view.SourceLabel != cardSource || view.FooterLeft != cardFooterLeft || view.FooterRight != cardFooterRgt {
		t.Fatalf("view labels = %+v", view)
	}
	if len(view.Sections) != 1 || len(view.Sections[0].Paragraphs) != 1 || view.Sections[0].Paragraphs[0] != "正文" {
		t.Fatalf("view sections = %+v", view.Sections)
	}
	// A section with no remaining paragraphs is dropped.
	item.Sections = append(item.Sections, section{Heading: "空节", Paragraphs: []string{"  "}})
	if got := buildCardView(item); len(got.Sections) != 1 {
		t.Fatalf("empty section kept: %+v", got.Sections)
	}
}

func TestCardTemplateStaticRules(t *testing.T) {
	if cardTemplateErr != nil || cardTemplate == nil {
		t.Fatalf("card template load error: %v", cardTemplateErr)
	}
	for _, banned := range []string{"<script", `style="`, "http://", "https://", "url(file:", "@import", "font-face"} {
		if strings.Contains(cardHTML, banned) {
			t.Fatalf("card template contains banned %q", banned)
		}
	}
	for _, want := range []string{"MIYOUSHE · OBC", `id="ready"`, "760px", "28px", `{{.FooterLeft}}`, `{{.FooterRight}}`} {
		if !strings.Contains(cardHTML, want) {
			t.Fatalf("card template missing %q", want)
		}
	}
}

package yenai

import (
	"context"
	"errors"
	stdhtml "html"
	"regexp"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fallbackTextRenderer struct{ text string }

func (r fallbackTextRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{}, errors.New(r.text)
}

func (r fallbackTextRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	return sdk.RenderOutcome{Text: r.text, Err: errors.New(r.text)}
}

func assistantRule(t *testing.T, id string) sdk.Rule {
	t.Helper()
	router := &fakeRouter{}
	if err := NewAssistant().Register(router); err != nil {
		t.Fatal(err)
	}
	for _, rule := range router.rules {
		if rule.ID == id {
			return rule
		}
	}
	t.Fatalf("assistant rule %q not found", id)
	return sdk.Rule{}
}

func TestAssistantDescriptorDeclaresRender(t *testing.T) {
	descriptor := NewAssistant().Descriptor()
	if descriptor.ID != AssistantID || descriptor.Version != Version || descriptor.Priority != Priority {
		t.Fatalf("assistant descriptor identity changed: %+v", descriptor)
	}
	caps := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		caps[capability] = true
	}
	for _, capability := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender} {
		if !caps[capability] {
			t.Fatalf("assistant descriptor missing %q: %+v", capability, descriptor.Capabilities)
		}
	}
}

func TestAssistantHelpRuleCoversAliasesOnly(t *testing.T) {
	rule := assistantRule(t, "yenai.help")
	if rule.Event != "message" {
		t.Fatalf("help rule event = %q", rule.Event)
	}
	pattern, err := regexp.Compile(rule.Pattern)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"#椰奶", "#椰奶帮助", "#椰奶 help"} {
		if !pattern.MatchString(text) {
			t.Fatalf("help rule does not match %q", text)
		}
	}
	for _, text := range []string{"#椰奶状态", "#椰奶帮助 nsfw", "#椰奶帮助nsfw"} {
		if pattern.MatchString(text) {
			t.Fatalf("help rule stole %q", text)
		}
	}
}

func TestAssistantHelpRendersOneGlassImage(t *testing.T) {
	renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶帮助"), sender, newFakeStore(), newFakeConfig(nil))
	c.Render = renderer
	result, err := (&assistantPlugin{}).claim((&assistantPlugin{}).handleHelp)(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop {
		t.Fatalf("help result = %v, want Stop", result)
	}
	if len(sender.outgoing) != 1 {
		t.Fatalf("help sent %d messages, want exactly 1", len(sender.outgoing))
	}
	out := sender.last()
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("help outgoing = %+v, want one image segment", out)
	}
	file, _ := out.Message[0].Data["file"].(string)
	if !strings.HasPrefix(file, "base64://") || strings.TrimPrefix(file, "base64://") == "" {
		t.Fatalf("help image is not inline: %q", file)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("render calls = %d, want 1", len(renderer.requests))
	}
	request := renderer.requests[0]
	if request.Options.Width != 700 || request.Options.Height != 1389 {
		t.Fatalf("render size = %dx%d, want 700x1389", request.Options.Width, request.Options.Height)
	}
	if request.Options.DeviceScaleFactor != 2 || request.Options.WaitUntil != sdk.WaitDocumentStable ||
		request.Options.WaitSelector != "#ready" || !request.Options.OmitBackground {
		t.Fatalf("render options = %+v", request.Options)
	}
	html := request.HTML
	plain := stdhtml.UnescapeString(html)
	for _, want := range []string{
		"椰奶帮助", "主动动作", "只读与成员", "白名单与状态", "扩展能力",
		"#椰奶发送群 <群号> <文本>", "#椰奶转发 <群|好友> <目标> <文本>",
		"#椰奶成员信息 <群号> <QQ>", "#椰奶许可 <用户|群> <ID>",
		"#椰奶状态", "#椰奶帮助 nsfw", "NSFW 默认关闭",
		// The usage strip states the graded quoted recall without listing a
		// command row, so five groups / fifteen rows / 1389 px stay unchanged.
		"引用消息发 #撤回 可分级撤回",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("help card missing %q", want)
		}
	}
	// The text fallback is generated from the same model and must carry it too.
	if text := helpText(newHelpCardData(nil)); !strings.Contains(text, "引用消息发 #撤回 可分级撤回") {
		t.Fatalf("help text fallback missing the usage line: %q", text)
	}
	for _, want := range []string{"backdrop-filter", `id="ready"`, "OTONASHI · 音无", "YENAI · 椰奶索引"} {
		if !strings.Contains(html, want) {
			t.Fatalf("help card missing shared glass marker %q", want)
		}
	}
	for _, forbidden := range []string{`style="`, "http://", "https://", "url(", "<script", "<img", "src="} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("help card contains forbidden %q", forbidden)
		}
	}
}

func TestAssistantHelpFallsBackToExactlyOneText(t *testing.T) {
	baseCtx := func(renderer sdk.Renderer) (*fakeSender, *sdk.Context) {
		sender := &fakeSender{}
		c := newContext(textEvent("#椰奶帮助"), sender, newFakeStore(), newFakeConfig(nil))
		c.Render = renderer
		return sender, c
	}
	tests := []struct {
		name     string
		renderer sdk.Renderer
		template *sdk.HTMLTemplate
	}{
		{name: "no renderer", renderer: nil, template: helpTemplate()},
		{name: "no template", renderer: &fakeRenderer{}, template: nil},
		{name: "empty image", renderer: &fakeRenderer{image: &sdk.RenderImage{Format: "png"}}, template: helpTemplate()},
		{name: "render error text", renderer: fallbackTextRenderer{text: "SECRET https://internal.test /tmp/card stack"}, template: helpTemplate()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sender, c := baseCtx(test.renderer)
			result, err := (&assistantPlugin{}).renderHelp(context.Background(), c, test.template)
			if err != nil {
				t.Fatal(err)
			}
			if result != sdk.Stop {
				t.Fatalf("fallback result = %v, want Stop", result)
			}
			if len(sender.outgoing) != 1 {
				t.Fatalf("fallback sent %d messages, want exactly 1", len(sender.outgoing))
			}
			out := sender.last()
			if len(out.Message) != 1 || out.Message[0].Type != "text" {
				t.Fatalf("fallback outgoing = %+v, want one text segment", out)
			}
			text := textOf(out)
			for _, want := range []string{
				"椰奶帮助", "主动动作", "只读与成员", "白名单与状态", "扩展能力",
				"#椰奶发送群 <群号> <文本>", "#椰奶成员信息 <群号> <QQ>", "#椰奶状态", "#椰奶帮助 nsfw",
			} {
				if !strings.Contains(text, want) {
					t.Fatalf("fallback missing %q:\n%s", want, text)
				}
			}
			for _, forbidden := range []string{"SECRET", "https://", "/tmp/", "render fallback", "stack"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("fallback leaked %q", forbidden)
				}
			}
		})
	}
}

func TestAssistantHelpHTMLUsesContextualEscaping(t *testing.T) {
	tmpl := helpTemplate()
	if tmpl == nil {
		t.Fatal("help template did not parse")
	}
	data := helpCardData{
		Title:    `<script>alert("title")</script>`,
		Subtitle: `"><img src=x onerror=alert(1)>`,
		Footer:   "OTONASHI · 音无", FooterIndex: "YENAI", Version: Version, PageLabel: "1/1",
		Groups: []helpCardGroup{{
			Name:  `<b>group & "quoted"</b>`,
			Items: []helpCardItem{{Command: `#椰奶<script>`, Desc: `<img src=x onerror=alert(1)>`}},
		}},
	}
	html, err := tmpl.Render(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<script>", `"><img`, "<b>group", "#椰奶<script>"} {
		if strings.Contains(html, raw) {
			t.Fatalf("unescaped dynamic text %q survived", raw)
		}
	}
	for _, escaped := range []string{"&lt;script&gt;", "&lt;img", "&lt;b&gt;group"} {
		if !strings.Contains(html, escaped) {
			t.Fatalf("escaped form %q missing", escaped)
		}
	}
}

func TestAssistantHelpHeightMatchesGroupsAndRows(t *testing.T) {
	data := newHelpCardData(nil)
	if len(data.Groups) != 5 {
		t.Fatalf("help groups = %d, want 5", len(data.Groups))
	}
	rows := 0
	for _, group := range data.Groups {
		rows += len(group.Items)
	}
	if rows != 15 {
		t.Fatalf("help rows = %d, want 15", rows)
	}
	want := helpCardFixedHeight + helpCardGroupHeight*len(data.Groups) + helpCardRowHeight*rows
	if data.Height != want || data.Height != 1389 {
		t.Fatalf("help height = %d, want %d (1389)", data.Height, want)
	}
}

func TestAssistantHelpClaimKeepsAccountAndArbiterGates(t *testing.T) {
	plugin := &assistantPlugin{}
	for _, tc := range []struct {
		name   string
		claim  bool
		adjust func(*sdk.Context)
	}{
		{name: "arbiter claim", claim: true},
		{name: "zero account", adjust: func(c *sdk.Context) {
			c.Runtime.AccountID = 0
			c.Event.SelfID = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
			sender := &fakeSender{}
			c := newContext(textEvent("#椰奶帮助"), sender, newFakeStore(), newFakeConfig(nil))
			c.Render = renderer
			if tc.claim {
				c.Commands = &fakeArbiter{claimed: true}
			}
			if tc.adjust != nil {
				tc.adjust(c)
			}
			result, err := plugin.claim(plugin.handleHelp)(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if result != sdk.Next {
				t.Fatalf("gated help result = %v, want Next", result)
			}
			if len(sender.outgoing) != 0 || len(renderer.requests) != 0 {
				t.Fatalf("gated help replied/rendered: outgoing=%d requests=%d", len(sender.outgoing), len(renderer.requests))
			}
		})
	}
}

func TestNSFWHelpRuleRemainsSeparateAndDefaultOff(t *testing.T) {
	assistant := assistantRule(t, "yenai.help")
	nsfwRouter := &fakeRouter{}
	if err := NewNSFW().Register(nsfwRouter); err != nil {
		t.Fatal(err)
	}
	var nsfwRule sdk.Rule
	for _, rule := range nsfwRouter.rules {
		if rule.ID == "yenai.nsfw.help" {
			nsfwRule = rule
		}
	}
	if nsfwRule.ID == "" {
		t.Fatal("yenai.nsfw.help rule disappeared")
	}
	text := "#椰奶帮助 nsfw"
	assistantPattern, err := regexp.Compile(assistant.Pattern)
	if err != nil {
		t.Fatal(err)
	}
	nsfwPattern, err := regexp.Compile(nsfwRule.Pattern)
	if err != nil {
		t.Fatal(err)
	}
	if assistantPattern.MatchString(text) {
		t.Fatal("main help rule stole the NSFW help command")
	}
	if !nsfwPattern.MatchString(text) {
		t.Fatal("NSFW help rule no longer matches")
	}
	handler := newNSFWPlugin().guard(func(context.Context, *sdk.Context) (sdk.Result, error) {
		t.Fatal("disabled NSFW help must not reach its handler")
		return sdk.Stop, nil
	})
	sender := &fakeSender{}
	c := newContext(textEvent(text), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": false}))
	if result, err := handler(context.Background(), c); err != nil || result != sdk.Stop {
		t.Fatalf("disabled NSFW help = %v, %v", result, err)
	}
	if len(sender.outgoing) != 0 {
		t.Fatalf("disabled NSFW help replied: %+v", sender.outgoing)
	}

	nsfw := newNSFWPlugin()
	enabled := nsfw.guard(nsfw.handleNSFWHelp)
	ownerSender := &fakeSender{}
	ownerCtx := newContext(textEvent(text), ownerSender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	ownerCtx.Permissions.IsMaster = true
	if result, err := enabled(context.Background(), ownerCtx); err != nil || result != sdk.Stop {
		t.Fatalf("enabled owner NSFW help = %v, %v", result, err)
	}
	if len(ownerSender.outgoing) != 1 || !strings.Contains(textOf(ownerSender.last()), "椰奶 NSFW 子组") {
		t.Fatalf("enabled owner NSFW help outgoing = %+v", ownerSender.outgoing)
	}

	deniedSender := &fakeSender{}
	deniedCtx := newContext(textEvent(text), deniedSender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	if result, err := enabled(context.Background(), deniedCtx); err != nil || result != sdk.Stop {
		t.Fatalf("denied NSFW help = %v, %v", result, err)
	}
	if len(deniedSender.outgoing) != 1 || !strings.Contains(textOf(deniedSender.last()), "未对") {
		t.Fatalf("denied NSFW help outgoing = %+v", deniedSender.outgoing)
	}
}

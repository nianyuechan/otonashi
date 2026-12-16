package yenai

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestHelpTemplateUsesSharedBackdropOnly(t *testing.T) {
	body, err := helpAssets.ReadFile("assets/help.html")
	if err != nil {
		t.Fatal(err)
	}
	template := string(body)
	for _, forbidden := range []string{"#181d38", "#202747", "#292143", "radial-gradient", "145deg"} {
		if strings.Contains(template, forbidden) {
			t.Fatalf("help template still contains yenai-only backdrop %q", forbidden)
		}
	}
	for _, want := range []string{
		"linear-gradient(160deg,rgba(22,28,64,.14) 0%,rgba(255,255,255,.04) 55%,rgba(22,28,64,.10) 100%)",
		"{{.BackgroundCSS}}",
	} {
		if !strings.Contains(template, want) {
			t.Fatalf("help template missing shared backdrop marker %q", want)
		}
	}
}

func TestHelpBackgroundCSSFallsBackToNone(t *testing.T) {
	if got := (helpCardData{}).BackgroundCSS(); got != "none" {
		t.Fatalf("empty hero BackgroundCSS = %q, want none", got)
	}
	data := helpCardData{HeroURI: `data:image/jpeg;base64,AAAA`}
	if got := string(data.BackgroundCSS()); got != `url("data:image/jpeg;base64,AAAA")` {
		t.Fatalf("hero BackgroundCSS = %q", got)
	}
}

func TestAssistantHelpRendersWithoutHero(t *testing.T) {
	tests := []struct {
		name  string
		build func() sdk.Plugin
	}{
		{name: "zero options", build: NewAssistant},
		{name: "empty provider", build: func() sdk.Plugin {
			return NewAssistantWithOptions(AssistantOptions{
				BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
					return BackgroundImage{}
				},
			})
		}},
		{name: "nil provider with options", build: func() sdk.Plugin {
			return NewAssistantWithOptions(AssistantOptions{})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plugin := test.build().(*assistantPlugin)
			renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
			sender := &fakeSender{}
			c := newContext(textEvent("#椰奶帮助"), sender, newFakeStore(), newFakeConfig(nil))
			c.Render = renderer
			result, err := plugin.claim(plugin.handleHelp)(context.Background(), c)
			if err != nil {
				t.Fatal(err)
			}
			if result != sdk.Stop || len(sender.outgoing) != 1 || len(renderer.requests) != 1 {
				t.Fatalf("help result=%v outgoing=%d requests=%d", result, len(sender.outgoing), len(renderer.requests))
			}
			html := renderer.requests[0].HTML
			if !strings.Contains(html, ",none,linear-gradient(160deg,#242e64 0%,#2f3c7d 52%,#3b4b96 100%)}") {
				t.Fatalf("no-hero card did not keep the gradient-only backdrop:\n%s", html)
			}
			if strings.Contains(html, `url("`) {
				t.Fatalf("no-hero card unexpectedly contains a picture layer")
			}
		})
	}
}

func TestAssistantHelpUsesInjectedHeroWithCache(t *testing.T) {
	requests := make([]BackgroundImageRequest, 0, 2)
	plugin := NewAssistantWithOptions(AssistantOptions{
		Now: func() time.Time { return time.Unix(1_700_000_000, 0) },
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			requests = append(requests, request)
			return BackgroundImage{URI: "data:image/jpeg;base64,HERO"}
		},
	}).(*assistantPlugin)
	renderer := &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	sender := &fakeSender{}
	store := newFakeStore()
	c := newContext(textEvent("#椰奶帮助"), sender, store, newFakeConfig(nil))
	c.Render = renderer

	for i := 0; i < 2; i++ {
		if _, err := plugin.claim(plugin.handleHelp)(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	if len(requests) != 1 {
		t.Fatalf("provider calls = %d, want 1 (second hit must come from the cache)", len(requests))
	}
	got := requests[0]
	if got.AccountID != 1 || got.GroupID != 200 || got.UserID != 100 {
		t.Fatalf("provider request = %+v", got)
	}
	if got.Store != store {
		t.Fatalf("provider request lost the plugin store")
	}
	for i, request := range renderer.requests {
		if !strings.Contains(request.HTML, `url("data:image/jpeg;base64,HERO")`) {
			t.Fatalf("render %d missing injected hero:\n%s", i, request.HTML)
		}
	}

	// A different group is a different slot and must ask the provider again.
	other := newContext(textEvent("#椰奶帮助"), &fakeSender{}, store, newFakeConfig(nil))
	other.Event.GroupID = 300
	other.Runtime.GroupID = 300
	other.Render = renderer
	if _, err := plugin.claim(plugin.handleHelp)(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 || requests[1].GroupID != 300 {
		t.Fatalf("second group requests = %+v", requests)
	}
}

func TestAssistantHelpKeepsTextFallbackWithHero(t *testing.T) {
	plugin := NewAssistantWithOptions(AssistantOptions{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{URI: "data:image/jpeg;base64,HERO"}
		},
	}).(*assistantPlugin)
	sender := &fakeSender{}
	c := newContext(textEvent("#椰奶帮助"), sender, newFakeStore(), newFakeConfig(nil))
	// No renderer: the picture must not change the text fallback.
	if result, err := plugin.claim(plugin.handleHelp)(context.Background(), c); err != nil || result != sdk.Stop {
		t.Fatalf("fallback result=%v err=%v", result, err)
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "text" {
		t.Fatalf("fallback outgoing = %+v", sender.outgoing)
	}
	text := textOf(sender.last())
	if strings.Contains(text, "data:image") || !strings.Contains(text, "主动动作") || !strings.Contains(text, "#椰奶帮助 nsfw") {
		t.Fatalf("fallback text changed with hero:\n%s", text)
	}
}

func TestAssistantConstructorVariantsKeepDescriptor(t *testing.T) {
	for _, plugin := range []sdk.Plugin{NewAssistant(), NewAssistantWithOptions(AssistantOptions{})} {
		descriptor := plugin.Descriptor()
		if descriptor.ID != AssistantID || descriptor.Version != Version || descriptor.Priority != Priority {
			t.Fatalf("descriptor changed: %+v", descriptor)
		}
		router := &fakeRouter{}
		if err := plugin.Register(router); err != nil {
			t.Fatal(err)
		}
		ids := map[string]bool{}
		for _, rule := range router.rules {
			ids[rule.ID] = true
		}
		for _, want := range []string{"yenai.help", "yenai.recall.stash", "yenai.notice", "yenai.request"} {
			if !ids[want] {
				t.Fatalf("rule %q missing from %s", want, descriptor.ID)
			}
		}
	}
}

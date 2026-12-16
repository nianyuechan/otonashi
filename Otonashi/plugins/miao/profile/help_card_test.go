package profile

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestProfileHelpAliasesRenderNativeGlassMenu(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{"data": map[string]any{"name": "雷电将军"}}}
	router, _, _ := newProfileDetailHarness(t, provider)
	var firstImage []byte
	for index, alias := range []string{"#面板帮助", "#面板菜单", "#miao帮助", "#miao菜单"} {
		t.Run(alias, func(t *testing.T) {
			renderer := &profileTestRenderer{}
			sender := &profileTestSender{}
			result, err := router.handlers["miao.profile.help"](context.Background(), &sdk.Context{
				Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(alias)}},
				Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
				Sender:  sender, Render: renderer, Store: &profileTestStore{},
			})
			if err != nil || result != sdk.Stop {
				t.Fatalf("help result=%v error=%v", result, err)
			}
			wantRenders := 0
			if index == 0 {
				// The first alias renders the menu. Every later alias hits the
				// finished PNG cache: same pinned hero, same template revision.
				wantRenders = 1
			}
			if len(renderer.requests) != wantRenders || len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "image" {
				t.Fatalf("help replies/renders = %+v / %d, want renders=%d", sender.outgoing, len(renderer.requests), wantRenders)
			}
			if index == 0 {
				request := renderer.requests[0]
				for _, want := range []string{"#面板帮助", "面板与伤害", "圣遗物评分", "绑定与 UID 管理", "返回 #音无帮助", "OTONASHI · 音无"} {
					if !strings.Contains(request.HTML, want) {
						t.Errorf("help HTML misses %q", want)
					}
				}
				for _, forbidden := range []string{"TRSS-Yunzai", "art-template", "http://", "https://"} {
					if strings.Contains(request.HTML, forbidden) {
						t.Errorf("help HTML contains %q", forbidden)
					}
				}
				options := request.Options
				if options.Width != 700 || options.Height <= 0 || options.DeviceScaleFactor != 2 || !options.OmitBackground || options.WaitUntil != sdk.WaitDocumentStable || options.WaitSelector != "#ready" || options.ImageFormat != "png" {
					t.Fatalf("help render options = %+v", options)
				}
				firstImage = append([]byte(nil), sdkImageBytes(t, sender.outgoing[0].Message[0])...)
				return
			}
			if image := sdkImageBytes(t, sender.outgoing[0].Message[0]); len(firstImage) > 0 && string(image) != string(firstImage) {
				t.Fatalf("cached help image = %q, want %q", image, firstImage)
			}
		})
	}
}

func sdkImageBytes(t *testing.T, segment sdk.Segment) []byte {
	t.Helper()
	encoded, ok := segment.Data["file"].(string)
	if !ok {
		t.Fatalf("image segment has no file: %#v", segment)
	}
	const prefix = "base64://"
	if !strings.HasPrefix(encoded, prefix) {
		t.Fatalf("image segment is not base64: %q", encoded)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, prefix))
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

// TestProfileHelpCardCacheRendersOnceAndKeepsOrigin is the cache contract: two
// identical menu hits render once, and the cached reply still records the
// pinned hero so #查看原图 works from the second message too.
func TestProfileHelpCardCacheRendersOnceAndKeepsOrigin(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{"data": map[string]any{"name": "雷电将军"}}}
	router, _, _ := newProfileDetailHarnessWithOptions(t, provider, Options{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage {
			return BackgroundImage{URI: "data:image/png;base64,QUJD", Original: []byte("original"), OriginalMIME: "image/png"}
		},
	})
	renderer := &profileTestRenderer{}
	send := func(store *profileTestStore) *profileTestSender {
		sender := &profileTestSender{messageID: -1}
		result, err := router.handlers["miao.profile.help"](context.Background(), &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#面板帮助")}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		})
		if err != nil || result != sdk.Stop {
			t.Fatalf("help result=%v error=%v", result, err)
		}
		return sender
	}
	send(&profileTestStore{})
	secondStore := &profileTestStore{}
	second := send(secondStore)
	if len(renderer.requests) != 1 {
		t.Fatalf("help renders = %d, want 1", len(renderer.requests))
	}
	if len(second.outgoing) != 1 || second.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("cached help reply = %#v", second.outgoing)
	}
	if _, ok := secondStore.values[pluginkit.OriginMessageKey(10000, -1)]; !ok {
		t.Fatal("cached help reply did not record its hero origin")
	}
}

func TestProfileHelpUsesInjectedIllustration(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{"data": map[string]any{"name": "雷电将军"}}}
	called := false
	router, _, _ := newProfileDetailHarnessWithOptions(t, provider, Options{
		BackgroundImageWithOrigin: func(_ context.Context, request BackgroundImageRequest) BackgroundImage {
			called = true
			if request.AccountID != 10000 || request.GroupID != 30000 || request.UserID != 20000 || request.Store == nil {
				t.Fatalf("background request = %+v", request)
			}
			return BackgroundImage{URI: "data:image/png;base64,AA==", Original: []byte{1, 2, 3}, OriginalMIME: "image/png"}
		},
	})
	if rule := router.rules["miao.profile.origin"]; rule.Pattern != pluginkit.OriginPattern {
		t.Fatalf("origin rule = %+v", rule)
	}
	renderer := &profileTestRenderer{}
	sender := &profileTestSender{messageID: -1}
	store := &profileTestStore{}
	result, err := router.handlers["miao.profile.help"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#面板帮助")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Sender:  sender, Render: renderer, Store: store,
	})
	if err != nil || result != sdk.Stop || !called {
		t.Fatalf("help result=%v error=%v background called=%v", result, err, called)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("help renders = %d", len(renderer.requests))
	}
	document := renderer.requests[0].HTML
	for _, want := range []string{`linear-gradient(160deg,rgba(27,31,59,.24)`, `url("data:image/png;base64,AA==")`, `.footer{margin-top:14px}`} {
		if !strings.Contains(document, want) {
			t.Errorf("help HTML misses %q", want)
		}
	}
	if _, ok := store.values[pluginkit.OriginMessageKey(10000, -1)]; !ok {
		t.Fatal("help card did not retain its original background receipt")
	}
}

func TestProfileHelpFallsBackToCompleteText(t *testing.T) {
	provider := &profileDetailTestProvider{data: map[string]any{"data": map[string]any{"name": "雷电将军"}}}
	router, _, _ := newProfileDetailHarness(t, provider)
	sender := &profileTestSender{}
	result, err := router.handlers["miao.profile.help"](context.Background(), &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#面板帮助")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, MessageType: "group"},
		Sender:  sender, Store: &profileTestStore{},
	})
	if err != nil || result != sdk.Stop {
		t.Fatalf("help result=%v error=%v", result, err)
	}
	text := profileOutgoingText(sender)
	for _, want := range []string{"#<角色>面板", "#<角色>伤害", "#<角色>圣遗物", "#面板列表", "#绑定", "返回 #音无帮助"} {
		if !strings.Contains(text, want) {
			t.Errorf("help text misses %q: %q", want, text)
		}
	}
}

func TestProfileHelpStaysDormantWithoutProvider(t *testing.T) {
	instance := New(Options{})
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	result, err := router.handlers["miao.profile.help"](context.Background(), &sdk.Context{
		Event: &sdk.Event{Message: []sdk.Segment{sdk.Text("#面板帮助")}}, Sender: &profileTestSender{},
	})
	if err != nil || result != sdk.Next {
		t.Fatalf("dormant help result=%v error=%v", result, err)
	}
}

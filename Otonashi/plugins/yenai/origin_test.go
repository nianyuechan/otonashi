package yenai

// origin_test.go covers the shared #查看原图 receipt chain for the two yenai
// cards. The command itself lives in pluginkit; these tests prove the receipts
// are written, that an unconfigured slice stays silent, and that two slices at
// the same priority never answer twice (ADR 0026 §6).

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// laterArbiter models the real manager: another plugin also owns the literal,
// so the chain is allowed to yield instead of answering "missing".
type laterArbiter struct{ later bool }

func (a laterArbiter) ClaimsText(string) bool           { return false }
func (a laterArbiter) ClaimsLiteral(string) bool        { return false }
func (a laterArbiter) ClaimsHigherPriority(string) bool { return false }
func (a laterArbiter) ClaimsLater(string) bool          { return a.later }

func originKey(accountID, messageID int64) string {
	return "origin:msg:" + strconv.FormatInt(accountID, 10) + ":" + strconv.FormatInt(messageID, 10)
}

// originEventSeq keeps every test event's protocol id unique: the shared chain
// remembers answered events in one process-wide map, so reusing an id would
// make a later test look like a duplicate of an earlier one.
var originEventSeq int64

func replyEventTo(messageID int64, text string) *sdk.Event {
	originEventSeq++
	event := textEvent(text)
	event.MessageID = 900000 + originEventSeq*7
	event.Message = []sdk.Segment{sdk.Reply(messageID), sdk.Text(text)}
	return event
}

func heroBackdrop() BackgroundImage {
	return BackgroundImage{
		URI:          "data:image/jpeg;base64,AAAA",
		Original:     []byte("original-bytes"),
		OriginalMIME: "image/jpeg",
	}
}

func hasImageSegment(out sdk.Outgoing) bool {
	for _, segment := range out.Message {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

// TestHelpCardStoresOriginReceipt is the happy path: one image reply, one
// receipt, and the quoted command returns the original once.
func TestHelpCardStoresOriginReceipt(t *testing.T) {
	store := newFakeStore()
	sender := &fakeSender{}
	plugin := NewAssistantWithOptions(AssistantOptions{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage { return heroBackdrop() },
	}).(*assistantPlugin)
	c := newContext(textEvent("#椰奶帮助"), sender, store, newFakeConfig(map[string]any{"enabled": true}))
	c.Render = &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c.Commands = &fakeArbiter{}
	if _, err := plugin.handleHelp(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(sender.outgoing) != 1 {
		t.Fatalf("help replies = %d, want exactly one", len(sender.outgoing))
	}
	raw, err := store.Get(context.Background(), originKey(1, 1))
	if err != nil {
		t.Fatalf("help receipt missing: %v", err)
	}
	if !strings.Contains(string(raw), "sha256") || !strings.Contains(string(raw), "image/jpeg") {
		t.Fatalf("help receipt = %s", raw)
	}

	replySender := &fakeSender{}
	replyCtx := newContext(replyEventTo(1, "#查看原图"), replySender, store, newFakeConfig(map[string]any{"enabled": true}))
	replyCtx.Commands = &fakeArbiter{}
	result, err := plugin.cardOriginCommand(plugin.helpOriginEnabled)(context.Background(), replyCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("origin result = %v/%v, want Stop", result, err)
	}
	if !hasImageSegment(replySender.last()) {
		t.Fatal("the receipt did not return an image")
	}
}

// TestHelpCardWithoutPictureStoresEmptyReceipt pins the friendly empty state.
func TestHelpCardWithoutPictureStoresEmptyReceipt(t *testing.T) {
	store := newFakeStore()
	plugin := NewAssistantWithOptions(AssistantOptions{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage { return BackgroundImage{} },
	}).(*assistantPlugin)
	c := newContext(textEvent("#椰奶帮助"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	c.Render = &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	c.Commands = &fakeArbiter{}
	if _, err := plugin.handleHelp(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	replySender := &fakeSender{}
	replyCtx := newContext(replyEventTo(1, "#查看原图"), replySender, store, newFakeConfig(map[string]any{"enabled": true}))
	replyCtx.Commands = &fakeArbiter{}
	result, err := plugin.cardOriginCommand(plugin.helpOriginEnabled)(context.Background(), replyCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("empty origin result = %v/%v", result, err)
	}
	if text := textOf(replySender.last()); text != pluginkit.OriginEmptyText {
		t.Fatalf("empty origin text = %q", text)
	}
}

// TestOriginWithoutProviderStaysSilent keeps a zero-option slice out of the
// chain: it never had a backdrop, so it must not answer at all.
func TestOriginWithoutProviderStaysSilent(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	c := newContext(replyEventTo(5, "#查看原图"), sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Commands = &fakeArbiter{}
	result, err := plugin.cardOriginCommand(plugin.helpOriginEnabled)(context.Background(), c)
	if err != nil || result != sdk.Next {
		t.Fatalf("result = %v/%v, want Next", result, err)
	}
	if len(sender.outgoing) != 0 {
		t.Fatal("a slice without a provider answered #查看原图")
	}
}

// TestStateCardReceiptYieldsFromAnotherSlice covers the same-priority chain:
// the help slice yields, the state slice finds its own receipt and answers once.
func TestStateCardReceiptYieldsFromAnotherSlice(t *testing.T) {
	store := newFakeStore()
	state := NewStateWithOptions(StateOptions{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage { return heroBackdrop() },
	}).(*statePlugin)
	cardCtx := newContext(textEvent("#椰奶状态"), &fakeSender{}, store, newFakeConfig(map[string]any{"enabled": true}))
	cardCtx.Permissions.IsMaster = true
	cardCtx.Query = &fakeQuerier{login: sdk.LoginInfo{UserID: 10001, Nickname: "状态姬"}}
	cardCtx.Render = &fakeRenderer{image: &sdk.RenderImage{Data: []byte("png"), Format: "png"}}
	cardCtx.Commands = &fakeArbiter{}
	if _, err := state.handleState(context.Background(), cardCtx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(context.Background(), originKey(1, 1)); err != nil {
		t.Fatalf("state receipt missing: %v", err)
	}

	yieldSender := &fakeSender{}
	yieldCtx := newContext(replyEventTo(1, "#查看原图"), yieldSender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	yieldCtx.Commands = laterArbiter{later: true}
	result, err := pluginkit.HandleCardOriginCommand(context.Background(), yieldCtx, false)
	if err != nil || result != sdk.Next {
		t.Fatalf("yielding result = %v/%v, want Next", result, err)
	}
	if len(yieldSender.outgoing) != 0 {
		t.Fatal("the yielding slice replied anyway")
	}

	stateSender := &fakeSender{}
	stateCtx := newContext(replyEventTo(1, "#查看原图"), stateSender, store, newFakeConfig(map[string]any{"enabled": true}))
	stateCtx.Commands = &fakeArbiter{}
	result, err = pluginkit.HandleCardOriginCommand(context.Background(), stateCtx, state.stateOriginEnabled(stateCtx))
	if err != nil || result != sdk.Stop {
		t.Fatalf("state origin result = %v/%v, want Stop", result, err)
	}
	if !hasImageSegment(stateSender.last()) {
		t.Fatal("the state receipt did not return an image")
	}

	// The same event must not be answered twice.
	again := &fakeSender{}
	againCtx := newContext(replyEventTo(1, "#查看原图"), again, store, newFakeConfig(map[string]any{"enabled": true}))
	againCtx.Event = stateCtx.Event
	againCtx.Commands = &fakeArbiter{}
	result, err = pluginkit.HandleCardOriginCommand(context.Background(), againCtx, state.stateOriginEnabled(againCtx))
	if err != nil || result != sdk.Next {
		t.Fatalf("second reply result = %v/%v, want Next", result, err)
	}
}

// TestOriginMissingPaths covers the two failure texts.
func TestOriginMissingPaths(t *testing.T) {
	plugin := NewAssistantWithOptions(AssistantOptions{
		BackgroundImageWithOrigin: func(context.Context, BackgroundImageRequest) BackgroundImage { return heroBackdrop() },
	}).(*assistantPlugin)
	noReplySender := &fakeSender{}
	noReply := newContext(textEvent("#查看原图"), noReplySender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	noReply.Commands = &fakeArbiter{}
	result, err := plugin.cardOriginCommand(plugin.helpOriginEnabled)(context.Background(), noReply)
	if err != nil || result != sdk.Stop {
		t.Fatalf("no-reply result = %v/%v", result, err)
	}
	if text := textOf(noReplySender.last()); text != pluginkit.OriginNoReplyText {
		t.Fatalf("no-reply text = %q", text)
	}

	missingSender := &fakeSender{}
	missing := newContext(replyEventTo(77, "#查看原图"), missingSender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	missing.Commands = &fakeArbiter{}
	result, err = plugin.cardOriginCommand(plugin.helpOriginEnabled)(context.Background(), missing)
	if err != nil || result != sdk.Stop {
		t.Fatalf("missing result = %v/%v", result, err)
	}
	if text := textOf(missingSender.last()); text != pluginkit.OriginMissingText {
		t.Fatalf("missing text = %q", text)
	}
}

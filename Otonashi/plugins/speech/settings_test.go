package speech

// settings_test.go covers the master-only override surface and the destructive
// clear flow, including its one-shot confirmation session.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func masterContext(sender sdk.Sender, store sdk.KVStore, text string) *sdk.Context {
	ctx := newContextWith(sender, store, newEvent(testEvent{Segments: textEvent(text)}))
	ctx.Permissions = sdk.Permissions{IsMaster: true, Masters: []int64{30003}}
	return ctx
}

func TestSettingsRejectGroupOwner(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	ctx := masterContext(sender, store, "#水群设置 显示人数 15")
	ctx.Permissions = sdk.Permissions{IsOwner: true}
	if _, err := plugin.handleSettingsSet(context.Background(), ctx); err != nil {
		t.Fatalf("handleSettingsSet: %v", err)
	}
	if text := sender.lastText(); text != masterOnlyText {
		t.Fatalf("reply = %q", text)
	}
	if len(store.keys()) != 0 {
		t.Fatalf("group owner wrote %v", store.keys())
	}
	if _, err := plugin.handleSettingsReset(context.Background(), ctx); err != nil {
		t.Fatalf("handleSettingsReset: %v", err)
	}
	if text := sender.lastText(); text != masterOnlyText {
		t.Fatalf("reset reply = %q", text)
	}
}

func TestSettingsSetPersistsAndInvalidatesCache(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	owner := masterContext(sender, store, "#水群设置 显示人数 15")
	if _, err := plugin.handleSettingsSet(context.Background(), owner); err != nil {
		t.Fatalf("handleSettingsSet: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "显示人数 = 15") {
		t.Fatalf("reply = %q", text)
	}
	show := masterContext(sender, store, "#水群设置")
	if _, err := plugin.handleSettingsShow(context.Background(), show); err != nil {
		t.Fatalf("handleSettingsShow: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "排行显示人数：15") {
		t.Fatalf("settings = %q", text)
	}
	// Toggling a switch keeps the earlier override.
	toggle := masterContext(sender, store, "#水群设置 图片 关")
	if _, err := plugin.handleSettingsSet(context.Background(), toggle); err != nil {
		t.Fatalf("toggle: %v", err)
	}
	cfg := plugin.configFor(context.Background(), show, 10001)
	if cfg.DisplayCount != 15 || cfg.UsePicture {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, err := plugin.handleSettingsReset(context.Background(), toggle); err != nil {
		t.Fatalf("reset: %v", err)
	}
	cfg = plugin.configFor(context.Background(), show, 10001)
	if cfg.DisplayCount != defaultDisplayCount || !cfg.UsePicture {
		t.Fatalf("cfg after reset = %+v", cfg)
	}
}

func TestSettingsSetRejectsInvalidValues(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	for _, command := range []string{"#水群设置 显示人数 99", "#水群设置 字数 很多"} {
		ctx := masterContext(sender, store, command)
		if _, err := plugin.handleSettingsSet(context.Background(), ctx); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		text := sender.lastText()
		if !strings.Contains(text, "需要") && !strings.Contains(text, "只接受") {
			t.Fatalf("%s reply = %q", command, text)
		}
	}
	if len(store.keys()) != 0 {
		t.Fatalf("invalid value was stored: %v", store.keys())
	}
}

func TestClearNeedsTheConfirmationSession(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	seedGroupRaw(t, store, 10001, 20002, []UserStats{{UserID: 30003, Nickname: "甲", Total: 3}})
	session := &fakeSession{}
	ctx := masterContext(sender, store, "#水群清除统计")
	ctx.Session = session
	if _, err := plugin.handleClear(context.Background(), ctx); err != nil {
		t.Fatalf("handleClear: %v", err)
	}
	if session.sets != 1 || session.handler == nil {
		t.Fatalf("session = %+v", session)
	}
	if text := sender.lastText(); !strings.Contains(text, "30 秒内") {
		t.Fatalf("arm reply = %q", text)
	}
	// A different message falls through and keeps the statistics.
	wrong := masterContext(sender, store, "#水群排行")
	if result, err := session.handler(context.Background(), wrong); err != nil || result != sdk.Next {
		t.Fatalf("mismatched confirm = %v,%v want Next", result, err)
	}
	if members := groupMembers(context.Background(), wrong, 10001, 20002); len(members) != 1 {
		t.Fatalf("statistics were removed by a mismatched message: %v", members)
	}
	confirm := masterContext(sender, store, "#确认清除统计")
	if result, err := session.handler(context.Background(), confirm); err != nil || result != sdk.Stop {
		t.Fatalf("confirm = %v,%v want Stop", result, err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已清除本群 1 位成员") {
		t.Fatalf("confirm reply = %q", text)
	}
	if members := groupMembers(context.Background(), confirm, 10001, 20002); len(members) != 0 {
		t.Fatalf("members survived: %v", members)
	}
}

func TestClearConfirmWithoutWindowExplainsItself(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := masterContext(sender, newMemStore(), "#确认清除统计")
	if _, err := plugin.handleClearConfirm(context.Background(), ctx); err != nil {
		t.Fatalf("handleClearConfirm: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "没有待确认") {
		t.Fatalf("reply = %q", text)
	}
}

func TestHelpAndInfoListTheSurface(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群帮助")}))
	if _, err := plugin.handleHelp(context.Background(), ctx); err != nil {
		t.Fatalf("handleHelp: %v", err)
	}
	// Without a render backend the poster falls back to its own text model.
	text := sender.lastText()
	for _, needle := range []string{"水群帮助", "【排行与统计】", "#水群排行", "#水群成就", "#查看原图", "#水群清除统计"} {
		if !strings.Contains(text, needle) {
			t.Fatalf("help misses %q", needle)
		}
	}
	if !strings.Contains(text, "绝不保存聊天正文") {
		t.Fatalf("help text lost its privacy note: %q", text)
	}

	// use_picture off must keep the same text instead of rendering a poster.
	quiet := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群帮助")}))
	quiet.Render = &fakeRenderer{data: mustPNG(t)}
	quiet.Config = fakeConfig{"use_picture": json.RawMessage("false")}
	if _, err := plugin.handleHelp(context.Background(), quiet); err != nil {
		t.Fatalf("handleHelp with use_picture off: %v", err)
	}
	if got := sender.lastText(); !strings.Contains(got, "水群帮助") {
		t.Fatalf("help text with use_picture off = %q", got)
	}
	info := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群信息")}))
	if _, err := plugin.handleInfo(context.Background(), info); err != nil {
		t.Fatalf("handleInfo: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, Version) || !strings.Contains(text, PluginID) {
		t.Fatalf("info = %q", text)
	}
}

func TestForwardFallbackSplitsLongText(t *testing.T) {
	plugin := newTestPlugin(t, Options{})
	sender := &fakeSender{}
	ctx := newContextWith(sender, newMemStore(), newEvent(testEvent{Segments: textEvent("#水群帮助")}))
	ctx.Config = fakeConfig{"use_forward": []byte("true")}
	// fakeSender has no forward capability, so the text must still arrive.
	if _, err := plugin.replyText(context.Background(), ctx, speechConfig{UseForward: true}, strings.Repeat("行", 1200)); err != nil {
		t.Fatalf("replyText: %v", err)
	}
	if text := sender.lastText(); len([]rune(text)) == 0 {
		t.Fatal("long text produced no reply")
	}
}

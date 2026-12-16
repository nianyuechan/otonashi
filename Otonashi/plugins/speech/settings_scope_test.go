package speech

// settings_scope_test.go pins the account-level wording and the no-op guards:
// the operator must never read "本群" for a switch that spans every group, and
// an unchanged value must not be reported as an update.

import (
	"context"
	"strings"
	"testing"
)

func TestSettingsTextStatesTheAccountScope(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	ctx := masterContext(sender, store, "#水群设置")
	if _, err := plugin.handleSettingsShow(context.Background(), ctx); err != nil {
		t.Fatalf("handleSettingsShow: %v", err)
	}
	text := sender.lastText()
	for _, needle := range []string{
		"当前账号水群统计设置",
		"生效于本账号全部群",
		"分群覆写",
		"作用域：本账号全部群",
	} {
		if !strings.Contains(text, needle) {
			t.Fatalf("settings text misses %q:\n%s", needle, text)
		}
	}
	if strings.Contains(text, "本群水群统计设置") {
		t.Fatalf("settings text still claims a single-group scope:\n%s", text)
	}
}

func TestSettingsSetAndResetSpeakAboutTheAccount(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	set := masterContext(sender, store, "#水群设置 显示人数 9")
	if _, err := plugin.handleSettingsSet(context.Background(), set); err != nil {
		t.Fatalf("handleSettingsSet: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已更新当前账号设置") || !strings.Contains(text, "作用于本账号全部群") {
		t.Fatalf("set reply = %q", text)
	}
	reset := masterContext(sender, store, "#水群设置重置")
	if _, err := plugin.handleSettingsReset(context.Background(), reset); err != nil {
		t.Fatalf("handleSettingsReset: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "已清除当前账号的运行时设置覆盖") {
		t.Fatalf("reset reply = %q", text)
	}
	if strings.Contains(sender.lastText(), "本群") {
		t.Fatalf("reset reply still claims a single-group scope: %q", sender.lastText())
	}
}

func TestSettingsResetWithoutOverrideWritesNothing(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	ctx := masterContext(sender, store, "#水群设置重置")
	if _, err := plugin.handleSettingsReset(context.Background(), ctx); err != nil {
		t.Fatalf("handleSettingsReset: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "没有运行时设置覆盖") {
		t.Fatalf("reply = %q", text)
	}
	if len(store.keys()) != 0 {
		t.Fatalf("a no-op reset wrote %v", store.keys())
	}
}

func TestSettingsSetReportsAnUnchangedValue(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	first := masterContext(sender, store, "#水群设置 字数 关")
	if _, err := plugin.handleSettingsSet(context.Background(), first); err != nil {
		t.Fatalf("first set: %v", err)
	}
	before := store.writes
	second := masterContext(sender, store, "#水群设置 字数 关")
	if _, err := plugin.handleSettingsSet(context.Background(), second); err != nil {
		t.Fatalf("second set: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "设置没有变化") {
		t.Fatalf("reply = %q", text)
	}
	if store.writes != before {
		t.Fatalf("an unchanged value performed %d writes", store.writes-before)
	}
	if strings.Contains(sender.lastText(), "已更新") {
		t.Fatalf("an unchanged value was announced as an update: %q", sender.lastText())
	}
}

func TestSettingsSetRejectsAnUnknownKey(t *testing.T) {
	plugin := pluginAt(t, testNow, Options{})
	sender := &fakeSender{}
	store := newMemStore()
	ctx := masterContext(sender, store, "#水群设置 不存在的项 1")
	if _, err := plugin.handleSettingsSet(context.Background(), ctx); err != nil {
		t.Fatalf("handleSettingsSet: %v", err)
	}
	if text := sender.lastText(); !strings.Contains(text, "用法：#水群设置") {
		t.Fatalf("reply = %q", text)
	}
	if len(store.keys()) != 0 {
		t.Fatalf("an unknown key wrote %v", store.keys())
	}
}

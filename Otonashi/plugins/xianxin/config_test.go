package xianxin

import (
	"encoding/json"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type fakeConfigView struct {
	values map[string]any
}

func (f fakeConfigView) Revision() uint64 { return 1 }

func (f fakeConfigView) Get(key string) (json.RawMessage, bool) {
	value, ok := f.values[key]
	if !ok {
		return nil, false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

func TestReadSettingsDefaults(t *testing.T) {
	config := readSettings(nil)
	if !config.Enabled || !config.UsePicture || config.CooldownSeconds != 5 || config.IsReplyMulti || !config.IsExactMatch ||
		config.CosRandomMax != 100 || config.CosDbyRandomMax != 40 {
		t.Fatalf("defaults = %+v", config)
	}
	if got := readSettings(fakeConfigView{}); got != config {
		t.Fatalf("empty view = %+v, want %+v", got, config)
	}
}

// TestRandomMaxPriorityBugFixed pins the upstream bug: the original template
// expression always produced 40 because the truthy default of 100 short-
// circuited the ternary. 原神 must default to 100, 大别野 to 40, and each can be
// overridden independently.
func TestRandomMaxPriorityBugFixed(t *testing.T) {
	defaults := readSettings(nil)
	if got := defaults.randomMax("ys"); got != 100 {
		t.Fatalf("ys default random max = %d, want 100", got)
	}
	if got := defaults.randomMax("dby"); got != 40 {
		t.Fatalf("dby default random max = %d, want 40", got)
	}
	if got := (settings{}).randomMax("ys"); got != 100 {
		t.Fatalf("zero settings ys random max = %d, want 100", got)
	}
	if got := (settings{}).randomMax("dby"); got != 40 {
		t.Fatalf("zero settings dby random max = %d, want 40", got)
	}

	ysOverride := readSettings(fakeConfigView{values: map[string]any{"cos_random_max": 60}})
	if got := ysOverride.randomMax("ys"); got != 60 {
		t.Fatalf("ys override = %d, want 60", got)
	}
	if got := ysOverride.randomMax("dby"); got != 40 {
		t.Fatalf("ys override leaked into dby: %d", got)
	}

	dbyOverride := readSettings(fakeConfigView{values: map[string]any{"cos_dby_random_max": 20}})
	if got := dbyOverride.randomMax("dby"); got != 20 {
		t.Fatalf("dby override = %d, want 20", got)
	}
	if got := dbyOverride.randomMax("ys"); got != 100 {
		t.Fatalf("dby override leaked into ys: %d", got)
	}
}

func TestReadSettingsValidationAndToggles(t *testing.T) {
	config := readSettings(fakeConfigView{values: map[string]any{
		"enabled":            false,
		"use_picture":        false,
		"cooldown_seconds":   0,
		"is_reply_multi":     true,
		"is_exact_match":     false,
		"cos_random_max":     0,
		"cos_dby_random_max": 5000,
	}})
	if config.Enabled || config.UsePicture || config.CooldownSeconds != 0 || !config.IsReplyMulti || config.IsExactMatch {
		t.Fatalf("toggles = %+v", config)
	}
	if config.CosRandomMax != 100 || config.CosDbyRandomMax != 40 {
		t.Fatalf("out-of-range random max not ignored: %+v", config)
	}
	tooBig := readSettings(fakeConfigView{values: map[string]any{"cooldown_seconds": 999}})
	if tooBig.CooldownSeconds != 5 {
		t.Fatalf("cooldown out of range = %d, want default 5", tooBig.CooldownSeconds)
	}
}

func TestConfigSchemaIsValid(t *testing.T) {
	instance, ok := New(Options{}).(*plugin)
	if !ok {
		t.Fatal("New did not return *plugin")
	}
	schema := instance.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("schema invalid: %v", err)
	}
	enabled := false
	for _, field := range schema.Fields {
		if field.Key == "enabled" {
			enabled = field.Kind == sdk.ConfigFieldBool && field.Default == true && field.Title != "" && field.Description != ""
		}
	}
	if !enabled {
		t.Fatal("schema lacks enabled bool default true")
	}
}

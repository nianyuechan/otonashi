package main

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestExtensionPluginsContract(t *testing.T) {
	want := map[string]bool{
		"gomoku": true, "texttools": true, "reminder": true, "idiom": true,
		"minigames": true, "rhythmsign": true, "anime": true, "notecard": true, "bakery": true, "party": true, "p520": true, "whoatme": true,
		"gachasim": true, "textplay": true, "daily": true, "musiccard": true, "gamecalendar": true, "wordcloud": true, "zzzpanel": true,
		"mcbridge": true, "pixiv": true, "phigros": true,
	}
	plugins := extensionPlugins()
	if len(plugins) != len(want) {
		t.Fatalf("extension plugins = %d, want %d", len(plugins), len(want))
	}
	seen := map[string]bool{}
	for _, plugin := range plugins {
		descriptor := plugin.Descriptor()
		if !want[descriptor.ID] {
			t.Fatalf("unexpected extension plugin %q", descriptor.ID)
		}
		if seen[descriptor.ID] {
			t.Fatalf("duplicate extension plugin %q", descriptor.ID)
		}
		seen[descriptor.ID] = true
		bandMax := 49
		if descriptor.ID == "gachasim" {
			// gachasim intentionally uses the post-extension slot 52; keep the
			// rest of the extension list in the 40–49 band apart from mcbridge 50.
			bandMax = 52
		}
		if descriptor.ID == "mcbridge" {
			bandMax = 50
		}
		if descriptor.ID == "pixiv" {
			// pixiv intentionally uses slot 51, between mcbridge (50) and the
			// post-extension gachasim slot (52).
			bandMax = 51
		}
		if descriptor.ID == "phigros" {
			// phigros intentionally uses slot 53, right after gachasim (52).
			bandMax = 53
		}
		if descriptor.Priority < 40 || descriptor.Priority > bandMax {
			t.Fatalf("%s priority = %d, want 40..%d", descriptor.ID, descriptor.Priority, bandMax)
		}
		if descriptor.ID == "mcbridge" && descriptor.Priority != 50 {
			t.Fatalf("mcbridge priority = %d, want 50", descriptor.Priority)
		}
		if descriptor.ID == "phigros" && descriptor.Priority != 53 {
			t.Fatalf("phigros priority = %d, want 53", descriptor.Priority)
		}
		if descriptor.ID == "pixiv" {
			if descriptor.Priority != 51 {
				t.Fatalf("pixiv priority = %d, want 51", descriptor.Priority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range descriptor.Capabilities {
				capabilities[capability] = true
			}
			if len(descriptor.Capabilities) != 2 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] {
				t.Fatalf("pixiv capabilities = %v, want messages/render", descriptor.Capabilities)
			}
		}
		if descriptor.ID == "zzzpanel" && descriptor.Priority != 49 {
			t.Fatalf("zzzpanel priority = %d, want 49", descriptor.Priority)
		}
		if descriptor.ID == "wordcloud" && descriptor.Priority != 48 {
			t.Fatalf("wordcloud priority = %d, want 48", descriptor.Priority)
		}
		if len(descriptor.Capabilities) == 0 {
			t.Fatalf("%s declares no capabilities", descriptor.ID)
		}
		provider, ok := plugin.(sdk.ConfigSchemaProvider)
		if !ok {
			t.Fatalf("%s does not implement ConfigSchemaProvider", descriptor.ID)
		}
		schema := provider.ConfigSchema()
		if err := schema.Validate(); err != nil {
			t.Fatalf("%s ConfigSchema is invalid: %v", descriptor.ID, err)
		}
		found := false
		for _, field := range schema.Fields {
			if field.Key != "enabled" {
				continue
			}
			found = true
			if field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title == "" || field.Description == "" {
				t.Fatalf("%s enabled field = %+v, want bool default true with title and description", descriptor.ID, field)
			}
		}
		if !found {
			t.Fatalf("%s ConfigSchema does not declare enabled", descriptor.ID)
		}
		if descriptor.ID == "party" {
			if descriptor.Priority != 49 {
				t.Fatalf("party priority = %d, want 49", descriptor.Priority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range descriptor.Capabilities {
				capabilities[capability] = true
			}
			if len(descriptor.Capabilities) != 3 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] || !capabilities[sdk.CapabilityStorage] {
				t.Fatalf("party capabilities = %v, want messages/render/storage", descriptor.Capabilities)
			}
			wantFields := map[string]string{
				"enabled": "启用", "use_picture": "图片卡片", "dice_enabled": "大话骰开关",
				"guess_enabled": "你说我猜开关", "trivia_enabled": "一站到底开关", "story_enabled": "故事接龙开关",
			}
			if len(schema.Fields) != len(wantFields) {
				t.Fatalf("party schema fields = %d, want %d", len(schema.Fields), len(wantFields))
			}
			for _, field := range schema.Fields {
				title, ok := wantFields[field.Key]
				if !ok || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title != title || field.Description == "" {
					t.Fatalf("party schema field = %+v, want bool default true title %q", field, title)
				}
				delete(wantFields, field.Key)
			}
			if len(wantFields) != 0 {
				t.Fatalf("party schema missing fields: %v", wantFields)
			}
		}
		if descriptor.ID == "minigames" {
			if descriptor.Priority != 44 {
				t.Fatalf("minigames priority = %d, want 44", descriptor.Priority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range descriptor.Capabilities {
				capabilities[capability] = true
			}
			if len(descriptor.Capabilities) != 3 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] || !capabilities[sdk.CapabilityStorage] {
				t.Fatalf("minigames capabilities = %v, want messages/render/storage", descriptor.Capabilities)
			}
			wantFields := map[string]string{
				"enabled": "启用", "use_picture": "图片卡片", "rps_enabled": "猜拳开关",
				"memory_enabled": "记忆练习开关", "blackjack_enabled": "21点开关", "seecolor_enabled": "找色差开关",
			}
			if len(schema.Fields) != len(wantFields) {
				t.Fatalf("minigames schema fields = %d, want %d", len(schema.Fields), len(wantFields))
			}
			for _, field := range schema.Fields {
				title, ok := wantFields[field.Key]
				if !ok || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title != title || field.Description == "" {
					t.Fatalf("minigames schema field = %+v, want bool default true title %q", field, title)
				}
				delete(wantFields, field.Key)
			}
			if len(wantFields) != 0 {
				t.Fatalf("minigames schema missing fields: %v", wantFields)
			}
		}
		if descriptor.ID == "rhythmsign" || descriptor.ID == "bakery" {
			wantPriority := 45
			if descriptor.ID == "bakery" {
				wantPriority = 48
			}
			if descriptor.Priority != wantPriority {
				t.Fatalf("%s priority = %d, want %d", descriptor.ID, descriptor.Priority, wantPriority)
			}
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range descriptor.Capabilities {
				capabilities[capability] = true
			}
			if len(descriptor.Capabilities) != 3 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityRender] || !capabilities[sdk.CapabilityStorage] {
				t.Fatalf("%s capabilities = %v, want messages/render/storage", descriptor.ID, descriptor.Capabilities)
			}
			wantFields := map[string]string{"enabled": "启用", "use_picture": "图片卡片"}
			if len(schema.Fields) != len(wantFields) {
				t.Fatalf("%s schema fields = %d, want %d", descriptor.ID, len(schema.Fields), len(wantFields))
			}
			for _, field := range schema.Fields {
				title, ok := wantFields[field.Key]
				if !ok || field.Kind != sdk.ConfigFieldBool || field.Default != true || field.Title != title || field.Description == "" {
					t.Fatalf("%s schema field = %+v, want bool default true title %q", descriptor.ID, field, title)
				}
				delete(wantFields, field.Key)
			}
			if len(wantFields) != 0 {
				t.Fatalf("%s schema missing fields: %v", descriptor.ID, wantFields)
			}
		}
		if descriptor.ID == "anime" {
			capabilities := map[sdk.Capability]bool{}
			for _, capability := range descriptor.Capabilities {
				capabilities[capability] = true
			}
			for _, want := range []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage} {
				if !capabilities[want] {
					t.Fatalf("anime capabilities = %v, missing %q", descriptor.Capabilities, want)
				}
			}
			usePicture := false
			for _, field := range schema.Fields {
				if field.Key == "use_picture" {
					usePicture = field.Kind == sdk.ConfigFieldBool && field.Default == true && field.Title == "图片卡片" && field.Description != ""
				}
			}
			if !usePicture {
				t.Fatalf("anime schema lacks use_picture: %+v", schema.Fields)
			}
		}
	}
}

func TestHighPriorityRulesDoNotShadowLowerPriorityCommands(t *testing.T) {
	m := newMatrix(t)
	arbiter := m.manager.CommandArbiterFor("rconsole")
	if arbiter == nil {
		t.Fatal("CommandArbiterFor(rconsole) returned nil")
	}
	for _, text := range []string{
		"https://www.bilibili.com/video/BV1xx411c7mD",
		"普通群聊消息",
	} {
		if arbiter.ClaimsHigherPriority(text) {
			t.Fatalf("rconsole ClaimsHigherPriority(%q) = true, want false", text)
		}
	}
}

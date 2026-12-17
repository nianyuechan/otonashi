package daily

import (
	"reflect"
	"testing"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg := loadConfig(nil)
	want := defaultConfig()
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("defaults = %+v, want %+v", cfg, want)
	}
	if cfg.PushTime != "09:00" || len(cfg.PushGroups) != 0 || cfg.CacheMinutes != 30 || cfg.MaxImageMB != 5 {
		t.Fatalf("default fields = %+v", cfg)
	}
	if !cfg.Enabled || !cfg.MoyuEnabled || !cfg.NewsEnabled || !cfg.BangumiPushEnabled {
		t.Fatalf("default switches = %+v", cfg)
	}
	empty := loadConfig(testConfigView{values: map[string]any{}})
	if !reflect.DeepEqual(empty, want) {
		t.Fatalf("empty view = %+v, want %+v", empty, want)
	}
}

func TestLoadConfigOverridesAndValidation(t *testing.T) {
	cfg := loadConfig(testConfigView{values: map[string]any{
		"enabled":              false,
		"moyu_enabled":         false,
		"news_enabled":         false,
		"bangumi_push_enabled": false,
		"push_time":            "9:05",
		"push_groups":          []string{"1001", "1002", "1001", "bad", "-5", "0", " 1003 "},
		"cache_minutes":        99,
		"max_image_mb":         8,
	}})
	if cfg.Enabled || cfg.MoyuEnabled || cfg.NewsEnabled || cfg.BangumiPushEnabled {
		t.Fatalf("switches = %+v", cfg)
	}
	if cfg.PushTime != "09:05" {
		t.Fatalf("push_time = %q, want 09:05", cfg.PushTime)
	}
	if want := []int64{1001, 1002, 1003}; !reflect.DeepEqual(cfg.PushGroups, want) {
		t.Fatalf("push_groups = %v, want %v", cfg.PushGroups, want)
	}
	if cfg.CacheMinutes != 99 || cfg.MaxImageMB != 8 {
		t.Fatalf("numbers = %+v", cfg)
	}

	numeric := loadConfig(testConfigView{values: map[string]any{
		"push_groups": []any{float64(2001), "2002"},
	}})
	if want := []int64{2001, 2002}; !reflect.DeepEqual(numeric.PushGroups, want) {
		t.Fatalf("numeric push_groups = %v, want %v", numeric.PushGroups, want)
	}

	invalidTime := loadConfig(testConfigView{values: map[string]any{
		"push_time": "25:99", "cache_minutes": -4, "max_image_mb": 0,
	}})
	if invalidTime.PushTime != "09:00" || invalidTime.CacheMinutes != 0 || invalidTime.MaxImageMB != 1 {
		t.Fatalf("clamping/fallback = %+v", invalidTime)
	}
	high := loadConfig(testConfigView{values: map[string]any{
		"push_time": "12:60", "cache_minutes": 99999, "max_image_mb": 999,
	}})
	if high.PushTime != "09:00" || high.CacheMinutes != maxCacheMinutes || high.MaxImageMB != maxImageMBLimit {
		t.Fatalf("clamping high = %+v", high)
	}
	if got := parsePushMinutes("09:30"); got != 9*60+30 {
		t.Fatalf("parsePushMinutes = %d", got)
	}
	if got := parsePushMinutes("bad"); got != 9*60 {
		t.Fatalf("parsePushMinutes bad = %d", got)
	}
}

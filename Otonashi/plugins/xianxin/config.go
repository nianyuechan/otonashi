package xianxin

import (
	"encoding/json"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	defaultCooldownSeconds = 5
	maxCooldownSeconds     = 300
	defaultCosRandomMax    = 100
	defaultDbyRandomMax    = 40
	maxRandomMax           = 1000
)

// settings is the decoded plugins.settings["xianxin"] view. The ConfigView is
// already layered per account/group by the host, so a group override such as
// groups.<id>.enabled=false disables the plugin for that group only.
type settings struct {
	Enabled         bool
	UsePicture      bool
	CooldownSeconds int
	IsReplyMulti    bool
	IsExactMatch    bool
	CosRandomMax    int
	CosDbyRandomMax int
}

func defaultSettings() settings {
	return settings{
		Enabled:         true,
		UsePicture:      true,
		CooldownSeconds: defaultCooldownSeconds,
		IsReplyMulti:    false,
		IsExactMatch:    true,
		CosRandomMax:    defaultCosRandomMax,
		CosDbyRandomMax: defaultDbyRandomMax,
	}
}

func readSettings(view sdk.ConfigView) settings {
	config := defaultSettings()
	if view == nil {
		return config
	}
	if raw, ok := view.Get("enabled"); ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err == nil {
			config.Enabled = enabled
		}
	}
	if raw, ok := view.Get("use_picture"); ok {
		var usePicture bool
		if err := json.Unmarshal(raw, &usePicture); err == nil {
			config.UsePicture = usePicture
		}
	}
	if raw, ok := view.Get("is_reply_multi"); ok {
		var multi bool
		if err := json.Unmarshal(raw, &multi); err == nil {
			config.IsReplyMulti = multi
		}
	}
	if raw, ok := view.Get("is_exact_match"); ok {
		var exact bool
		if err := json.Unmarshal(raw, &exact); err == nil {
			config.IsExactMatch = exact
		}
	}
	if raw, ok := view.Get("cooldown_seconds"); ok {
		var seconds int
		if err := json.Unmarshal(raw, &seconds); err == nil && seconds >= 0 && seconds <= maxCooldownSeconds {
			config.CooldownSeconds = seconds
		}
	}
	if raw, ok := view.Get("cos_random_max"); ok {
		var limit int
		if err := json.Unmarshal(raw, &limit); err == nil && limit >= 1 && limit <= maxRandomMax {
			config.CosRandomMax = limit
		}
	}
	if raw, ok := view.Get("cos_dby_random_max"); ok {
		var limit int
		if err := json.Unmarshal(raw, &limit); err == nil && limit >= 1 && limit <= maxRandomMax {
			config.CosDbyRandomMax = limit
		}
	}
	return config
}

// randomMax resolves the per-category search pool size. The upstream template
// evaluated `cosRandomMax || key === "dby" ? 40 : 100` as
// `(cosRandomMax || key === "dby") ? 40 : 100`, so a truthy default of 100
// always produced 40. Here 原神 uses cos_random_max (default 100) and 大别野 uses
// cos_dby_random_max (default 40), each overridable independently.
func (s settings) randomMax(category string) int {
	if category == "dby" {
		if s.CosDbyRandomMax > 0 {
			return s.CosDbyRandomMax
		}
		return defaultDbyRandomMax
	}
	if s.CosRandomMax > 0 {
		return s.CosRandomMax
	}
	return defaultCosRandomMax
}

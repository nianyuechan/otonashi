package memes

// config.go parses the operator-facing settings block (memes.core). Only the
// generator base URL is read at assembly time; the enabled flag is evaluated
// per event by memeConfigEnabled so a settings reload takes effect immediately.

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// BaseURLFromConfig returns the trimmed base_url override, or "" when the
// setting is absent or not a string. The OTONASHI_MEMES_BASE_URL environment
// variable wins over the YAML value so an operator can point the plugin at a
// local meme-generator without editing config.local.yaml.
func BaseURLFromConfig(view sdk.ConfigView) string {
	if override := strings.TrimSpace(os.Getenv("OTONASHI_MEMES_BASE_URL")); override != "" {
		return override
	}
	if view == nil {
		return ""
	}
	raw, ok := view.Get("base_url")
	if !ok {
		return ""
	}
	var base string
	if err := json.Unmarshal(raw, &base); err != nil {
		return ""
	}
	return strings.TrimSpace(base)
}

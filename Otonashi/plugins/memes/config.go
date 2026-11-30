package memes

// config.go parses the operator-facing settings block (memes.core). Only the
// generator base URL is read at assembly time; the enabled flag is evaluated
// per event by memeConfigEnabled so a settings reload takes effect immediately.

import (
	"encoding/json"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// BaseURLFromConfig returns the trimmed base_url override, or "" when the
// setting is absent or not a string. An empty result keeps the default
// generator; an invalid URL is rejected later by the client constructor.
func BaseURLFromConfig(view sdk.ConfigView) string {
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

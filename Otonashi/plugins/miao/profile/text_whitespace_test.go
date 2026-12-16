package profile

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestProfileEventTextTrimsMentionSpace keeps a leading @mention space out of
// the character lookup.
func TestProfileEventTextTrimsMentionSpace(t *testing.T) {
	event := &sdk.Event{Message: []sdk.Segment{
		{Type: "at", Data: map[string]any{"qq": "30"}},
		sdk.Text(" #胡桃面板 "),
	}}
	if got := profileEventText(event); got != "#胡桃面板" {
		t.Fatalf("profileEventText = %q", got)
	}
}

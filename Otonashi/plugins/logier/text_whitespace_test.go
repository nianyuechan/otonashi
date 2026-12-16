package logier

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestMessageTextTrimsMentionSpace pins the dispatcher-aligned view: a tapped
// mention leaves a leading space in the first text segment.
func TestMessageTextTrimsMentionSpace(t *testing.T) {
	event := &sdk.Event{Message: []sdk.Segment{
		{Type: "at", Data: map[string]any{"qq": "30"}},
		sdk.Text(" #签到 "),
	}}
	if got := messageText(event); got != "#签到" {
		t.Fatalf("messageText = %q, want #签到", got)
	}
	if got := messageText(nil); got != "" {
		t.Fatalf("messageText(nil) = %q", got)
	}
}

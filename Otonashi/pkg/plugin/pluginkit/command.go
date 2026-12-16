package pluginkit

import (
	"context"
	"errors"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// CommandText mirrors the dispatcher's matching view. A mention or other
// non-text segment splits the text into several segments. Never re-interpret
// segment data as CQ markup. A nil event yields an empty string.
func CommandText(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range event.Message {
		if part.Type == "text" {
			text, _ := part.Data["text"].(string)
			b.WriteString(text)
		}
	}
	return strings.TrimSpace(b.String())
}

// ReplyText completes the current plugin's rule with a single text segment.
// A nil context returns an error instead of panicking.
func ReplyText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	if c == nil {
		return sdk.Stop, errors.New("pluginkit: nil context")
	}
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

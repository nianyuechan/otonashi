package logier

import (
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// messageText concatenates the text segments of one message event. Non-text
// segments contribute nothing, so an image or face cannot change the literal
// a plugin compares. The helper is shared by every slice that matches message
// text, which keeps one definition of "the message text".
func messageText(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	var builder strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			continue
		}
		if value, ok := segment.Data["text"].(string); ok {
			builder.WriteString(value)
		}
	}
	// Same view as the dispatcher's pattern match: a tapped mention adds a
	// leading space, which no ^# command should have to know about.
	return strings.TrimSpace(builder.String())
}

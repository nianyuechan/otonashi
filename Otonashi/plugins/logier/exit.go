// The exit plugin migrates the original group-decrease notice into an offline
// plain-text message. It never queries a departed member and never fetches a
// QQ avatar.
package logier

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// ExitPluginID is the stable identifier of the group-decrease notice.
	ExitPluginID = "logier.exit"
	// ExitVersion is the plugin version reported by Descriptor.
	ExitVersion = "0.1.0"
	// ExitPriority is explicit in Go; the original constructor omitted it.
	ExitPriority = 4999

	exitTips = "永久的离开了我们"
)

// ExitOptions is a placeholder for future injection points.
type ExitOptions struct{}

type exitPlugin struct{}

// NewExit constructs the group-decrease notice plugin.
func NewExit(ExitOptions) sdk.Plugin {
	return &exitPlugin{}
}

func (p *exitPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           ExitPluginID,
		Version:      ExitVersion,
		Priority:     ExitPriority,
		Description:  "退群通知",
		Events:       []string{"notice.group_decrease"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *exitPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "logier.exit.decrease", Event: "notice.group_decrease", Description: "成员退群时发送通知"}, p.handle)
}

func (p *exitPlugin) Start(context.Context) error { return nil }

func (p *exitPlugin) Stop(context.Context) error { return nil }

func (p *exitPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !exitEnabled(c.Config) {
		return sdk.Next, nil
	}
	evt := c.Event
	if evt.PostType != "notice" || evt.NoticeType != "group_decrease" ||
		evt.GroupID <= 0 || evt.UserID <= 0 || evt.SelfID <= 0 {
		return sdk.Next, nil
	}
	accountID := c.Runtime.AccountID
	if accountID <= 0 {
		accountID = evt.SelfID
	}
	if accountID <= 0 || evt.UserID == evt.SelfID || evt.UserID == accountID {
		return sdk.Next, nil
	}

	text := exitMessage(evt)
	if _, err := c.Reply(ctx, sdk.Text(text)); err != nil {
		return sdk.Next, fmt.Errorf("logier.exit: send notice: %w", err)
	}
	return sdk.Stop, nil
}

// exitMessage preserves the original text semantics:
//
//	<name>(<id>) 永久的离开了我们
//	<id> 永久的离开了我们
//
// The name comes only from identity-consistent event data (card_old, nickname,
// card). A departed member is never queried and an unknown subtype never invents
// a leave/kick reason.
func exitMessage(evt *sdk.Event) string {
	if evt == nil {
		return ""
	}
	name := ""
	if evt.Sender.UserID == evt.UserID {
		name = firstNonEmptyTrimmed(evt.Sender.CardOld, evt.Sender.Nickname, evt.Sender.Card)
	}
	if name != "" {
		return fmt.Sprintf("%s(%d) %s", name, evt.UserID, exitTips)
	}
	return fmt.Sprintf("%d %s", evt.UserID, exitTips)
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func exitEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}

package app

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

// LiveScope is the admission scope of the explicitly enabled live-integration
// instance. It is deliberately separate from sdk.Policy: it does not change the
// default product entry or the global user/group allow lists. Only an
// application constructed with Options.LiveScope evaluates it.
//
// The scope admits exactly two kinds of message events for one bot account and
// one user: that user's private messages, and that user's messages in one
// group. Every other user, group, account, and every non-message event is
// rejected before the plugin manager sees it, so no provider, plugin state
// write, render request or reply can be triggered by an out-of-scope event.
type LiveScope struct {
	AccountID int64
	UserID    int64
	GroupID   int64
}

// Allows reports whether evt is inside the scope. Only message events are
// admitted: notice, request and meta-event handling is outside the command
// integration this scope exists for, so those are rejected even when they
// carry an authorised group id.
func (s LiveScope) Allows(evt *event.Event) bool {
	if evt == nil || evt.PostType != "message" {
		return false
	}
	if evt.SelfID != s.AccountID || evt.UserID != s.UserID {
		return false
	}
	switch evt.MessageType {
	case "private":
		return evt.GroupID == 0
	case "group":
		return evt.GroupID == s.GroupID
	default:
		return false
	}
}

// liveScopeGate is the dispatcher handler used by a live-scope application. A
// rejected event returns without calling the next handler, which is the
// plugin manager; nothing below the gate observes it.
type liveScopeGate struct {
	scope LiveScope
	next  event.Handler
}

func (g liveScopeGate) HandleEvent(ctx context.Context, evt *event.Event) error {
	if !g.scope.Allows(evt) {
		return nil
	}
	return g.next.HandleEvent(ctx, evt)
}

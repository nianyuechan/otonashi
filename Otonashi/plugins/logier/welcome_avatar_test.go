package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// TestWelcomeIncludesNewcomerAvatar pins the original logier welcome shape:
// At the newcomer, then their QQ avatar image, then the random welcome line.
func TestWelcomeIncludesNewcomerAvatar(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	avatar := []byte{0xff, 0xd8, 0xff, 0xdb, 1, 2, 3}
	var requested int64
	manager, _ := newWelcomeManager(t, sender, store, nil, nil, logier.WelcomeOptions{
		Random: func(int) int { return 0 },
		Avatar: func(_ context.Context, userID int64) ([]byte, error) {
			requested = userID
			return avatar, nil
		},
	})

	evt := noticeEvent(10, 100, 20, "group_increase", "approve")
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	if requested != 20 {
		t.Fatalf("avatar user = %d, want the newcomer 20", requested)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("welcome sends = %d", len(outgoing))
	}
	segments := outgoing[0].Message
	if len(segments) != 3 || segments[0].Type != "at" || segments[1].Type != "image" || segments[2].Type != "text" {
		t.Fatalf("welcome segments = %+v, want at+image+text", segments)
	}
	file, _ := segments[1].Data["file"].(string)
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
	if err != nil || !bytes.Equal(payload, avatar) {
		t.Fatalf("welcome avatar payload = %q, err=%v", file, err)
	}
	if outgoingAt(outgoing[0]) != "20" {
		t.Fatalf("welcome at = %q", outgoingAt(outgoing[0]))
	}
}

// TestWelcomeAvatarSwitchDisablesImage gives operators an explicit off switch:
// avatar_enabled=false must skip the download entirely, not just hide the image.
func TestWelcomeAvatarSwitchDisablesImage(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	calls := 0
	manager, _ := newWelcomeManager(t, sender, store, nil, map[string]pluginconfig.Layers{
		logier.WelcomePluginID: {Defaults: map[string]any{"avatar_enabled": false}},
	}, logier.WelcomeOptions{
		Random: func(int) int { return 0 },
		Avatar: func(context.Context, int64) ([]byte, error) {
			calls++
			return []byte{1, 2, 3}, nil
		},
	})

	evt := noticeEvent(10, 100, 20, "group_increase", "approve")
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("avatar fetched %d times with avatar_enabled=false", calls)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("welcome sends = %d", len(outgoing))
	}
	segments := outgoing[0].Message
	if len(segments) != 2 || segments[0].Type != "at" || segments[1].Type != "text" {
		t.Fatalf("welcome segments = %+v, want at+text with the switch off", segments)
	}
}

// TestWelcomeAvatarFailureFallsBackToText keeps the previous offline behaviour
// as the degradation path: no avatar must never block the welcome itself.
func TestWelcomeAvatarFailureFallsBackToText(t *testing.T) {
	sender := &captureSender{}
	store := newNoticeStore()
	manager, _ := newWelcomeManager(t, sender, store, nil, nil, logier.WelcomeOptions{
		Random: func(int) int { return 0 },
		Avatar: func(context.Context, int64) ([]byte, error) {
			return nil, errors.New("qlogo unreachable")
		},
	})

	evt := noticeEvent(10, 100, 20, "group_increase", "approve")
	if err := manager.HandleEvent(context.Background(), evt); err != nil {
		t.Fatal(err)
	}
	outgoing := sender.snapshot()
	if len(outgoing) != 1 {
		t.Fatalf("welcome sends = %d", len(outgoing))
	}
	segments := outgoing[0].Message
	if len(segments) != 2 || segments[0].Type != "at" || segments[1].Type != "text" {
		t.Fatalf("welcome segments = %+v, want at+text fallback", segments)
	}
}

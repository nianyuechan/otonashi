package logier

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestWelcomeDataIsVerbatim(t *testing.T) {
	if len(welcomeMessages) != 126 {
		t.Fatalf("welcome messages = %d, want 126", len(welcomeMessages))
	}
	sum := sha256.Sum256(welcomeData)
	if got := fmt.Sprintf("%X", sum); got != "C3A6731CBB7EF55028236705DB1A1878DEDA8F742CBD967843AD034860DFD59F" {
		t.Fatalf("welcome data sha256 = %s", got)
	}
	for index, message := range welcomeMessages {
		if strings.TrimSpace(message) == "" {
			t.Fatalf("welcome message %d is empty", index)
		}
		if !strings.Contains(message, "{0}") {
			t.Fatalf("welcome message %d has no {0}: %q", index, message)
		}
	}
	if !strings.HasPrefix(welcomeMessages[0], "  ") || !strings.HasPrefix(welcomeMessages[len(welcomeMessages)-1], "  ") {
		t.Fatalf("leading spaces were not preserved")
	}
}

func TestWelcomeRandomAndReplacementBoundaries(t *testing.T) {
	p := &welcomePlugin{random: func(int) int { return 0 }}
	if got, want := p.message("昵称"), strings.Replace(welcomeMessages[0], "{0}", "昵称", 1); got != want {
		t.Fatalf("random 0 message = %q, want %q", got, want)
	}

	p.random = func(int) int { return len(welcomeMessages) - 1 }
	if got, want := p.message("末位"), strings.Replace(welcomeMessages[len(welcomeMessages)-1], "{0}", "末位", 1); got != want {
		t.Fatalf("last message = %q, want %q", got, want)
	}

	for _, index := range []int{len(welcomeMessages), -1, -100} {
		p.random = func(int) int { return index }
		if got, want := p.message("越界"), strings.Replace(welcomeMessages[0], "{0}", "越界", 1); got != want {
			t.Fatalf("out-of-range index %d = %q", index, got)
		}
	}
}

func TestWelcomeLockSetReclaimsEntries(t *testing.T) {
	var locks welcomeLockSet
	unlock := locks.lock("welcome:10:100")
	unlock()
	if len(locks.entries) != 0 {
		t.Fatalf("lock entries after release = %d", len(locks.entries))
	}
}

func TestExitMessageNamePriority(t *testing.T) {
	cases := []struct {
		name   string
		sender sdk.SenderInfo
		want   string
	}{
		{"card_old", sdk.SenderInfo{UserID: 20, CardOld: "旧名片", Nickname: "昵称", Card: "名片"}, "旧名片(20) 永久的离开了我们"},
		{"nickname", sdk.SenderInfo{UserID: 20, Nickname: "昵称", Card: "名片"}, "昵称(20) 永久的离开了我们"},
		{"card", sdk.SenderInfo{UserID: 20, Card: "名片"}, "名片(20) 永久的离开了我们"},
		{"id_only", sdk.SenderInfo{UserID: 20}, "20 永久的离开了我们"},
		{"mismatch", sdk.SenderInfo{UserID: 21, Nickname: "别人"}, "20 永久的离开了我们"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			evt := &sdk.Event{UserID: 20, Sender: test.sender}
			if got := exitMessage(evt); got != test.want {
				t.Fatalf("exit message = %q, want %q", got, test.want)
			}
		})
	}
}

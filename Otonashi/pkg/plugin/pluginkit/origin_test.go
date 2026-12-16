package pluginkit

// origin_test.go pins the shared origin command contract: the canonical
// "#查看原图" always behaves as before, and the bare "查看原图" may only answer
// when the user quoted a card whose receipt this plugin owns.

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type originTestStore struct {
	mu     sync.Mutex
	values map[string][]byte
}

func newOriginTestStore() *originTestStore {
	return &originTestStore{values: map[string][]byte{}}
}

func (s *originTestStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *originTestStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	return nil
}

func (s *originTestStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *originTestStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, nil
}

func (s *originTestStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

type originTestSender struct {
	mu       sync.Mutex
	segments [][]sdk.Segment
}

func (s *originTestSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.segments = append(s.segments, append([]sdk.Segment(nil), outgoing.Message...))
	return sdk.SendResult{MessageID: int64(len(s.segments))}, nil
}

func (s *originTestSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *originTestSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.segments)
}

func (s *originTestSender) text(index int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 || index >= len(s.segments) {
		return ""
	}
	var builder strings.Builder
	for _, segment := range s.segments[index] {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				builder.WriteString(value)
			}
		}
	}
	return builder.String()
}

// originTestArbiter lets a test declare whether a later plugin also claims the
// command, which is exactly what canYieldOrigin asks.
type originTestArbiter struct{ later bool }

func (a originTestArbiter) ClaimsText(string) bool           { return a.later }
func (a originTestArbiter) ClaimsLiteral(string) bool        { return a.later }
func (a originTestArbiter) ClaimsHigherPriority(string) bool { return false }
func (a originTestArbiter) ClaimsLater(string) bool          { return a.later }

func originContext(t *testing.T, store sdk.KVStore, sender sdk.Sender, messageID int64, segments ...sdk.Segment) *sdk.Context {
	t.Helper()
	event := &sdk.Event{
		PostType:    "message",
		MessageType: "group",
		SelfID:      10001,
		GroupID:     20002,
		UserID:      30003,
		MessageID:   messageID,
		Message:     segments,
	}
	return &sdk.Context{
		Event:    event,
		Sender:   sender,
		Runtime:  sdk.RuntimeContext{AccountID: 10001, GroupID: 20002, UserID: 30003, MessageID: messageID, DispatchID: uint64(messageID)},
		Store:    store,
		Commands: originTestArbiter{},
	}
}

func TestOriginPatternAcceptsBothForms(t *testing.T) {
	pattern := regexp.MustCompile(OriginPattern)
	matched := []string{"#查看原图", "查看原图", " #查看原图 ", " 查看原图 ", "\t查看原图"}
	for _, text := range matched {
		if !pattern.MatchString(text) {
			t.Fatalf("%q should match the origin command", text)
		}
	}
	rejected := []string{" 查看原图吧", "#查看原图1", "", "   ", "我想查看原图", "#查看原图 谢谢"}
	for _, text := range rejected {
		if pattern.MatchString(text) {
			t.Fatalf("%q must not match the origin command", text)
		}
	}
}

func TestOriginCommandTextStaysCanonical(t *testing.T) {
	if OriginCommandText != "#查看原图" {
		t.Fatalf("display form changed to %q", OriginCommandText)
	}
	if !regexp.MustCompile(OriginPattern).MatchString(OriginCommandText) {
		t.Fatal("the canonical form no longer matches the pattern")
	}
}

func TestOriginWithoutQuotedMessage(t *testing.T) {
	t.Run("hash replies with the hint", func(t *testing.T) {
		sender := &originTestSender{}
		ctx := originContext(t, newOriginTestStore(), sender, 5001, sdk.Text("#查看原图"))
		result, err := HandleCardOriginCommand(context.Background(), ctx, true)
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v,%v want Stop", result, err)
		}
		if got := sender.text(0); got != OriginNoReplyText {
			t.Fatalf("reply = %q", got)
		}
	})

	t.Run("bare form stays silent", func(t *testing.T) {
		for _, segments := range [][]sdk.Segment{
			{sdk.Text("查看原图")},
			{sdk.At(10001), sdk.Text(" 查看原图")},
			{sdk.At(10001), sdk.Text(" 查看原图 ")},
		} {
			sender := &originTestSender{}
			ctx := originContext(t, newOriginTestStore(), sender, 5002, segments...)
			result, err := HandleCardOriginCommand(context.Background(), ctx, true)
			if err != nil || result != sdk.Next {
				t.Fatalf("%v: result = %v,%v want Next", segments, result, err)
			}
			if sender.count() != 0 {
				t.Fatalf("%v: the bot answered %d time(s)", segments, sender.count())
			}
		}
	})
}

// seedOrigin stores one receipt the way a card plugin does after sending.
func seedOrigin(t *testing.T, store *originTestStore, cardMessageID int64) {
	t.Helper()
	cardCtx := originContext(t, store, &originTestSender{}, 9001, sdk.Text("卡片"))
	StoreCardOrigin(context.Background(), cardCtx, "test.card", cardMessageID, []byte("original-bytes"), "image/png", true)
}

func TestOriginQuotedHitAnswersBothForms(t *testing.T) {
	for index, command := range []string{"#查看原图", "查看原图"} {
		store := newOriginTestStore()
		seedOrigin(t, store, 4242)
		sender := &originTestSender{}
		ctx := originContext(t, store, sender, int64(6101+index),
			sdk.Reply(4242), sdk.At(10001), sdk.Text(" "+command))
		result, err := HandleCardOriginCommand(context.Background(), ctx, true)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q: result = %v,%v want Stop", command, result, err)
		}
		if sender.count() != 1 {
			t.Fatalf("%q: answered %d times", command, sender.count())
		}
		var hasImage bool
		for _, segment := range sender.segments[0] {
			if segment.Type == "image" {
				hasImage = true
			}
		}
		if !hasImage {
			t.Fatalf("%q: reply carries no image", command)
		}
	}
}

func TestOriginQuotedHitAcceptsNegativeMessageID(t *testing.T) {
	store := newOriginTestStore()
	seedOrigin(t, store, -1086832118)
	sender := &originTestSender{}
	ctx := originContext(t, store, sender, 6103,
		sdk.Reply(-1086832118), sdk.Text(" 查看原图"))
	result, err := HandleCardOriginCommand(context.Background(), ctx, true)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("result = %v,%v sends=%d", result, err, sender.count())
	}
}

func TestOriginEmptyReceiptAnswersBothForms(t *testing.T) {
	for index, command := range []string{"#查看原图", "查看原图"} {
		store := newOriginTestStore()
		cardCtx := originContext(t, store, &originTestSender{}, 9002, sdk.Text("卡片"))
		StoreCardOrigin(context.Background(), cardCtx, "test.card", 4343, nil, "", false)
		sender := &originTestSender{}
		ctx := originContext(t, store, sender, int64(6104+index), sdk.Reply(4343), sdk.Text(" "+command))
		result, err := HandleCardOriginCommand(context.Background(), ctx, true)
		if err != nil || result != sdk.Stop {
			t.Fatalf("%q: result = %v,%v", command, result, err)
		}
		if got := sender.text(0); got != OriginEmptyText {
			t.Fatalf("%q: reply = %q", command, got)
		}
	}
}

func TestOriginChainTailMissing(t *testing.T) {
	t.Run("hash explains the miss", func(t *testing.T) {
		sender := &originTestSender{}
		ctx := originContext(t, newOriginTestStore(), sender, 6106,
			sdk.Reply(7777), sdk.Text(" #查看原图"))
		result, err := HandleCardOriginCommand(context.Background(), ctx, true)
		if err != nil || result != sdk.Stop {
			t.Fatalf("result = %v,%v", result, err)
		}
		if got := sender.text(0); got != OriginMissingText {
			t.Fatalf("reply = %q", got)
		}
	})

	t.Run("bare form stays silent", func(t *testing.T) {
		sender := &originTestSender{}
		ctx := originContext(t, newOriginTestStore(), sender, 6107,
			sdk.Reply(7777), sdk.Text(" 查看原图"))
		result, err := HandleCardOriginCommand(context.Background(), ctx, true)
		if err != nil || result != sdk.Next {
			t.Fatalf("result = %v,%v want Next", result, err)
		}
		if sender.count() != 0 {
			t.Fatalf("the bot answered %d time(s)", sender.count())
		}
	})

	t.Run("bare form stays silent on a disabled tail", func(t *testing.T) {
		sender := &originTestSender{}
		ctx := originContext(t, newOriginTestStore(), sender, 6108,
			sdk.Reply(7777), sdk.Text(" 查看原图"))
		// An earlier enabled plugin staged a miss, then every later plugin is off.
		stageOriginMissing(originContext(t, newOriginTestStore(), &originTestSender{}, 6108, sdk.Reply(7777), sdk.Text(" 查看原图")))
		if result, err := HandleCardOriginCommand(context.Background(), ctx, false); err != nil || result != sdk.Next {
			t.Fatalf("result = %v,%v want Next", result, err)
		}
		if sender.count() != 0 {
			t.Fatalf("the disabled tail answered %d time(s)", sender.count())
		}
	})
}

func TestOriginChainHandsOffToTheNextPlugin(t *testing.T) {
	store := newOriginTestStore()
	seedOrigin(t, store, 8888)
	sender := &originTestSender{}
	// First plugin: same store, no receipt for this card, and a later plugin
	// claims the command, so it yields.
	first := originContext(t, newOriginTestStore(), sender, 6109,
		sdk.Reply(8888), sdk.Text(" 查看原图"), sdk.At(10001))
	first.Commands = originTestArbiter{later: true}
	result, err := HandleCardOriginCommand(context.Background(), first, true)
	if err != nil || result != sdk.Next {
		t.Fatalf("first plugin = %v,%v want Next", result, err)
	}
	if sender.count() != 0 {
		t.Fatal("the first plugin answered instead of yielding")
	}
	// Second plugin owns the receipt and answers once.
	second := originContext(t, store, sender, 6109,
		sdk.Reply(8888), sdk.Text(" 查看原图"))
	result, err = HandleCardOriginCommand(context.Background(), second, true)
	if err != nil || result != sdk.Stop || sender.count() != 1 {
		t.Fatalf("second plugin = %v,%v sends=%d", result, err, sender.count())
	}
	// A third invocation for the same dispatch is deduplicated.
	third := originContext(t, store, sender, 6109, sdk.Reply(8888), sdk.Text(" 查看原图"))
	if result, err := HandleCardOriginCommand(context.Background(), third, true); err != nil || result != sdk.Next {
		t.Fatalf("third plugin = %v,%v want Next", result, err)
	}
	if sender.count() != 1 {
		t.Fatalf("the command answered %d times", sender.count())
	}
}

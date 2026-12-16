package bakery

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type sink struct {
	sdk.Sender
	mu    sync.Mutex
	texts []string
}

func (s *sink) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(m.Message) > 0 {
		if t, ok := m.Message[0].Data["text"].(string); ok {
			s.texts = append(s.texts, t)
		}
	}
	return sdk.SendResult{}, nil
}

type testView struct{ raw json.RawMessage }

func (testView) Revision() uint64 { return 1 }
func (v testView) Get(key string) (json.RawMessage, bool) {
	if key == "enabled" {
		return v.raw, true
	}
	return nil, false
}

func TestShop(t *testing.T) {
	s := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(200, 0) }}
	run := func(cmd string) {
		_, err := p.shop(t.Context(), &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: s, Event: &sdk.Event{GroupID: 3, UserID: 2, Message: []sdk.Segment{sdk.Text(cmd)}}})
		if err != nil {
			t.Error(err)
		}
	}
	read := func() inventory {
		var x inventory
		raw, err := s.Get(t.Context(), "bag:1:3:2")
		if err != nil || json.Unmarshal(raw, &x) != nil {
			t.Fatal("missing state")
		}
		return x
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { run("#买面包") })
	}
	wg.Wait()
	v := read()
	if v.Next != 230 || v.Owned < 1 || v.Owned > 10 {
		t.Fatal(v)
	}
	rawBoard, err := s.Get(t.Context(), "board:1:3")
	var b board
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || b[2] != v.Owned {
		t.Fatalf("board = %v err = %v", b, err)
	}
	run("#买面包")
	run("#吃面包")
	next := read()
	if next.Owned < 0 || next.Eaten < 1 || next.Owned+next.Eaten != v.Owned {
		t.Fatal(next)
	}
	rawBoard, err = s.Get(t.Context(), "board:1:3")
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || b[2] != next.Owned {
		t.Fatalf("board after eat = %v err = %v", b, err)
	}
}
func TestRanking(t *testing.T) {
	s := board{1: 3, 2: 8, 3: 8}
	if !strings.Contains(s.ranking(3), "第 2 名 · 8 个（你）") {
		t.Fatal("tie order")
	}
}
func TestConcurrentUsersIsolatedBags(t *testing.T) {
	store := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(300, 0) }}
	var wg sync.WaitGroup
	for i := 1; i <= 12; i++ {
		wg.Go(func() {
			_, err := p.shop(t.Context(), &sdk.Context{Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store, Event: &sdk.Event{GroupID: 5, UserID: int64(100 + i), Message: []sdk.Segment{sdk.Text("#买面包")}}})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rawBoard, err := store.Get(t.Context(), "board:1:5")
	var b board
	if err != nil || json.Unmarshal(rawBoard, &b) != nil || len(b) != 12 {
		t.Fatalf("board members = %d err = %v", len(b), err)
	}
	for i := 1; i <= 12; i++ {
		raw, err := store.Get(t.Context(), bagKey(1, 5, int64(100+i)))
		var x inventory
		if err != nil || json.Unmarshal(raw, &x) != nil || x.Owned < 1 || x.Owned > 10 {
			t.Fatalf("bag %d = %+v err = %v", i, x, err)
		}
	}
}
func TestDisabledSwitch(t *testing.T) {
	store := storage.NewMemory().Scope(PluginID)
	p := plugin{now: func() time.Time { return time.Unix(400, 0) }}
	disabled := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store,
		Config: testView{raw: json.RawMessage("false")},
		Event:  &sdk.Event{GroupID: 5, UserID: 2, Message: []sdk.Segment{sdk.Text("#买面包")}},
	}
	result, err := p.shop(t.Context(), disabled)
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled result = %v, %v; want Next, nil", result, err)
	}
	if _, err := store.Get(t.Context(), bagKey(1, 5, 2)); err == nil {
		t.Fatal("disabled plugin still wrote a bag")
	}
	malformed := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 1}, Sender: &sink{}, Store: store,
		Config: testView{raw: json.RawMessage("not-json")},
		Event:  &sdk.Event{GroupID: 5, UserID: 2, Message: []sdk.Segment{sdk.Text("#面包帮助")}},
	}
	result, err = p.shop(t.Context(), malformed)
	if err != nil || result != sdk.Stop {
		t.Fatalf("malformed enabled result = %v, %v; want Stop, nil", result, err)
	}
}

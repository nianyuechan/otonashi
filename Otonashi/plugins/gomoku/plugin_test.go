package gomoku

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestMoves(t *testing.T) {
	var b board
	b.apply(1, "五子棋")
	for _, tc := range []struct {
		user int64
		cmd  string
		ok   bool
	}{{2, "落子H8", false}, {1, "落子 P16", false}, {1, "落子 h8", true}, {1, "落子H7", false}, {2, "落子H8", false}, {3, "落子H7", true}, {2, "落子I8", false}, {2, "弃子", false}, {3, "弃子", true}} {
		before := b
		_, ok := b.apply(tc.user, tc.cmd)
		if ok != tc.ok || !ok && before != b {
			t.Fatal(tc)
		}
	}
	if !b.Closed || b.Players[1] != 3 {
		t.Fatal("resignation or seat")
	}
	b.apply(2, "五子棋")
	if b.Moves != 0 || b.Players[1] != 0 || b.Closed {
		t.Fatal("new game")
	}
}
func TestLinesAndEdges(t *testing.T) {
	for _, step := range []int{1, 15, 16, 14} {
		var b board
		for n := -2; n <= 2; n++ {
			b.Cells[112+n*step] = 2
		}
		if !b.won(112) {
			t.Fatal(step)
		}
	}
	var b board
	for i := 12; i <= 16; i++ {
		b.Cells[i] = 1
	}
	if b.won(14) {
		t.Fatal("row wraps")
	}
	if coordinate("O15") != 224 || coordinate("A1") != 0 || coordinate("A0") != -1 {
		t.Fatal("bounds")
	}
}

type fakeRoom struct {
	sdk.KVStore
	sdk.Sender
	key, text string
	ttl       time.Duration
	conflict  bool
}

func (*fakeRoom) Get(context.Context, string) ([]byte, error) { return nil, sdk.ErrKeyNotFound }
func (f *fakeRoom) CompareAndSwap(_ context.Context, k string, old, _ []byte, d time.Duration) (bool, error) {
	f.key = k
	f.ttl = d
	return old == nil && !f.conflict, nil
}
func (f *fakeRoom) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	f.text = m.Message[0].Data["text"].(string)
	return sdk.SendResult{}, nil
}
func TestRoomAndCard(t *testing.T) {
	f := &fakeRoom{}
	c := &sdk.Context{Store: f, Sender: f, Runtime: sdk.RuntimeContext{AccountID: 2}, Event: &sdk.Event{UserID: 1, GroupID: 3, Message: []sdk.Segment{sdk.Text("#五"), sdk.Text("子棋")}}}
	if _, err := play(t.Context(), c); err != nil || f.key != "room:2:3" || f.ttl != idle || !strings.Contains(f.text, "#落子 H8") {
		t.Fatal(err, f)
	}
	f.conflict = true
	play(t.Context(), c)
	if !strings.Contains(f.text, "变化") {
		t.Fatal(f.text)
	}
	var b board
	b.apply(1, "五子棋")
	s, _ := b.apply(1, "落子H8")
	data, txt := display(b, s)
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	html, err := boardTemplate.Render(data)
	if err != nil || strings.Count(html, "<i class=") != 225 || !strings.Contains(html, "black last") || !strings.Contains(txt, "H8") {
		t.Fatal("bad template or fallback", err)
	}
}

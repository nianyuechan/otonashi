package logier

import (
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestHelloLibraryCoversEveryPhraseAndSlot(t *testing.T) {
	if len(helloPhraseSlots) != 10 {
		t.Fatalf("phrase slots = %d, want the original ten phrases", len(helloPhraseSlots))
	}
	seenSlots := map[helloSlot]bool{}
	for phrase, slot := range helloPhraseSlots {
		if strings.TrimSpace(phrase) != phrase || phrase == "" {
			t.Fatalf("library phrase %q is not a clean token", phrase)
		}
		lines := helloLibrary[slot]
		if len(lines) < 3 {
			t.Fatalf("slot %q has only %d lines", slot, len(lines))
		}
		for index, line := range lines {
			if strings.TrimSpace(line) == "" || strings.Contains(line, "http") {
				t.Fatalf("slot %q line %d is invalid: %q", slot, index, line)
			}
		}
		seenSlots[slot] = true
	}
	for _, slot := range []helloSlot{helloMorning, helloNoon, helloAfternoon, helloEvening, helloNight} {
		if !seenSlots[slot] {
			t.Fatalf("slot %q is not reachable from any phrase", slot)
		}
	}
}

func TestHelloPeriodBucketsMatchGetdate(t *testing.T) {
	for _, test := range []struct {
		hour int
		want string
	}{
		{0, "凌晨"}, {5, "凌晨"}, {6, "上午"}, {11, "上午"},
		{12, "下午"}, {17, "下午"}, {18, "晚上"}, {23, "晚上"},
		{24, "晚上"}, {-1, "晚上"},
	} {
		if got := helloPeriod(test.hour); got != test.want {
			t.Fatalf("helloPeriod(%d) = %q, want %q", test.hour, got, test.want)
		}
	}
}

func TestHelloPhraseRequiresOneExactTextMessage(t *testing.T) {
	for _, test := range []struct {
		name     string
		segments []sdk.Segment
		want     string
		ok       bool
	}{
		{name: "single text", segments: []sdk.Segment{sdk.Text("早安")}, want: "早安", ok: true},
		{name: "split text segments", segments: []sdk.Segment{sdk.Text("早"), sdk.Text("安")}, want: "早安", ok: true},
		{name: "image plus phrase", segments: []sdk.Segment{sdk.ImagePNG([]byte{0x89}), sdk.Text("早安")}},
		{name: "unknown phrase", segments: []sdk.Segment{sdk.Text("早安呀")}},
		{name: "leading space", segments: []sdk.Segment{sdk.Text(" 早安")}},
		{name: "empty message", segments: nil},
	} {
		got, ok := helloPhrase(&sdk.Event{Message: test.segments})
		if ok != test.ok || got != test.want {
			t.Fatalf("%s: helloPhrase = %q,%v, want %q,%v", test.name, got, ok, test.want, test.ok)
		}
	}
}

func TestHelloGreetingAddsTimeNoteOnlyWhenSlotMismatches(t *testing.T) {
	p := NewHello(HelloOptions{
		Random: func(int) int { return 1 },
		Now:    func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
	}).(*helloPlugin)
	if got := p.greeting(helloMorning, p.now()); got != helloLibrary[helloMorning][1] {
		t.Fatalf("morning greeting = %q", got)
	}
	if got := p.greeting(helloNight, p.now()); !strings.Contains(got, "现在是上午") {
		t.Fatalf("night greeting lost the morning note: %q", got)
	}
	if got := p.greeting(helloNoon, p.now()); strings.Contains(got, "现在是") {
		t.Fatalf("noon greeting gained a note at 上午: %q", got)
	}

	late := NewHello(HelloOptions{
		Random: func(int) int { return 0 },
		Now:    func() time.Time { return time.Date(2026, 11, 16, 23, 0, 0, 0, time.Local) },
	}).(*helloPlugin)
	if got := late.greeting(helloMorning, late.now()); !strings.Contains(got, "现在是晚上") {
		t.Fatalf("morning greeting lost the evening note: %q", got)
	}
	if got := late.greeting(helloNight, late.now()); strings.Contains(got, "现在是") {
		t.Fatalf("night greeting gained a note at 晚上: %q", got)
	}

	early := NewHello(HelloOptions{
		Random: func(int) int { return 0 },
		Now:    func() time.Time { return time.Date(2026, 11, 16, 2, 0, 0, 0, time.Local) },
	}).(*helloPlugin)
	if got := early.greeting(helloMorning, early.now()); !strings.Contains(got, "现在是凌晨") {
		t.Fatalf("morning greeting lost the dawn note: %q", got)
	}
	if got := early.greeting(helloNight, early.now()); strings.Contains(got, "现在是") {
		t.Fatalf("night greeting gained a note at 凌晨: %q", got)
	}
}

func TestHelloGreetingClampsRandomIndex(t *testing.T) {
	p := NewHello(HelloOptions{
		Random: func(int) int { return 99 },
		Now:    func() time.Time { return time.Date(2026, 11, 16, 10, 0, 0, 0, time.Local) },
	}).(*helloPlugin)
	if got := p.greeting(helloMorning, p.now()); got != helloLibrary[helloMorning][0] {
		t.Fatalf("out-of-range random did not clamp to the first line: %q", got)
	}
}

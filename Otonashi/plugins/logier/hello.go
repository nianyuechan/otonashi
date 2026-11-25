// Package logier's hello plugin migrates the original Hello.js greeting rule
// as an offline text reply. The original delegated the greeting to GPT; this
// Go slice never contacts GPT or any other network service and instead selects
// from an embedded greeting library by the phrase's intended time slot. The
// original getdate helper's four time buckets (凌晨/上午/下午/晚上) are kept for
// the time-of-day note.
package logier

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// HelloPluginID is the stable identifier of the offline greeting plugin.
	HelloPluginID = "logier.hello"
	// HelloVersion is the plugin version reported by Descriptor.
	HelloVersion = "0.1.0"
	// HelloPriority keeps the original Hello.js priority.
	HelloPriority = 4999
)

// helloData is the offline greeting library. It has no source counterpart:
// the original Hello.js sent the message to GPT, so the Go replacement owns
// its wording and documents that it is not migrated original text.
//
//go:embed assets/hello.json
var helloData []byte

type helloSlot string

const (
	helloMorning   helloSlot = "morning"
	helloNoon      helloSlot = "noon"
	helloAfternoon helloSlot = "afternoon"
	helloEvening   helloSlot = "evening"
	helloNight     helloSlot = "night"
)

var helloLibrary = loadHelloLibrary()

func loadHelloLibrary() map[helloSlot][]string {
	var library map[helloSlot][]string
	if err := json.Unmarshal(helloData, &library); err != nil {
		panic(fmt.Sprintf("logier.hello: decode embedded library: %v", err))
	}
	for _, slot := range []helloSlot{helloMorning, helloNoon, helloAfternoon, helloEvening, helloNight} {
		if len(library[slot]) == 0 {
			panic(fmt.Sprintf("logier.hello: embedded library has no lines for %q", slot))
		}
	}
	return library
}

// helloPhraseSlots is copied from the original rule's phrase list. Each phrase
// maps to the time slot it belongs to, not to the current clock: "早安" at night
// still answers a morning line and adds a time-of-day note.
var helloPhraseSlots = map[string]helloSlot{
	"早上好": helloMorning,
	"早":   helloMorning,
	"早安":  helloMorning,
	"上午好": helloMorning,
	"中午好": helloNoon,
	"午安":  helloNoon,
	"下午好": helloAfternoon,
	"晚上好": helloEvening,
	"晚安":  helloNight,
	"睡觉了": helloNight,
}

// helloSlotPeriods lists the getdate time buckets in which a slot is natural.
// Noon accepts both neighbours because the original four buckets have no noon
// entry.
var helloSlotPeriods = map[helloSlot]map[string]bool{
	helloMorning:   {"上午": true},
	helloNoon:      {"上午": true, "下午": true},
	helloAfternoon: {"下午": true},
	helloEvening:   {"晚上": true},
	helloNight:     {"晚上": true, "凌晨": true},
}

// HelloOptions injects randomness and the clock. Nil values use the
// concurrency-safe math/rand global source and time.Now.
type HelloOptions struct {
	Random func(n int) int
	Now    func() time.Time
}

type helloPlugin struct {
	random func(n int) int
	now    func() time.Time
}

// NewHello constructs the offline greeting plugin.
func NewHello(opts HelloOptions) sdk.Plugin {
	random := opts.Random
	if random == nil {
		random = rand.Intn
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &helloPlugin{random: random, now: now}
}

func (p *helloPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           HelloPluginID,
		Version:      HelloVersion,
		Priority:     HelloPriority,
		Description:  "问候语回复",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (p *helloPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.hello.greeting",
		Event:       "message",
		Description: "收到早安/晚安等问候时回复",
		// The original Hello.js rule, verbatim: one anchored alternation over
		// ten phrases, no optional #, no case folding.
		Pattern: `^(早上好|晚上好|早安|晚安|早|睡觉了|中午好|午安|上午好|下午好)$`,
	}, p.handle)
}

func (p *helloPlugin) Start(context.Context) error { return nil }

func (p *helloPlugin) Stop(context.Context) error { return nil }

func (p *helloPlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !helloEnabled(c.Config) {
		return sdk.Next, nil
	}
	evt := c.Event
	if evt.PostType != "message" || (evt.MessageType != "group" && evt.MessageType != "private") {
		return sdk.Next, nil
	}
	if evt.UserID <= 0 || evt.SelfID <= 0 || evt.UserID == evt.SelfID {
		return sdk.Next, nil
	}
	if evt.MessageType == "group" && evt.GroupID <= 0 {
		return sdk.Next, nil
	}
	phrase, ok := helloPhrase(evt)
	if !ok {
		return sdk.Next, nil
	}
	slot := helloPhraseSlots[phrase]
	text := p.greeting(slot, p.now())

	segments := []sdk.Segment{sdk.Text(text)}
	if evt.MessageType == "group" && evt.GroupID > 0 {
		segments = append([]sdk.Segment{sdk.At(evt.UserID)}, segments...)
	}
	if _, err := c.Reply(ctx, segments...); err != nil {
		return sdk.Stop, fmt.Errorf("logier.hello: send greeting: %w", err)
	}
	return sdk.Stop, nil
}

// helloPhrase accepts only a message made of text segments whose exact content
// is one of the ten phrases. The dispatcher matches patterns against the
// concatenated text segments, so a message carrying an image or At segment
// would otherwise slip through the same regex.
func helloPhrase(evt *sdk.Event) (string, bool) {
	if evt == nil || len(evt.Message) == 0 {
		return "", false
	}
	var text strings.Builder
	for _, segment := range evt.Message {
		if segment.Type != "text" {
			return "", false
		}
		value, ok := segment.Data["text"].(string)
		if !ok {
			return "", false
		}
		text.WriteString(value)
	}
	phrase := text.String()
	if _, known := helloPhraseSlots[phrase]; !known {
		return "", false
	}
	return phrase, true
}

func (p *helloPlugin) greeting(slot helloSlot, now time.Time) string {
	lines := helloLibrary[slot]
	index := p.random(len(lines))
	if index < 0 || index >= len(lines) {
		index = 0
	}
	text := lines[index]
	if period := helloPeriod(now.Hour()); !helloSlotPeriods[slot][period] {
		text += "\n现在是" + period + "，记得按自己的作息来。"
	}
	return text
}

// helloPeriod keeps the original getdate buckets: 0-5 凌晨, 6-11 上午,
// 12-17 下午, 18-23 晚上.
func helloPeriod(hour int) string {
	switch {
	case hour >= 0 && hour < 6:
		return "凌晨"
	case hour >= 6 && hour < 12:
		return "上午"
	case hour >= 12 && hour < 18:
		return "下午"
	case hour >= 18 && hour <= 23:
		return "晚上"
	default:
		// Hour values outside 0..23 cannot come from time.Time.Hour; keep a
		// deterministic fallback for direct unit tests.
		return "晚上"
	}
}

func helloEnabled(view sdk.ConfigView) bool {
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

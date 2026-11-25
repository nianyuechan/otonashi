// Package logier implements the first non-system business slice for Otonashi:
// the notice.notify.poke reaction from the legacy logier plugin.
//
// Behaviour is deliberately small and injectable: deterministic RNG, an emoji
// provider, and an optional text provider. No real GPT or image download is
// wired by default, so tests and offline runs never touch the public network.
package logier

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// PluginID is the stable plugin identifier used in configuration and logs.
	PluginID = "logier.poke"
	// Version is the plugin version reported by Descriptor.
	Version = "0.1.0"
	// Priority runs after builtin.system (20) and before bench (50).
	Priority = 30

	defaultEmojiRate = 0.7
	defaultCategory  = "default"
	// FallbackText is the last-resort reply when both the text and emoji
	// providers fail. It contains no provider error details.
	FallbackText = "[logier] 戳一戳表情暂时不可用"
	// pokeAccountNoMaterialText is the account-scoped state: this account has no
	// material of its own. It must never reuse FallbackText, which claims a
	// temporary failure, and it must not mention a path or another account.
	pokeAccountNoMaterialText = "[logier] 当前账号没有可用的表情素材"
)

// EmojiProvider returns one image segment for a configured category. A
// provider must not block forever and must return an error instead of a
// partially built segment.
type EmojiProvider interface {
	Emoji(ctx context.Context, category string) (sdk.Segment, error)
}

// EmojiCategoryLister is an optional extension to EmojiProvider. A sparse
// provider (such as an operator's offline library) reports the categories it
// can actually serve; emojihub intersects its repository pool with that list.
// Providers that do not implement it keep the legacy behaviour of trying every
// built-in category.
type EmojiCategoryLister interface {
	EmojiCategories() []string
}

// errPokeInvalidSegment marks a provider segment that does not pass the shared
// inline-image output boundary. Its detail stays internal; users see
// FallbackText.
var errPokeInvalidSegment = errors.New("logier: poke emoji segment is not a verified inline image")

// TextProvider returns the optional text reply (the legacy GPT branch). A
// nil provider, an error, or an empty string routes the event to the emoji
// branch instead.
type TextProvider interface {
	Text(ctx context.Context, evt *sdk.Event) (string, error)
}

// Options injects the non-deterministic and external edges of the plugin.
// Zero values are safe: Rand uses the concurrency-safe math/rand global source
// and Emoji uses a built-in placeholder image.
type Options struct {
	Rand  func() float64
	Emoji EmojiProvider
	// EmojiForAccount optionally selects one read-only provider per accepted
	// event from the bot account. A nil selector keeps the legacy Emoji wiring
	// untouched; when it is set, its answer (including nil) is authoritative.
	EmojiForAccount EmojiProviderForAccount
	Text            TextProvider
}

// New creates the poke plugin.
func New(opts Options) sdk.Plugin {
	random := opts.Rand
	if random == nil {
		random = rand.Float64
	}
	emoji := opts.Emoji
	if emoji == nil {
		emoji = defaultEmojiProvider{}
	}
	return &Plugin{
		random: random,
		emoji:  emojiSelection{selector: opts.EmojiForAccount, legacy: emoji},
		text:   opts.Text,
	}
}

// Plugin reacts to a poke whose target is the bot account.
type Plugin struct {
	random func() float64
	emoji  emojiSelection
	text   TextProvider
}

// Descriptor identifies the poke plugin and limits it to poke notices.
func (p *Plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      Version,
		Priority:     Priority,
		Description:  "戳一戳回应",
		Events:       []string{"notice.notify.poke"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

// Register installs the single poke rule. Pattern is unused because non-message
// events carry no text segments.
func (p *Plugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{
		ID:          "logier.poke.reply",
		Event:       "notice.notify.poke",
		Description: "被戳时按配置概率回复表情或文字",
	}, p.handlePoke)
}

func (p *Plugin) Start(context.Context) error { return nil }

func (p *Plugin) Stop(context.Context) error { return nil }

type pokeSettings struct {
	enabled  bool
	rate     float64
	category string
}

func (p *Plugin) handlePoke(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	evt := c.Event
	// A group poke of A -> B arrives with target_id=B. Only a poke aimed at
	// this account may answer; otherwise every group member's poke would make
	// the bot reply to an unrelated pair.
	if evt.SelfID <= 0 || evt.TargetID != evt.SelfID {
		return sdk.Next, nil
	}
	if evt.UserID <= 0 && evt.GroupID <= 0 {
		return sdk.Next, nil
	}
	settings := readSettings(c.Config)
	if !settings.enabled {
		return sdk.Next, nil
	}
	// One selection per accepted event: the local provider below serves this
	// event only, so two accounts can never cross libraries and the plugin
	// fields are never rewritten.
	provider, hasMaterial := p.emoji.selectForAccount(evt.SelfID)

	useEmoji := p.text == nil || p.random() < settings.rate
	if !useEmoji {
		text, err := p.text.Text(ctx, evt)
		if err == nil && strings.TrimSpace(text) != "" {
			_, replyErr := c.Reply(ctx, sdk.Text(text))
			return sdk.Stop, replyErr
		}
		// Provider failure or empty text degrades to the image branch.
	}
	if !hasMaterial {
		_, err := c.Reply(ctx, sdk.Text(pokeAccountNoMaterialText))
		return sdk.Stop, err
	}
	if err := p.sendEmoji(ctx, c, provider, settings.category); err == nil {
		return sdk.Stop, nil
	}
	_, err := c.Reply(ctx, sdk.Text(FallbackText))
	return sdk.Stop, err
}

func (p *Plugin) sendEmoji(ctx context.Context, c *sdk.Context, provider EmojiProvider, category string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	segment, err := provider.Emoji(ctx, category)
	if err != nil {
		return err
	}
	// The same inline-image boundary as emojihub: only base64:// PNG/JPEG/GIF
	// bytes within the byte and dimension budget may reach the protocol, and
	// provider-only fields are dropped. A placeholder or arbitrary segment is
	// never forwarded.
	verified, ok := emojiImageVerifySegment(segment)
	if !ok {
		return errPokeInvalidSegment
	}
	_, err = c.Reply(ctx, verified)
	return err
}

// readSettings reads the current ConfigView on every event, so a settings
// reload changes behaviour on the next poke without restarting the plugin.
// Missing or malformed values fall back to documented defaults; an
// out-of-range emoji_rate is clamped to [0, 1] instead of silently disabling
// or always selecting the image branch.
func readSettings(view sdk.ConfigView) pokeSettings {
	settings := pokeSettings{enabled: true, rate: defaultEmojiRate, category: defaultCategory}
	if view == nil {
		return settings
	}
	if raw, ok := view.Get("enabled"); ok {
		var enabled bool
		if err := json.Unmarshal(raw, &enabled); err == nil {
			settings.enabled = enabled
		}
	}
	if raw, ok := view.Get("emoji_rate"); ok {
		var rate float64
		if err := json.Unmarshal(raw, &rate); err == nil {
			switch {
			case rate < 0:
				settings.rate = 0
			case rate > 1:
				settings.rate = 1
			default:
				settings.rate = rate
			}
		}
	}
	if raw, ok := view.Get("category"); ok {
		var category string
		if err := json.Unmarshal(raw, &category); err == nil {
			if trimmed := strings.TrimSpace(category); trimmed != "" {
				settings.category = trimmed
			}
		}
	}
	return settings
}

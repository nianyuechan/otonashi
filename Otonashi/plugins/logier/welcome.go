// The welcome plugin migrates the original group-increase notice: At the
// newcomer, their QQ avatar image, then one embedded welcome line. The avatar
// is fetched from qlogo with a smaller-size fallback; any avatar failure
// degrades the notice to the previous At+text form. The cooldown is a
// per-account/per-group KVStore entry guarded by an in-process lock around
// read-check-write.
package logier

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// WelcomePluginID is the stable identifier of the group-increase notice.
	WelcomePluginID = "logier.welcome"
	// WelcomeVersion is the plugin version reported by Descriptor.
	WelcomeVersion = "0.1.0"
	// WelcomePriority keeps the original 4999 notice priority.
	WelcomePriority = 4999

	welcomeCooldown = 30 * time.Second
)

// welcomeData is copied byte-for-byte from the original data/welcome.json.
//
//go:embed assets/welcome.json
var welcomeData []byte

var welcomeMessages = loadWelcomeMessages()

func loadWelcomeMessages() []string {
	var messages []string
	if err := json.Unmarshal(welcomeData, &messages); err != nil {
		panic(fmt.Sprintf("logier.welcome: decode embedded messages: %v", err))
	}
	if len(messages) == 0 {
		panic("logier.welcome: embedded messages are empty")
	}
	return messages
}

// WelcomeOptions injects randomness and the avatar edge. A nil Random uses the
// concurrency-safe math/rand global source.
type WelcomeOptions struct {
	Random func(n int) int
	// Avatar returns the newcomer's QQ avatar bytes (JPEG/PNG). Nil uses the
	// default qlogo fetcher (640 px with a 100 px fallback). Any error degrades
	// the notice to the original At+text form instead of blocking the welcome.
	Avatar func(ctx context.Context, userID int64) ([]byte, error)
	// Logger receives avatar-fetch diagnostics; nil uses slog.Default().
	Logger *slog.Logger
}

type welcomePlugin struct {
	random func(n int) int
	avatar func(ctx context.Context, userID int64) ([]byte, error)
	logger *slog.Logger
	locks  welcomeLockSet
}

// welcomeLockSet serialises one account+group claim. Entries are reference
// counted and deleted after the last waiter leaves, so the key set cannot grow
// for the process lifetime.
type welcomeLockSet struct {
	mu      sync.Mutex
	entries map[string]*welcomeLockEntry
}

type welcomeLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *welcomeLockSet) lock(key string) func() {
	s.mu.Lock()
	if s.entries == nil {
		s.entries = make(map[string]*welcomeLockEntry)
	}
	entry := s.entries[key]
	if entry == nil {
		entry = &welcomeLockEntry{}
		s.entries[key] = entry
	}
	entry.refs++
	s.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.entries, key)
		}
		s.mu.Unlock()
	}
}

// NewWelcome constructs the group-increase notice plugin.
func NewWelcome(opts WelcomeOptions) sdk.Plugin {
	random := opts.Random
	if random == nil {
		random = rand.Intn
	}
	avatar := opts.Avatar
	if avatar == nil {
		avatar = defaultWelcomeAvatar
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &welcomePlugin{random: random, avatar: avatar, logger: logger}
}

func (p *welcomePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           WelcomePluginID,
		Version:      WelcomeVersion,
		Priority:     WelcomePriority,
		Description:  "入群欢迎",
		Events:       []string{"notice.group_increase"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage},
	}
}

func (p *welcomePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "logier.welcome.increase", Event: "notice.group_increase", Description: "新成员入群时发送欢迎语"}, p.handle)
}

func (p *welcomePlugin) Start(context.Context) error { return nil }

func (p *welcomePlugin) Stop(context.Context) error { return nil }

func (p *welcomePlugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !welcomeEnabled(c.Config) {
		return sdk.Next, nil
	}
	evt := c.Event
	if evt.PostType != "notice" || evt.NoticeType != "group_increase" ||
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

	key := welcomeCooldownKey(accountID, evt.GroupID)
	claimed, err := p.claimCooldown(ctx, c, key)
	if err != nil {
		return sdk.Next, err
	}
	if !claimed {
		return sdk.Next, nil
	}

	nickname := p.nickname(ctx, c)
	text := p.message(nickname)
	segments := []sdk.Segment{sdk.At(evt.UserID)}
	if welcomeAvatarEnabled(c.Config) {
		if data, err := p.avatar(ctx, evt.UserID); err == nil && len(data) > 0 {
			segments = append(segments, sdk.ImageJPEG(data))
		} else if err != nil {
			p.logger.Warn("welcome avatar unavailable, using text fallback", "plugin", WelcomePluginID, "user_id", evt.UserID, "error", err)
		}
	}
	segments = append(segments, sdk.Text(text))
	if _, err := c.Reply(ctx, segments...); err != nil {
		// The cooldown was already written before the send attempt. A send
		// failure therefore consumes this group's 30-second window, matching
		// the original "Redis set first, reply second" ordering.
		return sdk.Next, fmt.Errorf("logier.welcome: send notice: %w", err)
	}
	return sdk.Stop, nil
}

// claimCooldown claims the per-account/per-group window with one conditional
// write (SetNX), so a second process cannot slip between a read and a write.
// The local lock only removes same-process contention; it is not the atomicity
// source (AGENTS.md §2).
func (p *welcomePlugin) claimCooldown(ctx context.Context, c *sdk.Context, key string) (bool, error) {
	if c.Store == nil {
		return false, fmt.Errorf("logier.welcome: cooldown unavailable: %w", sdk.ErrStoreUnavailable)
	}
	unlock := p.locks.lock(key)
	defer unlock()

	claimed, err := c.Store.SetNX(ctx, key, []byte("1"), welcomeCooldown)
	if err != nil {
		if errors.Is(err, sdk.ErrStoreUnavailable) {
			return false, fmt.Errorf("logier.welcome: cooldown unavailable: %w", err)
		}
		return false, fmt.Errorf("logier.welcome: write cooldown: %w", err)
	}
	if !claimed {
		return false, nil
	}
	return true, nil
}

func welcomeCooldownKey(accountID, groupID int64) string {
	return fmt.Sprintf("welcome:%d:%d", accountID, groupID)
}

// nickname uses only an identity-consistent event name, then an optional
// get_group_member_info query. Query failure, identity mismatch or an empty
// nickname falls back to the numeric user ID.
func (p *welcomePlugin) nickname(ctx context.Context, c *sdk.Context) string {
	evt := c.Event
	if evt.Sender.UserID == evt.UserID {
		if name := strings.TrimSpace(evt.Sender.Nickname); name != "" {
			return name
		}
		if name := strings.TrimSpace(evt.Sender.Card); name != "" {
			return name
		}
	}
	if c.Query == nil {
		return strconv.FormatInt(evt.UserID, 10)
	}
	info, err := c.Query.GetGroupMemberInfo(ctx, evt.GroupID, evt.UserID)
	if err != nil || info.GroupID != evt.GroupID || info.UserID != evt.UserID {
		return strconv.FormatInt(evt.UserID, 10)
	}
	if name := strings.TrimSpace(info.Nickname); name != "" {
		return name
	}
	return strconv.FormatInt(evt.UserID, 10)
}

// message picks one embedded line and replaces the first {0} exactly as the
// original JS String.replace('{0}', nickname) call did. An invalid injected
// random index is bounded back to the first line instead of panicking.
func (p *welcomePlugin) message(nickname string) string {
	index := 0
	if p.random != nil {
		index = p.random(len(welcomeMessages))
	}
	if index < 0 || index >= len(welcomeMessages) {
		index = 0
	}
	return strings.Replace(welcomeMessages[index], "{0}", nickname, 1)
}

func welcomeEnabled(view sdk.ConfigView) bool {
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

// welcomeAvatarEnabled mirrors welcomeEnabled for the avatar image. The default
// is on: the newcomer avatar is part of the original welcome, and an explicit
// avatar_enabled=false is the operator's way back to the text-only notice.
func welcomeAvatarEnabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("avatar_enabled")
	if !ok {
		return true
	}
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		return true
	}
	return enabled
}

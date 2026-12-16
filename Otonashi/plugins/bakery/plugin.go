// Package bakery keeps a small, independent bread inventory for each group.
package bakery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "bakery"
const help = "【面包商店】\n#买面包 随机获得 1–10 个，30 秒后可再买。\n#啃面包 随机吃掉 1–5 个。\n#面包记录 · #面包排行\n面包只在本群有效。"

const (
	boardLimit        = 1024
	bagAttempts       = 8
	boardAttempts     = 64
	bagTTL            = 30 * 24 * time.Hour
	boardTTL          = 30 * 24 * time.Hour
	buyCooldownSecond = 30
	boardTopN         = 10
)

// BackgroundImageRequest identifies the event asking for a card backdrop.
type BackgroundImageRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// BackgroundImage carries the inline card URI plus the unscaled bytes kept for
// the #查看原图 receipt.
type BackgroundImage struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// Options injects the clock and optional shared illustration. The zero value
// runs fully offline with the gradient card.
type Options struct {
	Now                       func() time.Time
	BackgroundImageWithOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

type plugin struct {
	now              func() time.Time
	backgroundOrigin func(context.Context, BackgroundImageRequest) BackgroundImage
}

func New() sdk.Plugin { return NewWithOptions(Options{}) }

func NewWithOptions(opts Options) sdk.Plugin {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return plugin{now: now, backgroundOrigin: opts.BackgroundImageWithOrigin}
}

func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: PluginID, Version: "1.0.0", Priority: 48, Description: "面包商店与群内排行",
		Events: []string{"message"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage,
		},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema { return configSchema() }

func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }

func (p plugin) Register(r sdk.Router) error {
	if err := r.Rule(sdk.Rule{
		ID: "bakery.shop", Event: "message",
		Pattern:    `^[#/](?:买面包|啃面包|吃面包|面包(?:商店|帮助|记录|排行))$`,
		Permission: sdk.PermissionAll, Description: "领取、食用面包和查看排行",
	}, p.shop); err != nil {
		return err
	}
	return r.Rule(sdk.Rule{
		ID: "bakery.origin", Event: "message", Pattern: pluginkit.OriginPattern,
		Permission: sdk.PermissionAll, Description: "查看所引用面包卡片的原图",
	}, p.handleOrigin)
}

// handleOrigin deliberately skips ClaimsHigherPriority: pluginkit walks the
// plugin priority chain itself.
func (p plugin) handleOrigin(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	return pluginkit.HandleCardOriginCommand(ctx, c, configFor(c.Config).Enabled && p.backgroundOrigin != nil)
}

func (p plugin) currentNow() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// inventory is one user's independent bag. It lives under its own key so two
// members buying or eating concurrently never contend on a shared document.
// Name is a best-effort nickname snapshot carried along with the same write.
type inventory struct {
	Owned, Eaten int
	Next         int64
	Name         string `json:"name,omitempty"`
}

// board is the bounded group ranking (user -> owned). It is only a lightweight
// projection of the per-user bags and is synced when a balance changes. Its
// JSON shape stays map[int64]int for live SQLite compatibility.
type board map[int64]int

func bagKey(account, group, user int64) string {
	return fmt.Sprintf("bag:%d:%d:%d", account, group, user)
}
func boardKey(account, group int64) string {
	return fmt.Sprintf("board:%d:%d", account, group)
}

func sortedBoardIDs(s board) []int64 {
	ids := make([]int64, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		if s[a] != s[b] {
			return s[a] > s[b]
		}
		return a < b
	})
	return ids
}

func (s board) ranking(user int64) string {
	if len(s) == 0 {
		return "本群还没有面包，发送 #买面包 领一份吧。"
	}
	ids := sortedBoardIDs(s)
	var b strings.Builder
	b.WriteString("【本群面包排行】")
	for i, id := range ids {
		if i < 5 {
			fmt.Fprintf(&b, "\n第 %d 名 · %d 个", i+1, s[id])
			if id == user {
				b.WriteString("（你）")
			}
		} else if id == user {
			fmt.Fprintf(&b, "\n你排第 %d 名 · %d 个", i+1, s[id])
		}
	}
	return b.String()
}

func loadBoard(ctx context.Context, store sdk.KVStore, key string) ([]byte, board, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, board{}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var b board
	if json.Unmarshal(raw, &b) != nil || b == nil || len(b) > boardLimit {
		return raw, nil, errors.New("bakery: invalid board")
	}
	return raw, b, nil
}

func boardRetryDelay(attempt int) time.Duration {
	const (
		minDelay   = 50 * time.Microsecond
		maxCeiling = time.Millisecond
	)
	ceiling := time.Duration(attempt+1) * 100 * time.Microsecond
	if ceiling > maxCeiling {
		ceiling = maxCeiling
	}
	if ceiling < minDelay {
		ceiling = minDelay
	}
	return minDelay + time.Duration(rand.Int64N(int64(ceiling)))
}

func waitBoardRetry(ctx context.Context, attempt int) error {
	timer := time.NewTimer(boardRetryDelay(attempt))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// syncBoard updates one user's entry in the bounded group board. CAS conflicts
// retry with a little jitter up to boardAttempts times so concurrent buyers do
// not silently drop a member; exhaustion is returned as an explicit error. The
// caller's bag write already succeeded, so the purchase reply itself does not
// fail on a transient board contention.
func syncBoard(ctx context.Context, store sdk.KVStore, key string, user int64, owned int) error {
	for attempt := range boardAttempts {
		raw, b, err := loadBoard(ctx, store, key)
		if err != nil {
			return err
		}
		_, exists := b[user]
		if !exists && len(b) >= boardLimit {
			return nil
		}
		if exists && b[user] == owned {
			return nil
		}
		b[user] = owned
		data, err := json.Marshal(b)
		if err != nil {
			return err
		}
		ok, err := store.CompareAndSwap(ctx, key, raw, data, boardTTL)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		if attempt == boardAttempts-1 {
			break
		}
		if err := waitBoardRetry(ctx, attempt); err != nil {
			return err
		}
	}
	return fmt.Errorf("bakery: board update conflicted after %d attempts", boardAttempts)
}

// sanitizeName filters control, format and bidi runes, collapses whitespace
// and caps the display snapshot at 16 runes.
func sanitizeName(raw string) string {
	if !utf8.ValidString(raw) {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var builder strings.Builder
	previousSpace := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		if unicode.IsSpace(r) {
			if previousSpace || builder.Len() == 0 {
				continue
			}
			builder.WriteRune(' ')
			previousSpace = true
			continue
		}
		previousSpace = false
		builder.WriteRune(r)
	}
	cleaned := strings.TrimSpace(builder.String())
	runes := []rune(cleaned)
	if len(runes) > 16 {
		runes = append(runes[:15], '…')
	}
	return string(runes)
}

func senderName(event *sdk.Event) string {
	if event == nil {
		return ""
	}
	if name := sanitizeName(event.Sender.Card); name != "" {
		return name
	}
	return sanitizeName(event.Sender.Nickname)
}

func (p plugin) backgroundFor(ctx context.Context, c *sdk.Context) BackgroundImage {
	if p.backgroundOrigin == nil || c == nil || c.Event == nil {
		return BackgroundImage{}
	}
	account := c.Runtime.AccountID
	if account <= 0 {
		account = c.Event.SelfID
	}
	background := p.backgroundOrigin(ctx, BackgroundImageRequest{
		AccountID: account,
		GroupID:   c.Event.GroupID,
		UserID:    c.Event.UserID,
		Store:     c.Store,
	})
	return sanitizeBackground(background)
}

func (p plugin) shop(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	reply := func(s string) (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, s) }
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	cfg := configFor(c.Config)
	if !cfg.Enabled {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	user := c.Event.UserID
	cmd := strings.TrimLeft(text, "#/")
	if cmd == "面包商店" || cmd == "面包帮助" {
		if !cfg.UsePicture || c.Render == nil {
			return reply(help)
		}
		return p.renderHelpCard(ctx, c, cfg, help)
	}
	if c.Event.GroupID <= 0 {
		return reply("面包商店在群里营业，发送 #面包帮助 查看玩法。")
	}
	if user <= 0 || c.Runtime.AccountID <= 0 {
		return sdk.Next, nil
	}
	keys := bagKey(c.Runtime.AccountID, c.Event.GroupID, user)
	listKey := boardKey(c.Runtime.AccountID, c.Event.GroupID)
	now := p.currentNow().Unix()
	portion := 1 + rand.IntN(5)
	batch := 1 + rand.IntN(10)
	snapshot := senderName(c.Event)

	switch cmd {
	case "面包排行":
		raw, b, err := loadBoard(ctx, c.Store, listKey)
		if err != nil {
			if raw != nil {
				return reply("面包记录暂时读不到，请稍后再试。")
			}
			return sdk.Stop, err
		}
		if !cfg.UsePicture || c.Render == nil {
			return reply(b.ranking(user))
		}
		return p.renderBoardCard(ctx, c, cfg, b, user, b.ranking(user))
	case "面包记录":
		raw, x, err := loadBag(ctx, c.Store, keys)
		if err != nil {
			if raw != nil {
				return reply("面包记录暂时读不到，请稍后再试。")
			}
			return sdk.Stop, err
		}
		boardRaw, b, err := loadBoard(ctx, c.Store, listKey)
		if err != nil {
			if boardRaw != nil {
				return reply("面包记录暂时读不到，请稍后再试。")
			}
			return sdk.Stop, err
		}
		fallback := fmt.Sprintf("【我的面包】还剩 %d 个，累计吃掉 %d 个。", x.Owned, x.Eaten)
		if !cfg.UsePicture || c.Render == nil {
			return reply(fallback)
		}
		return p.renderRecordCard(ctx, c, cfg, x, b, now, fallback)
	}

	if cmd == "买面包" {
		// A brand-new participant is refused once the bounded board is full;
		// the check is repeated atomically enough by syncBoard's cap.
		if _, b, err := loadBoard(ctx, c.Store, listKey); err == nil {
			if _, exists := b[user]; !exists && len(b) >= boardLimit {
				return reply("本群的面包架已经满了。")
			}
		}
	}

	for range bagAttempts {
		raw, err := c.Store.Get(ctx, keys)
		if errors.Is(err, sdk.ErrKeyNotFound) {
			raw = nil
		} else if err != nil {
			return sdk.Stop, err
		}
		x := inventory{}
		if len(raw) > 0 && json.Unmarshal(raw, &x) != nil {
			return reply("面包记录暂时读不到，请稍后再试。")
		}
		var text string
		changed := false
		x.Name = snapshot
		switch cmd {
		case "买面包":
			if now < x.Next {
				return reply(fmt.Sprintf("面包还在烤，%d 秒后再来吧。", x.Next-now))
			}
			take := min(batch, 9999-x.Owned)
			if take <= 0 {
				return reply("面包篮满了，先 #啃面包 吧。")
			}
			x.Owned += take
			x.Next = now + buyCooldownSecond
			text = fmt.Sprintf("刚出炉的面包有 %d 个，篮子里一共 %d 个。", take, x.Owned)
			changed = true
		default:
			if x.Owned <= 0 {
				return reply("面包篮空了，先发送 #买面包 吧。")
			}
			take := min(x.Owned, portion)
			x.Owned -= take
			x.Eaten += take
			text = fmt.Sprintf("吃掉了 %d 个面包，还剩 %d 个。", take, x.Owned)
			changed = true
		}
		data, err := json.Marshal(x)
		if err != nil {
			return sdk.Stop, err
		}
		ok, err := c.Store.CompareAndSwap(ctx, keys, raw, data, bagTTL)
		if err != nil {
			return sdk.Stop, err
		}
		if ok {
			if changed {
				_ = syncBoard(ctx, c.Store, listKey, user, x.Owned)
			}
			return reply(text)
		}
	}
	return reply("面包架刚有变化，请再试一次。")
}

func loadBag(ctx context.Context, store sdk.KVStore, key string) ([]byte, inventory, error) {
	raw, err := store.Get(ctx, key)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, inventory{}, nil
	}
	if err != nil {
		return nil, inventory{}, err
	}
	var x inventory
	if len(raw) > 0 && json.Unmarshal(raw, &x) != nil {
		return raw, inventory{}, errors.New("bakery: invalid bag")
	}
	return raw, x, nil
}

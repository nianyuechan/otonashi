package profile

// binding.go migrates the everyday UID-binding flow the original bots exposed
// (#绑定 / #星铁绑定 / #uid / #删除uid / #解绑). The native uid-list glass card
// shares the same commands and keeps the readable text list as its fallback.
// Bindings are stored per
// account+user+game under the existing plugin-scoped key, updated through
// SetNX/CompareAndSwap retries, and the previous bare-UID value stays readable.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	profileBindRulePattern       = regexp.MustCompile(`^[#*](原神|星铁)?绑定(uid|UID)?(\s|\+)*(\S*)\s*$`)
	profileUIDRulePattern        = regexp.MustCompile(`^[#*](uid|UID)(\d{0,2})$`)
	profileUIDDeleteRulePattern  = regexp.MustCompile(`^[#*](原神|星铁)?删除(uid|UID)(\d{0,2})$`)
	profileUnbindRulePattern     = regexp.MustCompile(`^[#*](原神|星铁)?(删除绑定|取消绑定|解除绑定|解绑)$`)
	profileBindStarRailIndicator = "星铁"

	// errCorruptBinding is a fixed, desensitized classification for a stored
	// binding record that exists but cannot be decoded safely. Its text never
	// includes a UID or any raw JSON/bytes (ADR 0016 §1).
	errCorruptBinding = errors.New("miao profile binding: corrupt binding record")
	// errBindingIndexOutOfRange means the user-supplied 1-based index does not
	// exist in the current snapshot.
	errBindingIndexOutOfRange = errors.New("miao profile binding: index out of range")
	// errBindingTargetChanged means the UID locked by the pre-read snapshot was
	// removed by a concurrent writer before the CAS callback could apply.
	errBindingTargetChanged = errors.New("miao profile binding: target uid changed")
)

const bindingTargetChangedText = "该 UID 绑定已变更，请先发送 #uid 查看最新列表。"

// profileBinding is the persisted per-game binding: an ordered uid list and
// the index of the current one, mirroring the original addRegUid/main-uid model.
type profileBinding struct {
	UIDs []string `json:"uids"`
	Main int      `json:"main"`
}

// parseProfileBinding decodes a stored binding value. A missing key is passed
// as nil by readBinding/mutateBinding and maps to the empty initial state. A
// present key with blank, "null", malformed JSON, unexpected shape or invalid
// UID entries is a corrupt record: callers must refuse to overwrite it instead
// of silently resetting it to an empty binding (ADR 0016 §1).
func parseProfileBinding(raw []byte) (profileBinding, error) {
	if raw == nil {
		return profileBinding{}, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return profileBinding{}, errCorruptBinding
	}
	if strings.HasPrefix(trimmed, "{") {
		var binding profileBinding
		if err := json.Unmarshal([]byte(trimmed), &binding); err != nil {
			return profileBinding{}, errCorruptBinding
		}
		for _, uid := range binding.UIDs {
			if !publicUIDPattern.MatchString(uid) {
				return profileBinding{}, errCorruptBinding
			}
		}
		binding.normalize()
		return binding, nil
	}
	// Legacy value: one bare uid string written before the list format existed.
	if publicUIDPattern.MatchString(trimmed) {
		return profileBinding{UIDs: []string{trimmed}}, nil
	}
	return profileBinding{}, errCorruptBinding
}

func (b profileBinding) indexOf(uid string) int {
	for index, existing := range b.UIDs {
		if existing == uid {
			return index
		}
	}
	return -1
}

func (b *profileBinding) normalize() {
	if b.Main < 0 || b.Main >= len(b.UIDs) {
		b.Main = 0
	}
}

func (b profileBinding) current() string {
	if len(b.UIDs) == 0 || b.Main < 0 || b.Main >= len(b.UIDs) {
		return ""
	}
	return b.UIDs[b.Main]
}

func (b profileBinding) encode() []byte {
	if len(b.UIDs) == 0 {
		return []byte(`{"uids":[],"main":0}`)
	}
	encoded, err := json.Marshal(b)
	if err != nil {
		return []byte(`{"uids":[],"main":0}`)
	}
	return encoded
}

// add appends a new uid and makes it current; rebinding an existing uid only
// switches the current entry, matching the original "bind then use" flow.
func (b *profileBinding) add(uid string) {
	for index, existing := range b.UIDs {
		if existing == uid {
			b.Main = index
			return
		}
	}
	b.UIDs = append(b.UIDs, uid)
	b.Main = len(b.UIDs) - 1
}

func (b *profileBinding) delete(index int) {
	if index < 0 || index >= len(b.UIDs) {
		return
	}
	prevMain := b.Main
	selected := ""
	if prevMain >= 0 && prevMain < len(b.UIDs) {
		selected = b.UIDs[prevMain]
	}
	b.UIDs = append(b.UIDs[:index], b.UIDs[index+1:]...)
	switch {
	case index == prevMain:
		// The current entry itself was deleted: fall back to the first item.
		b.Main = 0
	case b.indexOf(selected) >= 0:
		// Deleting an entry before the current one shifts its index; keep the
		// actual selected UID by value instead of drifting to a neighbour.
		b.Main = b.indexOf(selected)
	default:
		b.Main = prevMain
	}
	b.normalize()
}

type profileBindCommand struct {
	Game string
	Tail string
}

func parseProfileBindCommand(text string) (profileBindCommand, bool) {
	match := profileBindRulePattern.FindStringSubmatch(text)
	if match == nil {
		return profileBindCommand{}, false
	}
	game := "gs"
	if strings.HasPrefix(text, "*") || match[1] == profileBindStarRailIndicator {
		game = "sr"
	}
	return profileBindCommand{Game: game, Tail: match[4]}, true
}

func profileBindingGameOf(text, prefix string) string {
	if strings.HasPrefix(text, "*") || strings.Contains(prefix, profileBindStarRailIndicator) {
		return "sr"
	}
	return "gs"
}

func (p *plugin) mutateBinding(ctx context.Context, store sdk.KVStore, game string, accountID, userID int64, mutate func(*profileBinding) error) error {
	if store == nil {
		return fmt.Errorf("miao profile binding: %w", sdk.ErrStoreUnavailable)
	}
	key := profileBindingStoreKey(game, accountID, userID)
	for attempt := 0; attempt < profileListCASAttempts; attempt++ {
		raw, err := store.Get(ctx, key)
		missing := false
		if errors.Is(err, sdk.ErrKeyNotFound) {
			raw = nil
			missing = true
			err = nil
		}
		if err != nil {
			return err
		}
		binding := profileBinding{}
		if !missing {
			if raw == nil {
				// The key exists but its value is empty: a corrupt record, never
				// an absent key.
				return errCorruptBinding
			}
			binding, err = parseProfileBinding(raw)
			if err != nil {
				// A corrupt record is never overwritten with SetNX or
				// CompareAndSwap: the original bytes stay intact.
				return err
			}
		}
		if err := mutate(&binding); err != nil {
			return err
		}
		encoded := binding.encode()
		var swapped bool
		if missing {
			swapped, err = store.SetNX(ctx, key, encoded, 0)
		} else {
			swapped, err = store.CompareAndSwap(ctx, key, raw, encoded, 0)
		}
		if err != nil {
			return err
		}
		if swapped {
			return nil
		}
	}
	return errors.New("miao profile binding: update conflict")
}

// mutateBindingUIDAtIndex locks the 1-based index against the current snapshot,
// then re-locates the locked UID by value inside every CAS retry so concurrent
// deletions or reorders cannot make a stale index hit a neighbouring entry
// (ADR 0016 §1).
func (p *plugin) mutateBindingUIDAtIndex(ctx context.Context, store sdk.KVStore, game string, accountID, userID int64, index int, mutate func(*profileBinding, int)) error {
	if store == nil {
		return fmt.Errorf("miao profile binding: %w", sdk.ErrStoreUnavailable)
	}
	existing, err := p.readBinding(ctx, store, game, accountID, userID)
	if err != nil {
		return err
	}
	if index < 1 || index > len(existing.UIDs) {
		return errBindingIndexOutOfRange
	}
	targetUID := existing.UIDs[index-1]
	return p.mutateBinding(ctx, store, game, accountID, userID, func(current *profileBinding) error {
		pos := current.indexOf(targetUID)
		if pos < 0 {
			return errBindingTargetChanged
		}
		mutate(current, pos)
		return nil
	})
}

func profileBindingAccountID(c *sdk.Context) int64 {
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	return accountID
}

func (p *plugin) handleBind(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	text := profileEventText(c.Event)
	command, ok := parseProfileBindCommand(text)
	if !ok {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	gamePrompt, gameInvalid := "请发送绑定的原神uid", "原神UID输入错误"
	if command.Game == "sr" {
		gamePrompt, gameInvalid = "请发送绑定的星铁uid", "星铁UID输入错误"
	}
	if command.Tail == "" {
		return p.replyBindingAt(ctx, c, gamePrompt)
	}
	uid := profileUIDPattern.FindString(command.Tail)
	if uid == "" || !publicUIDPattern.MatchString(uid) {
		return p.replyBindingAt(ctx, c, gameInvalid)
	}
	err := p.mutateBinding(ctx, c.Store, command.Game, profileBindingAccountID(c), c.Event.UserID, func(binding *profileBinding) error {
		binding.add(uid)
		return nil
	})
	if err != nil {
		return sdk.Stop, err
	}
	return p.replyUIDList(ctx, c)
}

// readBinding tolerates a missing store (degraded runtimes) and legacy values,
// but propagates a controlled error when the stored record is corrupt.
func (p *plugin) readBinding(ctx context.Context, store sdk.KVStore, game string, accountID, userID int64) (profileBinding, error) {
	if store == nil {
		return profileBinding{}, nil
	}
	raw, err := store.Get(ctx, profileBindingStoreKey(game, accountID, userID))
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return profileBinding{}, nil
	}
	if err != nil {
		return profileBinding{}, err
	}
	if raw == nil {
		return profileBinding{}, errCorruptBinding
	}
	return parseProfileBinding(raw)
}

// boundUID returns the sender's current binding for one game, or "" when
// nothing is bound yet.
func (p *plugin) boundUID(ctx context.Context, c *sdk.Context, game string) (string, error) {
	binding, err := p.readBinding(ctx, c.Store, game, profileBindingAccountID(c), c.Event.UserID)
	if err != nil {
		return "", err
	}
	return binding.current(), nil
}

func (p *plugin) handleUID(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	text := profileEventText(c.Event)
	match := profileUIDRulePattern.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	if match[2] == "" {
		return p.replyUIDList(ctx, c)
	}
	index, _ := strconv.Atoi(match[2])
	game := profileBindingGameOf(text, "")
	err := p.mutateBindingUIDAtIndex(ctx, c.Store, game, profileBindingAccountID(c), c.Event.UserID, index, func(current *profileBinding, pos int) {
		current.Main = pos
		current.normalize()
	})
	switch {
	case errors.Is(err, errBindingIndexOutOfRange):
		return p.replyBindingText(ctx, c, "uid序号输入错误")
	case errors.Is(err, errBindingTargetChanged):
		return p.replyBindingText(ctx, c, bindingTargetChangedText)
	case err != nil:
		return sdk.Stop, err
	}
	return p.replyUIDList(ctx, c)
}

func (p *plugin) handleUIDDelete(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	text := profileEventText(c.Event)
	match := profileUIDDeleteRulePattern.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	game := profileBindingGameOf(text, match[1])
	if match[3] == "" {
		return p.replyBindingText(ctx, c, "删除uid请带上序号\n例如：#删除uid1\n发送【#uid】可查看绑定的uid以及对应的序号")
	}
	index, _ := strconv.Atoi(match[3])
	err := p.mutateBindingUIDAtIndex(ctx, c.Store, game, profileBindingAccountID(c), c.Event.UserID, index, func(binding *profileBinding, pos int) {
		binding.delete(pos)
	})
	switch {
	case errors.Is(err, errBindingIndexOutOfRange):
		return p.replyBindingText(ctx, c, "uid序号输入错误")
	case errors.Is(err, errBindingTargetChanged):
		return p.replyBindingText(ctx, c, bindingTargetChangedText)
	case err != nil:
		return sdk.Stop, err
	}
	return p.replyUIDList(ctx, c)
}

func (p *plugin) handleUnbind(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	text := profileEventText(c.Event)
	match := profileUnbindRulePattern.FindStringSubmatch(text)
	if match == nil {
		return sdk.Next, nil
	}
	if profileYieldsToHigherPriority(c, text) {
		return sdk.Next, nil
	}
	game := profileBindingGameOf(text, match[1])
	err := p.mutateBinding(ctx, c.Store, game, profileBindingAccountID(c), c.Event.UserID, func(binding *profileBinding) error {
		binding.UIDs = nil
		binding.Main = 0
		return nil
	})
	if err != nil {
		return sdk.Stop, err
	}
	return p.replyUIDList(ctx, c)
}

// replyUIDList renders the native uid-list glass card when the renderer is
// available, and keeps the readable text list as the degradation path.
func (p *plugin) replyUIDList(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	sent, err := p.replyUIDListCard(ctx, c)
	if err != nil {
		return sdk.Stop, err
	}
	if sent {
		return sdk.Stop, nil
	}
	accountID := profileBindingAccountID(c)
	games := []struct {
		key   string
		title string
		empty string
	}{
		{"gs", "【原神 (#uid)】", "暂无，通过#绑定123456789来绑定UID"},
		{"sr", "【星穹铁道 (*uid)】", "暂无，通过*绑定123456789来绑定UID"},
	}
	lines := []string{"通过【#uid+序号】来切换uid，【#删除uid+序号】删除uid"}
	for _, game := range games {
		lines = append(lines, game.title)
		binding, err := p.readBinding(ctx, c.Store, game.key, accountID, c.Event.UserID)
		if err != nil {
			return sdk.Stop, err
		}
		if len(binding.UIDs) == 0 {
			lines = append(lines, game.empty)
			continue
		}
		for index, uid := range binding.UIDs {
			line := fmt.Sprintf("%d: %s (绑定 Uid)", index+1, uid)
			if index == binding.Main {
				line += " ☑"
			}
			lines = append(lines, line)
		}
	}
	return p.replyBindingText(ctx, c, strings.Join(lines, "\n"))
}

func (p *plugin) replyBindingText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text(text))
	return sdk.Stop, err
}

func (p *plugin) replyBindingAt(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.At(c.Event.UserID), sdk.Text(text))
	return sdk.Stop, err
}

package logier

// origin.go keeps the short-lived link between a sent fortune/sign card and the
// unscaled background picture it used. Each plugin resolves the receipt through
// its own scoped KVStore: the message key carries the bot account and message
// id, and the image key carries a content hash. No key is shared between
// logier.jrys and logier.sign, so a command handled by one plugin can never read
// the other plugin's bytes directly; arbitration deliberately hands the event
// to the next plugin instead.

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	originCommandText = "#查看原图"
	originPattern     = `^\s*#查看原图\s*$`

	originNoReplyText = "请引用需要查看的运势或签到卡片消息后再发送 #查看原图。"
	originEmptyText   = "该卡片当时未加载背景插画，没有原图可发。"
	originMissingText = "未找到该卡片的原图记录，可能已过期或不是运势/签到卡片。"

	// originMessageTTL and originImageTTL match the contract: one day is enough
	// for a quoted reply, and the SQLite TTL sweeper removes both layers without
	// a plugin goroutine.
	originMessageTTL = 24 * time.Hour
	originImageTTL   = 24 * time.Hour
)

// originMessageRecord is the small JSON value stored at
// origin:msg:<accountID>:<messageID>. SHA256 is empty for a card that rendered
// without a background picture, so the empty state is distinct from an expired
// or foreign message.
type originMessageRecord struct {
	Kind    string `json:"kind,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	MIME    string `json:"mime,omitempty"`
	Empty   bool   `json:"empty,omitempty"`
	GroupID int64  `json:"group_id,omitempty"`
	UserID  int64  `json:"user_id,omitempty"`
}

type originLookupState uint8

const (
	originMissing originLookupState = iota
	originFound
	originEmpty
)

func originMessageKey(accountID, messageID int64) string {
	return "origin:msg:" + strconv.FormatInt(accountID, 10) + ":" + strconv.FormatInt(messageID, 10)
}

func originImageKey(hash string) string {
	return "origin:img:" + hash
}

// storeCardOrigin is best effort by contract: the card has already been sent,
// and a closed or failed store must not turn that success into a send failure.
// The image is written first so a visible message key never points at missing
// bytes. A nil Original with no URL is an authoritative "no background" card;
// a URL without retained bytes is skipped rather than mislabelled empty.
func storeCardOrigin(ctx context.Context, c *sdk.Context, kind string, messageID int64, poster CardPoster) {
	if c == nil || c.Event == nil || c.Store == nil || messageID <= 0 {
		return
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 {
		return
	}
	groupID := c.Event.GroupID
	userID := c.Event.UserID
	if userID <= 0 {
		return
	}

	record := originMessageRecord{Kind: kind, GroupID: groupID, UserID: userID}
	original, mime := poster.originalImage()
	if len(original) == 0 {
		if strings.TrimSpace(string(poster.URL)) != "" {
			// The card did have a picture but this path did not retain its
			// bytes. Do not claim "no illustration"; leave no record so the
			// lookup reports an expired/missing receipt instead.
			return
		}
		record.Empty = true
	} else {
		normalised, normalisedMIME, err := illustrationOriginalBytes(Illustration{Data: original, MIME: mime})
		if err != nil || len(normalised) == 0 {
			return
		}
		original, mime = normalised, normalisedMIME
		if len(original) > illustrationOriginalMaxBytes {
			return
		}
		record.SHA256 = illustrationKey(original)
		record.MIME = mime
		if err := c.Store.Set(ctx, originImageKey(record.SHA256), original, originImageTTL); err != nil {
			return
		}
	}

	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	_ = c.Store.Set(ctx, originMessageKey(accountID, messageID), encoded, originMessageTTL)
}

// loadOrigin looks up one plugin's own receipt. Scope is checked before the
// empty marker or the image bytes are exposed, so a forwarded message id from
// another group/private chat cannot probe whether that card existed.
func loadOrigin(ctx context.Context, c *sdk.Context) (originLookupState, []byte, string) {
	if c == nil || c.Event == nil || c.Store == nil {
		return originMissing, nil, ""
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 {
		return originMissing, nil, ""
	}
	targetID, ok := sdk.ReplyTargetID(c.Event)
	if !ok || targetID <= 0 {
		return originMissing, nil, ""
	}
	encoded, err := c.Store.Get(ctx, originMessageKey(accountID, targetID))
	if err != nil {
		return originMissing, nil, ""
	}
	var record originMessageRecord
	if err := json.Unmarshal(encoded, &record); err != nil {
		return originMissing, nil, ""
	}
	if !originScopeMatches(record, c.Event) {
		return originMissing, nil, ""
	}
	if record.Empty {
		return originEmpty, nil, ""
	}
	if !validOriginHash(record.SHA256) {
		return originMissing, nil, ""
	}
	original, err := c.Store.Get(ctx, originImageKey(record.SHA256))
	if err != nil || len(original) == 0 || len(original) > illustrationOriginalMaxBytes {
		return originMissing, nil, ""
	}
	return originFound, original, record.MIME
}

// originScopeMatches treats a group card as visible to that group only, and a
// private card as visible to the same private chat only. A forwarded message id
// from another group, or a different private peer, is indistinguishable from an
// expired receipt.
func originScopeMatches(record originMessageRecord, event *sdk.Event) bool {
	if event == nil || event.UserID <= 0 {
		return false
	}
	if event.GroupID > 0 {
		return record.GroupID == event.GroupID
	}
	return record.GroupID == 0 && record.UserID == event.UserID
}

func validOriginHash(hash string) bool {
	if len(hash) != sha256HexLength {
		return false
	}
	for _, r := range hash {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// canYieldOrigin implements the jrys 31 -> sign 32 handoff without sharing
// storage. ClaimsText ignores the caller itself. If another plugin claims the
// command and no higher-priority owner exists, the claimant is later in the
// chain, so Next is safe. At the tail (or when only a higher-priority owner
// exists) the command must answer definitively.
func canYieldOrigin(c *sdk.Context) bool {
	if c == nil || c.Commands == nil {
		return false
	}
	return c.Commands.ClaimsText(originCommandText) && !c.Commands.ClaimsHigherPriority(originCommandText)
}

const originHandledTTL = 2 * time.Minute

type originHandledKey struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	MessageID int64
}

var originHandledCommands = struct {
	sync.Mutex
	expires map[originHandledKey]time.Time
}{expires: map[originHandledKey]time.Time{}}

// originCommandHandled reports whether an earlier plugin in this dispatch chain
// already answered the same command message. It is intentionally limited to
// manager-built contexts: direct unit tests have Commands == nil, and the marker
// is not part of durable storage. Message ids are unique per account, so two
// independent command messages can never suppress each other.
func originCommandHandled(c *sdk.Context) bool {
	key, ok := originHandledKeyFor(c)
	if !ok {
		return false
	}
	now := time.Now()
	originHandledCommands.Lock()
	defer originHandledCommands.Unlock()
	for stale, expires := range originHandledCommands.expires {
		if !expires.After(now) {
			delete(originHandledCommands.expires, stale)
		}
	}
	expires, found := originHandledCommands.expires[key]
	return found && expires.After(now)
}

func markOriginCommandHandled(c *sdk.Context) {
	key, ok := originHandledKeyFor(c)
	if !ok {
		return
	}
	originHandledCommands.Lock()
	originHandledCommands.expires[key] = time.Now().Add(originHandledTTL)
	originHandledCommands.Unlock()
}

func originHandledKeyFor(c *sdk.Context) (originHandledKey, bool) {
	if c == nil || c.Event == nil || c.Commands == nil || c.Event.MessageID <= 0 {
		return originHandledKey{}, false
	}
	accountID := c.Runtime.AccountID
	if accountID == 0 {
		accountID = c.Event.SelfID
	}
	if accountID <= 0 || c.Event.UserID <= 0 {
		return originHandledKey{}, false
	}
	return originHandledKey{
		AccountID: accountID,
		GroupID:   c.Event.GroupID,
		UserID:    c.Event.UserID,
		MessageID: c.Event.MessageID,
	}, true
}

func handleCardOriginCommand(ctx context.Context, c *sdk.Context, enabled bool) (sdk.Result, error) {
	if c == nil || c.Event == nil || !enabled {
		return sdk.Next, nil
	}
	// sdk.Stop only ends the current plugin's rule loop; sign still receives the
	// same event after jrys answers. This short-lived, in-process marker is not a
	// KV key and never carries image bytes: it only prevents the second plugin in
	// the same dispatch chain from appending a contradictory "not found" reply.
	if originCommandHandled(c) {
		return sdk.Next, nil
	}
	if _, ok := sdk.ReplyTargetID(c.Event); !ok {
		result, err := replyOriginText(ctx, c, originNoReplyText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	}
	state, original, mime := loadOrigin(ctx, c)
	switch state {
	case originFound:
		result, err := replyOriginImage(ctx, c, original, mime)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	case originEmpty:
		result, err := replyOriginText(ctx, c, originEmptyText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	default:
		if canYieldOrigin(c) {
			return sdk.Next, nil
		}
		result, err := replyOriginText(ctx, c, originMissingText)
		if err == nil {
			markOriginCommandHandled(c)
		}
		return result, err
	}
}

func replyOriginText(ctx context.Context, c *sdk.Context, text string) (sdk.Result, error) {
	_, err := c.Reply(ctx, cardSegments(c.Event, sdk.Text(text))...)
	return sdk.Stop, err
}

func replyOriginImage(ctx context.Context, c *sdk.Context, original []byte, mime string) (sdk.Result, error) {
	if len(original) == 0 || len(original) > sdk.MaxRenderImageBytes {
		return replyOriginText(ctx, c, originMissingText)
	}
	segment := sdk.ImagePNG(original)
	if strings.EqualFold(mime, "image/jpeg") || strings.EqualFold(mime, "image/jpg") {
		segment = sdk.ImageJPEG(original)
	}
	_, err := c.Reply(ctx, cardSegments(c.Event, segment)...)
	return sdk.Stop, err
}

// originalImage returns the unscaled bytes captured on the poster. Illustration
// JPEG paths populate both fields; a manually constructed poster without them
// falls back to no bytes so the caller can distinguish "no picture" from
// "picture but no retained receipt".
func (p CardPoster) originalImage() ([]byte, string) {
	if len(p.Original) == 0 {
		return nil, ""
	}
	return p.Original, p.OriginalMIME
}

// sha256HexLength is the only hash shape accepted from the message record.
const sha256HexLength = 64

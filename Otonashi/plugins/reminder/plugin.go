// Package reminder delivers a bounded personal reminder in the originating chat.
package reminder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "reminder"
const indexKey = "pending:index"
const limit = 128
const tick = 5 * time.Second
const itemTTL = 25 * time.Hour
const leaseSeconds = 30
const retryDelaySeconds = 15
const maxAttempts = 3
const staleAfterSeconds = 300
const deliverBudget = 4 * time.Second
const deliverBatch = 8
const help = "【个人提醒】\n发送 #1小时30分后提醒 开会\n支持 5 秒至 24 小时，每个会话每人一条。\n#我的提醒 · #取消提醒"

type plugin struct{ now func() time.Time }

func New() sdk.Plugin { return plugin{now: time.Now} }
func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: "1.0.0", Priority: 42, Description: "当前会话的个人提醒", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage}}
}
func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "当前会话的个人提醒",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}
func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }
func (p plugin) Register(r sdk.Router) error {
	if err := r.Rule(sdk.Rule{ID: "reminder.manage", Event: "message", Pattern: `^[#/](?:提醒帮助|我的提醒|取消提醒|[0-9小时分秒钟个]+后提醒.*)$`, Permission: sdk.PermissionAll, Description: "添加、查看或取消提醒"}, p.handle); err != nil {
		return err
	}
	return r.Task(sdk.Task{ID: "reminder.deliver", Every: tick}, p.deliver)
}

func enabled(view sdk.ConfigView) bool {
	if view == nil {
		return true
	}
	raw, ok := view.Get("enabled")
	if !ok {
		return true
	}
	var on bool
	if err := json.Unmarshal(raw, &on); err != nil {
		return true
	}
	return on
}

var part = regexp.MustCompile(`^([0-9]{1,5})(个小时|小时|时|分钟|分|秒钟|秒)`)

func parse(text string) (time.Duration, string, bool) {
	head, content, ok := strings.Cut(text, "后提醒")
	content = strings.TrimSpace(content)
	if !ok || len(head) > 48 || content == "" || utf8.RuneCountInString(content) > 120 || strings.IndexFunc(content, unicode.IsControl) >= 0 {
		return 0, "", false
	}
	var d time.Duration
	prev := 24 * time.Hour
	for head != "" {
		m := part.FindStringSubmatch(head)
		if m == nil {
			return 0, "", false
		}
		head = head[len(m[0]):]
		n, _ := strconv.Atoi(m[1])
		unit := time.Second
		switch m[2] {
		case "个小时", "小时", "时":
			unit = time.Hour
		case "分钟", "分":
			unit = time.Minute
		}
		if unit >= prev {
			return 0, "", false
		}
		d += time.Duration(n) * unit
		prev = unit
	}
	return d, content, d >= tick && d <= 24*time.Hour
}

type owner struct{ Account, Group, User int64 }

// item is the per-owner body stored under its own key. It never competes with
// other users' writes; the scheduling metadata mirrors the lightweight index.
type item struct {
	Due         int64  `json:"due"`
	Text        string `json:"text"`
	Attempts    int    `json:"attempts,omitempty"`
	NextRetry   int64  `json:"next_retry,omitempty"`
	LockedUntil int64  `json:"locked_until,omitempty"`
}

// entry is the lightweight scheduler metadata kept in pending:index.
type entry struct {
	Key         string `json:"key"`
	Owner       owner  `json:"owner"`
	Due         int64  `json:"due"`
	LockedUntil int64  `json:"locked_until,omitempty"`
	Attempts    int    `json:"attempts,omitempty"`
	NextRetry   int64  `json:"next_retry,omitempty"`
}

func itemKey(o owner) string {
	return fmt.Sprintf("item:%d:%d:%d", o.Account, o.Group, o.User)
}

func loadIndex(ctx context.Context, store sdk.KVStore) ([]byte, []entry, error) {
	raw, err := store.Get(ctx, indexKey)
	if errors.Is(err, sdk.ErrKeyNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > 256<<10 {
		return nil, nil, errors.New("reminder: invalid index")
	}
	var list []entry
	if json.Unmarshal(raw, &list) != nil || len(list) > limit {
		return nil, nil, errors.New("reminder: invalid index")
	}
	for _, v := range list {
		if v.Key == "" || v.Owner.Account <= 0 || v.Owner.User <= 0 || v.Owner.Group < 0 || v.Due <= 0 || v.Attempts < 0 {
			return nil, nil, errors.New("reminder: invalid index")
		}
	}
	return raw, list, nil
}

func saveIndex(ctx context.Context, store sdk.KVStore, old []byte, list []entry) (bool, error) {
	if list == nil {
		list = []entry{}
	}
	data, err := json.Marshal(list)
	if err != nil {
		return false, err
	}
	ttl := itemTTL
	if len(list) == 0 {
		ttl = tick
	}
	return store.CompareAndSwap(ctx, indexKey, old, data, ttl)
}

func sameEntry(a, b entry) bool {
	return a.Key == b.Key && a.Owner == b.Owner && a.Due == b.Due
}

// removeEntry removes one entry matching identity (key+owner+due) with a
// bounded CAS retry loop.
func removeEntry(ctx context.Context, store sdk.KVStore, match entry) error {
	for range 8 {
		old, list, err := loadIndex(ctx, store)
		if err != nil {
			return err
		}
		out := make([]entry, 0, len(list))
		found := false
		for _, v := range list {
			if sameEntry(v, match) {
				found = true
				continue
			}
			out = append(out, v)
		}
		if !found {
			return nil
		}
		ok, err := saveIndex(ctx, store, old, out)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errors.New("reminder: index conflict")
}

// mutateEntry updates one entry matching identity with a bounded CAS retry loop.
func mutateEntry(ctx context.Context, store sdk.KVStore, match entry, fn func(*entry)) error {
	for range 8 {
		old, list, err := loadIndex(ctx, store)
		if err != nil {
			return err
		}
		found := false
		for i := range list {
			if sameEntry(list[i], match) {
				fn(&list[i])
				found = true
				break
			}
		}
		if !found {
			return nil
		}
		ok, err := saveIndex(ctx, store, old, list)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return errors.New("reminder: index conflict")
}

// writeItem stores the body after the index slot was reserved. The item key is
// owned by one user, so a stale leftover is overwritten with CAS.
func writeItem(ctx context.Context, store sdk.KVStore, key string, body []byte) (bool, error) {
	for range 4 {
		ok, err := store.CompareAndSwap(ctx, key, nil, body, itemTTL)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
		raw, err := store.Get(ctx, key)
		if errors.Is(err, sdk.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		ok, err = store.CompareAndSwap(ctx, key, raw, body, itemTTL)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

func (p plugin) clock() func() time.Time {
	if p.now != nil {
		return p.now
	}
	return time.Now
}

func (p plugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !enabled(c.Config) {
		return sdk.Next, nil
	}
	text := pluginkit.CommandText(c.Event)
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	cmd := strings.TrimLeft(text, "#/")
	who := owner{c.Runtime.AccountID, c.Event.GroupID, c.Event.UserID}
	if who.Account <= 0 || who.User <= 0 || who.Group < 0 || c.Event.MessageType == "group" && who.Group == 0 || c.Event.MessageType == "private" && who.Group != 0 {
		return sdk.Next, nil
	}
	if cmd == "提醒帮助" {
		return pluginkit.ReplyText(ctx, c, help)
	}
	d, content, valid := parse(cmd)
	if cmd != "我的提醒" && cmd != "取消提醒" && !valid {
		return pluginkit.ReplyText(ctx, c, help+"\n提醒正文限 120 字。")
	}
	now := p.clock()()

	if cmd == "我的提醒" {
		_, list, err := loadIndex(ctx, c.Store)
		if err != nil {
			return sdk.Stop, err
		}
		for _, v := range list {
			if v.Owner != who {
				continue
			}
			raw, err := c.Store.Get(ctx, v.Key)
			if err != nil {
				if errors.Is(err, sdk.ErrKeyNotFound) {
					_ = removeEntry(ctx, c.Store, v)
					return pluginkit.ReplyText(ctx, c, "当前会话没有待办提醒。")
				}
				return sdk.Stop, err
			}
			var body item
			if json.Unmarshal(raw, &body) != nil || body.Text == "" {
				_ = removeEntry(ctx, c.Store, v)
				return pluginkit.ReplyText(ctx, c, "当前会话没有待办提醒。")
			}
			return pluginkit.ReplyText(ctx, c, fmt.Sprintf("【个人提醒】%s\n%s", time.Unix(v.Due, 0).In(now.Location()).Format("01-02 15:04:05"), body.Text))
		}
		return pluginkit.ReplyText(ctx, c, "当前会话没有待办提醒。")
	}

	if cmd == "取消提醒" {
		for range 4 {
			old, list, err := loadIndex(ctx, c.Store)
			if err != nil {
				return sdk.Stop, err
			}
			index := -1
			for i, v := range list {
				if v.Owner == who {
					index = i
					break
				}
			}
			if index < 0 {
				return pluginkit.ReplyText(ctx, c, "当前会话没有待办提醒。")
			}
			removed := list[index]
			next := append(append([]entry{}, list[:index]...), list[index+1:]...)
			ok, err := saveIndex(ctx, c.Store, old, next)
			if err != nil {
				return sdk.Stop, err
			}
			if ok {
				_ = c.Store.Delete(ctx, removed.Key)
				return pluginkit.ReplyText(ctx, c, "已取消当前会话的提醒。")
			}
		}
		return pluginkit.ReplyText(ctx, c, "提醒列表刚刚有变化，请稍后再试。")
	}

	// New reminder: reserve the lightweight index slot first, then write the
	// body key. If the body write fails the reservation is rolled back; a
	// crash between the two steps leaves an entry whose missing body deliver
	// cleans up.
	for range 4 {
		old, list, err := loadIndex(ctx, c.Store)
		if err != nil {
			return sdk.Stop, err
		}
		for _, v := range list {
			if v.Owner == who {
				return pluginkit.ReplyText(ctx, c, "已有一条提醒，发送 #我的提醒 查看，或先 #取消提醒。")
			}
		}
		if len(list) >= limit {
			return pluginkit.ReplyText(ctx, c, "提醒已排满，请稍后再试。")
		}
		due := now.Add(d + time.Second - 1).Truncate(time.Second)
		key := itemKey(who)
		reservation := entry{Key: key, Owner: who, Due: due.Unix()}
		next := append(append([]entry{}, list...), reservation)
		ok, err := saveIndex(ctx, c.Store, old, next)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			continue
		}
		body, err := json.Marshal(item{Due: reservation.Due, Text: content})
		if err != nil {
			return sdk.Stop, err
		}
		written, err := writeItem(ctx, c.Store, key, body)
		if err != nil {
			_ = removeEntry(ctx, c.Store, reservation)
			return sdk.Stop, err
		}
		if !written {
			_ = removeEntry(ctx, c.Store, reservation)
			return pluginkit.ReplyText(ctx, c, "提醒列表刚刚有变化，请稍后再试。")
		}
		return pluginkit.ReplyText(ctx, c, "已记下，将在 "+due.Format("01-02 15:04:05")+" 左右提醒你。")
	}
	return pluginkit.ReplyText(ctx, c, "提醒列表刚刚有变化，请稍后再试。")
}

// deliver claims one due entry with a 30-second CAS lease before sending. The
// body stays stored until delivery succeeds; a transient send failure schedules
// a retry instead of dropping the reminder or blocking other recipients.
func (p plugin) deliver(ctx context.Context, t *sdk.TaskContext) error {
	if t == nil || t.Store == nil || t.Sender == nil {
		return nil
	}
	if !enabled(t.Config) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, deliverBudget)
	defer cancel()
	clock := p.clock()
	processed := 0
	for attempts := 0; processed < deliverBatch && attempts < deliverBatch*4; attempts++ {
		if ctx.Err() != nil {
			return nil
		}
		now := clock().Unix()
		old, list, err := loadIndex(ctx, t.Store)
		if err != nil {
			return err
		}
		idx := -1
		for i, v := range list {
			if v.Due <= now && (v.NextRetry == 0 || v.NextRetry <= now) && v.LockedUntil <= now {
				if idx < 0 || v.Due < list[idx].Due {
					idx = i
				}
			}
		}
		if idx < 0 {
			return nil
		}
		claimed := list[idx]
		claimList := append([]entry{}, list...)
		claimList[idx].LockedUntil = now + leaseSeconds
		ok, err := saveIndex(ctx, t.Store, old, claimList)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		processed++

		raw, err := t.Store.Get(ctx, claimed.Key)
		if errors.Is(err, sdk.ErrKeyNotFound) {
			_ = removeEntry(ctx, t.Store, claimed)
			continue
		}
		if err != nil {
			return err
		}
		var body item
		if json.Unmarshal(raw, &body) != nil || body.Text == "" || body.Due != claimed.Due {
			_ = removeEntry(ctx, t.Store, claimed)
			_ = t.Store.Delete(ctx, claimed.Key)
			continue
		}
		due := claimed.Due
		if due < now-staleAfterSeconds {
			_ = removeEntry(ctx, t.Store, claimed)
			_ = t.Store.Delete(ctx, claimed.Key)
			continue
		}
		o := claimed.Owner
		if o.Account <= 0 || o.User <= 0 || o.Group < 0 {
			_ = removeEntry(ctx, t.Store, claimed)
			_ = t.Store.Delete(ctx, claimed.Key)
			continue
		}
		msg := sdk.Outgoing{AccountID: o.Account, MessageType: "private", UserID: o.User, Message: []sdk.Segment{sdk.Text("【提醒】" + body.Text)}}
		if o.Group > 0 {
			msg.MessageType = "group"
			msg.GroupID = o.Group
			msg.UserID = 0
			msg.Message = append([]sdk.Segment{sdk.At(o.User)}, msg.Message...)
		}
		if _, sendErr := t.Sender.SendMessage(ctx, msg); sendErr != nil {
			if claimed.Attempts < maxAttempts && due >= now-staleAfterSeconds {
				attempt := claimed.Attempts + 1
				_ = mutateEntry(ctx, t.Store, claimed, func(e *entry) {
					e.Attempts = attempt
					e.NextRetry = now + retryDelaySeconds
					e.LockedUntil = 0
				})
				slog.Warn("reminder delivery failed; retry scheduled", "plugin", PluginID, "attempt", attempt)
			} else {
				_ = removeEntry(ctx, t.Store, claimed)
				_ = t.Store.Delete(ctx, claimed.Key)
				slog.Warn("reminder delivery dropped after retries", "plugin", PluginID, "attempts", claimed.Attempts)
			}
			continue
		}
		if err := removeEntry(ctx, t.Store, claimed); err != nil {
			slog.Warn("reminder delivered but index cleanup deferred", "plugin", PluginID)
		}
		_ = t.Store.Delete(ctx, claimed.Key)
	}
	return nil
}

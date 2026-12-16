package yenai

import (
	"context"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// NewAssistant builds the notification, assistant, request-ledger and
// member-snapshot slice with no injected dependencies. It never performs
// network I/O and keeps the gradient-only help card.
func NewAssistant() sdk.Plugin { return NewAssistantWithOptions(AssistantOptions{}) }

// NewAssistantWithOptions is the additive constructor: the zero options value
// is exactly NewAssistant(). The optional backdrop closure is supplied by the
// composition root from the shared illustration provider.
func NewAssistantWithOptions(options AssistantOptions) sdk.Plugin {
	return &assistantPlugin{options: options, heroes: newHelpHeroCache(options.Now), groupNames: newRecallGroupNameCache()}
}

// NewNSFW builds the default-off adult content slice. All outbound traffic is
// explicit-command only and passes through the policy client in net.go.
func NewNSFW() sdk.Plugin { return newNSFWPlugin() }

type assistantPlugin struct {
	options    AssistantOptions
	heroes     *helpHeroCache
	groupNames *recallGroupNameCache
}

func (p *assistantPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:          AssistantID,
		Version:     Version,
		Priority:    Priority,
		Description: "椰奶助手：事件通知、主动发送、申请登记与只读成员查询",
		Events:      []string{"message", "notice", "request"},
		Capabilities: []sdk.Capability{
			sdk.CapabilityMessages,
			sdk.CapabilityStorage,
			sdk.CapabilityRender,
		},
	}
}

func (p *assistantPlugin) Register(router sdk.Router) error {
	if err := router.Rule(sdk.Rule{
		ID:          "yenai.recall.stash",
		Event:       "message",
		Description: "暂存待撤回消息",
	}, p.stashMessage(p.handleRecallStash)); err != nil {
		return err
	}
	// Graded quoted recall for non-masters. builtin.system.recall owns the same
	// text for masters, so this rule uses a non-arbitrating wrapper.
	if err := router.Rule(sdk.Rule{
		ID:          quotedRecallRuleID,
		Event:       "message",
		Pattern:     `^#?撤回$`,
		Description: "引用撤回消息（群管撤回群消息，群友/私聊撤回机器人消息）",
	}, p.quotedRecallWrapper(p.handleQuotedRecall)); err != nil {
		return err
	}
	rules := []struct {
		id      string
		event   string
		pattern string
		desc    string
		handler sdk.HandlerFunc
	}{
		{"yenai.help", "message", `^#椰奶(?:\s*(?:帮助|help))?\s*$`, "椰奶帮助入口", p.handleHelp},
		{"yenai.send.group", "message", `^#椰奶发送群\s+(\d+)\s+([\s\S]+)$`, "向指定群发送文本", p.handleSendGroup},
		{"yenai.send.private", "message", `^#椰奶发送好友\s+(\d+)\s+([\s\S]+)$`, "向指定好友发送文本", p.handleSendPrivate},
		{"yenai.forward", "message", `^#椰奶转发\s+(群|好友)\s+(\d+)\s+([\s\S]+)$`, "向指定会话发送合并转发", p.handleForward},
		{"yenai.poke", "message", `^#椰奶戳(?:群)?\s+(\d+)(?:\s+(\d+))?\s*$`, "主动戳一戳", p.handlePoke},
		{"yenai.requests", "message", `^#椰奶申请(?:\s+(\d+))?\s*$`, "查询好友申请与群邀请登记", p.handleRequests},
		{"yenai.members", "message", `^#椰奶成员\s+(\d+)(?:\s+(\d+))?\s*$`, "只读群成员快照", p.handleMembers},
		{"yenai.member", "message", `^#椰奶成员信息\s+(\d+)\s+(\d+)\s*$`, "只读群成员详情", p.handleMember},
		{"yenai.allow.list", "message", `^#椰奶名单\s*$`, "查看助手白名单", p.handleAllowList},
		{"yenai.allow.add", "message", `^#椰奶许可\s+(用户|群)\s+(\d+)\s*$`, "添加助手白名单", p.handleAllowAdd},
		{"yenai.allow.remove", "message", `^#椰奶移除\s+(用户|群)\s+(\d+)\s*$`, "移除助手白名单", p.handleAllowRemove},
		{"yenai.notice", "notice", ``, "事件通知与申请登记", p.handleNotice},
		{"yenai.request", "request", ``, "好友申请与群邀请登记", p.handleRequest},
		// Everyday assistant tools (ADR 0026 §3/§6). Any allowed user may use
		// them, so they keep the ordinary claim gate but add no master check.
		{"yenai.tool.image_link", "message", toolImageLinkPattern, "提取图片/文件直链", p.handleImageLink},
		{"yenai.tool.face", "message", toolFacePattern, "提取 QQ 表情 ID", p.handleFace},
		{"yenai.tool.avatar", "message", toolAvatarPattern, "查看或获取头像", p.handleAvatar},
	}
	for _, rule := range rules {
		if err := router.Rule(sdk.Rule{
			ID:          rule.id,
			Event:       rule.event,
			Pattern:     rule.pattern,
			Description: rule.desc,
		}, p.claim(rule.handler)); err != nil {
			return err
		}
	}
	// #查看原图 is registered WITHOUT the claim wrapper on purpose: logier,
	// deer, memes, rconsole and miao already own the same literal at lower
	// priorities, so commandAllowed would always yield and this slice could
	// never answer its own receipt (ADR 0026 §6). The shared chain owns the
	// ordering, the "last enabled plugin" fallback and the one-reply guarantee.
	return router.Rule(sdk.Rule{
		ID:          "yenai.help.origin",
		Event:       "message",
		Pattern:     pluginkit.OriginPattern,
		Description: "查看椰奶帮助卡的背景原图",
	}, p.cardOriginCommand(p.helpOriginEnabled))
}

// cardOriginCommand is the thin, non-arbitrating wrapper shared by the help and
// state slices. It only proves the account is usable; the enabled decision stays
// with the owning slice so a plugin built without a provider never answers.
func (p *assistantPlugin) cardOriginCommand(enabled func(*sdk.Context) bool) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || accountID(c) <= 0 {
			return sdk.Next, nil
		}
		return pluginkit.HandleCardOriginCommand(ctx, c, enabled(c))
	}
}

func (p *assistantPlugin) claim(next sdk.HandlerFunc) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || accountID(c) <= 0 {
			return sdk.Next, nil
		}
		if c.Event != nil && c.Event.PostType == "message" {
			if !commandAllowed(c, messageText(c.Event)) {
				return sdk.Next, nil
			}
		}
		return next(ctx, c)
	}
}

func (p *assistantPlugin) stashMessage(next sdk.HandlerFunc) sdk.HandlerFunc {
	return func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || accountID(c) <= 0 || c.Event.PostType != "message" {
			return sdk.Next, nil
		}
		return next(ctx, c)
	}
}

func (p *assistantPlugin) Start(context.Context) error { return nil }

// now returns the injected clock or the wall clock. It is safe on a zero-value
// plugin, which the package tests construct directly.
func (p *assistantPlugin) now() time.Time {
	if p != nil && p.options.Now != nil {
		return p.options.Now()
	}
	return time.Now()
}

// location returns the injected time zone or the host's local zone. Nil keeps
// the historical behaviour; contract replay injects UTC so notice texts are
// machine-independent (ADR 0026 §3).
func (p *assistantPlugin) location() *time.Location {
	if p != nil && p.options.Location != nil {
		return p.options.Location
	}
	return time.Local
}

func (p *assistantPlugin) Stop(context.Context) error {
	if p.heroes != nil {
		p.heroes.clear()
	}
	if p.groupNames != nil {
		p.groupNames.clear()
	}
	return nil
}

func (p *assistantPlugin) ConfigSchema() sdk.ConfigSchema { return assistantSchema() }

func (p *assistantPlugin) handleHelp(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.renderHelp(ctx, c, helpTemplate())
}

func (p *assistantPlugin) handleSendGroup(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.sendText(ctx, c, "group")
}

func (p *assistantPlugin) handleSendPrivate(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	return p.sendText(ctx, c, "private")
}

func (p *assistantPlugin) sendText(ctx context.Context, c *sdk.Context, kind string) (sdk.Result, error) {
	if !isMaster(c) && !p.isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有使用椰奶助手的权限。")
	}
	text := messageText(c.Event)
	re := regexpFor(kind)
	match := re.FindStringSubmatch(text)
	if len(match) < 3 {
		return replyText(ctx, c, "目标或内容不完整。")
	}
	target, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "目标 ID 必须是正整数。")
	}
	body := truncateRunes(match[2], 1000)
	if body == "" {
		return replyText(ctx, c, "发送内容不能为空。")
	}
	if _, err := sendTo(ctx, c, kind, target, sdk.Text(body)); err != nil {
		return sdk.Stop, err
	}
	return replyText(ctx, c, "已发送。")
}

func (p *assistantPlugin) handleForward(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !isMaster(c) && !p.isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有使用椰奶助手的权限。")
	}
	match := forwardPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 4 {
		return replyText(ctx, c, "转发参数不完整。")
	}
	target, ok := parsePositiveInt(match[2])
	if !ok {
		return replyText(ctx, c, "目标 ID 必须是正整数。")
	}
	kind := "group"
	if match[1] == "好友" {
		kind = "private"
	}
	body := truncateRunes(match[3], 1000)
	if body == "" {
		return replyText(ctx, c, "转发内容不能为空。")
	}
	nodes := []sdk.ForwardNode{{
		Name:    "椰奶助手",
		UserID:  accountID(c),
		Content: []sdk.Segment{sdk.Text(body)},
	}}
	out := sdk.Outgoing{MessageType: kind, AccountID: accountID(c), Message: []sdk.Segment{sdk.Forward(nodes...)}}
	if kind == "group" {
		out.GroupID = target
	} else {
		out.UserID = target
	}
	forwarder, ok := c.Sender.(sdk.ForwardSender)
	if !ok {
		return replyText(ctx, c, "当前消息后端不支持合并转发。")
	}
	if _, err := forwarder.SendForwardMessage(ctx, out); err != nil {
		return sdk.Stop, err
	}
	return replyText(ctx, c, "已发送合并转发。")
}

func (p *assistantPlugin) handlePoke(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !isMaster(c) && !p.isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有使用椰奶助手的权限。")
	}
	matches := pokePattern.FindStringSubmatch(messageText(c.Event))
	if len(matches) < 2 {
		return replyText(ctx, c, "戳一戳目标缺失。")
	}
	first, ok := parsePositiveInt(matches[1])
	if !ok {
		return replyText(ctx, c, "目标 ID 必须是正整数。")
	}
	var groupID, userID int64
	if len(matches) >= 3 && matches[2] != "" {
		groupID = first
		userID, ok = parsePositiveInt(matches[2])
	} else {
		userID = first
		if c.Event != nil {
			groupID = c.Event.GroupID
		}
	}
	if !ok || !validID(userID) {
		return replyText(ctx, c, "目标 ID 必须是正整数。")
	}
	poke := sdk.Poke{UserID: userID, GroupID: groupID, AccountID: accountID(c)}
	poker, ok := c.Sender.(sdk.PokeSender)
	if !ok {
		return replyText(ctx, c, "当前消息后端不支持主动戳一戳。")
	}
	if err := poker.SendPoke(ctx, poke); err != nil {
		return sdk.Stop, err
	}
	return replyText(ctx, c, "已戳一戳。")
}

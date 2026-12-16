// Package sdk contains the stable contract exposed to Go plugins.
package sdk

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotRunning = errors.New("plugin runtime is not running")
	// ErrCapabilityRequired reports an action that needs a capability the
	// plugin did not declare. Deletion and read-only queries are the current
	// users; sending stays available for plugins written before the capability
	// was enforced.
	ErrCapabilityRequired = errors.New("plugin capability not declared")
	// ErrQueryUnavailable reports a read-only query when the core has no
	// adapter query backend injected. It is distinct from ErrNotRunning so a
	// plugin can tell "this deployment cannot answer queries" from "my plugin
	// generation has stopped".
	ErrQueryUnavailable = errors.New("plugin query backend is unavailable")
)

// Capability is a named permission requested by a plugin.
type Capability string

const (
	CapabilityMessages Capability = "messages"
	CapabilityRender   Capability = "render"
	// CapabilityStorage grants access to the plugin-scoped key/value store.
	// Context.Store and TaskContext.Store are nil without this declaration.
	CapabilityStorage Capability = "storage"
	// CapabilityWebpage grants external webpage inspection. It is separate
	// from CapabilityRender: card rendering stays on the offline egress policy.
	CapabilityWebpage Capability = "webpage"
)

// Policy controls which plugin capabilities and event subjects may run.
// Empty allow lists mean unrestricted access; deny lists take precedence.
type Policy struct {
	// Masters maps an account id to its trusted owner user ids.
	Masters             map[int64][]int64
	AllowedCapabilities []Capability
	AllowUsers          []int64
	DenyUsers           []int64
	AllowGroups         []int64
	DenyGroups          []int64
	Cooldown            time.Duration
}

// Descriptor identifies a plugin and controls its dispatch order.
// Description is optional human-readable metadata used by the built-in help
// menu; it is never interpreted as a command or exposed to protocol peers.
type Descriptor struct {
	ID           string
	Version      string
	Priority     int
	Description  string
	Events       []string
	Capabilities []Capability
}

// Plugin is the lifecycle contract for an in-process plugin.
type Plugin interface {
	Descriptor() Descriptor
	Register(Router) error
	Start(context.Context) error
	Stop(context.Context) error
}

// CommandArbiter answers read-only collision questions against static message
// rules. It never invokes another handler, provider, or configuration read.
// ClaimsText and ClaimsLiteral report any other plugin's registered message
// rule, which is the conservative collision test used by operator-configured
// literal commands: sdk.Stop is plugin-local, so even a later slice can produce
// a second reply. ClaimsHigherPriority reports only rules that run before the
// asking plugin (smaller Priority first; equal priorities follow registration
// order), which is the test a built-in slice uses to yield to an owner that
// already handled the same text. The answer is live, so a dynamic Load reserves
// a literal immediately and an Unload releases it.
type CommandArbiter interface {
	ClaimsText(text string) bool
	ClaimsLiteral(command string) bool
	ClaimsHigherPriority(text string) bool
}

// Router collects rules, an optional accept hook, and tasks during Register.
type Router interface {
	Rule(Rule, HandlerFunc) error
	Accept(AcceptFunc) error
	Task(Task, TaskFunc) error
}

// Task runs once in the background when Every is zero, or at the given
// interval. The first periodic invocation runs after one interval. Each task
// runs serially and must return when its context is canceled.
type Task struct {
	ID    string
	Every time.Duration
}

type TaskFunc func(context.Context, *TaskContext) error

type TaskContext struct {
	PluginID string
	Sender   Sender
	// Commands answers read-only command-collision questions against rules
	// registered by plugins that run before this one. It is nil only when the
	// context was built outside a plugin manager (for example, a unit test).
	Commands CommandArbiter
	// Query is always non-nil; calls fail with ErrNotRunning,
	// ErrCapabilityRequired, or ErrQueryUnavailable when they cannot be served.
	Query Querier
	// Render is always non-nil; calls fail with ErrNotRunning,
	// ErrCapabilityRequired, or ErrRenderUnavailable when they cannot be served.
	Render Renderer
	// Webpage is always non-nil; calls fail with ErrNotRunning,
	// ErrCapabilityRequired, or ErrWebpageUnavailable/Disabled when they cannot
	// be served.
	Webpage WebpageInspector
	// Store is nil unless the plugin declares CapabilityStorage.
	Store  KVStore
	Config ConfigView
}

// RegexEngine identifies the regular expression implementation used by a rule.
type RegexEngine uint8

const (
	RegexRE2 RegexEngine = iota
)

// Rule describes one event matching rule.
//
// Event uses "<post_type>" or "<post_type>.<sub_kind>", optionally followed by
// a third "<sub_type>" segment. For messages sub_kind is message_type
// ("message.group"); for other categories it is notice_type, request_type or
// meta_event_type ("notice.group_increase", "request.friend",
// "meta_event.heartbeat"). An empty Event matches every event; a value that is
// only whitespace is rejected at registration instead of being treated as the
// wildcard. Pattern only applies to message events and is evaluated against
// concatenated text segments.
//
// Engine selects the regex implementation. Its zero value, RegexRE2, is the
// default and the only supported engine; registration rejects every other
// value with an error, so an unknown engine never silently falls back to RE2.
// Pattern is compiled and matched by the selected engine at registration and
// dispatch time respectively.
type Rule struct {
	ID         string
	Event      string
	Pattern    string
	Engine     RegexEngine
	Cooldown   time.Duration
	Permission Permission
	// Description is optional human-readable help metadata. It is not used for
	// matching, permission decisions, or dispatch; an empty value lets the help
	// menu fall back to the rule id.
	Description string
}

// Result controls whether the next rule in the current plugin is evaluated.
type Result uint8

const (
	Stop Result = iota
	Next
)

// HandlerFunc handles a matched rule.
type HandlerFunc func(context.Context, *Context) (Result, error)

// Context contains the event and capabilities available to a handler.
type Context struct {
	Event  *Event
	Sender Sender
	// Commands answers read-only command-collision questions against rules
	// registered by plugins that run before this one. It is nil only when the
	// context was built outside a plugin manager (for example, a unit test).
	Commands CommandArbiter
	// Query is always non-nil; calls fail with ErrNotRunning,
	// ErrCapabilityRequired, or ErrQueryUnavailable when they cannot be served.
	Query Querier
	// Render is always non-nil; calls fail with ErrNotRunning,
	// ErrCapabilityRequired, or ErrRenderUnavailable when they cannot be served.
	Render      Renderer
	Webpage     WebpageInspector
	Runtime     RuntimeContext
	Session     Session
	Permissions Permissions
	// Store is nil unless the plugin declares CapabilityStorage.
	Store  KVStore
	Config ConfigView
}

// Session registers a one-shot continuation for the next message from the
// same account, user, message type, and group, scoped to this plugin. Set
// replaces an existing continuation; timeouts must be positive. A continuation
// runs before accepts and rules: Stop skips this plugin's accept and rules,
// Next falls through. Other plugins still receive the event.
// Expired sessions and all sessions at shutdown are discarded.
type Session interface {
	Set(timeout time.Duration, handler HandlerFunc) error
	Clear()
}

// Reply sends a message to the current private conversation or group.
//
// Message events carry message_type ("private" or "group"). Notice events such
// as a poke or a group-increase notice do not: their message_type is an empty
// string, and only group_id/user_id identify the conversation. For those the
// target is inferred from the identifiers — group_id first, then user_id.
func (c *Context) Reply(ctx context.Context, segments ...Segment) (SendResult, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return SendResult{}, errors.New("reply requires an event and message sender")
	}
	outgoing, err := c.replyTarget()
	if err != nil {
		return SendResult{}, err
	}
	outgoing.Message = segments
	return c.Sender.SendMessage(ctx, outgoing)
}

// SendForward sends a merged forward message to the current conversation. It
// maps to OneBot v11 send_forward_msg and requires the optional ForwardSender
// capability on the installed adapter.
func (c *Context) SendForward(ctx context.Context, nodes ...ForwardNode) (SendResult, error) {
	if c == nil || c.Event == nil || c.Sender == nil {
		return SendResult{}, errors.New("forward requires an event and message sender")
	}
	if len(nodes) == 0 {
		return SendResult{}, errors.New("forward requires at least one node")
	}
	sender, ok := c.Sender.(ForwardSender)
	if !ok {
		return SendResult{}, errors.New("message sender does not support forward messages")
	}
	outgoing, err := c.replyTarget()
	if err != nil {
		return SendResult{}, err
	}
	outgoing.AccountID = c.Runtime.AccountID
	outgoing.Message = []Segment{Forward(nodes...)}
	return sender.SendForwardMessage(ctx, outgoing)
}

// SendPoke sends a proactive poke to userID in the current conversation. A
// group event targets its group; a private event leaves group_id unset.
func (c *Context) SendPoke(ctx context.Context, userID int64) error {
	if c == nil || c.Event == nil || c.Sender == nil {
		return errors.New("poke requires an event and message sender")
	}
	if userID <= 0 {
		return errors.New("poke requires a positive user id")
	}
	sender, ok := c.Sender.(PokeSender)
	if !ok {
		return errors.New("message sender does not support poke")
	}
	target := Poke{UserID: userID, GroupID: c.Event.GroupID, AccountID: c.Runtime.AccountID}
	return sender.SendPoke(ctx, target)
}

// replyTarget resolves the event's conversation into the message routing
// fields shared by Reply and SendForward. It does not attach message content.
func (c *Context) replyTarget() (Outgoing, error) {
	messageType := c.Event.MessageType
	if messageType == "" {
		switch {
		case c.Event.GroupID > 0:
			messageType = "group"
		case c.Event.UserID > 0:
			messageType = "private"
		default:
			return Outgoing{}, errors.New("reply requires a private or group message")
		}
	}
	outgoing := Outgoing{MessageType: messageType}
	switch messageType {
	case "private":
		if c.Event.UserID <= 0 {
			return Outgoing{}, errors.New("reply requires a positive user id")
		}
		outgoing.UserID = c.Event.UserID
	case "group":
		if c.Event.GroupID <= 0 {
			return Outgoing{}, errors.New("reply requires a positive group id")
		}
		outgoing.GroupID = c.Event.GroupID
	default:
		return Outgoing{}, errors.New("reply requires a private or group message")
	}
	outgoing.AccountID = c.Runtime.AccountID
	return outgoing, nil
}

// Recall deletes a message the bot sent earlier. Deletion is a destructive
// action: the core only forwards it when the plugin declared CapabilityMessages
// and its runtime generation is still alive; otherwise the returned error wraps
// ErrCapabilityRequired or ErrNotRunning.
func (c *Context) Recall(ctx context.Context, messageID int64) error {
	if c == nil || c.Sender == nil {
		return errors.New("recall requires a message sender")
	}
	if messageID <= 0 {
		return errors.New("recall requires a positive message id")
	}
	return c.Sender.DeleteMessage(ctx, messageID)
}

// RuntimeContext provides stable account, subject, and message identifiers
// without requiring plugins to reconstruct them from protocol fields.
type RuntimeContext struct {
	AccountID   int64
	UserID      int64
	GroupID     int64
	MessageID   int64
	MessageType string
	SubType     string
	// DispatchID 是同一次 Manager.HandleEvent 调用中所有插件共享的进程内
	// 不透明标识；协议 message_id 为零时，事件内协调仍能区分不同事件。
	DispatchID uint64
}

// Event is the public, protocol-neutral event shape exposed to plugins.
type Event struct {
	Time          int64
	SelfID        int64
	PostType      string
	MessageType   string
	SubType       string
	MessageID     int64
	UserID        int64
	GroupID       int64
	Message       []Segment
	Sender        SenderInfo
	NoticeType    string
	RequestType   string
	MetaEventType string
	TargetID      int64
	OperatorID    int64
	Flag          string
	Comment       string
	Interval      int64
	// Duration is the notice-level duration in seconds (group_ban mute length).
	Duration int64
	Status   map[string]any
}

// SenderInfo contains the sender fields common to message events.
type SenderInfo struct {
	UserID   int64
	Nickname string
	Card     string
	CardOld  string
	Sex      string
	Age      int
	Role     string
}

// Segment is an open message segment. Unknown segment types remain available.
type Segment struct {
	Type string
	Data map[string]any
}

// Outgoing is a message sent by a plugin.
//
// AccountID optionally selects the OneBot account that should carry the
// message. Zero keeps the historical behaviour: an event-scoped sender uses
// the account bound to Context.Runtime.AccountID, and a task or other
// accountless sender uses the application's configured default account. A
// non-zero value explicitly routes to that account and fails with a routing
// error when it is unknown or offline.
type Outgoing struct {
	MessageType string
	UserID      int64
	GroupID     int64
	Message     []Segment
	AccountID   int64
}

// SendResult contains the protocol message identifier returned by the adapter.
type SendResult struct {
	MessageID int64
}

// ForwardNode is one card inside a merged forward message. UserID is sent as
// the OneBot node uin, Name is the display name, and Content is the node body.
type ForwardNode struct {
	Name    string
	UserID  int64
	Time    int64
	Content []Segment
}

// Poke identifies a proactive send_poke target. GroupID is zero for a private
// conversation and positive for a group conversation.
type Poke struct {
	UserID    int64
	GroupID   int64
	AccountID int64
}

// Sender sends a message through the configured adapter.
type Sender interface {
	SendMessage(context.Context, Outgoing) (SendResult, error)
	// DeleteMessage recalls a message by its adapter message id (delete_msg).
	DeleteMessage(context.Context, int64) error
}

// ForwardSender is the optional merged-forward extension. It stays separate
// from Sender so existing plugin-side test doubles keep compiling.
type ForwardSender interface {
	SendForwardMessage(context.Context, Outgoing) (SendResult, error)
}

// PokeSender is the optional proactive-poke extension. It stays separate from
// Sender so existing plugin-side test doubles keep compiling.
type PokeSender interface {
	SendPoke(context.Context, Poke) error
}

// Clock is reserved for deterministic time injection in later SDK revisions.
type Clock interface {
	Now() time.Time
}

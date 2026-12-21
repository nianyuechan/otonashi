package plugin

import (
	"context"
	"fmt"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// scopedSender 把适配器 Sender 绑定到某个插件的一次运行代次：
//   - 插件停止、卸载或管理器关闭后，run.ctx 已取消，任何调用返回
//     sdk.ErrNotRunning（与 Handler/Task 的代次校验同一判据）；
//   - 撤回（delete_msg）是破坏性动作，插件未声明 CapabilityMessages 时返回
//     sdk.ErrCapabilityRequired。SendMessage 不做逐调用门控：能力白名单仍在
//     注册时生效，收紧发送需要单独的破坏性变更（见 ADR 0008）。
type scopedSender struct {
	sender   message.Sender
	run      *pluginRun
	pluginID string
	messages bool
	// accountID is the account bound to an event-scoped Context. It is zero for
	// TaskContext and other accountless senders, where AccountID in Outgoing (or
	// the application's default account) decides the route.
	accountID int64
}

func (s scopedSender) SendMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if err := s.checkAlive(); err != nil {
		return sdk.SendResult{}, err
	}
	if s.sender == nil {
		return sdk.SendResult{}, fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return sdk.SendResult{}, err
	}
	defer cleanup()
	accountID := outgoing.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	segments := make([]message.Segment, len(outgoing.Message))
	for i, segment := range outgoing.Message {
		segments[i] = message.Segment{Type: segment.Type, Data: segment.Data}
	}
	wire := message.Outgoing{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Message:     segments,
		AccountID:   accountID,
	}
	var result message.Result
	if router, ok := s.sender.(message.AccountSender); ok {
		result, err = router.SendMessageForAccount(bound, accountID, wire)
	} else {
		result, err = s.sender.SendMessage(bound, wire)
	}
	if err != nil {
		return sdk.SendResult{}, err
	}
	return sdk.SendResult{MessageID: result.MessageID}, nil
}

func (s scopedSender) DeleteMessage(ctx context.Context, messageID int64) error {
	if err := s.checkAlive(); err != nil {
		return err
	}
	if !s.messages {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to delete messages",
			sdk.ErrCapabilityRequired, s.pluginID, sdk.CapabilityMessages)
	}
	if s.sender == nil {
		return fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return err
	}
	defer cleanup()
	if router, ok := s.sender.(message.AccountSender); ok {
		return router.DeleteMessageForAccount(bound, s.accountID, messageID)
	}
	return s.sender.DeleteMessage(bound, messageID)
}

func (s scopedSender) SendForwardMessage(ctx context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	if err := s.checkAlive(); err != nil {
		return sdk.SendResult{}, err
	}
	if s.sender == nil {
		return sdk.SendResult{}, fmt.Errorf("message sender is unavailable")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return sdk.SendResult{}, err
	}
	defer cleanup()
	accountID := outgoing.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	wire := message.Outgoing{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Message:     sdkSegments(outgoing.Message),
		AccountID:   accountID,
	}
	var result message.Result
	if router, ok := s.sender.(message.AccountForwardSender); ok {
		result, err = router.SendForwardMessageForAccount(bound, accountID, wire)
	} else if forward, ok := s.sender.(message.ForwardSender); ok {
		result, err = forward.SendForwardMessage(bound, wire)
	} else {
		return sdk.SendResult{}, fmt.Errorf("%w: forward messages", sdk.ErrCapabilityRequired)
	}
	if err != nil {
		return sdk.SendResult{}, err
	}
	return sdk.SendResult{MessageID: result.MessageID}, nil
}

func (s scopedSender) SendPoke(ctx context.Context, poke sdk.Poke) error {
	if err := s.checkAlive(); err != nil {
		return err
	}
	if s.sender == nil {
		return fmt.Errorf("message sender is unavailable")
	}
	if poke.UserID <= 0 {
		return fmt.Errorf("poke requires a positive user id")
	}
	bound, cleanup, err := bindRunContext(ctx, s.run)
	if err != nil {
		return err
	}
	defer cleanup()
	accountID := poke.AccountID
	if accountID == 0 {
		accountID = s.accountID
	}
	target := message.Poke{UserID: poke.UserID, GroupID: poke.GroupID}
	if router, ok := s.sender.(message.AccountPokeSender); ok {
		return router.SendPokeForAccount(bound, accountID, target)
	}
	if poker, ok := s.sender.(message.PokeSender); ok {
		return poker.SendPoke(bound, target)
	}
	return fmt.Errorf("%w: poke", sdk.ErrCapabilityRequired)
}

func sdkSegments(segments []sdk.Segment) []message.Segment {
	result := make([]message.Segment, len(segments))
	for i, segment := range segments {
		result[i] = message.Segment{Type: segment.Type, Data: segment.Data}
	}
	return result
}

func (s scopedSender) checkAlive() error {
	if s.run == nil || s.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	return nil
}

// senderFor 为一次插件代次构造发送器；accountID 来自事件的 SelfID，
// 对无事件上下文（任务）为 0。capabilities 来自插件描述符。
func (m *Manager) senderFor(run *pluginRun, plugin *registeredPlugin, accountID int64) scopedSender {
	return scopedSender{
		sender: m.sender, run: run, pluginID: plugin.descriptor.ID,
		messages:  declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityMessages),
		accountID: accountID,
	}
}

// AccountQuerier is the optional multi-account query extension of Querier.
// accountID selects the OneBot account explicitly; zero asks the backing
// router for its default account. The interface is deliberately internal: it
// is a core-to-adapter contract, not a new plugin-visible Querier method.
type AccountQuerier interface {
	sdk.Querier
	GetLoginInfoForAccount(context.Context, int64) (sdk.LoginInfo, error)
	GetMessageForAccount(context.Context, int64, int64) (sdk.MessageRecord, error)
	GetGroupMemberInfoForAccount(context.Context, int64, int64, int64) (sdk.GroupMemberInfo, error)
}

// AccountGroupMemberLister is the optional account-aware form of
// GroupMemberLister. It remains separate from AccountQuerier so a backend can
// support account routing without promising the member-list extension.
type AccountGroupMemberLister interface {
	GetGroupMemberListForAccount(context.Context, int64, int64) ([]sdk.GroupMemberInfo, error)
}

// AccountGroupInfoQuerier is the optional account-aware form of
// sdk.GroupInfoQuerier (ADR 0031). A backend can support account routing
// without promising the group-info extension, so the two stay separate.
type AccountGroupInfoQuerier interface {
	GetGroupInfoForAccount(context.Context, int64, int64) (sdk.GroupInfo, error)
}

// scopedQuerier 把适配器的只读查询能力绑定到某个插件的一次运行代次：
//   - 插件停止、卸载或管理器关闭后返回 sdk.ErrNotRunning；
//   - 插件未声明 CapabilityMessages 时返回 sdk.ErrCapabilityRequired；
//   - 核心未注入查询后端时返回 sdk.ErrQueryUnavailable。
//
// GetMessage 返回的消息段在交给插件前已深拷贝，插件修改 Data 不会污染
// 适配器缓存或另一个事件的快照。accountID 为事件 SelfID；任务上下文为 0，
// 由底层路由选择默认账号。
type scopedQuerier struct {
	backend   sdk.Querier
	run       *pluginRun
	pluginID  string
	messages  bool
	accountID int64
}

var _ sdk.GroupMemberLister = scopedQuerier{}
var _ sdk.GroupInfoQuerier = scopedQuerier{}

func (q scopedQuerier) GetLoginInfo(ctx context.Context) (sdk.LoginInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.LoginInfo{}, err
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.LoginInfo{}, err
	}
	defer cleanup()
	if backend, ok := q.backend.(AccountQuerier); ok {
		return backend.GetLoginInfoForAccount(bound, q.accountID)
	}
	return q.backend.GetLoginInfo(bound)
}

func (q scopedQuerier) GetMessage(ctx context.Context, messageID int64) (sdk.MessageRecord, error) {
	if err := q.prepare(); err != nil {
		return sdk.MessageRecord{}, err
	}
	if messageID == 0 {
		return sdk.MessageRecord{}, fmt.Errorf("get_msg requires a non-zero message_id")
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	defer cleanup()
	var record sdk.MessageRecord
	if backend, ok := q.backend.(AccountQuerier); ok {
		record, err = backend.GetMessageForAccount(bound, q.accountID, messageID)
	} else {
		record, err = q.backend.GetMessage(bound, messageID)
	}
	if err != nil {
		return sdk.MessageRecord{}, err
	}
	record.Message = cloneSDKSegments(record.Message)
	return record, nil
}

func (q scopedQuerier) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	if groupID <= 0 || userID <= 0 {
		return sdk.GroupMemberInfo{}, fmt.Errorf("get_group_member_info requires positive group_id and user_id")
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.GroupMemberInfo{}, err
	}
	defer cleanup()
	if backend, ok := q.backend.(AccountQuerier); ok {
		return backend.GetGroupMemberInfoForAccount(bound, q.accountID, groupID, userID)
	}
	return q.backend.GetGroupMemberInfo(bound, groupID, userID)
}

// GetGroupMemberList serves the optional GroupMemberLister extension. The
// facade always implements the interface so plugins can type-assert c.Query
// unconditionally; a backend that only implements the original Querier
// methods makes this return ErrQueryUnavailable. The returned slice is a copy:
// a plugin mutating it cannot change the backend's snapshot or a later call.
func (q scopedQuerier) GetGroupMemberList(ctx context.Context, groupID int64) ([]sdk.GroupMemberInfo, error) {
	if err := q.prepare(); err != nil {
		return nil, err
	}
	if groupID <= 0 {
		return nil, fmt.Errorf("get_group_member_list requires a positive group_id")
	}
	accountBackend, hasAccount := q.backend.(AccountGroupMemberLister)
	lister, hasLister := q.backend.(sdk.GroupMemberLister)
	if !hasAccount && !hasLister {
		return nil, sdk.ErrQueryUnavailable
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if hasAccount {
		members, err := accountBackend.GetGroupMemberListForAccount(bound, q.accountID, groupID)
		if err != nil {
			return nil, err
		}
		return cloneGroupMemberList(members), nil
	}
	members, err := lister.GetGroupMemberList(bound, groupID)
	if err != nil {
		return nil, err
	}
	return cloneGroupMemberList(members), nil
}

// GetGroupInfo serves the optional GroupInfoQuerier extension. The facade
// always implements the interface so a plugin can type-assert c.Query
// unconditionally; a backend without the extension returns ErrQueryUnavailable.
func (q scopedQuerier) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	if err := q.prepare(); err != nil {
		return sdk.GroupInfo{}, err
	}
	if groupID <= 0 {
		return sdk.GroupInfo{}, fmt.Errorf("get_group_info requires a positive group_id")
	}
	accountBackend, hasAccount := q.backend.(AccountGroupInfoQuerier)
	querier, hasQuerier := q.backend.(sdk.GroupInfoQuerier)
	if !hasAccount && !hasQuerier {
		return sdk.GroupInfo{}, sdk.ErrQueryUnavailable
	}
	bound, cleanup, err := bindRunContext(ctx, q.run)
	if err != nil {
		return sdk.GroupInfo{}, err
	}
	defer cleanup()
	if hasAccount {
		return accountBackend.GetGroupInfoForAccount(bound, q.accountID, groupID)
	}
	return querier.GetGroupInfo(bound, groupID)
}

func (q scopedQuerier) prepare() error {
	if q.run == nil || q.run.ctx.Err() != nil {
		return sdk.ErrNotRunning
	}
	if !q.messages {
		return fmt.Errorf("%w: plugin %q must declare the %s capability to query messages",
			sdk.ErrCapabilityRequired, q.pluginID, sdk.CapabilityMessages)
	}
	if q.backend == nil {
		return sdk.ErrQueryUnavailable
	}
	return nil
}

// querierFor 为一次插件代次构造只读查询器；accountID 来自事件 SelfID，
// 无事件上下文（任务）为 0，由底层路由选择默认账号。
func (m *Manager) querierFor(run *pluginRun, plugin *registeredPlugin, accountID int64) scopedQuerier {
	return scopedQuerier{
		backend: m.querier, run: run, pluginID: plugin.descriptor.ID,
		messages:  declaresCapability(plugin.descriptor.Capabilities, sdk.CapabilityMessages),
		accountID: accountID,
	}
}

func cloneSDKSegments(segments []sdk.Segment) []sdk.Segment {
	if segments == nil {
		return nil
	}
	clone := make([]sdk.Segment, len(segments))
	for i, segment := range segments {
		clone[i] = sdk.Segment{Type: segment.Type, Data: cloneData(segment.Data)}
	}
	return clone
}

// cloneGroupMemberList isolates the plugin-visible slice from the backend's
// snapshot. GroupMemberInfo holds only scalars/strings, so a shallow copy is
// enough; nil stays nil and an empty list stays empty.
func cloneGroupMemberList(members []sdk.GroupMemberInfo) []sdk.GroupMemberInfo {
	if members == nil {
		return nil
	}
	clone := make([]sdk.GroupMemberInfo, len(members))
	copy(clone, members)
	return clone
}

func toSDKEvent(evt *event.Event) *sdk.Event {
	segments := make([]sdk.Segment, len(evt.Message))
	for i, segment := range evt.Message {
		segments[i] = sdk.Segment{Type: segment.Type, Data: cloneData(segment.Data)}
	}
	return &sdk.Event{
		Time:          evt.Time,
		SelfID:        evt.SelfID,
		PostType:      evt.PostType,
		MessageType:   evt.MessageType,
		SubType:       evt.SubType,
		MessageID:     evt.MessageID,
		UserID:        evt.UserID,
		GroupID:       evt.GroupID,
		Message:       segments,
		Sender:        sdk.SenderInfo{UserID: evt.Sender.UserID, Nickname: evt.Sender.Nickname, Card: evt.Sender.Card, CardOld: evt.Sender.CardOld, Sex: evt.Sender.Sex, Age: evt.Sender.Age, Role: evt.Sender.Role},
		NoticeType:    evt.NoticeType,
		RequestType:   evt.RequestType,
		MetaEventType: evt.MetaEventType,
		TargetID:      evt.TargetID,
		OperatorID:    evt.OperatorID,
		Flag:          evt.Flag,
		Comment:       evt.Comment,
		Interval:      evt.Interval,
		Duration:      evt.Duration,
		Status:        cloneData(evt.Status),
	}
}

func cloneData(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	clone := make(map[string]any, len(data))
	for key, value := range data {
		clone[key] = cloneValue(value)
	}
	return clone
}

// cloneValue 递归复制 map/slice，确保插件拿到的消息段与状态字段不共享
// 底层可变引用；标量（string/bool/数字）值本身不可变。
func cloneValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneData(typed)
	case []any:
		clone := make([]any, len(typed))
		for i, item := range typed {
			clone[i] = cloneValue(item)
		}
		return clone
	default:
		return value
	}
}

func runtimeContext(evt *event.Event) sdk.RuntimeContext {
	return sdk.RuntimeContext{
		AccountID:   evt.SelfID,
		UserID:      evt.UserID,
		GroupID:     evt.GroupID,
		MessageID:   evt.MessageID,
		MessageType: evt.MessageType,
		SubType:     evt.SubType,
	}
}

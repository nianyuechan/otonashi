package sdk

import "context"

// Querier is the read-only OneBot query surface for plugins. It is a separate
// interface from Sender on purpose: plugins written against the pre-query
// Sender contract keep compiling unchanged (ADR 0009), while read-only queries
// stay capability-gated and generation-scoped.
//
// All methods are read-only. They never mutate server state, and the core
// returns cloned message segments so a plugin cannot corrupt another event's
// data through a shared map.
type Querier interface {
	// GetLoginInfo returns the bot account the adapter is logged in as
	// (OneBot v11 get_login_info).
	GetLoginInfo(context.Context) (LoginInfo, error)
	// GetMessage returns one message record by adapter message id
	// (OneBot v11 get_msg). messageID must be positive.
	GetMessage(ctx context.Context, messageID int64) (MessageRecord, error)
	// GetGroupMemberInfo returns a group member's card and role
	// (OneBot v11 get_group_member_info).
	GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (GroupMemberInfo, error)
}

// GroupMemberLister is an optional extension of Querier for backends that can
// return a group's member snapshot (OneBot v11 get_group_member_list).
//
// It is deliberately separate from Querier: adding a method to the stable
// Querier interface would break every plugin or fake that already implements
// the three original query methods (ADR 0004, ADR 0011). Plugins opt in with a
// type assertion:
//
//	if lister, ok := c.Query.(sdk.GroupMemberLister); ok {
//		members, err := lister.GetGroupMemberList(ctx, groupID)
//	}
//
// The core query facade always implements this interface, so the assertion
// succeeds even when the backend cannot serve it; the call then returns
// sdk.ErrQueryUnavailable. An empty list is a valid response, not an error.
type GroupMemberLister interface {
	GetGroupMemberList(context.Context, int64) ([]GroupMemberInfo, error)
}

// GroupInfoQuerier is an optional extension of Querier for backends that can
// return one group's name and member counts (OneBot v11 get_group_info).
//
// It is deliberately separate from Querier for the same reason as
// GroupMemberLister: adding a method to the stable interface would break every
// existing implementation and fake (ADR 0004, ADR 0031). Plugins opt in with a
// type assertion, and the core facade always implements it so the assertion
// succeeds even when the backend cannot serve it; the call then returns
// sdk.ErrQueryUnavailable.
type GroupInfoQuerier interface {
	GetGroupInfo(context.Context, int64) (GroupInfo, error)
}

// GroupInfo is a read-only metadata snapshot of one QQ group.
type GroupInfo struct {
	GroupID        int64
	GroupName      string
	MemberCount    int
	MaxMemberCount int
}

// LoginInfo is the bot account identity.
type LoginInfo struct {
	UserID   int64
	Nickname string
}

// MessageRecord is a read-only snapshot of one message returned by get_msg.
type MessageRecord struct {
	MessageID   int64
	MessageType string
	UserID      int64
	GroupID     int64
	Sender      SenderInfo
	Message     []Segment
	Time        int64
}

// GroupMemberInfo is the group member card/role snapshot returned by
// get_group_member_info.
type GroupMemberInfo struct {
	GroupID  int64
	UserID   int64
	Nickname string
	Card     string
	Role     string
}

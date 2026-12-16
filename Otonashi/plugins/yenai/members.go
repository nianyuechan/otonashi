package yenai

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const memberPageSize = 20

func (p *assistantPlugin) handleMembers(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Query == nil {
		return replyText(ctx, c, "当前查询后端不支持群成员列表。")
	}
	if !isMaster(c) && !p.isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有查看群成员快照的权限。")
	}
	match := membersPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 2 {
		return replyText(ctx, c, "群号缺失。")
	}
	groupID, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "群号必须是正整数。")
	}
	if !isMaster(c) && (c.Event == nil || groupID != c.Event.GroupID) {
		return replyText(ctx, c, "非主人只能查询当前群的成员快照。")
	}
	page := int64(1)
	if len(match) >= 3 && match[2] != "" {
		if parsed, valid := parsePositiveInt(match[2]); valid {
			page = parsed
		}
	}
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok || c.Query == nil {
		return replyText(ctx, c, "当前查询后端不支持群成员列表。")
	}
	members, err := lister.GetGroupMemberList(ctx, groupID)
	if err != nil {
		return replyText(ctx, c, "群成员查询失败："+err.Error())
	}
	if len(members) == 0 {
		return replyText(ctx, c, "该群没有返回成员快照。")
	}
	sort.SliceStable(members, func(i, j int) bool { return members[i].UserID < members[j].UserID })
	totalPages := int64((len(members) + memberPageSize - 1) / memberPageSize)
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * memberPageSize
	end := start + memberPageSize
	if end > int64(len(members)) {
		end = int64(len(members))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "群 %d 成员快照 %d–%d / 共 %d 人（第 %d/%d 页）\n", groupID, start+1, end, len(members), page, totalPages)
	for _, member := range members[start:end] {
		name := member.Card
		if name == "" {
			name = member.Nickname
		}
		if name == "" {
			name = "未命名"
		}
		fmt.Fprintf(&b, "\n%d · %s", member.UserID, name)
		if member.Role != "" {
			fmt.Fprintf(&b, "（%s）", member.Role)
		}
	}
	b.WriteString("\n\n本命令为只读快照，不修改群成员。")
	return replyText(ctx, c, b.String())
}

func (p *assistantPlugin) handleMember(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Query == nil {
		return replyText(ctx, c, "当前查询后端不支持群成员详情。")
	}
	if !isMaster(c) && !p.isAllowed(ctx, c) {
		return replyText(ctx, c, "你没有查看群成员快照的权限。")
	}
	match := memberPattern.FindStringSubmatch(messageText(c.Event))
	if len(match) < 3 {
		return replyText(ctx, c, "群号或 QQ 缺失。")
	}
	groupID, ok := parsePositiveInt(match[1])
	if !ok {
		return replyText(ctx, c, "群号必须是正整数。")
	}
	userID, ok := parsePositiveInt(match[2])
	if !ok {
		return replyText(ctx, c, "QQ 必须是正整数。")
	}
	if !isMaster(c) && (c.Event == nil || groupID != c.Event.GroupID) {
		return replyText(ctx, c, "非主人只能查询当前群的成员详情。")
	}
	member, err := c.Query.GetGroupMemberInfo(ctx, groupID, userID)
	if err != nil {
		return replyText(ctx, c, "群成员查询失败："+err.Error())
	}
	name := member.Card
	if name == "" {
		name = member.Nickname
	}
	if name == "" {
		name = "未命名"
	}
	return replyText(ctx, c, fmt.Sprintf("群 %d 成员\nQQ：%d\n昵称：%s\n群名片：%s\n角色：%s", groupID, member.UserID, member.Nickname, name, member.Role))
}

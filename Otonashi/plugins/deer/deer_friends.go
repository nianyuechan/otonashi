package deer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// deerFriendMutation reports a locked add/remove attempt. Changed=false means
// the request was already satisfied and no Set happened.
type deerFriendMutation struct {
	Changed bool
	Status  string
}

func (p *deerPlugin) handleAddFriend(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	tail, ok := deerCommandTail(deerEventText(c.Event), "添加", "友")
	if !ok {
		return p.replyText(ctx, c, "无法识别添加鹿友命令。")
	}
	target, refusal := p.resolveCommandTarget(ctx, c, tail)
	if refusal != "" {
		return p.replyText(ctx, c, refusal)
	}
	mutation, err := p.addFriendLocked(ctx, c, target.UserID)
	if err != nil {
		return p.replyText(ctx, c, deerFriendWriteErrorText(err))
	}
	name := p.deerTargetDisplayName(ctx, c, target)
	if !mutation.Changed {
		return p.replyText(ctx, c, fmt.Sprintf("鹿友已存在，无须重复添加：%s", deerTargetLabel(name, target.UserID)))
	}
	return p.replyText(ctx, c, fmt.Sprintf("已添加鹿友：%s\n授权方向：该鹿友可以帮你鹿（不是你可以帮对方）。", deerTargetLabel(name, target.UserID)))
}

func (p *deerPlugin) handleRemoveFriend(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	tail, ok := deerCommandTail(deerEventText(c.Event), "绝交", "友")
	if !ok {
		return p.replyText(ctx, c, "无法识别绝交鹿友命令。")
	}
	target, refusal := p.resolveCommandTarget(ctx, c, tail)
	if refusal != "" {
		return p.replyText(ctx, c, refusal)
	}
	mutation, err := p.removeFriendLocked(ctx, c, target.UserID)
	if err != nil {
		return p.replyText(ctx, c, deerFriendWriteErrorText(err))
	}
	name := p.deerTargetDisplayName(ctx, c, target)
	if !mutation.Changed {
		return p.replyText(ctx, c, mutation.Status)
	}
	return p.replyText(ctx, c, fmt.Sprintf("已绝交鹿友：%s\n对方不再能帮你鹿。", deerTargetLabel(name, target.UserID)))
}

// addFriendLocked holds the owner's friend key for same-process ordering, and
// the write itself is a compare-and-swap on the bytes read in the same attempt.
// It never touches another owner's record. A corrupt value keeps returning
// errDeerFriendsCorrupt and is never overwritten.
func (p *deerPlugin) addFriendLocked(ctx context.Context, c *sdk.Context, targetID int64) (deerFriendMutation, error) {
	ownerID := c.Event.UserID
	key := deerFriendsKey(c.Runtime.AccountID, ownerID)
	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerFriendsCASAttempts; attempt++ {
		record, raw, found, err := deerLoadFriends(ctx, c.Store, key, ownerID)
		if err != nil {
			return deerFriendMutation{}, err
		}
		if !found {
			record = deerEmptyFriends(ownerID)
		}
		if !deerFriendAdd(&record, targetID) {
			return deerFriendMutation{Changed: false, Status: "鹿友已存在，无须重复添加。"}, nil
		}
		encoded, err := deerEncodeFriends(record)
		if err != nil {
			return deerFriendMutation{}, err
		}
		swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return deerFriendMutation{}, fmt.Errorf("%w: %v", errDeerFriendsStore, err)
		}
		if swapped {
			return deerFriendMutation{Changed: true}, nil
		}
	}
	return deerFriendMutation{}, errDeerFriendsConflict
}

func (p *deerPlugin) removeFriendLocked(ctx context.Context, c *sdk.Context, targetID int64) (deerFriendMutation, error) {
	ownerID := c.Event.UserID
	key := deerFriendsKey(c.Runtime.AccountID, ownerID)
	unlock := p.locks.lock(key)
	defer unlock()

	for attempt := 0; attempt < deerFriendsCASAttempts; attempt++ {
		record, raw, found, err := deerLoadFriends(ctx, c.Store, key, ownerID)
		if err != nil {
			return deerFriendMutation{}, err
		}
		if !found || len(record.Trusted) == 0 {
			return deerFriendMutation{Changed: false, Status: "你还没有鹿友，无须绝交。"}, nil
		}
		if !deerFriendRemove(&record, targetID) {
			return deerFriendMutation{Changed: false, Status: "该成员不在你的鹿友列表中，无须绝交。"}, nil
		}
		encoded, err := deerEncodeFriends(record)
		if err != nil {
			return deerFriendMutation{}, err
		}
		swapped, err := c.Store.CompareAndSwap(ctx, key, raw, encoded, 0)
		if err != nil {
			return deerFriendMutation{}, fmt.Errorf("%w: %v", errDeerFriendsStore, err)
		}
		if swapped {
			return deerFriendMutation{Changed: true}, nil
		}
	}
	return deerFriendMutation{}, errDeerFriendsConflict
}

func (p *deerPlugin) handleFriendList(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if !p.ready(c) {
		return sdk.Next, nil
	}
	if c.Store == nil {
		return p.replyText(ctx, c, deerUnavailableText)
	}
	key := deerFriendsKey(c.Runtime.AccountID, c.Event.UserID)
	record, _, found, err := deerLoadFriends(ctx, c.Store, key, c.Event.UserID)
	if err != nil {
		return p.replyText(ctx, c, deerFriendReadErrorText(err))
	}
	if !found || len(record.Trusted) == 0 {
		return p.replyText(ctx, c, "你还没有鹿友，当前没有授权任何人帮你鹿。")
	}
	if c.Event.GroupID <= 0 {
		return p.replyFriendList(ctx, c, deerFriendListPrivateData(record))
	}

	totalAuthorized := len(record.Trusted)
	if c.Query == nil {
		return p.replyText(ctx, c, fmt.Sprintf("群成员列表暂时不可用，无法筛选本群鹿友；授权共 %d 位。", totalAuthorized))
	}
	lister, ok := c.Query.(sdk.GroupMemberLister)
	if !ok {
		return p.replyText(ctx, c, fmt.Sprintf("当前部署不支持群成员列表，无法筛选本群鹿友；授权共 %d 位。", totalAuthorized))
	}
	members, err := lister.GetGroupMemberList(ctx, c.Event.GroupID)
	if err != nil {
		text := fmt.Sprintf("群成员列表查询失败，无法筛选本群鹿友；授权共 %d 位。", totalAuthorized)
		if errors.Is(err, sdk.ErrQueryUnavailable) {
			text = fmt.Sprintf("群成员列表暂时不可用，无法筛选本群鹿友；授权共 %d 位。", totalAuthorized)
		}
		return p.replyText(ctx, c, text)
	}
	if len(members) == 0 {
		return p.replyText(ctx, c, fmt.Sprintf("本群没有可用的成员信息，无法筛选鹿友；授权共 %d 位。", totalAuthorized))
	}

	memberByID := make(map[int64]sdk.GroupMemberInfo, len(members))
	for _, member := range deerDedupeMembers(members) {
		if _, exists := memberByID[member.UserID]; !exists || deerNameQuality(member) > deerNameQuality(memberByID[member.UserID]) {
			memberByID[member.UserID] = member
		}
	}
	rows := make([]deerFriendRow, 0, len(record.Trusted))
	for _, trusted := range record.Trusted {
		member, ok := memberByID[trusted]
		if !ok {
			continue
		}
		rows = append(rows, deerFriendRow{UserID: trusted, Name: deerMemberName(member, trusted)})
	}
	sort.Slice(rows, func(left, right int) bool { return rows[left].UserID < rows[right].UserID })
	if len(rows) == 0 {
		return p.replyText(ctx, c, fmt.Sprintf("本群没有你的鹿友；授权共 %d 位（其他群或私聊仍可使用）。", totalAuthorized))
	}
	return p.replyFriendList(ctx, c, deerFriendListGroupData(rows, totalAuthorized))
}

type deerFriendRow struct {
	UserID int64
	Name   string
}

type deerFriendListData struct {
	Title         string
	Subtitle      string
	Height        int
	Rows          []deerFriendRowView
	Range         string
	Note          string
	BackgroundURI string
}

type deerFriendRowView struct {
	UserID int64
	ID     string
	Name   string
	Long   bool
}

const deerFriendRowHeight = 45
const deerFriendListLimit = 20

func deerFriendListHeight(rows int) int {
	if rows < 1 {
		rows = 1
	}
	return 344 + rows*deerFriendRowHeight
}

func deerFriendListPrivateData(record deerFriendsRecord) deerFriendListData {
	rows := make([]deerFriendRowView, 0, len(record.Trusted))
	for _, trusted := range record.Trusted {
		rows = append(rows, deerFriendRowView{UserID: trusted, ID: strconv.FormatInt(trusted, 10), Name: "用户"})
	}
	rangeText := fmt.Sprintf("共 %d 位授权鹿友", len(rows))
	return deerFriendListData{
		Title:    "我的鹿友",
		Subtitle: "以下鹿友可以帮你鹿（不是你可以帮对方）",
		Height:   deerFriendListHeight(len(rows)),
		Rows:     rows,
		Range:    rangeText,
		Note:     "私聊展示全部授权 ID，不查询群成员",
	}
}

func deerFriendListGroupData(rows []deerFriendRow, totalAuthorized int) deerFriendListData {
	display := rows
	if len(display) > deerFriendListLimit {
		display = display[:deerFriendListLimit]
	}
	views := make([]deerFriendRowView, 0, len(display))
	for _, row := range display {
		name, long := deerBoardName(row.Name)
		views = append(views, deerFriendRowView{UserID: row.UserID, ID: strconv.FormatInt(row.UserID, 10), Name: name, Long: long})
	}
	rangeText := fmt.Sprintf("共 %d 位授权鹿友", totalAuthorized)
	note := fmt.Sprintf("本群显示 %d 位 · 总授权 %d 位", len(rows), totalAuthorized)
	if len(rows) > deerFriendListLimit {
		rangeText = fmt.Sprintf("显示第 1–%d 位 · 本群 %d 位 · 总授权 %d 位", len(views), len(rows), totalAuthorized)
		note = "超过 20 位时只展示前 20 位，完整授权仍然保留"
	}
	return deerFriendListData{
		Title:    "我的鹿友",
		Subtitle: "以下本群鹿友可以帮你鹿（不是你可以帮对方）",
		Height:   deerFriendListHeight(len(views)),
		Rows:     views,
		Range:    rangeText,
		Note:     note,
	}
}

func (p *deerPlugin) replyFriendList(ctx context.Context, c *sdk.Context, data deerFriendListData) (sdk.Result, error) {
	if c.Render == nil {
		return p.replyText(ctx, c, deerFriendListText(data, ""))
	}
	background := p.cardBackground(ctx, c)
	data.BackgroundURI = background.URI
	html, err := sdk.RenderHTMLTemplate("deer.friends.card", deerFriendsTemplate, data)
	if err != nil {
		return p.replyText(ctx, c, deerFriendListText(data, "模板渲染失败，已改为文字结果。"))
	}
	outcome := c.Render.RenderWithFallback(ctx, sdk.RenderRequest{
		HTML: html,
		Options: sdk.RenderOptions{
			Width:             pluginkit.PosterGlassWidth,
			Height:            data.Height,
			DeviceScaleFactor: 2,
			WaitUntil:         sdk.WaitDocumentStable,
			WaitSelector:      "#ready",
			OmitBackground:    true,
		},
	})
	if outcome.Image != nil {
		result, err := c.Reply(ctx, deerReplySegments(c.Event, sdk.ImagePNG(outcome.Image.Data))...)
		if err != nil {
			return sdk.Stop, err
		}
		pluginkit.StoreCardOrigin(ctx, c, PluginID, result.MessageID, background.Original, background.OriginalMIME, background.URI != "")
		return sdk.Stop, nil
	}
	return p.replyText(ctx, c, deerFriendListText(data, outcome.Text))
}

func deerFriendListText(data deerFriendListData, note string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "【我的鹿友】%s\n%s\n", data.Range, data.Subtitle)
	for _, row := range data.Rows {
		fmt.Fprintf(&builder, "- %s（ID %s）\n", row.Name, row.ID)
	}
	if trimmed := strings.TrimSpace(data.Note); trimmed != "" {
		fmt.Fprintf(&builder, "（%s）\n", trimmed)
	}
	if trimmed := strings.TrimSpace(note); trimmed != "" {
		fmt.Fprintf(&builder, "（%s）", trimmed)
	}
	return strings.TrimRight(builder.String(), "\n")
}

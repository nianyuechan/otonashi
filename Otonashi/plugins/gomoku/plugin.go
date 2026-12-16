// Package gomoku runs a two-player, group-scoped game on a 15 by 15 board.
package gomoku

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "gomoku"
const side = 15
const idle = 3 * time.Minute

type plugin struct{}

func New() sdk.Plugin { return plugin{} }
func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: "1.0.0", Priority: 40, Description: "双人五子棋", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage, sdk.CapabilityRender}}
}
func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "双人五子棋",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}
func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }
func (plugin) Register(r sdk.Router) error {
	if templateErr != nil {
		return templateErr
	}
	return r.Rule(sdk.Rule{ID: "gomoku.play", Event: "message", Pattern: `^[#/](?:五子棋|棋盘|弃子|落子\s*[a-zA-Z]{1,2}\d{1,3})$`, Description: "开局、查看棋盘、落子或认输", Permission: sdk.PermissionAll}, play)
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

type board struct {
	Players [2]int64
	Cells   [side * side]byte
	Moves   int
	Last    int
	Closed  bool
}

func coordinate(s string) int {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) < 2 || s[0] < 'A' || s[0] >= 'A'+side {
		return -1
	}
	row, err := strconv.Atoi(s[1:])
	if err != nil || row < 1 || row > side {
		return -1
	}
	return (row-1)*side + int(s[0]-'A')
}
func (b *board) won(i int) bool {
	row, col := i/side, i%side
	for _, d := range [][2]int{{1, 0}, {0, 1}, {1, 1}, {1, -1}} {
		count := 1
		for _, sign := range []int{1, -1} {
			dr, dc := d[0]*sign, d[1]*sign
			for r, c := row+dr, col+dc; r >= 0 && r < side && c >= 0 && c < side && b.Cells[r*side+c] == b.Cells[i]; r, c = r+dr, c+dc {
				count++
			}
		}
		if count >= 5 {
			return true
		}
	}
	return false
}
func (b *board) next() string {
	if b.Moves == 0 {
		return "发起者执黑，请先落子"
	}
	if b.Moves == 1 {
		return "等一位群友落子，加入白方"
	}
	if b.Moves%2 == 0 {
		return "轮到黑方落子"
	}
	return "轮到白方落子"
}

// apply never assigns the second seat until a legal first white move.
func (b *board) apply(user int64, cmd string) (string, bool) {
	if b.Closed || b.Players[0] == 0 {
		if cmd != "五子棋" {
			return "棋局已结束或超时，发送 #五子棋 开一局吧。", false
		}
		*b = board{Players: [2]int64{user, 0}, Last: -1}
		return b.next(), true
	}
	if cmd == "棋盘" || cmd == "五子棋" {
		return b.next(), false
	}
	if cmd == "弃子" {
		if user != b.Players[0] && user != b.Players[1] {
			return "只有对局中的棋手可以认输。", false
		}
		b.Closed = true
		if b.Players[1] == 0 {
			return "已收起棋盘。", true
		}
		if user == b.Players[0] {
			return "黑方认输，白方获胜。", true
		}
		return "白方认输，黑方获胜。", true
	}
	turn := b.Moves % 2
	if user == b.Players[1-turn] || b.Players[turn] != 0 && b.Players[turn] != user {
		return b.next() + "。", false
	}
	i := coordinate(strings.TrimPrefix(cmd, "落子"))
	if i < 0 {
		return "棋盘范围是 A1 到 O15，试试 #落子 H8。", false
	}
	if b.Cells[i] != 0 {
		return "这里已有棋子，换个位置吧。", false
	}
	b.Players[turn] = user
	b.Cells[i] = byte(turn + 1)
	b.Moves++
	b.Last = i
	if b.won(i) {
		b.Closed = true
		return []string{"黑方五子连珠，获胜！", "白方五子连珠，获胜！"}[turn], true
	}
	if b.Moves == len(b.Cells) {
		b.Closed = true
		return "棋盘已满，这局平手。", true
	}
	return b.next(), true
}
func play(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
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
	e := c.Event
	if e.GroupID <= 0 {
		return pluginkit.ReplyText(ctx, c, "五子棋需要两位棋手，请到群里发送 #五子棋。")
	}
	if e.UserID <= 0 || c.Runtime.AccountID <= 0 {
		return sdk.Next, nil
	}
	cmd := strings.TrimLeft(text, "#/")
	key := fmt.Sprintf("room:%d:%d", c.Runtime.AccountID, e.GroupID)
	raw, err := c.Store.Get(ctx, key)
	var b board
	if errors.Is(err, sdk.ErrKeyNotFound) {
		raw = nil
	} else if err != nil {
		return sdk.Stop, err
	} else if json.Unmarshal(raw, &b) != nil || b.Players[0] <= 0 || b.Moves < 0 || b.Moves > len(b.Cells) || b.Last < -1 || b.Last >= len(b.Cells) {
		return pluginkit.ReplyText(ctx, c, "棋盘暂时无法读取，请稍后再开一局。")
	}
	status, write := b.apply(e.UserID, cmd)
	if write {
		updated, err := json.Marshal(b)
		if err != nil {
			return sdk.Stop, err
		}
		// Leave a short CAS tombstone. A plain Delete after the winning write
		// could otherwise delete a replacement game created by another instance.
		ttl := idle
		if b.Closed {
			ttl = time.Second
		}
		ok, err := c.Store.CompareAndSwap(ctx, key, raw, updated, ttl)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			return pluginkit.ReplyText(ctx, c, "棋盘刚刚有变化，请发送 #棋盘 查看。")
		}
	} else if b.Closed || b.Players[0] == 0 || cmd != "棋盘" && cmd != "五子棋" {
		return pluginkit.ReplyText(ctx, c, status)
	}
	return show(ctx, c, b, status)
}

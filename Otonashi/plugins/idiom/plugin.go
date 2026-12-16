// Package idiom hosts a short emoji riddle in a group. Every command is explicit
// so unrelated conversations never incur a store lookup.
package idiom

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "idiom"
const window = 2 * time.Minute

var puzzles = []struct{ clue, answer string }{
	{"🐍 🖌️ 🦶", "画蛇添足"}, {"🐔 ✈️ 🐶 ⬆️", "鸡飞狗跳"}, {"👂 🐔 💃", "闻鸡起舞"}, {"🐮 🎻", "对牛弹琴"}, {"🦊 🐯", "狐假虎威"}, {"🐑 🏃 🛠️ 🏠", "亡羊补牢"}, {"🌳 ⏳ 🐇", "守株待兔"}, {"🐲 ✍️ 👁️", "画龙点睛"},
	{"🏹 🦅 🦅", "一箭双雕"}, {"🙉 🔔", "掩耳盗铃"}, {"🐸 🕳️ ⬆️ ☁️", "坐井观天"}, {"🐴 🏁 🏆", "马到成功"}, {"🗻 🌊 🌊", "排山倒海"}, {"🐤 🐤 🦢 🐤", "鹤立鸡群"}, {"🥛 💧 🚗 🔥", "杯水车薪"}, {"🤲 🌙 💧", "水中捞月"},
	{"🐉 🐯 🐾", "龙腾虎跃"}, {"🎨 🫓 🍽️", "画饼充饥"}, {"🤐 🍶", "守口如瓶"}, {"🔥 ⬆️ 🛢️", "火上浇油"}, {"❄️ 🎁 🪵", "雪中送炭"}, {"🪨 2️⃣ 🐦", "一石二鸟"}, {"3️⃣ ❤️ 2️⃣ 💭", "三心二意"}, {"5️⃣ 🎨 6️⃣ 🌈", "五颜六色"},
	{"7️⃣ ⬆️ 8️⃣ ⬇️", "七上八下"}, {"9️⃣ 🐂 1️⃣ 🪶", "九牛一毛"}, {"👴 ⛰️ ⛏️", "愚公移山"}, {"🔪 🚣 🗡️", "刻舟求剑"}, {"🙈 🐘 🖐️", "盲人摸象"}, {"👉 🦌 ➡️ 🐴", "指鹿为马"}, {"🌅 3️⃣ 🌆 4️⃣", "朝三暮四"}, {"🛡️ ⚔️", "自相矛盾"},
}

type round struct {
	Puzzle int
	Host   int64
	ID     uint64
	Closed bool
}
type plugin struct{}

func New() sdk.Plugin { return plugin{} }
func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: "1.0.0", Priority: 43, Description: "表情猜成语", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage}}
}
func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "表情猜成语",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}
func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }
func (plugin) Register(r sdk.Router) error {
	return r.Rule(sdk.Rule{ID: "idiom.play", Event: "message", Pattern: `^[#/](?:(?:表情)?猜成语|成语答案|猜成语\s*\p{Han}{4})$`, Description: "发起表情猜成语或抢答", Permission: sdk.PermissionAll}, play)
}
func play(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	reply := func(s string) (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, s) }
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !enabled(c.Config) {
		return sdk.Next, nil
	}
	if text := pluginkit.CommandText(c.Event); c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	e := c.Event
	if e.GroupID <= 0 {
		return reply("请到群里发送 #猜成语，和大家一起猜吧。")
	}
	if e.UserID <= 0 || c.Runtime.AccountID <= 0 {
		return sdk.Next, nil
	}
	key := fmt.Sprintf("round:%d:%d", c.Runtime.AccountID, e.GroupID)
	cmd := strings.TrimLeft(pluginkit.CommandText(e), "#/")
	start := cmd == "表情猜成语" || cmd == "猜成语"
	raw, err := c.Store.Get(ctx, key)
	var game round
	if errors.Is(err, sdk.ErrKeyNotFound) {
		raw = nil
	} else if err != nil {
		return sdk.Stop, err
	} else if json.Unmarshal(raw, &game) != nil || game.Puzzle < 0 || game.Puzzle >= len(puzzles) {
		return reply("这道题暂时读不到，稍后再试吧。")
	}
	save := func(ttl time.Duration) (bool, error) {
		buf, err := json.Marshal(game)
		if err != nil {
			return false, err
		}
		return c.Store.CompareAndSwap(ctx, key, raw, buf, ttl)
	}
	if raw == nil || game.Closed {
		if !start {
			return reply("本轮已结束，发送 #猜成语 出一道新题。")
		}
		game = round{Puzzle: rand.IntN(len(puzzles)), Host: e.UserID, ID: rand.Uint64()}
		ok, err := save(window)
		if err != nil {
			return sdk.Stop, err
		}
		if !ok {
			return reply("已有群友出题了，发送 #猜成语 查看。")
		}
	}
	q := puzzles[game.Puzzle]
	if start {
		return reply("【表情猜成语】\n" + q.clue + "\n发送 #猜成语 加四字答案。每轮 2 分钟，出题人可发 #成语答案。")
	}
	reveal := cmd == "成语答案"
	if reveal && game.Host != e.UserID {
		return reply("只有出题人可以提前揭晓答案。")
	}
	if !reveal && strings.TrimSpace(strings.TrimPrefix(cmd, "猜成语")) != q.answer {
		return reply("还差一点，再看看这组表情吧。\n" + q.clue)
	}
	game.Closed = true
	ok, err := save(time.Second)
	if err != nil {
		return sdk.Stop, err
	}
	if !ok {
		return reply("这轮已经结束，发送 #猜成语 再试一题。")
	}
	if reveal {
		return reply("本轮答案是「" + q.answer + "」。")
	}
	_, err = c.Reply(ctx, sdk.At(e.UserID), sdk.Text(" 答对啦！就是「"+q.answer+"」。"))
	return sdk.Stop, err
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

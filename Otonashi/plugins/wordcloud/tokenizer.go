package wordcloud

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type counts map[string]int
type term struct {
	Text  string
	Count int
}

func wordSet(s string) map[string]bool {
	m := make(map[string]bool)
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var stops = wordSet(`
 我们 你们 他们 大家 自己 别人 这个 那个 这些 那些 这里 那里 这样 那样 什么 怎么 为什么 哪个 多少
 有人 知道 觉得 其实 还是 但是 然后 所以 因为 如果 而且 就是 也是 可以 应该 一个 一下 一起 真的
 确实 没有 已经 好像 不是 不会 现在 今天 昨天 明天 刚刚 时候 怎么样 有点 非常 这个人
 哈哈 哈哈哈 笑死 是的 好的 好吧 收到 谢谢 嗯嗯 啊啊 卧槽 牛逼 还有 能不能 有没有 怎么办
 the and or for of in on with is are was were be to it this that you your me my we us they he she his her
 do does did have has had can will would if but as at by so no not yes just ok lol haha what how why where when
`)
var lexicon = wordSet(`
 绝区零 原神 星铁 崩坏 星穹铁道 明日方舟 鸣潮 王者荣耀 英雄联盟 我的世界 赛博朋克 黑神话 悟空
 二次元 米哈游 二游 手游 新版本 版本 更新 卡池 抽卡 保底 十连 角色 攻略 属性 伤害 强度 养成
 游戏 联机 组队 开黑 上分 排位 副本 装备 皮肤 地图 活动 任务 剧情 直播 比赛 战队 冠军 小丑
 烧烤 奶茶 火锅 咖啡 早餐 午饭 晚饭 夜宵 周末 假期 旅行 天气 猫猫 狗狗 上班 加班 下班 摸鱼
 编程 代码 开发 程序员 程序 设计 编译 性能 优化 开源 测试 上线 项目 需求 接口 插件 框架 算法
 人工智能 大模型 机器学习 深度学习 显卡 电脑 手机 服务器 网络 机器人 消息 群聊 词云 周报 音无
 音乐 视频 动漫 动画 电影 表情包 好玩 好看 好吃 可爱 离谱 破防 逆天 电子榨菜 遥遥领先
`)

var (
	noise = regexp.MustCompile(`(?i)(?:[a-z]+://|www\.)[^\s，。！？；]+|(?:[a-z0-9._%+\-]+@)?(?:[a-z0-9\-]+\.)+[a-z]{2,}(?:/[^\s，。！？；]*)?|[@＠][^\s，。！？；]+|\[CQ:[^\]]*\]`)
	runs  = regexp.MustCompile(`[\p{Han}]+|[a-z0-9]+`)
)

// Keep segment boundaries: an image or mention between two words cannot
// accidentally form a new token. Never enqueue a slice of the message string.
func messageTerms(e *sdk.Event, extra map[string]bool) (counts, bool) {
	var text strings.Builder
	for _, s := range e.Message {
		if s.Type != "text" {
			continue
		}
		v, _ := s.Data["text"].(string)
		if text.Len()+len(v) > 8192 {
			return nil, false
		}
		if v != "" {
			text.WriteString(v)
			text.WriteByte(' ')
		}
	}
	raw := strings.TrimSpace(text.String())
	if raw == "" || raw[0] == '#' || raw[0] == '/' || commandRE.MatchString(strings.ReplaceAll(raw, " ", "")) {
		return nil, false
	}
	clean := strings.TrimSpace(noise.ReplaceAllString(strings.ToLower(raw), " "))
	if clean == "" || strings.HasPrefix(clean, "#") || strings.HasPrefix(clean, "/") {
		return nil, false
	}
	if strings.IndexFunc(clean, unicode.IsLetter) < 0 {
		return nil, false
	}
	out := counts{}
	add := func(w string) {
		if stops[w] || extra[w] {
			return
		}
		if out[w] > 0 {
			out[w]++
		} else if len(out) < 128 {
			out[strings.Clone(w)] = 1
		}
	}
	for _, run := range runs.FindAllString(clean, 256) {
		if len(out) >= 128 {
			break
		}
		if run[0] < 128 {
			if len(run) >= 2 && len(run) <= 24 && strings.IndexFunc(run, unicode.IsLetter) >= 0 {
				add(run)
			}
			continue
		}
		if !extra[run] {
			splitHan([]rune(run), extra, add)
		}
	}
	return out, true
}

// Longest matches anchor a run. Partition unknown spans into disjoint 2–4
// rune phrases, preserving short names and avoiding a one-rune tail. In
// particular, do not persist a sliding window that reconstructs a sentence.
func splitHan(r []rune, extra map[string]bool, add func(string)) {
	flush := func(span []rune) {
		for len(span) >= 2 {
			n := len(span)
			if n > 4 {
				n = 2
			}
			word := string(span[:n])
			if strings.Trim(word, string(span[0])) != "" {
				add(word)
			}
			span = span[n:]
		}
	}
	start := 0
	for i := 0; i < len(r); {
		n := min(4, len(r)-i)
		for ; n >= 2; n-- {
			w := string(r[i : i+n])
			if extra[w] || stops[w] || lexicon[w] {
				break
			}
		}
		if n >= 2 {
			flush(r[start:i])
			add(string(r[i : i+n]))
			i += n
			start = i
		} else {
			if strings.ContainsRune("的了呢啊吗吧呀哦嗯哈嘛哇啦是在有和与也就都还很真太要想去玩来把给让看我你他她它这那个么到过得着不", r[i]) {
				flush(r[start:i])
				start = i + 1
			}
			i++
		}
	}
	flush(r[start:])
}

// Suppress a short Han fragment only if a longer phrase explains at least
// 80% of its hits. Never suppress English words such as go inside golang.
func ranked(freq counts, extra map[string]bool) []term {
	hidden := map[string]bool{}
	for w, n := range freq {
		if extra[w] || utf8.RuneCountInString(w) < 3 {
			continue
		}
		r := []rune(w)
		if !unicode.Is(unicode.Han, r[0]) {
			continue
		}
		for i := 0; i < len(r); i++ {
			for j := i + 2; j <= len(r) && j-i < len(r); j++ {
				sub := string(r[i:j])
				if k := freq[sub]; k > 0 && k*4 <= n*5 {
					hidden[sub] = true
				}
			}
		}
	}
	list := make([]term, 0, len(freq))
	for w, n := range freq {
		if !hidden[w] && !extra[w] && !stops[w] {
			list = append(list, term{w, n})
		}
	}
	sortTerms(list)
	return list
}

func sortTerms(list []term) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count != list[j].Count {
			return list[i].Count > list[j].Count
		}
		return list[i].Text < list[j].Text
	})
}

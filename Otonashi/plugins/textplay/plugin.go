// Package textplay implements bounded, fully offline text play commands:
// abstract emoji translation, reverse restoration, periodic-table chemistry
// translation and toneless pinyin conversion.
package textplay

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// PluginID is the stable plugin identifier. Priority shares the texttools
// band (40–49) and the same numeric slot as texttools; the two plugins claim
// disjoint commands.
const PluginID = "textplay"

const priority = 41

// commandPattern intentionally requires an explicit leading '#': ordinary
// chat such as "抽象一下" or "化学 你好" never matches. The help aliases come
// before the shorter commands so 抽象帮助/cxbz are not captured as text.
const commandPattern = `(?is)^#(抽象帮助|cxbz|抽象|cx|还抽|hc|化学|hx|转拼|zp)(?:\s*(.*))?$`

var commandRe = regexp.MustCompile(commandPattern)

const usage = `【抽象文字转换】
#抽象 <文本> / #cx <文本>：汉字转同音/谐音 emoji，并给出抽象度
#还抽 <文本> / #hc <文本>：把抽象 emoji 还原为拼音音节，其他字符原样保留
#化学 <文本> / #hx <文本>：按拼音谐音/首音转成化学元素符号，并给出化学度
#转拼 <文本> / #zp <文本>：汉字转无空格无声调拼音，英文数字标点原样保留
#抽象帮助 / #cxbz：显示本说明
示例：#抽象 你好 / #还抽 🧒😋 / #化学 氢氦锂 / #转拼 你好Hello
每条指令最多 4096 字节，所有转换均在本地完成。`

type plugin struct{}

// New returns the zero-dependency plugin used by ExtraPluginsWithDeps.
func New() sdk.Plugin { return plugin{} }

func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID:           PluginID,
		Version:      "1.0.0",
		Priority:     priority,
		Description:  "离线抽象 emoji、化学元素与拼音文字转换",
		Events:       []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages},
	}
}

func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "离线抽象 emoji、化学元素与拼音转换（纯本地计算，无外部网络与图片素材）",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}

func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }

func (plugin) Register(r sdk.Router) error {
	return r.Rule(sdk.Rule{
		ID:          "textplay.command",
		Event:       "message",
		Pattern:     commandPattern,
		Permission:  sdk.PermissionAll,
		Description: "抽象话/还抽/化学/转拼文字小游戏",
	}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
		if c == nil || c.Event == nil || c.Sender == nil {
			return sdk.Next, nil
		}
		if !enabled(c.Config) {
			return sdk.Next, nil
		}
		text := pluginkit.CommandText(c.Event)
		if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
			return sdk.Next, nil
		}
		return pluginkit.ReplyText(ctx, c, convert(text))
	})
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

// executeCommand is the single pure entry point shared by the router handler
// and unit tests. It never panics on any UTF-8 input.
func executeCommand(text string) string {
	if !utf8.ValidString(text) {
		return "这段内容不是有效的 UTF-8 文本，请检查后重试。"
	}
	if len(text) > maxInputBytes {
		return fmt.Sprintf("内容有点长（%d 字节），请控制在 %d 字节以内后再试。", len(text), maxInputBytes)
	}
	command, input, ok := parseCommand(text)
	if !ok {
		return usage
	}
	command = strings.ToLower(command)
	input = strings.TrimSpace(input)
	if command == "抽象帮助" || command == "cxbz" {
		return usage
	}
	if input == "" {
		switch command {
		case "抽象", "cx":
			return "请在 #抽象 后输入文本，例如：#抽象 你好。"
		case "还抽", "hc":
			return "请在 #还抽 后输入抽象 emoji，例如：#还抽 🧒😋。"
		case "化学", "hx":
			return "请在 #化学 后输入文本，例如：#化学 氢氦锂。"
		case "转拼", "zp":
			return "请在 #转拼 后输入文本，例如：#转拼 你好Hello。"
		}
	}
	if len(text) > maxInputBytes {
		return fmt.Sprintf("内容有点长（%d 字节），请控制在 %d 字节以内后再试。", len(text), maxInputBytes)
	}
	switch command {
	case "抽象", "cx":
		out, mapped, total := abstractText(input)
		return fmt.Sprintf("%s\n抽象度：%d%%", out, percentage(mapped, total))
	case "还抽", "hc":
		return restoreText(input)
	case "化学", "hx":
		out, mapped, total := chemicalText(input)
		return fmt.Sprintf("%s\n化学度：%d%%", out, percentage(mapped, total))
	case "转拼", "zp":
		return pinyinText(input)
	default:
		return usage
	}
}

func parseCommand(text string) (string, string, bool) {
	match := commandRe.FindStringSubmatch(text)
	if match == nil {
		return "", "", false
	}
	return match[1], match[2], true
}

func percentage(part, total int) int {
	if total <= 0 {
		return 0
	}
	if part < 0 {
		part = 0
	}
	if part > total {
		part = total
	}
	return (part*100 + total/2) / total
}

// pinyinText converts Hanzi to toneless pinyin with no separators. English
// letters, digits, punctuation and spaces are copied verbatim; unknown Hanzi
// are preserved rather than guessed.
func pinyinText(input string) string {
	var builder strings.Builder
	for _, unit := range pinyinUnits(input) {
		if unit.isHanzi && unit.pinyin != "" {
			builder.WriteString(unit.pinyin)
			continue
		}
		builder.WriteString(unit.text)
	}
	return builder.String()
}

// convert is kept as the package-local name used by tests.
func convert(text string) string { return executeCommand(text) }

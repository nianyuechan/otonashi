// Package texttools performs bounded, offline conversions on plain text.
package texttools

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const PluginID = "texttools"
const pattern = `(?is)^[#/](文字工具|进制转换|去空格|(?:url|unicode|ascii|hex)(?:编码|解码))(.*)$`

var command = regexp.MustCompile(pattern)

const usage = `【文字工具】
#进制转换 FF 16 10
#URL编码 音无 · #HEX解码 4142
#Unicode编码 星 · #ASCII解码 \x41
#去空格 一 二 三
编码和解码均可用，请勿发送私密信息。`

type plugin struct{}

func New() sdk.Plugin { return plugin{} }
func (plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: PluginID, Version: "1.0.0", Priority: 41, Description: "离线编码与进制转换", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages}}
}
func (plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{
		Description: "离线编码与进制转换",
		Fields: []sdk.ConfigField{{
			Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true,
			Title: "启用", Description: "关闭后该插件不再响应，下一次消息即生效",
		}},
	}
}
func (plugin) Start(context.Context) error { return nil }
func (plugin) Stop(context.Context) error  { return nil }
func (plugin) Register(r sdk.Router) error {
	return r.Rule(sdk.Rule{ID: "texttools.convert", Event: "message", Pattern: pattern, Permission: sdk.PermissionAll, Description: "文字工具、进制转换和编解码"}, func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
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
func convert(text string) string {
	if len(text) > 4096 {
		return "内容有点长，请缩短后再试。"
	}
	match := command.FindStringSubmatch(text)
	if match == nil {
		return usage
	}
	name, input := strings.ToLower(match[1]), strings.TrimLeftFunc(match[2], unicode.IsSpace)
	if name == "文字工具" || input == "" {
		return usage
	}
	var out string
	var err error
	switch name {
	case "去空格":
		out = strings.Join(strings.Fields(input), "")
	case "进制转换":
		fields := strings.Fields(input)
		const sample = "请按「数字 原进制 目标进制」输入，例如 #进制转换 FF 16 10，进制范围 2–36。"
		if len(fields) != 3 || len(fields[0]) > 256 {
			return sample
		}
		from, _ := strconv.Atoi(fields[1])
		to, _ := strconv.Atoi(fields[2])
		if from < 2 || from > 36 || to < 2 || to > 36 {
			return sample
		}
		n, ok := new(big.Int).SetString(fields[0], from)
		if !ok {
			return sample
		}
		out = strings.ToUpper(n.Text(to))
	case "url编码":
		// encodeURIComponent semantics: a literal plus is not a space.
		out = strings.ReplaceAll(url.QueryEscape(input), "+", "%20")
		out = strings.NewReplacer("%21", "!", "%27", "'", "%28", "(", "%29", ")", "%2A", "*").Replace(out)
	case "url解码":
		out, err = url.PathUnescape(input)
	case "hex编码":
		out = hex.EncodeToString([]byte(input))
	case "hex解码":
		var data []byte
		data, err = hex.DecodeString(strings.Join(strings.Fields(input), ""))
		out = string(data)
	case "unicode编码", "ascii编码":
		var encoded strings.Builder
		for _, unit := range utf16.Encode([]rune(input)) {
			if name == "ascii编码" {
				if unit > 127 {
					return "ASCII 只支持英文、数字和基础符号。中文请用 #Unicode编码。"
				}
				fmt.Fprintf(&encoded, `\x%02x`, unit)
			} else {
				fmt.Fprintf(&encoded, `\u%04x`, unit)
			}
		}
		out = encoded.String()
	case "unicode解码", "ascii解码":
		var ok bool
		out, ok = unescape(input, name == "ascii解码")
		if !ok {
			return `请检查转义格式，例如 #Unicode解码 \u97f3 或 #ASCII解码 \x41。`
		}
	}
	if err != nil || !utf8.ValidString(out) || strings.TrimSpace(out) == "" || strings.IndexFunc(out, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Bidi_Control, r)
	}) >= 0 {
		return "这段内容无法转为可显示的文字，请检查编码。"
	}
	if utf8.RuneCountInString(out) > 1800 {
		return "转换结果太长，请分段发送。"
	}
	return out
}
func unescape(input string, ascii bool) (string, bool) {
	width, prefix := 6, `\u`
	if ascii {
		width, prefix = 4, `\x`
	}
	var decoded strings.Builder
	var high rune
	for len(input) > 0 {
		if len(input) < width || !strings.HasPrefix(input, prefix) {
			return "", false
		}
		n, err := strconv.ParseUint(input[2:width], 16, 16)
		if err != nil || ascii && n > 127 {
			return "", false
		}
		input = input[width:]
		r := rune(n)
		switch {
		case high != 0:
			if r < 0xdc00 || r > 0xdfff {
				return "", false
			}
			decoded.WriteRune(utf16.DecodeRune(high, r))
			high = 0
		case r >= 0xd800 && r <= 0xdbff:
			high = r
		case utf16.IsSurrogate(r):
			return "", false
		default:
			decoded.WriteRune(r)
		}
	}
	return decoded.String(), high == 0
}

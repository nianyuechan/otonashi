package zzzpanel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const help = `【绝区零 · 公开展柜】
#zzz绑定 UID / #zzz解绑
#zzz更新面板 / #zzz展柜 / #zzz面板列表
#zzz面板 星见雅
查询末尾可空格加 UID，不会改变绑定。zzz 可换成绝区零。
仅查询 Enka 公开数据，刷新遵循缓存时间。建议私聊绑定。`

var rules = []struct {
	id, title string
	re        *regexp.Regexp
}{
	{"bind", "绑定公开展柜", regexp.MustCompile(`(?i)^[#/]?(?:绝区零|zzz)绑定\s*(\d{8,10})\s*$`)},
	{"unbind", "解除展柜绑定", regexp.MustCompile(`(?i)^[#/]?(?:绝区零|zzz)(?:解绑|解除绑定)\s*$`)},
	{"showcase", "查询公开展柜", regexp.MustCompile(`(?i)^[#/]?(?:绝区零|zzz)(?:更新面板|展柜|面板列表)(?:\s+(\d{8,10}))?\s*$`)},
	{"agent", "查询代理人面板", regexp.MustCompile(`(?i)^[#/]?(?:绝区零|zzz)面板\s+(\S+)(?:\s+(\d{8,10}))?\s*$`)},
	{"help", "展柜帮助", regexp.MustCompile(`(?i)^[#/]?(?:绝区零|zzz)面板帮助\s*$`)},
}
var uidRE = regexp.MustCompile(`^[0-9]{8,10}$`)

type plugin struct{ api *client }

func New() sdk.Plugin { return &plugin{api: newClient()} }

func (*plugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "zzzpanel", Version: "1.0.0", Priority: 49, Description: "绝区零 Enka 公开展柜与代理人面板（免 Cookie）", Events: []string{"message"}, Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityRender, sdk.CapabilityStorage}}
}

func (*plugin) ConfigSchema() sdk.ConfigSchema {
	return sdk.ConfigSchema{Description: "仅访问 Enka 公开展柜。", Fields: []sdk.ConfigField{
		{Key: "enabled", Kind: sdk.ConfigFieldBool, Default: true, Title: "启用绝区零展柜", Description: "关闭后停止响应绑定、展柜与代理人面板指令。"},
	}}
}

func (p *plugin) Register(r sdk.Router) error {
	if templateErr != nil {
		return templateErr
	}
	if r == nil {
		return errors.New("zzzpanel: missing router")
	}
	for _, rule := range rules {
		if err := r.Rule(sdk.Rule{ID: "zzzpanel." + rule.id, Event: "message", Pattern: rule.re.String(), Description: rule.title, Permission: sdk.PermissionAll}, p.handle); err != nil {
			return err
		}
	}
	return nil
}

func (*plugin) Start(context.Context) error { return nil }

func (p *plugin) Stop(context.Context) error { p.api.clear(); return nil }

func bindingKey(c *sdk.Context) string {
	account := c.Runtime.AccountID
	if account == 0 {
		account = c.Event.SelfID
	}
	if account <= 0 || c.Event.UserID <= 0 {
		return ""
	}
	return fmt.Sprintf("bind:%d:%d", account, c.Event.UserID)
}

func bind(ctx context.Context, kv sdk.KVStore, key, uid string) error {
	// Delete is atomic. Replacements compare the exact bytes read, including
	// absence, so a concurrent writer cannot be overwritten with stale state.
	if uid == "" {
		return kv.Delete(ctx, key)
	}
	for range 16 {
		old, err := kv.Get(ctx, key)
		if errors.Is(err, sdk.ErrKeyNotFound) {
			old = nil
		} else if err != nil {
			return err
		}
		ok, err := kv.CompareAndSwap(ctx, key, old, []byte(uid), 0)
		if err != nil || ok {
			return err
		}
	}
	return sdk.ErrStoreUnavailable
}

func (p *plugin) handle(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil || c.Sender == nil || c.Event.PostType != "message" {
		return sdk.Next, nil
	}
	if c.Config != nil {
		if raw, ok := c.Config.Get("enabled"); ok {
			enabled := true
			if json.Unmarshal(raw, &enabled) == nil && !enabled {
				return sdk.Next, nil
			}
		}
	}
	text := strings.TrimSpace(pluginkit.CommandText(c.Event))
	if c.Commands != nil && c.Commands.ClaimsHigherPriority(text) {
		return sdk.Next, nil
	}
	for _, rule := range rules {
		if m := rule.re.FindStringSubmatch(text); m != nil {
			return p.dispatch(ctx, c, rule.id, m[1:])
		}
	}
	return sdk.Next, nil
}

func (p *plugin) dispatch(ctx context.Context, c *sdk.Context, id string, args []string) (sdk.Result, error) {
	reply := func(s string) (sdk.Result, error) { return pluginkit.ReplyText(ctx, c, s) }
	if id == "help" {
		return reply(help)
	}
	uid := ""
	if len(args) > 0 {
		uid = args[len(args)-1]
	}
	key := bindingKey(c)
	const storageError = "绑定信息暂时不可用，请稍后重试。"
	if id == "bind" || id == "unbind" || uid == "" {
		if key == "" || c.Store == nil {
			return reply(storageError)
		}
		if id == "bind" || id == "unbind" {
			if bind(ctx, c.Store, key, uid) != nil {
				return reply(storageError)
			}
			if id == "unbind" {
				return reply("已解除绝区零展柜绑定。")
			}
			return reply("已绑定绝区零展柜，发送 #zzz展柜 查看。")
		}
		b, err := c.Store.Get(ctx, key)
		if errors.Is(err, sdk.ErrKeyNotFound) {
			return reply("请先私聊发送 #zzz绑定 UID，或在查询末尾加上 UID。")
		}
		if err != nil || !uidRE.Match(b) {
			return reply(storageError)
		}
		uid = string(b)
	}
	v, msg := p.api.get(ctx, uid)
	if msg != "" {
		return reply(msg)
	}
	if len(v.Agents) == 0 {
		return reply("展柜暂无公开代理人，请在游戏中开启展示。")
	}
	if id == "agent" {
		for _, a := range v.Agents {
			if a.matches(args[0]) {
				v.Detail = &a
				return send(ctx, c, v)
			}
		}
		return reply("公开展柜中找不到这位代理人，请用 #zzz展柜 查看名称。")
	}
	return send(ctx, c, v)
}

package logier

// origin.go 保留 logier 的原图归一化与既有测试锚点；命令、回执读取和
// 跨插件仲裁统一由 pluginkit 提供，存储仍使用各插件自己的 KVStore。

import (
	"context"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	originCommandText = pluginkit.OriginCommandText
	originPattern     = pluginkit.OriginPattern
	originNoReplyText = pluginkit.OriginNoReplyText
	originEmptyText   = pluginkit.OriginEmptyText
	originMissingText = pluginkit.OriginMissingText
	originMessageTTL  = pluginkit.OriginMessageTTL
	originImageTTL    = pluginkit.OriginImageTTL
	originHandledTTL  = 2 * time.Minute
)

type originMessageRecord = pluginkit.OriginMessageRecord
type originLookupState = pluginkit.OriginLookupState

const (
	originMissing = pluginkit.OriginMissing
	originFound   = pluginkit.OriginFound
	originEmpty   = pluginkit.OriginEmpty
)

func originMessageKey(accountID, messageID int64) string {
	return pluginkit.OriginMessageKey(accountID, messageID)
}

func originImageKey(hash string) string { return pluginkit.OriginImageKey(hash) }

func storeCardOrigin(ctx context.Context, c *sdk.Context, kind string, messageID int64, poster CardPoster) {
	original, mime := poster.originalImage()
	if len(original) > 0 {
		normalised, normalisedMIME, err := illustrationOriginalBytes(Illustration{Data: original, MIME: mime})
		if err != nil || len(normalised) == 0 {
			return
		}
		original, mime = normalised, normalisedMIME
	}
	pluginkit.StoreCardOrigin(ctx, c, kind, messageID, original, mime, strings.TrimSpace(string(poster.URL)) != "")
}

func loadOrigin(ctx context.Context, c *sdk.Context) (originLookupState, []byte, string) {
	return pluginkit.LoadOrigin(ctx, c)
}

func handleCardOriginCommand(ctx context.Context, c *sdk.Context, enabled bool) (sdk.Result, error) {
	return pluginkit.HandleCardOriginCommand(ctx, c, enabled)
}

// originalImage 返回海报上保留的未缩放原图；没有保留时让调用方区分
// “没有背景”和“有背景但没有回执”。
func (p CardPoster) originalImage() ([]byte, string) {
	if len(p.Original) == 0 {
		return nil, ""
	}
	return p.Original, p.OriginalMIME
}

// IllustrationOriginalBytes 暴露给 compositon root 做跨插件原图归一化；
// 各插件本身仍不 import 其他插件包。
func IllustrationOriginalBytes(validated Illustration) ([]byte, string, error) {
	return illustrationOriginalBytes(validated)
}

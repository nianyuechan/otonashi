package app

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/deer"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/genshinhistory"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/memes"
	miaoprofile "github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rconsole"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/webpage"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/xianxin"
)

// registerBuiltinPlugins wires the built-in business plugins. Registration
// order is part of the contract: capability-policy errors still point at the
// same first failing plugin, and help/dispatch ordering stays unchanged. Any
// registration failure goes through registerPlugins' shared rollback path.
func (a *App) registerBuiltinPlugins(emojiTable emojiAccountTable) error {
	return a.registerPlugins(a.builtinPlugins(emojiTable, logier.WelcomeOptions{}))
}

func (a *App) builtinPlugins(emojiTable emojiAccountTable, welcome logier.WelcomeOptions) []sdk.Plugin {
	plugins := a.plugins
	settings := a.settings
	logger := a.logger

	pokeOptions := logier.Options{}
	emojiHubOptions := logier.EmojiHubOptions{}
	customAPIOptions := logier.CustomAPIOptions{}
	// Arbitration is a manager-owned, read-only capability. It is evaluated
	// per message after every plugin is registered, so registration order does
	// not matter and a dynamic load/unload is visible on the next message. No
	// command-specific closure is injected here.
	availability := helpAvailability{
		running: plugins, settings: settings,
		customAPIArbiter: plugins.CommandArbiterFor(logier.CustomAPIPluginID),
	}
	autoHelp := autoHelpProvider{availability: availability, rules: plugins}
	helpOptions := logier.HelpOptions{Active: availability, Logger: logger}
	if emojiTable.mapped {
		// A configured account table is the only selector source. Its answer is
		// authoritative, including "no material", so the legacy Emoji injection
		// stays empty and the poke placeholder is unreachable.
		pokeOptions.EmojiForAccount = emojiTable.provider
		emojiHubOptions.EmojiForAccount = emojiTable.provider
		customAPIOptions.EmojiForAccount = emojiTable.provider
		// Help resolves the same table per event: the notice, the emoji
		// descriptions and the custom-command visibility all follow the asking
		// account instead of one build-wide answer.
		helpOptions.EmojiMaterialForAccount = emojiTable.hasMaterial
		availability.customAPIForAccount = emojiTable.provider
		helpOptions.Active = availability
	} else if emojiTable.defaultProvider != nil {
		// Legacy single-root wiring: one snapshot for every account, and no
		// selector at all; a configured root keeps the legacy help wiring and
		// the existing help copy byte-for-byte.
		pokeOptions.Emoji = emojiTable.defaultProvider
		emojiHubOptions.Emoji = emojiTable.defaultProvider
		// One snapshot feeds every consumer; the custom command slice never
		// loads or re-reads a library of its own.
		customAPIOptions.Emoji = emojiTable.defaultProvider
		helpOptions.EmojiLibrary = true
		availability.customAPI = emojiTable.defaultProvider
		helpOptions.Active = availability
	} else {
		// No real emoji library is configured. Production answers with the
		// built-in text replies instead of the 96x96 development placeholder,
		// and the placeholder provider stays unreachable even if an explicit
		// emoji/auto mode is selected later.
		pokeOptions.DefaultReplyMode = "text"
		pokeOptions.EmojiForAccount = func(int64) logier.EmojiProvider { return nil }
	}
	// One shared illustration provider serves every card that needs a
	// picture. It resolves the `logier.illustration` settings block per
	// account and group, so account A's sources never apply to account B,
	// and it stays fully offline unless a remote source is configured and
	// explicitly enabled.
	illustration := logier.NewIllustrationProvider(logier.IllustrationOptions{
		ConfigFor: func(accountID, groupID int64) sdk.ConfigView {
			return settings.Snapshot().View(logier.IllustrationConfigID, accountID, groupID)
		},
		Logger: logger,
	})
	a.illustration = illustration
	if closer, ok := illustration.(interface{ Close() error }); ok {
		a.illustrationStop = closer.Close
	}
	helpOptions.Illustration = illustration
	helpPlugin := logier.NewHelp(helpOptions)
	if cardRenderer, ok := helpPlugin.(logier.HelpCardRenderer); ok {
		a.helpCard = cardRenderer
	}
	signOptions := logier.SignOptions{Illustration: illustration, Logger: logger}
	if avatars, ok := illustration.(logier.AvatarProvider); ok {
		signOptions.Avatar = avatars
	}
	return []sdk.Plugin{
		system.New(system.Options{Status: a.systemStatus, Help: autoHelp, Reload: a.reloadPluginSettings, ControlLogin: a.controlLogin}),
		logier.New(pokeOptions),
		logier.NewFortune(logier.FortuneOptions{Illustration: illustration}),
		logier.NewSign(signOptions),
		logier.NewMarry(logier.MarryOptions{}),
		logier.NewSuanGua(logier.SuanGuaOptions{}),
		logier.NewEmojiHub(emojiHubOptions),
		logier.NewHello(logier.HelloOptions{}),
		logier.NewCPMaker(logier.CPMakerOptions{}),
		logier.NewTarot(logier.TarotOptions{}),
		helpPlugin,
		logier.NewWelcome(welcome),
		logier.NewExit(logier.ExitOptions{}),
		// 土块表情合成：独立领域包，词库内嵌，远程生成走带缓存与并发上限的客户端。
		memes.New(memes.Options{
			Logger:  logger,
			BaseURL: memes.BaseURLFromConfig(settings.Snapshot().View(memes.PluginID, 0, 0)),
			BackgroundImageWithOrigin: func(ctx context.Context, request memes.BackgroundImageRequest) memes.BackgroundImage {
				background := ResolveCardBackground(ctx, illustration, "memes", request.AccountID, request.GroupID, request.UserID, request.Store)
				return memes.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		// 喵喵面板迁移切片：与 memes 的环境自举一致，只有操作者设置
		// OTONASHI_MIAO_RESOURCE_ROOT（原 TRSS 运行时根，只读）才启用；
		// 未设置时插件休眠，不改变既有指令与装配行为。
		miaoprofile.New(miaoprofile.Options{
			Logger: logger,
			BackgroundImageWithOrigin: func(ctx context.Context, request miaoprofile.BackgroundImageRequest) miaoprofile.BackgroundImage {
				background := ResolveCardBackground(ctx, illustration, miaoprofile.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
				return miaoprofile.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		// The manager-owned arbitration capability is resolved per message,
		// after every plugin has registered, so a configured literal cannot
		// duplicate a registered command regardless of registration order.
		// No plugin-specific reservation closure is injected here.
		logier.NewCustomAPI(customAPIOptions),
		// R插件 MVP sits after the established logier slices so a capability
		// policy regression still points at the same first failing plugin.
		rconsole.New(rconsole.Options{
			Logger: logger,
			BackgroundImageWithOrigin: func(ctx context.Context, request rconsole.BackgroundImageRequest) rconsole.BackgroundImage {
				background := ResolveCardBackground(ctx, illustration, "rconsole", request.AccountID, request.GroupID, request.UserID, request.Store)
				return rconsole.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		// 米游社社区指令（闲心插件第一期纯 Go 重写）：图片帖、热门话题与文本查询。
		xianxin.New(xianxin.Options{Logger: logger}),
		deer.New(deer.Options{
			BackgroundImageWithOrigin: func(ctx context.Context, request deer.BackgroundImageRequest) deer.BackgroundImage {
				background := ResolveCardBackground(ctx, illustration, deer.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
				return deer.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		webpage.New(webpage.Options{}),
		webpage.NewGitHub(webpage.Options{}),
		webpage.NewAuto(webpage.Options{}),
		// The statistics slice only reads the core collector; it declares no
		// storage capability and never writes plugin state of its own.
		stats.New(stats.Options{Provider: statsProvider{app: a}}),
		// 原史：米游社观测枢原神百科词条查询，零本地题库，只访问官方公开接口。
		genshinhistory.New(genshinhistory.Options{}),
	}
}

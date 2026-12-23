package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/anime"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/bakery"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/daily"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/gachasim"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/gamecalendar"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/gomoku"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/idiom"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/mcbridge"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/minigames"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/musiccard"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/notecard"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/p520"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/party"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/phigros"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/pixiv"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/reminder"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rhythmsign"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/speech"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/textplay"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/texttools"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/whoatme"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/wordcloud"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/zzzpanel"
)

var errTopLevelPanicked = errors.New("Otonashi top-level panicked")

func main() {
	if err := runSafe(run); err != nil {
		slog.Error("Otonashi stopped", "error", err)
		os.Exit(1)
	}
}

func runSafe(fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			// 哨兵错误保持不变；panic 值与堆栈只进日志，便于定位现场。
			slog.Error("Otonashi top-level panicked",
				"panic", fmt.Sprint(r),
				"stack", string(debug.Stack()))
			err = errTopLevelPanicked
		}
	}()
	return fn()
}

func run() error {
	configFlag := flag.String("config", "config.yaml", "path to YAML configuration")
	flag.Parse()
	configExplicit := false
	flag.Visit(func(parsed *flag.Flag) {
		if parsed.Name == "config" {
			configExplicit = true
		}
	})
	configPath := resolveConfigPath(*configFlag, configExplicit, os.Stat, os.Executable)

	cfg, created, err := config.LoadOrCreate(configPath)
	if err != nil {
		return err
	}
	if created {
		slog.Info("created default configuration", "path", configPath, "setup", cfg.NeedsSetup())
	}
	pprofStop, err := observability.StartPprofFromEnv()
	if err != nil {
		return fmt.Errorf("start pprof: %w", err)
	}
	defer pprofStop()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.RunWith(ctx, cfg, app.Options{
		ConfigPath:           configPath,
		ExtraPluginsWithDeps: productPlugins,
	})
}

func productPlugins(deps app.ExtraPluginDeps) []sdk.Plugin {
	plugins := extensionPluginsWith(deps)
	return append(plugins,
		yenai.NewAssistantWithOptions(yenai.AssistantOptions{
			RecallAvatar: yenaiRecallAvatar,
			BackgroundImageWithOrigin: func(ctx context.Context, request yenai.BackgroundImageRequest) yenai.BackgroundImage {
				background := app.ResolveCardBackground(ctx, deps.Illustration, yenai.AssistantID, request.AccountID, request.GroupID, request.UserID, request.Store)
				return yenai.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		yenai.NewStateWithOptions(yenai.StateOptions{
			RuntimeStatus: func(context.Context) yenai.StateRuntimeStatus {
				return yenaiStateStatus(deps)
			},
			BackgroundImageWithOrigin: func(ctx context.Context, request yenai.BackgroundImageRequest) yenai.BackgroundImage {
				background := app.ResolveCardBackground(ctx, deps.Illustration, yenai.StateID, request.AccountID, request.GroupID, request.UserID, request.Store)
				return yenai.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
			},
		}),
		yenai.NewNSFW(),
		speech.New(speech.Options{
			BackgroundImageWithOrigin: func(ctx context.Context, request speech.BackgroundImageRequest) speech.BackgroundImage {
				return speechCardBackground(ctx, deps, request)
			},
			Avatar: func(ctx context.Context, request speech.AvatarRequest) speech.AvatarImage {
				return speechMemberAvatar(ctx, deps, request)
			},
			GroupAvatar: func(ctx context.Context, request speech.GroupAvatarRequest) speech.AvatarImage {
				return speechGroupAvatar(ctx, deps, request)
			},
		}),
	)
}

// resolveConfigPath picks the configuration file. An explicit -config flag is
// always honored as written. Without it, the historical cwd config.yaml wins
// when it already exists; when the cwd has no config.yaml the default is
// anchored next to the Otonashi executable, so a double-clicked portable exe
// finds or creates its configuration beside itself regardless of the shell or
// shortcut working directory.
func resolveConfigPath(flagValue string, explicit bool, stat func(string) (os.FileInfo, error), executable func() (string, error)) string {
	if explicit {
		return flagValue
	}
	if _, err := stat(flagValue); err == nil || !errors.Is(err, os.ErrNotExist) {
		return flagValue
	}
	if executable == nil {
		return flagValue
	}
	exePath, err := executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return flagValue
	}
	return filepath.Join(filepath.Dir(exePath), "config.yaml")
}

// extensionPlugins lists the built-in extension plugins with zero-dependency
// defaults. It stays the canonical list for tests and offline callers; run()
// mounts the same twenty-two plugins once through extensionPluginsWith so anime,
// party, rhythmsign, bakery and minigames can receive the shared illustration
// provider.
func extensionPlugins() []sdk.Plugin {
	return extensionPluginsWith(app.ExtraPluginDeps{})
}

// extensionPluginsWith mounts the same twenty-two extension plugins once, wiring
// anime, party, rhythmsign, bakery, minigames, mcbridge, pixiv and phigros's optional
// shared illustration providers when the built-in assembly supplied one. Each plugin reads its own plugins.settings.<id> switches and
// declares a control-plane ConfigSchema; most share the extension priority band
// 40–49, mcbridge uses slot 50, pixiv uses slot 51, gachasim uses the post-extension slot 52, and phigros uses slot 53 so
// their explicit commands sit after the established extensions, and the
// plugins with a help entry are grouped in #游艺帮助 / #工具帮助.
func extensionPluginsWith(deps app.ExtraPluginDeps) []sdk.Plugin {
	var animeOptions anime.Options
	var partyOptions party.Options
	var rhythmsignOptions rhythmsign.Options
	var bakeryOptions bakery.Options
	var minigamesOptions minigames.Options
	var mcbridgeOptions mcbridge.Options
	var pixivOptions pixiv.Options
	var phigrosOptions phigros.Options
	if deps.Illustration != nil {
		animeOptions.BackgroundImageWithOrigin = func(ctx context.Context, request anime.BackgroundImageRequest) anime.BackgroundImage {
			return animeCardBackground(ctx, deps, request)
		}
		partyOptions.BackgroundImageWithOrigin = func(ctx context.Context, request party.BackgroundImageRequest) party.BackgroundImage {
			return partyCardBackground(ctx, deps, request)
		}
		rhythmsignOptions.BackgroundImageWithOrigin = func(ctx context.Context, request rhythmsign.BackgroundImageRequest) rhythmsign.BackgroundImage {
			return rhythmsignCardBackground(ctx, deps, request)
		}
		bakeryOptions.BackgroundImageWithOrigin = func(ctx context.Context, request bakery.BackgroundImageRequest) bakery.BackgroundImage {
			return bakeryCardBackground(ctx, deps, request)
		}
		minigamesOptions.BackgroundImageWithOrigin = func(ctx context.Context, request minigames.BackgroundImageRequest) minigames.BackgroundImage {
			return minigamesCardBackground(ctx, deps, request)
		}
		mcbridgeOptions.BackgroundImageWithOrigin = func(ctx context.Context, request mcbridge.BackgroundImageRequest) mcbridge.BackgroundImage {
			return mcbridgeCardBackground(ctx, deps, request)
		}
		pixivOptions.BackgroundImageWithOrigin = func(ctx context.Context, request pixiv.BackgroundImageRequest) pixiv.BackgroundImage {
			return pixivCardBackground(ctx, deps, request)
		}
		phigrosOptions.BackgroundImageWithOrigin = func(ctx context.Context, request phigros.BackgroundImageRequest) phigros.BackgroundImage {
			return phigrosCardBackground(ctx, deps, request)
		}
	}
	return []sdk.Plugin{
		gomoku.New(),
		texttools.New(),
		textplay.New(),
		reminder.New(),
		idiom.New(),
		minigames.NewWithOptions(minigamesOptions),
		rhythmsign.NewWithOptions(rhythmsignOptions),
		anime.NewWithOptions(animeOptions),
		notecard.New(),
		daily.New(),
		musiccard.New(),
		gamecalendar.New(),
		wordcloud.New(),
		zzzpanel.New(),
		mcbridge.NewWithOptions(mcbridgeOptions),
		pixiv.NewWithOptions(pixivOptions),
		bakery.NewWithOptions(bakeryOptions),
		party.NewWithOptions(partyOptions),
		p520.New(),
		whoatme.New(),
		gachasim.New(),
		phigros.NewWithOptions(phigrosOptions),
	}
}

// yenaiRecallAvatar resolves the optional avatar attached to recall notices
// through the shared pluginkit fetcher (hot memory cache, 24h plugin KV cache,
// namespace-isolated user/group keys). It deliberately ignores
// logier.illustration's avatar_enabled switch so a default deployment still
// gets recall avatars. The 1.5s timeout matters: the fetcher wraps its caller
// context with context.WithoutCancel and retries 640 -> 100 px, so leaving the
// default 5s would block a recall notice for up to ten seconds.
const yenaiRecallAvatarFetchTimeout = 1500 * time.Millisecond

func yenaiRecallAvatar(ctx context.Context, request yenai.RecallAvatarRequest) yenai.RecallAvatarImage {
	if request.GroupID <= 0 && request.UserID <= 0 {
		return yenai.RecallAvatarImage{}
	}
	var uri string
	var err error
	if request.GroupID > 0 {
		fetcher := pluginkit.NewGroupAvatarFetcher(request.Store)
		fetcher.Timeout = yenaiRecallAvatarFetchTimeout
		uri, err = fetcher.Fetch(ctx, request.GroupID)
	} else {
		fetcher := pluginkit.NewAvatarFetcher(request.Store)
		fetcher.Timeout = yenaiRecallAvatarFetchTimeout
		uri, err = fetcher.Fetch(ctx, request.UserID)
	}
	if err != nil || uri == "" {
		return yenai.RecallAvatarImage{}
	}
	data := decodeRecallAvatarDataURI(uri)
	if len(data) == 0 {
		return yenai.RecallAvatarImage{}
	}
	return yenai.RecallAvatarImage{Data: data, MIME: "image/jpeg"}
}

// decodeRecallAvatarDataURI decodes only the inline JPEG data URI shape the
// pluginkit avatar fetchers produce; anything else is ignored.
func decodeRecallAvatarDataURI(uri string) []byte {
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil || len(data) == 0 {
		return nil
	}
	return data
}

// speechCardBackground adapts the shared illustration bridge to the speech card
// backdrop.
func speechCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request speech.BackgroundImageRequest) speech.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, speech.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return speech.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// animeCardBackground adapts the shared illustration bridge to the anime card
// backdrop.
func animeCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request anime.BackgroundImageRequest) anime.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, anime.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return anime.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// partyCardBackground adapts the shared illustration bridge to the party card
// backdrop.
func partyCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request party.BackgroundImageRequest) party.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, party.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return party.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// rhythmsignCardBackground adapts the shared illustration bridge to the rhythm
// sign card backdrop.
func rhythmsignCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request rhythmsign.BackgroundImageRequest) rhythmsign.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, rhythmsign.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return rhythmsign.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// bakeryCardBackground adapts the shared illustration bridge to the bakery card
// backdrop.
func bakeryCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request bakery.BackgroundImageRequest) bakery.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, bakery.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return bakery.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// minigamesCardBackground adapts the shared illustration bridge to the
// minigames card backdrop.
func minigamesCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request minigames.BackgroundImageRequest) minigames.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, minigames.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return minigames.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// mcbridgeCardBackground adapts the shared illustration bridge to the
// mcbridge help card backdrop.
func mcbridgeCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request mcbridge.BackgroundImageRequest) mcbridge.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, mcbridge.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return mcbridge.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// pixivCardBackground adapts the shared illustration bridge to the pixiv help
// card backdrop.
func pixivCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request pixiv.BackgroundImageRequest) pixiv.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, pixiv.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return pixiv.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// phigrosCardBackground adapts the shared illustration bridge to the phigros
// help card backdrop.
func phigrosCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request phigros.BackgroundImageRequest) phigros.BackgroundImage {
	background := app.ResolveCardBackground(ctx, deps.Illustration, phigros.PluginID, request.AccountID, request.GroupID, request.UserID, request.Store)
	return phigros.BackgroundImage{URI: background.URI, Original: background.Original, OriginalMIME: background.OriginalMIME}
}

// speechMemberAvatar resolves one member avatar through the shared provider.
// A deployment without avatars simply returns an empty image and the card falls
// back to the nickname initial.
func speechMemberAvatar(ctx context.Context, deps app.ExtraPluginDeps, request speech.AvatarRequest) speech.AvatarImage {
	provider, ok := deps.Illustration.(logier.AvatarProvider)
	if !ok {
		return speech.AvatarImage{}
	}
	picture, err := provider.Avatar(ctx, logier.AvatarRequest{
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return speech.AvatarImage{}
	}
	mime := picture.MIME
	if mime == "" {
		mime = "image/png"
	}
	return speech.AvatarImage{Data: picture.Data, MIME: mime}
}

// speechGroupAvatar resolves one group picture through the shared provider's
// optional extension. A deployment without it simply returns an empty image and
// the card paints the group-name initial instead.
func speechGroupAvatar(ctx context.Context, deps app.ExtraPluginDeps, request speech.GroupAvatarRequest) speech.AvatarImage {
	provider, ok := deps.Illustration.(logier.GroupAvatarProvider)
	if !ok {
		return speech.AvatarImage{}
	}
	picture, err := provider.GroupAvatar(ctx, logier.GroupAvatarRequest{
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return speech.AvatarImage{}
	}
	mime := picture.MIME
	if mime == "" {
		mime = "image/jpeg"
	}
	return speech.AvatarImage{Data: picture.Data, MIME: mime}
}

// yenaiStateStatus adapts the shared, already sanitized status and host
// snapshots to the plugin's own view. Both providers are optional: a missing
// one leaves that block empty, so the card degrades to "—" instead of failing.
// Nothing here reads a file, a network socket or an environment variable; every
// field is an in-process counter or a hardware reading.
func yenaiStateStatus(deps app.ExtraPluginDeps) yenai.StateRuntimeStatus {
	var status yenai.StateRuntimeStatus
	if deps.Status != nil {
		snapshot := deps.Status()
		status.UptimeSeconds = snapshot.UptimeSeconds
		status.OneBotConnected = snapshot.OneBot.Connected
		status.OneBotConnectTotal = snapshot.OneBot.ConnectTotal
		status.OneBotDisconnectTotal = snapshot.OneBot.DisconnectTotal
		status.RunningPlugins = snapshot.Plugins.Running
		status.DeliveredTotal = snapshot.Dispatcher.DeliveredTotal
		status.DroppedTotal = snapshot.Dispatcher.DroppedTotal
		status.QueueDepth = snapshot.Dispatcher.QueueDepth
		status.MessagesTotal = snapshot.Dispatcher.MessagesTotal
		status.RenderRequestsTotal = snapshot.Render.RequestsTotal
		status.RenderFailuresTotal = snapshot.Render.FailuresTotal
		status.RenderFallbacksTotal = snapshot.Render.FallbacksTotal
		status.TriggeredTotal = snapshot.TriggerStats.TriggeredTotal
		status.FailedTotal = snapshot.TriggerStats.FailedTotal
		for id, count := range snapshot.TriggerStats.Plugins {
			status.TopPlugins = append(status.TopPlugins, yenai.StatePluginStat{ID: id, Count: count})
		}
	}
	if deps.Host != nil {
		host := deps.Host()
		status.CPUModel = host.CPU.Model
		status.LogicalCores = host.CPU.LogicalCores
		status.ActiveCores = host.CPU.ActiveCores
		status.CPUUsagePercent = host.CPU.UsagePercent
		status.PerCorePercent = append([]float64(nil), host.CPU.PerCorePercent...)
		status.LoadAvg = append([]float64(nil), host.CPU.LoadAvg...)
		status.MemTotalBytes = host.Memory.TotalBytes
		status.MemUsedBytes = host.Memory.UsedBytes
		status.MemFreeBytes = host.Memory.FreeBytes
		status.ProcessRSSBytes = host.Memory.ProcessRSSBytes
		status.GoVersion = host.Process.GoVersion
		status.OS = host.Process.OS
		status.Arch = host.Process.Arch
		status.HeapAllocBytes = host.Process.HeapAllocBytes
		status.HeapSysBytes = host.Process.HeapSysBytes
		status.Goroutines = host.Process.Goroutines
		status.NumGC = host.Process.NumGC
	}
	return status
}

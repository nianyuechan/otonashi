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
	"github.com/nianyuechan/otonashi/Otonashi/plugins/gomoku"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/idiom"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/minigames"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/notecard"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/p520"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/party"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/reminder"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/rhythmsign"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/speech"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/texttools"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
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
	configPath := flag.String("config", "config.yaml", "path to YAML configuration")
	flag.Parse()

	cfg, created, err := config.LoadOrCreate(*configPath)
	if err != nil {
		return err
	}
	if created {
		fmt.Printf("已生成默认配置模板：%s\n请填写 onebot.access_token（协议端 WebSocket 访问令牌）后重新启动 Otonashi。\n", *configPath)
		return nil
	}
	pprofStop, err := observability.StartPprofFromEnv()
	if err != nil {
		return fmt.Errorf("start pprof: %w", err)
	}
	defer pprofStop()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.RunWith(ctx, cfg, app.Options{
		ConfigPath: *configPath,
		ExtraPluginsWithDeps: func(deps app.ExtraPluginDeps) []sdk.Plugin {
			plugins := extensionPluginsWith(deps)
			return append(plugins,
				yenai.NewAssistantWithOptions(yenai.AssistantOptions{
					RecallAvatar: yenaiRecallAvatar,
					BackgroundImageWithOrigin: func(ctx context.Context, request yenai.BackgroundImageRequest) yenai.BackgroundImage {
						if deps.Illustration == nil {
							return yenai.BackgroundImage{}
						}
						picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
							Kind:      yenai.AssistantID,
							AccountID: request.AccountID,
							GroupID:   request.GroupID,
							UserID:    request.UserID,
							Store:     request.Store,
						})
						if err != nil || len(picture.Data) == 0 {
							return yenai.BackgroundImage{}
						}
						return yenaiCardBackground(picture)
					},
				}),
				yenai.NewStateWithOptions(yenai.StateOptions{
					RuntimeStatus: func(context.Context) yenai.StateRuntimeStatus {
						return yenaiStateStatus(deps)
					},
					BackgroundImageWithOrigin: func(ctx context.Context, request yenai.BackgroundImageRequest) yenai.BackgroundImage {
						if deps.Illustration == nil {
							return yenai.BackgroundImage{}
						}
						picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
							Kind:      yenai.StateID,
							AccountID: request.AccountID,
							GroupID:   request.GroupID,
							UserID:    request.UserID,
							Store:     request.Store,
						})
						if err != nil || len(picture.Data) == 0 {
							return yenai.BackgroundImage{}
						}
						return yenaiCardBackground(picture)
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
		},
	})
}

// extensionPlugins lists the built-in extension plugins with zero-dependency
// defaults. It stays the canonical list for tests and offline callers; run()
// mounts the same eleven plugins once through extensionPluginsWith so anime,
// party, rhythmsign, bakery and minigames can receive the shared illustration
// provider.
func extensionPlugins() []sdk.Plugin {
	return extensionPluginsWith(app.ExtraPluginDeps{})
}

// extensionPluginsWith mounts the same eleven extension plugins once, wiring
// anime, party, rhythmsign, bakery and minigames' optional shared illustration
// providers when the built-in assembly supplied one. Each plugin reads its own plugins.settings.<id> switches and
// declares a control-plane ConfigSchema; they are grouped in #游艺帮助 /
// #工具帮助 under the shared priority band 40–49.
func extensionPluginsWith(deps app.ExtraPluginDeps) []sdk.Plugin {
	var animeOptions anime.Options
	var partyOptions party.Options
	var rhythmsignOptions rhythmsign.Options
	var bakeryOptions bakery.Options
	var minigamesOptions minigames.Options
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
	}
	return []sdk.Plugin{
		gomoku.New(),
		texttools.New(),
		reminder.New(),
		idiom.New(),
		minigames.NewWithOptions(minigamesOptions),
		rhythmsign.NewWithOptions(rhythmsignOptions),
		anime.NewWithOptions(animeOptions),
		notecard.New(),
		bakery.NewWithOptions(bakeryOptions),
		party.NewWithOptions(partyOptions),
		p520.New(),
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

// yenaiCardBackground converts the shared illustration into the plugin's
// backdrop value: the inline data URI for the card plus the unscaled bytes the
// shared #查看原图 receipt needs. A normalization failure keeps the card picture
// and simply omits the original, which is the documented "picture shown, no
// original retained" state rather than an empty card.
func yenaiCardBackground(picture logier.Illustration) yenai.BackgroundImage {
	background := yenai.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err := logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original = original
	background.OriginalMIME = mime
	return background
}

// speechCardBackground converts the shared illustration into the speech card
// backdrop: the inline data URI plus the unscaled bytes the shared #查看原图
// receipt needs. A missing provider or a normalization failure keeps the
// gradient card instead of an empty picture.
func speechCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request speech.BackgroundImageRequest) speech.BackgroundImage {
	if deps.Illustration == nil {
		return speech.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      speech.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return speech.BackgroundImage{}
	}
	background := speech.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
}

// animeCardBackground converts the shared illustration into the anime card
// backdrop: the inline data URI plus the unscaled bytes the shared #查看原图
// receipt needs. A missing provider or a normalization failure keeps the
// gradient card.
func animeCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request anime.BackgroundImageRequest) anime.BackgroundImage {
	if deps.Illustration == nil {
		return anime.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      anime.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return anime.BackgroundImage{}
	}
	background := anime.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
}

// partyCardBackground converts the shared illustration into the party card
// backdrop: the inline data URI plus the unscaled bytes the shared #查看原图
// receipt needs. A missing provider or a normalization failure keeps the
// gradient card.
func partyCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request party.BackgroundImageRequest) party.BackgroundImage {
	if deps.Illustration == nil {
		return party.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      party.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return party.BackgroundImage{}
	}
	background := party.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
}

// rhythmsignCardBackground converts the shared illustration into the rhythm
// sign card backdrop: the inline data URI plus the unscaled bytes the shared
// #查看原图 receipt needs. A missing provider or a normalization failure keeps
// the gradient card.
func rhythmsignCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request rhythmsign.BackgroundImageRequest) rhythmsign.BackgroundImage {
	if deps.Illustration == nil {
		return rhythmsign.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      rhythmsign.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return rhythmsign.BackgroundImage{}
	}
	background := rhythmsign.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
}

// bakeryCardBackground converts the shared illustration into the bakery card
// backdrop: the inline data URI plus the unscaled bytes the shared #查看原图
// receipt needs. A missing provider or a normalization failure keeps the
// gradient card.
func bakeryCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request bakery.BackgroundImageRequest) bakery.BackgroundImage {
	if deps.Illustration == nil {
		return bakery.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      bakery.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return bakery.BackgroundImage{}
	}
	background := bakery.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
}

// minigamesCardBackground converts the shared illustration into the minigames
// card backdrop: the inline data URI plus the unscaled bytes the shared
// #查看原图 receipt needs. A missing provider or a normalization failure keeps
// the gradient card.
func minigamesCardBackground(ctx context.Context, deps app.ExtraPluginDeps, request minigames.BackgroundImageRequest) minigames.BackgroundImage {
	if deps.Illustration == nil {
		return minigames.BackgroundImage{}
	}
	picture, err := deps.Illustration.Illustration(ctx, logier.IllustrationRequest{
		Kind:      minigames.PluginID,
		AccountID: request.AccountID,
		GroupID:   request.GroupID,
		UserID:    request.UserID,
		Store:     request.Store,
	})
	if err != nil || len(picture.Data) == 0 {
		return minigames.BackgroundImage{}
	}
	background := minigames.BackgroundImage{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original, background.OriginalMIME = original, mime
	return background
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

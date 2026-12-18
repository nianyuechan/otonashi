package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/dispatch"
	"github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/render"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// ReplayPlugins builds the production plugin list without starting the adapter,
// control server or host probes. The caller supplies a manager with offline
// backends, registers the instances and releases shared assets after Stop.
func ReplayPlugins(m *plugin.Manager, settings *pluginconfig.Registry, extras func(ExtraPluginDeps) []sdk.Plugin) ([]sdk.Plugin, func() error) {
	logger := slog.New(slog.DiscardHandler)
	a := &App{plugins: m, settings: settings, logger: logger, startedAt: time.Now(), dispatcher: dispatch.New(logger), renderer: &render.Client{}}
	list := a.builtinPlugins(emojiAccountTable{}, logier.WelcomeOptions{Avatar: func(context.Context, int64) ([]byte, error) { return nil, nil }})
	list = append(list, extras(ExtraPluginDeps{Illustration: a.illustration, Status: a.statusSnapshot})...)
	return list, func() error {
		if a.illustrationStop != nil {
			return a.illustrationStop()
		}
		return nil
	}
}

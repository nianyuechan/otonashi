// Command livescope is the explicitly enabled restricted live-integration
// instance. It runs the ordinary product assembly (config.Load → app.RunWith)
// behind a single-account, single-user, single-group admission gate:
//
//   - QQ 1486632609's private messages to bot 2081344177;
//   - that same user's message events in group 975187093.
//
// Every other user, group, bot account and every non-message event is rejected
// before the plugin manager, so it cannot invoke a provider, write plugin
// state or send a reply. The gate is an application option, not a change to
// plugins.allow_users/allow_groups or the SDK policy contract, and the default
// Otonashi entry point never sets it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

const (
	liveAccountID = int64(2081344177)
	liveUserID    = int64(1486632609)
	liveGroupID   = int64(975187093)
)

type options struct {
	configPath string
	scope      app.LiveScope
}

// prepare validates the explicit enable flag and the config path before the
// process is allowed to load the application. The scope itself is fixed: no
// command-line value can widen it.
func prepare(args []string) (options, error) {
	flags := flag.NewFlagSet("livescope", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enable := flags.Bool("enable-live-scope", false, "必须显式传入才会启动受限联调实例")
	configPath := flags.String("config", "", "受限联调实例的 YAML 配置路径")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("不接受位置参数")
	}
	if !*enable {
		return options{}, errors.New("-enable-live-scope 必须显式传入")
	}
	if strings.TrimSpace(*configPath) == "" {
		return options{}, errors.New("-config 必须指定受限实例配置")
	}
	return options{
		configPath: *configPath,
		scope: app.LiveScope{
			AccountID: liveAccountID, UserID: liveUserID, GroupID: liveGroupID,
		},
	}, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	options, err := prepare(args)
	if err != nil {
		fmt.Fprintf(stderr, "livescope 拒绝执行：%v\n", err)
		return 2
	}
	cfg, err := config.Load(options.configPath)
	if err != nil {
		fmt.Fprintf(stderr, "读取受限联调配置失败：%v\n", err)
		return 2
	}
	fmt.Fprintf(stdout, "受限联调范围：账号 %d；私聊 %d；群 %d（其余用户、群、账号与非消息事件在业务处理前拒绝）。\n",
		options.scope.AccountID, options.scope.UserID, options.scope.GroupID)
	if err := app.RunWith(ctx, cfg, app.Options{LiveScope: &options.scope}); err != nil {
		fmt.Fprintf(stderr, "受限联调实例退出：%v\n", err)
		return 1
	}
	return 0
}

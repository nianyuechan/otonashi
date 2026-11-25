package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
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
		if recover() != nil {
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
	return app.RunWith(ctx, cfg, app.Options{ConfigPath: *configPath})
}

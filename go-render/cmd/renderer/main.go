package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/internal/httpapi"
	"github.com/nianyuechan/otonashi/go-render/internal/observability"
	"github.com/nianyuechan/otonashi/go-render/internal/renderer"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := ParseFlags(os.Args[1:], os.Getenv)
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	pprofBound, stopPprof, err := observability.StartPprof(cfg.PprofAddr)
	if err != nil {
		logger.Error("pprof startup failed", "error", err)
		os.Exit(1)
	}
	defer stopPprof()
	if pprofBound != "" {
		logger.Info("pprof loopback server listening", "addr", pprofBound)
	}

	registry := prometheus.NewRegistry()
	metrics := renderer.NewMetrics(registry)
	provider, err := renderer.LookupProvider(cfg.Provider)
	if err != nil {
		logger.Error("invalid render provider", "error", err, "available", renderer.ProviderNames())
		os.Exit(2)
	}
	service := renderer.NewService(func(ctx context.Context) (renderer.Browser, error) {
		return provider.Factory(ctx, renderer.ProviderConfig{ChromiumPath: cfg.Chromium, AllowNetwork: cfg.AllowNetwork})
	}, renderer.Config{
		Concurrency:         cfg.Concurrency,
		QueueSize:           cfg.QueueSize,
		BrowserStartTimeout: cfg.BrowserStartTimeout,
	}, logger, metrics)

	startCtx, cancelStart := context.WithTimeout(context.Background(), cfg.BrowserStartTimeout+time.Duration(cfg.Concurrency)*5*time.Second)
	if err := service.Start(startCtx); err != nil {
		cancelStart()
		logger.Error("renderer startup failed", "error", err)
		os.Exit(1)
	}
	cancelStart()

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           httpapi.NewHandler(service, httpapi.Config{MaxTimeout: cfg.MaxTimeout, BodyLimit: cfg.BodyLimit, AuthToken: cfg.AuthToken, Logger: logger, Registry: registry}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.ListenAndServe() }()
	logger.Info("HTTP server listening", "addr", cfg.Addr)

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	var serveErr error
	select {
	case <-signalCtx.Done():
		logger.Info("shutdown signal received")
	case serveErr = <-serverErrors:
		if !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("HTTP server stopped", "error", serveErr)
		}
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()
	shutdownErr := server.Shutdown(shutdownCtx)
	closeErr := service.Close(shutdownCtx)
	if shutdownErr != nil || closeErr != nil || (serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed)) {
		logger.Error("renderer stopped with errors", "http_shutdown_error", shutdownErr, "service_close_error", closeErr, "serve_error", serveErr)
		os.Exit(1)
	}
	logger.Info("renderer stopped")
}

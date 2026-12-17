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
	logger.Info("browser executable resolved", "source", cfg.ChromiumSource)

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

	var webpageService *renderer.WebpageService
	// webpageRenderer stays a true nil interface unless the pool really started,
	// so the handler's own nil check sees "disabled" instead of a typed-nil
	// pointer that only the Inspect receiver guard can catch.
	var webpageRenderer httpapi.WebpageRenderer
	if cfg.AllowWebpage {
		// Any failure below exits before the normal shutdown path runs, so
		// the already-started main render browser has to be closed here to
		// keep Chromium from outliving the process.
		closeMainService := func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
			defer cancel()
			if closeErr := service.Close(closeCtx); closeErr != nil {
				logger.Error("renderer shutdown failed", "error", closeErr)
			}
		}
		ports, err := cfg.WebpagePorts()
		if err != nil {
			logger.Error("invalid webpage port list", "error", err)
			closeMainService()
			os.Exit(2)
		}
		upstreamProxy, err := renderer.ParseUpstreamProxy(cfg.WebpageProxy)
		if err != nil {
			logger.Error("invalid webpage upstream proxy", "error", err)
			closeMainService()
			os.Exit(2)
		}
		webpageService = renderer.NewWebpageService(context.Background(), renderer.WebpageServiceConfig{
			ChromiumPath:  cfg.Chromium,
			Concurrency:   cfg.WebpageConcurrency,
			QueueSize:     cfg.WebpageQueueSize,
			MaxTimeout:    cfg.MaxTimeout,
			StartTimeout:  cfg.BrowserStartTimeout,
			AllowedPorts:  ports,
			UpstreamProxy: cfg.WebpageProxy,
			Logger:        logger,
		})
		if err := webpageService.Start(); err != nil {
			logger.Error("webpage service startup failed", "error", err)
			_ = webpageService.Close()
			closeMainService()
			os.Exit(1)
		}
		defer func() { _ = webpageService.Close() }()
		webpageRenderer = webpageService
		logger.Info("webpage inspection pool started", "concurrency", cfg.WebpageConcurrency, "queue_size", cfg.WebpageQueueSize, "upstream_proxy_enabled", upstreamProxy != nil)
	}

	server := &http.Server{
		Addr: cfg.Addr,
		Handler: httpapi.NewHandler(service, httpapi.Config{
			MaxTimeout: cfg.MaxTimeout,
			BodyLimit:  cfg.BodyLimit,
			AuthToken:  cfg.AuthToken,
			Logger:     logger,
			Registry:   registry,
			Webpage:    webpageRenderer,
			FileRoot:   cfg.FileRoot,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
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
	var webpageCloseErr error
	if webpageService != nil {
		webpageCloseErr = webpageService.CloseContext(shutdownCtx)
	}
	closeErr := service.Close(shutdownCtx)
	if shutdownErr != nil || closeErr != nil || webpageCloseErr != nil || (serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed)) {
		logger.Error("renderer stopped with errors", "http_shutdown_error", shutdownErr, "webpage_close_error", webpageCloseErr, "service_close_error", closeErr, "serve_error", serveErr)
		os.Exit(1)
	}
	logger.Info("renderer stopped")
}

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

type Renderer interface {
	Render(context.Context, api.Request) ([]byte, error)
}

// WebpageRenderer is the optional, independent webpage inspection pool. A nil
// implementation means the feature is administratively disabled; the endpoint
// still exists and returns webpage_disabled rather than 404 or 500.
type WebpageRenderer interface {
	Inspect(context.Context, api.WebpageRequest) (api.WebpageResponse, error)
}

// readinessReporter is the optional pool surface behind GET /readyz. The
// production render service implements it; a renderer without it is reported
// as not ready rather than being assumed healthy.
type readinessReporter interface {
	Readiness() api.Readiness
}

type Config struct {
	MaxTimeout time.Duration
	BodyLimit  int64
	AuthToken  string
	Logger     *slog.Logger
	Registry   *prometheus.Registry
	Webpage    WebpageRenderer
	// FileRoot is the optional allowlist directory for file_path rendering. An
	// empty value keeps file:// rendering disabled, so the default deployment
	// only accepts inline HTML and cannot read arbitrary local files.
	FileRoot string
}

type handler struct {
	renderer  Renderer
	webpage   WebpageRenderer
	maxTime   time.Duration
	bodyLimit int64
	authToken string
	logger    *slog.Logger
	fileRoot  string
	requestID atomic.Uint64
}

func NewHandler(renderer Renderer, cfg Config) http.Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	h := &handler{
		renderer:  renderer,
		webpage:   cfg.Webpage,
		maxTime:   cfg.MaxTimeout,
		bodyLimit: cfg.BodyLimit,
		authToken: cfg.AuthToken,
		logger:    cfg.Logger,
		fileRoot:  cfg.FileRoot,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/render", h.requireAuth(h.render))
	mux.HandleFunc("POST /v1/webpage", h.requireAuth(h.webpageInspect))
	// /healthz stays a pure liveness probe: it answers 200 even while Chromium
	// is restarting, so an orchestrator does not restart a process that is
	// merely not ready yet. /readyz is the traffic gate.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", h.readyz)
	mux.Handle("GET /metrics", promhttp.HandlerFor(cfg.Registry, promhttp.HandlerOpts{}))
	return h.logRequests(mux)
}

func (h *handler) render(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, h.bodyLimit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req api.Request
	if err := decoder.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "request body too large"})
			return
		}
		writeError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "invalid JSON request"})
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "request must contain one JSON object"})
		return
	}
	if err := req.Validate(h.maxTime); err != nil {
		writeError(w, err)
		return
	}
	if req.FilePath != "" {
		if err := h.validateFilePath(&req); err != nil {
			writeError(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Options.TimeoutMS)*time.Millisecond)
	defer cancel()
	image, err := h.renderer.Render(ctx, req)
	if err != nil {
		var apiErr *api.Error
		if !errors.As(err, &apiErr) {
			h.logger.Error("render failed", "error", err)
			apiErr = &api.Error{Code: api.CodeInternal, Message: "render failed"}
		}
		writeError(w, apiErr)
		return
	}
	w.Header().Set("Content-Type", "image/"+req.Options.ImageFormat)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

// validateFilePath enforces the file:// allowlist: only existing .html files
// inside the configured root are rendered, and every other path is rejected
// before the renderer ever sees it. Both the root and the target are resolved
// through symlinks/junctions first, so a link inside the root cannot expose a
// file outside it; the request then carries the resolved paths, which keeps the
// renderer's own subresource allowlist comparing the same real locations.
func (h *handler) validateFilePath(req *api.Request) *api.Error {
	if h.fileRoot == "" {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path rendering is disabled"}
	}
	if !filepath.IsAbs(req.FilePath) || !strings.EqualFold(filepath.Ext(req.FilePath), ".html") {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path must be an absolute .html path"}
	}
	root, err := filepath.EvalSymlinks(h.fileRoot)
	if err != nil {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path rendering root is unavailable"}
	}
	target, err := filepath.EvalSymlinks(filepath.Clean(req.FilePath))
	if err != nil {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path must be an existing regular file"}
	}
	if !pathInsideRoot(root, target) {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path must stay inside the configured root"}
	}
	if !strings.EqualFold(filepath.Ext(target), ".html") {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path must be an absolute .html path"}
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return &api.Error{Code: api.CodeInvalidArgument, Message: "file_path must be an existing regular file"}
	}
	req.FilePath = target
	req.FileRoot = root
	return nil
}

// pathInsideRoot reports whether candidate is root itself or one of its
// descendants. The paths must already be symlink-resolved by the caller.
func pathInsideRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func (h *handler) webpageInspect(w http.ResponseWriter, r *http.Request) {
	if h.webpage == nil {
		writeWebpageError(w, &api.Error{Code: api.CodeWebpageDisabled, Message: "webpage inspection is disabled; start go-render with -allow-webpage"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, h.bodyLimit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var req api.WebpageRequest
	if err := decoder.Decode(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeWebpageError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "request body too large"})
			return
		}
		writeWebpageError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "invalid JSON request"})
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeWebpageError(w, &api.Error{Code: api.CodeInvalidArgument, Message: "request must contain one JSON object"})
		return
	}
	if err := req.Validate(api.WebpageLimits{MaxTimeout: h.maxTime}); err != nil {
		writeWebpageError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.Options.TimeoutMS)*time.Millisecond)
	defer cancel()
	response, err := h.webpage.Inspect(ctx, req)
	if err != nil {
		var apiErr *api.Error
		if !errors.As(err, &apiErr) {
			h.logger.Error("webpage inspection failed", "error", err)
			apiErr = &api.Error{Code: api.CodeUnavailable, Message: "webpage inspection failed"}
		} else if apiErr.Code == api.CodeInternal {
			// The client only gets the sanitized message below; the real
			// internal cause stays in the server log.
			h.logger.Error("webpage inspection failed", "error", apiErr.Message)
		}
		writeWebpageError(w, apiErr)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, response)
}

func writeWebpageError(w http.ResponseWriter, err *api.Error) {
	// writeError maps CodeInternal to the /v1/render wording, so the webpage
	// endpoint answers its own sanitized message before delegating the rest.
	if err.Code == api.CodeInternal {
		writeJSON(w, http.StatusInternalServerError, api.ErrorResponse{Error: &api.Error{
			Code:    api.CodeInternal,
			Message: "webpage inspection failed",
		}})
		return
	}
	writeError(w, err)
}

// readyz serves the traffic readiness probe. It answers 503 whenever the pool
// is unusable: the service is not accepting work, Chromium is not running, or
// the renderer cannot report its state at all.
func (h *handler) readyz(w http.ResponseWriter, _ *http.Request) {
	state := api.Readiness{Status: "not_ready", Reason: "renderer does not report readiness"}
	if reporter, ok := h.renderer.(readinessReporter); ok {
		state = reporter.Readiness()
	}
	if state.Ready {
		if state.Status == "" {
			state.Status = "ready"
		}
	} else {
		if state.Status == "" {
			state.Status = "not_ready"
		}
		if state.Reason == "" {
			state.Reason = "renderer is not ready"
		}
	}
	status := http.StatusOK
	if !state.Ready {
		status = http.StatusServiceUnavailable
	}
	// The optional webpage pool never gates the main render queue.
	webpage := "disabled"
	if h.webpage != nil {
		webpage = "unknown"
		if p, ok := h.webpage.(interface{ WebpageReady() bool }); ok {
			webpage = "not_ready"
			if p.WebpageReady() {
				webpage = "ready"
			}
		}
	}
	writeJSON(w, status, struct {
		api.Readiness
		Webpage string `json:"webpage"`
	}{state, webpage})
}

func writeError(w http.ResponseWriter, err *api.Error) {
	status := http.StatusInternalServerError
	switch err.Code {
	case api.CodeUnauthorized:
		status = http.StatusUnauthorized
	case api.CodeInvalidArgument:
		status = http.StatusBadRequest
		if err.Message == "request body too large" {
			status = http.StatusRequestEntityTooLarge
		}
	case api.CodeTimeout:
		status = http.StatusGatewayTimeout
	case api.CodePageCrashed, api.CodeBrowserUnavailable:
		status = http.StatusBadGateway
	case api.CodeQueueFull:
		status = http.StatusTooManyRequests
	case api.CodeWebpageDisabled:
		status = http.StatusServiceUnavailable
	case api.CodeWebpageBlocked:
		status = http.StatusForbidden
	case api.CodeWebpageTooLarge:
		status = http.StatusRequestEntityTooLarge
	case api.CodeUnavailable:
		status = http.StatusServiceUnavailable
	case api.CodeInternal:
		err = &api.Error{Code: api.CodeInternal, Message: "render failed"}
	}
	writeJSON(w, status, api.ErrorResponse{Error: err})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (h *handler) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)
		h.logger.Info("http request",
			"request_id", fmt.Sprintf("r-%d", h.requestID.Add(1)),
			"method", r.Method,
			"path", r.URL.Path,
			"status", wrapped.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

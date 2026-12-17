package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/control/ui"
	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	maxConfigBodyBytes = 1 << 20
	maxBackgroundBytes = 16 << 20
	pluginOpTimeout    = 10 * time.Second
	renderProbeTimeout = 800 * time.Millisecond
	backgroundTimeout  = 5 * time.Second
	helpCardTimeout    = 8 * time.Second
)

type overviewResponse struct {
	GeneratedAt   string                           `json:"generated_at"`
	UptimeSeconds float64                          `json:"uptime_seconds"`
	OneBot        observability.OneBotStatus       `json:"onebot"`
	Dispatcher    observability.DispatcherStatus   `json:"dispatcher"`
	Render        observability.RenderStatus       `json:"render"`
	RenderProbe   *renderProbeView                 `json:"render_probe,omitempty"`
	Plugins       pluginSummary                    `json:"plugins"`
	Accounts      []accountView                    `json:"accounts"`
	TriggerStats  observability.TriggerStatsStatus `json:"trigger_stats"`
	// Host carries the same read-only host view as GET /api/host so the
	// overview renders the host card on its first frame without a request
	// waterfall.
	Host *hostSnapshot `json:"host,omitempty"`
}

type renderProbeView struct {
	OK        bool `json:"ok"`
	LatencyMS int  `json:"latency_ms"`
}

type pluginSummary struct {
	Running int      `json:"running"`
	IDs     []string `json:"ids"`
}

type accountView struct {
	AccountID string `json:"account_id"`
	Online    bool   `json:"online"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	snapshot := observability.StatusSnapshot{}
	if s.opts.Status != nil {
		snapshot = s.opts.Status()
	}
	response := overviewResponse{
		GeneratedAt:   snapshot.GeneratedAt,
		UptimeSeconds: snapshot.UptimeSeconds,
		OneBot:        snapshot.OneBot,
		Dispatcher:    snapshot.Dispatcher,
		Render:        snapshot.Render,
		Plugins: pluginSummary{
			Running: snapshot.Plugins.Running,
			IDs:     append([]string(nil), snapshot.Plugins.IDs...),
		},
		Accounts:     []accountView{},
		TriggerStats: snapshot.TriggerStats,
	}
	if response.Plugins.IDs == nil {
		response.Plugins.IDs = []string{}
	}
	if response.TriggerStats.Plugins == nil {
		response.TriggerStats.Plugins = map[string]uint64{}
	}
	if s.opts.Accounts != nil {
		for _, account := range s.opts.Accounts() {
			response.Accounts = append(response.Accounts, accountView{
				AccountID: MaskAccountID(account.AccountID),
				Online:    account.Online,
			})
		}
	}
	if s.opts.RenderProbe != nil {
		ctx, cancel := context.WithTimeout(r.Context(), renderProbeTimeout)
		started := time.Now()
		err := s.opts.RenderProbe(ctx)
		cancel()
		response.RenderProbe = &renderProbeView{
			OK:        err == nil,
			LatencyMS: int(time.Since(started) / time.Millisecond),
		}
	}
	response.Host = s.hostSnapshot()
	writeJSON(w, http.StatusOK, response)
}

// hostSnapshot returns the current host view, or nil when the server was
// built without a sampler.
func (s *Server) hostSnapshot() *hostSnapshot {
	if s == nil || s.host == nil {
		return nil
	}
	return s.host()
}

// handleHost serves the read-only host view on its own so the host card can
// refresh without touching the rest of the overview.
func (s *Server) handleHost(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.hostSnapshot())
}

func (s *Server) handleBackground(w http.ResponseWriter, r *http.Request) {
	data, contentType := s.resolveBackground(r.Context())
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (s *Server) resolveBackground(parent context.Context) ([]byte, string) {
	if s.opts.Background != nil {
		ctx, cancel := context.WithTimeout(parent, backgroundTimeout)
		data, rawType, err := s.opts.Background(ctx)
		cancel()
		if err == nil && len(data) > 0 && len(data) <= maxBackgroundBytes {
			if mediaType, ok := allowedBackgroundContentType(rawType); ok {
				return data, mediaType
			}
		}
	}
	if fallback, ok := ui.AssetByName("control-bg.webp"); ok {
		return fallback.Body, fallback.ContentType
	}
	return nil, ""
}

func allowedBackgroundContentType(raw string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	mediaType = strings.ToLower(mediaType)
	switch mediaType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return mediaType, true
	default:
		return "", false
	}
}

type pluginView struct {
	ID                  string           `json:"id"`
	Kind                string           `json:"kind"`
	ManageableLifecycle bool             `json:"manageable_lifecycle"`
	Version             string           `json:"version"`
	Description         string           `json:"description"`
	Priority            int              `json:"priority"`
	Capabilities        []string         `json:"capabilities"`
	Running             bool             `json:"running"`
	Rules               []ruleView       `json:"rules"`
	Tasks               int              `json:"tasks"`
	Schema              sdk.ConfigSchema `json:"schema"`
	HasSchema           bool             `json:"has_schema"`
}

type ruleView struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Event       string `json:"event"`
	Pattern     string `json:"pattern"`
	Permission  string `json:"permission"`
}

type pluginsResponse struct {
	Plugins  []pluginView `json:"plugins"`
	Revision uint64       `json:"settings_revision"`
}

func (s *Server) handlePlugins(w http.ResponseWriter, r *http.Request) {
	infos := append([]PluginInfo(nil), s.opts.Plugins.List()...)
	sort.SliceStable(infos, func(i, j int) bool { return infos[i].ID < infos[j].ID })
	response := pluginsResponse{Plugins: make([]pluginView, 0, len(infos)), Revision: s.opts.Settings.Revision()}
	for _, info := range infos {
		kind := info.Kind
		if kind == "" {
			kind = PluginKindPlugin
		}
		view := pluginView{
			ID: info.ID, Kind: kind, ManageableLifecycle: kind != PluginKindShared,
			Version: info.Version, Description: info.Description,
			Priority: info.Priority, Running: info.Running, Tasks: info.Tasks,
			Capabilities: append([]string(nil), info.Capabilities...),
			Rules:        make([]ruleView, 0, len(info.Rules)),
		}
		if view.Capabilities == nil {
			view.Capabilities = []string{}
		}
		for _, rule := range info.Rules {
			view.Rules = append(view.Rules, ruleView{
				ID: rule.ID, Description: rule.Description, Event: rule.Event,
				Pattern: rule.Pattern, Permission: string(rule.Permission),
			})
		}
		if schema, ok := s.opts.Plugins.Schema(info.ID); ok {
			view.Schema = publicSchema(schema)
			view.HasSchema = true
		}
		if view.Schema.Fields == nil {
			view.Schema.Fields = []sdk.ConfigField{}
		}
		response.Plugins = append(response.Plugins, view)
	}
	writeJSON(w, http.StatusOK, response)
}

type pluginOpResponse struct {
	PluginID string `json:"plugin_id"`
	Running  bool   `json:"running"`
}

func (s *Server) handlePluginEnable(w http.ResponseWriter, r *http.Request) {
	s.handlePluginOp(w, r, true)
}

func (s *Server) handlePluginDisable(w http.ResponseWriter, r *http.Request) {
	s.handlePluginOp(w, r, false)
}

func (s *Server) handlePluginOp(w http.ResponseWriter, r *http.Request, enable bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_plugin_id", "plugin id is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pluginOpTimeout)
	defer cancel()
	var err error
	if enable {
		err = s.opts.Plugins.Enable(ctx, id)
	} else {
		err = s.opts.Plugins.Disable(ctx, id)
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrUnknownPlugin):
			writeError(w, http.StatusNotFound, "unknown_plugin", "plugin is not known to this assembly")
		case errors.Is(err, ErrLifecycleUnmanaged):
			writeError(w, http.StatusConflict, "lifecycle_unmanaged", ErrLifecycleUnmanaged.Error())
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			writeError(w, http.StatusGatewayTimeout, "plugin_timeout", "plugin operation did not finish in time")
		default:
			s.logger.Error("control plugin operation failed", "plugin", id, "enable", enable, "error", withoutPath(err))
			writeError(w, http.StatusConflict, "plugin_operation_failed", "plugin operation failed; see server logs")
		}
		return
	}
	writeJSON(w, http.StatusOK, pluginOpResponse{PluginID: id, Running: enable})
}

type pluginConfigResponse struct {
	PluginID string           `json:"plugin_id"`
	Revision uint64           `json:"revision"`
	Writable bool             `json:"writable"`
	Schema   sdk.ConfigSchema `json:"schema"`
	Layers   layersView       `json:"layers"`
}

type layersView struct {
	Defaults map[string]any            `json:"defaults"`
	User     map[string]any            `json:"user"`
	Groups   map[string]map[string]any `json:"groups"`
}

func (s *Server) handlePluginConfigGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_plugin_id", "plugin id is required")
		return
	}
	known := s.pluginKnown(id)
	layers, revision, ok := s.opts.Settings.LayersWithRevision(id)
	if !ok {
		if !known {
			writeError(w, http.StatusNotFound, "unknown_plugin", "plugin is not known to this assembly")
			return
		}
		layers = pluginconfig.Layers{}
	}
	schema, hasSchema := s.opts.Plugins.Schema(id)
	view := layersView{
		Defaults: map[string]any{}, User: map[string]any{}, Groups: map[string]map[string]any{},
	}
	if len(layers.Defaults) > 0 {
		view.Defaults = maskFields(layers.Defaults, schema)
	}
	if len(layers.User) > 0 {
		view.User = maskFields(layers.User, schema)
	}
	for selector, fields := range layers.Groups {
		view.Groups[selector] = maskFields(fields, schema)
	}
	response := pluginConfigResponse{
		PluginID: id, Revision: revision,
		Writable: hasSchema && len(schema.Fields) > 0, Schema: publicSchema(schema), Layers: view,
	}
	if response.Schema.Fields == nil {
		response.Schema.Fields = []sdk.ConfigField{}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handlePluginConfigPut(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_plugin_id", "plugin id is required")
		return
	}
	if !s.pluginKnown(id) {
		writeError(w, http.StatusNotFound, "unknown_plugin", "plugin is not known to this assembly")
		return
	}
	schema, hasSchema := s.opts.Plugins.Schema(id)
	if !hasSchema || len(schema.Fields) == 0 {
		writeError(w, http.StatusBadRequest, "schema_unavailable", ErrSchemaUnavailable.Error())
		return
	}
	var request layersRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "request body must contain defaults, user, groups, group_patches, promote_user_to_defaults or expected_revision")
		return
	}
	revision, err := s.opts.Settings.UpdateLayers(r.Context(), id, func(current pluginconfig.Layers, currentRevision uint64) (pluginconfig.Layers, error) {
		if request.ExpectedRevision != nil && *request.ExpectedRevision != currentRevision {
			return pluginconfig.Layers{}, &revisionConflictError{current: currentRevision}
		}
		merged, mergeErr := mergeLayers(current, request, schema)
		if mergeErr != nil {
			return pluginconfig.Layers{}, &invalidSettingsError{err: mergeErr}
		}
		// Validate the final layers with the same rules the loader applies: group
		// selectors, non-empty keys and JSON serializability. This runs inside the
		// settings write lock, before the file is touched.
		if _, validateErr := pluginconfig.New(map[string]pluginconfig.Layers{id: merged}); validateErr != nil {
			return pluginconfig.Layers{}, &invalidSettingsError{err: validateErr}
		}
		return merged, nil
	})
	if err != nil {
		var invalid *invalidSettingsError
		var conflict *revisionConflictError
		switch {
		case errors.As(err, &conflict):
			writeError(w, http.StatusConflict, "revision_conflict", fmt.Sprintf("configuration revision changed (current %d); reload the latest settings and retry", conflict.current))
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, "invalid_settings", invalid.Error())
		case errors.Is(err, ErrNoConfigFile):
			writeError(w, http.StatusConflict, "no_config_file", ErrNoConfigFile.Error())
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeError(w, http.StatusGatewayTimeout, "save_timeout", "configuration save did not finish in time")
		default:
			s.logger.Error("control settings save failed", "plugin", id, "error", withoutPath(err))
			writeError(w, http.StatusUnprocessableEntity, "save_failed", "configuration save failed; the original file was kept")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"plugin_id": id, "revision": revision,
		"restart_required": false, "saved": true,
	})
}

// invalidSettingsError marks a merge or validation failure returned from the
// UpdateLayers callback so the handler keeps mapping it to 400 invalid_settings
// instead of a storage failure.
type invalidSettingsError struct{ err error }

func (e *invalidSettingsError) Error() string { return e.err.Error() }
func (e *invalidSettingsError) Unwrap() error { return e.err }

// revisionConflictError marks an optimistic-lock rejection returned from the
// UpdateLayers callback so the handler maps it to HTTP 409 revision_conflict
// without writing the file or publishing a new snapshot.
type revisionConflictError struct{ current uint64 }

func (e *revisionConflictError) Error() string {
	return fmt.Sprintf("configuration revision conflict (current %d)", e.current)
}

func (s *Server) pluginKnown(id string) bool {
	for _, info := range s.opts.Plugins.List() {
		if info.ID == id {
			return true
		}
	}
	return false
}

// publicSchema removes secret defaults before a schema leaves the process. A
// default is documentation, but a plugin author could mistakenly put a real
// credential there; the control plane must not turn that into an API leak.
func publicSchema(schema sdk.ConfigSchema) sdk.ConfigSchema {
	view := schema
	view.Fields = append([]sdk.ConfigField(nil), schema.Fields...)
	for i := range view.Fields {
		if view.Fields[i].Secret {
			view.Fields[i].Default = nil
		}
	}
	return view
}

type systemConfigResponse struct {
	Entries              []systemEntryView `json:"entries"`
	RestartRequiredCount int               `json:"restart_required_count"`
}

type systemEntryView struct {
	Key             string `json:"key"`
	Value           any    `json:"value"`
	Secret          bool   `json:"secret"`
	RestartRequired bool   `json:"restart_required"`
	Description     string `json:"description,omitempty"`
}

func (s *Server) handleSystemConfig(w http.ResponseWriter, r *http.Request) {
	response := systemConfigResponse{Entries: []systemEntryView{}}
	if s.opts.SystemConfig != nil {
		for _, entry := range s.opts.SystemConfig() {
			value := entry.Value
			if entry.Secret {
				value = maskSecretValue(value)
			}
			if entry.RestartRequired {
				response.RestartRequiredCount++
			}
			response.Entries = append(response.Entries, systemEntryView{
				Key: entry.Key, Value: value, Secret: entry.Secret,
				RestartRequired: entry.RestartRequired, Description: entry.Description,
			})
		}
	}
	sort.SliceStable(response.Entries, func(i, j int) bool { return response.Entries[i].Key < response.Entries[j].Key })
	writeJSON(w, http.StatusOK, response)
}

type setupSaveResponse struct {
	OK              bool   `json:"ok"`
	RestartRequired bool   `json:"restart_required"`
	Message         string `json:"message"`
}

func (s *Server) setupFileStore() *FileStore {
	if s == nil || s.opts.FileStore == nil || strings.TrimSpace(s.opts.FileStore.Path()) == "" {
		return nil
	}
	return s.opts.FileStore
}

// handleSetupConfigGet returns only the whitelisted top-level setup fields.
// The access token is represented by a boolean so the plaintext secret never
// appears in any admin response.
func (s *Server) handleSetupConfigGet(w http.ResponseWriter, r *http.Request) {
	store := s.setupFileStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "setup_unavailable", "当前未提供配置文件，无法读取首次向导配置")
		return
	}
	config, err := store.ReadSetupConfig()
	if err != nil {
		s.logger.Warn("control setup config read failed", "error", withoutPath(err))
		if errors.Is(err, ErrNoConfigFile) {
			writeError(w, http.StatusServiceUnavailable, "setup_unavailable", "当前未提供配置文件，无法读取首次向导配置")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "setup_unavailable", "无法读取当前配置文件")
		return
	}
	writeJSON(w, http.StatusOK, config)
}

// handleSetupConfigPut validates the three whitelisted fields and atomically
// writes config.yaml. Saving never hot-applies the connection: the response
// always asks the operator to restart Otonashi.
func (s *Server) handleSetupConfigPut(w http.ResponseWriter, r *http.Request) {
	store := s.setupFileStore()
	if store == nil {
		writeError(w, http.StatusServiceUnavailable, "setup_unavailable", "当前未提供配置文件，无法保存首次向导配置")
		return
	}
	var request SetupConfigInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxConfigBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求体必须是包含 onebot_url、access_token、render_url 的 JSON")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pluginOpTimeout)
	defer cancel()
	if err := store.SaveSetupConfig(ctx, request); err != nil {
		switch {
		case errors.Is(err, errSetupInvalid):
			writeError(w, http.StatusBadRequest, "invalid_setup", err.Error())
		case errors.Is(err, ErrNoConfigFile):
			writeError(w, http.StatusServiceUnavailable, "setup_unavailable", "当前未提供配置文件，无法保存首次向导配置")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeError(w, http.StatusGatewayTimeout, "save_timeout", "配置保存超时，请重试")
		default:
			s.logger.Error("control setup save failed", "error", withoutPath(err))
			writeError(w, http.StatusUnprocessableEntity, "save_failed", "配置保存失败，原文件已保留")
		}
		return
	}
	writeJSON(w, http.StatusOK, setupSaveResponse{
		OK: true, RestartRequired: true, Message: "配置已保存，请重启音无生效",
	})
}

type helpCardResponse struct {
	Image     bool   `json:"image"`
	Text      string `json:"text"`
	Reason    string `json:"reason,omitempty"`
	Cached    bool   `json:"cached"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// handleHelpCard serves one already-authorized, render-only help snapshot.
// format=image (the default) returns the PNG bytes for an <img> element;
// format=json returns the same snapshot plus the plain-text fallback and
// cold/hot diagnostics. The handler never sees a sender, account id or plugin.
func (s *Server) handleHelpCard(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "image"
	}
	if format != "image" && format != "json" {
		writeError(w, http.StatusBadRequest, "invalid_format", "format must be image or json")
		return
	}
	if s.opts.HelpCard == nil {
		writeError(w, http.StatusServiceUnavailable, "help_unavailable", "帮助卡片尚未接入渲染服务")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), helpCardTimeout)
	defer cancel()
	card, err := s.opts.HelpCard(ctx)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			s.logger.Warn("control help card timed out", "timeout", helpCardTimeout.String())
			writeError(w, http.StatusGatewayTimeout, "help_timeout", "帮助卡片渲染超时")
		case errors.Is(err, context.Canceled):
			// The browser went away; there is no one to receive an error body.
		default:
			s.logger.Warn("control help card unavailable", "error", withoutPath(err))
			writeError(w, http.StatusServiceUnavailable, "help_unavailable", "帮助卡片暂时不可用")
		}
		return
	}
	if format == "json" {
		writeJSON(w, http.StatusOK, helpCardResponse{
			Image: len(card.Image) > 0, Text: card.Text, Reason: card.Reason,
			Cached: card.Cached, ElapsedMS: card.Elapsed.Milliseconds(),
		})
		return
	}
	if len(card.Image) == 0 {
		// The detailed reason is available in format=json for the UI. The image
		// endpoint only returns a fixed, safe message so an upstream render error
		// can never leak a path or backend detail through the error body.
		writeError(w, http.StatusServiceUnavailable, "help_degraded", "帮助卡片暂时只有文本，请查看文本兜底")
		return
	}
	contentType := http.DetectContentType(card.Image)
	if contentType != "image/png" && contentType != "image/jpeg" {
		s.logger.Warn("control help card returned non-image bytes", "content_type", contentType)
		writeError(w, http.StatusServiceUnavailable, "help_invalid_image", "帮助卡片返回了无法识别的图片")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(card.Image)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Otonashi-Help-Cached", boolHeader(card.Cached))
	w.Header().Set("X-Otonashi-Help-Elapsed-Ms", strconv.FormatInt(card.Elapsed.Milliseconds(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(card.Image)
}

func boolHeader(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

// MaskAccountID keeps enough digits for an operator to recognize a route while
// removing the full identifier from every control-plane response. The masking
// rule itself lives in observability so the runtime log ring and the API cannot
// drift apart.
func MaskAccountID(id int64) string {
	return observability.MaskAccountID(id)
}

func maskSecretValue(value any) any {
	if text, ok := value.(string); ok {
		if text == "" {
			return ""
		}
		return secretMask
	}
	if value == nil {
		return ""
	}
	return "***"
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(true)
	_ = encoder.Encode(payload)
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{Code: code, Message: message}})
}

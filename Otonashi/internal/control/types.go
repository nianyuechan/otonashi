// Package control implements the built-in, opt-in web control plane described
// by ADR 0025. It owns an HTTP listener on loopback, its own authentication
// and CSRF boundary, and a small read/write API over state the application
// already owns. Diagnostics probe only loopback readiness and local proxy ports.
package control

import (
	"context"
	"errors"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/observability"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// ErrUnknownPlugin reports an operation on a plugin id the assembly does not
// know. It is distinct from a plugin that exists but is currently unloaded.
var ErrUnknownPlugin = errors.New("unknown plugin")

// ErrNoConfigFile reports a write attempt when the application was started
// without an explicit configuration path. No filename is guessed in that case.
var ErrNoConfigFile = errors.New("no configuration file path supplied at startup")

// ErrSchemaUnavailable reports a settings write for a plugin that does not
// declare a usable configuration schema. Reading its current layers remains
// possible; writing arbitrary YAML is not.
var ErrSchemaUnavailable = errors.New("plugin does not declare a writable configuration schema")

// ErrLifecycleUnmanaged reports an enable/disable attempt on a registered
// shared configuration namespace. Such an entry has settings but no plugin
// instance, so the control plane must not call Load/Unload for it.
var ErrLifecycleUnmanaged = errors.New("shared configuration has no plugin lifecycle")

const (
	// PluginKindPlugin is an ordinary sdk.Plugin entry with a lifecycle.
	PluginKindPlugin = "plugin"
	// PluginKindShared is a registered settings namespace owned by a shared
	// service. It can be configured but cannot be enabled or disabled.
	PluginKindShared = "shared"
)

// Account is one sanitized account-route entry used by /api/overview.
type Account struct {
	AccountID int64
	Online    bool
}

// PluginInfo is one plugin catalogue entry assembled by the application. It
// contains static descriptor metadata and rule summaries only: no handler, no
// configuration values and no event payload.
type PluginInfo struct {
	ID           string
	Version      string
	Description  string
	Priority     int
	Capabilities []string
	Running      bool
	Rules        []RuleInfo
	Tasks        int
	// Kind is PluginKindPlugin when empty. PluginKindShared marks a settings
	// namespace that has no loadable plugin instance.
	Kind string
}

// RuleInfo is a read-only summary of one registered rule.
type RuleInfo struct {
	ID          string
	Description string
	Event       string
	Pattern     string
	Permission  sdk.Permission
}

// PluginCatalog is the application-owned plugin view. Implementations must be
// safe for concurrent use: the control server calls them from HTTP handlers
// while the dispatcher keeps running.
type PluginCatalog interface {
	List() []PluginInfo
	Schema(pluginID string) (sdk.ConfigSchema, bool)
	// Enable starts a known plugin. Enabling an already running plugin is a
	// no-op; an unknown id reports ErrUnknownPlugin.
	Enable(ctx context.Context, pluginID string) error
	// Disable drains and unloads a known plugin. Disabling an already unloaded
	// plugin is a no-op; an unknown id reports ErrUnknownPlugin.
	Disable(ctx context.Context, pluginID string) error
}

// SettingsService is the application-owned plugin settings view and write path.
type SettingsService interface {
	Revision() uint64
	// Layers returns the currently published four layers for pluginID.
	Layers(pluginID string) (pluginconfig.Layers, bool)
	// LayersWithRevision returns pluginID's layers and the revision from the
	// same immutable snapshot.
	LayersWithRevision(pluginID string) (pluginconfig.Layers, uint64, bool)
	// Save validates, persists and hot-applies one plugin's layers. The
	// returned revision belongs to the settings view published after the save.
	Save(ctx context.Context, pluginID string, layers pluginconfig.Layers) (uint64, error)
	// UpdateLayers atomically reads pluginID's current layers and revision,
	// applies merge, validates and persists/hot-applies the result while holding
	// the settings write lock. Concurrent updates for the same plugin are
	// serialized, so two writers touching different layers cannot drop each
	// other's changes. A merge error aborts without touching the file or the
	// live view.
	UpdateLayers(ctx context.Context, pluginID string, merge func(current pluginconfig.Layers, revision uint64) (pluginconfig.Layers, error)) (uint64, error)
}

// SystemEntry is one whitelisted core configuration value. The application
// decides the whitelist and performs masking; the control plane adds no keys of
// its own and never reads the configuration file for this view.
type SystemEntry struct {
	Key             string
	Value           any
	Secret          bool
	RestartRequired bool
	Description     string
}

// LogQuery is a validated read-only query over the in-memory runtime log ring.
// The control plane owns validation; the injected function owns the data.
type LogQuery struct {
	// Level is one of LogLevelAll, LogLevelInfo, LogLevelWarn, LogLevelError.
	Level string
	// Keyword is a case-insensitive needle matched against the message, the
	// level and every sanitized attribute key and value.
	Keyword string
	// Since returns only entries with Seq > Since, which is how the console
	// polls incrementally.
	Since uint64
	// Limit is validated to 1..MaxLogLimit.
	Limit int
}

// LogAttr is one sanitized structured field.
type LogAttr struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// LogEntry is one sanitized runtime log record.
type LogEntry struct {
	Seq     uint64    `json:"seq"`
	Time    string    `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"msg"`
	Attrs   []LogAttr `json:"attrs"`
}

// LogResponse is the /api/logs payload. Every field is already sanitized by
// the ring; the control plane adds no data of its own.
type LogResponse struct {
	Entries        []LogEntry `json:"entries"`
	LatestSeq      uint64     `json:"latest_seq"`
	TotalCaptured  uint64     `json:"total_captured"`
	Capacity       int        `json:"capacity"`
	DroppedTotal   uint64     `json:"dropped_total"`
	EffectiveLevel string     `json:"effective_level"`
}

// HelpCard is the render-only help snapshot supplied by the application. Image
// is already a finished PNG when non-empty; Text is the same plain-text menu a
// chat fallback would use. The control plane never sees the menu model, account
// id, group id, renderer or plugin instance behind it.
type HelpCard struct {
	Image   []byte
	Text    string
	Reason  string
	Cached  bool
	Elapsed time.Duration
}

// HelpCardService renders or reads the cached help card. It must be safe for
// concurrent calls and must honour the context deadline; it never sends a chat
// message and never writes configuration.
type HelpCardService func(context.Context) (HelpCard, error)

// Options wires the server to application-owned state. Status, Accounts and
// RenderProbe may be nil; the corresponding fields are then reported empty.
type Options struct {
	Listen     string
	Token      string
	SessionTTL time.Duration
	Logger     Logger
	Now        func() time.Time

	Diagnostics DiagnosticConfig
	Status      func() observability.StatusSnapshot
	Accounts    func() []Account
	RenderProbe func(context.Context) error
	// Host optionally supplies the application's shared host sampler. When nil
	// the control plane builds and primes a private one, so /api/host and the
	// overview keep working exactly as before.
	Host func() *observability.HostSnapshot
	// Background optionally supplies a runtime illustration for the
	// authenticated web console backdrop. Control never enumerates directories
	// or opens paths on disk; when nil or unavailable, /api/background falls
	// back to the embedded static illustration.
	Background func(context.Context) (data []byte, contentType string, err error)
	// Logs optionally serves the read-only, already sanitized runtime log ring.
	// Control never reads log files and never owns the ring; when nil,
	// /api/logs reports 503 instead of pretending an empty log.
	Logs func(context.Context, LogQuery) (LogResponse, error)
	// HelpCard optionally renders the read-only help menu card for the control
	// plane. When nil, /api/help/card reports 503 instead of inventing an image.
	HelpCard HelpCardService

	Plugins      PluginCatalog
	Settings     SettingsService
	SystemConfig func() []SystemEntry
	// FileStore optionally supplies the whitelisted top-level configuration
	// read/write used by the first-run setup wizard. When nil (or configured
	// without a path), /api/system/setup reports 503 instead of guessing a
	// filename or panicking.
	FileStore *FileStore
}

// Logger is the minimal logging surface used by the control plane. It keeps
// the package independent from a concrete slog handler while still allowing a
// test double. Messages never include tokens, request bodies or file contents.
type Logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

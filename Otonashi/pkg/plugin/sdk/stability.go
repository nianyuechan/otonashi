package sdk

// Stability tells a plugin author how much they may rely on an exported SDK
// symbol. It is a declaration, not a version number: this package is released
// together with the core, so there is nothing to negotiate at runtime.
//
// Three levels are used. There is deliberately no "internal" level: anything
// exported from this package is reachable by plugin authors, so calling it
// internal would be a promise the compiler cannot keep. Implementation details
// live in packages under internal/ instead.
type Stability uint8

const (
	// StabilityStable means the symbol is a contract. Removing it, renaming it,
	// changing its type, or changing its documented semantics breaks plugins and
	// requires an ADR plus a migration note (see ADR 0004).
	StabilityStable Stability = iota
	// StabilityExperimental means the symbol may change or disappear in any
	// release. A plugin may use it, but must not treat its shape as settled.
	StabilityExperimental
	// StabilityReserved means the symbol exists as a placeholder and must not be
	// depended on. It carries no behavioural guarantee yet.
	StabilityReserved
)

// String returns the lowercase level name used in documentation and errors.
func (s Stability) String() string {
	switch s {
	case StabilityStable:
		return "stable"
	case StabilityExperimental:
		return "experimental"
	case StabilityReserved:
		return "reserved"
	default:
		return "unknown"
	}
}

// stabilityIndex is the single source of truth for what a plugin may rely on.
// Every exported top-level symbol in this package must appear here; the
// contract test in stability_test.go reads the package AST and fails otherwise.
var stabilityIndex = map[string]Stability{
	// Plugin identity and lifecycle.
	"Plugin":     StabilityStable,
	"Descriptor": StabilityStable,

	// Registration surface.
	"Router":      StabilityStable,
	"Rule":        StabilityStable,
	"Result":      StabilityStable,
	"HandlerFunc": StabilityStable,
	"RegexEngine": StabilityStable,
	"RegexRE2":    StabilityStable,
	"Stop":        StabilityStable,
	"Next":        StabilityStable,

	// Accept phase.
	"AcceptFunc":       StabilityStable,
	"AcceptDecision":   StabilityStable,
	"AcceptNextPlugin": StabilityStable,
	"AcceptBreak":      StabilityStable,
	"AcceptReturn":     StabilityStable,

	// Context and event model.
	"CommandArbiter": StabilityStable,
	"Context":        StabilityStable,
	"Event":          StabilityStable,
	"Segment":        StabilityStable,
	"SenderInfo":     StabilityStable,
	"RuntimeContext": StabilityStable,

	// Read-only queries (ADR 0009). A separate interface so existing Sender
	// implementations stay source-compatible.
	"Querier":         StabilityStable,
	"LoginInfo":       StabilityStable,
	"MessageRecord":   StabilityStable,
	"GroupMemberInfo": StabilityStable,

	// Optional group-member list query (ADR 0011). Separate from Querier so
	// existing Querier implementations keep compiling; the core facade always
	// implements it and returns ErrQueryUnavailable when the backend cannot.
	"GroupMemberLister": StabilityStable,

	// Optional group-info query (ADR 0031). Same rationale: a separate
	// interface keeps the stable Querier contract intact.
	"GroupInfo":        StabilityStable,
	"GroupInfoQuerier": StabilityStable,

	// Rendering contract (ADR 0010). Context.Render and TaskContext.Render are
	// always non-nil facades over Renderer, gated by generation, capability, and
	// backend availability.
	"Renderer":               StabilityStable,
	"RenderRequest":          StabilityStable,
	"RenderOptions":          StabilityStable,
	"RenderImage":            StabilityStable,
	"RenderOutcome":          StabilityStable,
	"ErrRenderUnavailable":   StabilityStable,
	"ErrRenderImageTooLarge": StabilityStable,
	"MaxRenderImageBytes":    StabilityStable,
	"WaitDocumentStable":     StabilityStable,

	// Safe HTML template binding (ADR 0009).
	"RenderHTMLTemplate": StabilityStable,
	"HTMLTemplate":       StabilityStable,
	"ParseHTMLTemplate":  StabilityStable,

	// Independent webpage inspection (ADR 0013). Separate from Renderer so
	// card rendering keeps its offline egress policy; Context.Webpage and
	// TaskContext.Webpage are always non-nil facades.
	"WebpageInspector":            StabilityStable,
	"WebpageRequest":              StabilityStable,
	"WebpageOptions":              StabilityStable,
	"WebpageResult":               StabilityStable,
	"WebpageMode":                 StabilityStable,
	"WebpageModeExtract":          StabilityStable,
	"WebpageModeScreenshot":       StabilityStable,
	"WebpageModeBoth":             StabilityStable,
	"WebpageWaitLoad":             StabilityStable,
	"WebpageWaitDOMContentLoaded": StabilityStable,
	"WebpageWaitNetworkIdle":      StabilityStable,
	"ErrWebpageUnavailable":       StabilityStable,
	"ErrWebpageDisabled":          StabilityStable,
	"ErrWebpageBlocked":           StabilityStable,
	"ErrWebpageTooLarge":          StabilityStable,

	// Sending.
	"Sender":        StabilityStable,
	"ForwardSender": StabilityStable,
	"PokeSender":    StabilityStable,
	"ForwardNode":   StabilityStable,
	"Poke":          StabilityStable,
	"Outgoing":      StabilityStable,
	"SendResult":    StabilityStable,

	// Message segment constructors.
	"Text":       StabilityStable,
	"ImagePNG":   StabilityStable,
	"ImageJPEG":  StabilityStable,
	"VideoFile":  StabilityStable,
	"VideoURL":   StabilityStable,
	"RecordFile": StabilityStable,
	"RecordURL":  StabilityStable,
	"At":         StabilityStable,
	"AtAll":      StabilityStable,
	"Reply":      StabilityStable,
	"Face":       StabilityStable,
	"Forward":    StabilityStable,

	// Reply-target extraction for quoted messages.
	"ReplyTargetID":        StabilityStable,
	"ReplyTargetMessageID": StabilityStable,

	// Sessions.
	"Session": StabilityStable,

	// Tasks.
	"Task":        StabilityStable,
	"TaskFunc":    StabilityStable,
	"TaskContext": StabilityStable,

	// Policy and permissions.
	"Policy":             StabilityStable,
	"Capability":         StabilityStable,
	"CapabilityMessages": StabilityStable,
	"CapabilityRender":   StabilityStable,
	"CapabilityStorage":  StabilityStable,
	"CapabilityWebpage":  StabilityStable,
	"Permission":         StabilityStable,
	"PermissionAll":      StabilityStable,
	"PermissionMaster":   StabilityStable,
	"PermissionOwner":    StabilityStable,
	"PermissionAdmin":    StabilityStable,
	"Permissions":        StabilityStable,

	// Storage.
	"KVStore":             StabilityStable,
	"ConfigView":          StabilityStable,
	"ErrKeyNotFound":      StabilityStable,
	"ErrStoreUnavailable": StabilityStable,
	"ErrStoreCommand":     StabilityStable,
	"ErrStoreClosed":      StabilityStable,
	"ErrInvalidKey":       StabilityStable,
	"ErrInvalidTTL":       StabilityStable,

	// Runtime errors.
	"ErrNotRunning":         StabilityStable,
	"ErrCapabilityRequired": StabilityStable,
	"ErrQueryUnavailable":   StabilityStable,

	// Reserved: exists, but must not be depended on yet.
	"Clock": StabilityReserved,

	// Optional plugin configuration metadata (ADR 0025). The extension point is
	// optional and separate from Plugin; field semantics may still be refined
	// before the control-plane UI phase, so the whole surface is experimental.
	"ConfigSchemaProvider": StabilityExperimental,
	"ConfigSchema":         StabilityExperimental,
	"ConfigField":          StabilityExperimental,
	"ConfigFieldKind":      StabilityExperimental,
	"ConfigFieldString":    StabilityExperimental,
	"ConfigFieldInt":       StabilityExperimental,
	"ConfigFieldFloat":     StabilityExperimental,
	"ConfigFieldBool":      StabilityExperimental,
	"ConfigFieldList":      StabilityExperimental,
	"ConfigFieldEnum":      StabilityExperimental,

	// This classification surface.
	"Stability":             StabilityStable,
	"StabilityStable":       StabilityStable,
	"StabilityExperimental": StabilityStable,
	"StabilityReserved":     StabilityStable,
	"StabilityOf":           StabilityStable,
}

// StabilityOf reports the declared level of an exported SDK symbol. The second
// result is false when the name is not part of the SDK contract table.
func StabilityOf(name string) (Stability, bool) {
	level, ok := stabilityIndex[name]
	return level, ok
}

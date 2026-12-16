// Package contractreplay is the first offline contract-replay slice for
// Otonashi (M0). It replays complete synthetic OneBot inputs with a
// static-spec reference and compares the real Go core's canonical observation
// against a versioned, hand-written expectation.
//
// The package deliberately stays a small, closed schema instead of a general
// script/plugin DSL: it does not load arbitrary modules, does not read
// historical raw logs, and does not run Node. Every expectation is reviewed
// from the Go SDK/ADR contract, an existing Go behaviour, or the original JS
// static source; it is never produced from the current run's own output.
package contractreplay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
)

// SchemaVersion is the only manifest schema this package accepts. An unknown
// version fails loudly instead of guessing defaults.
const SchemaVersion = 1

// SuiteName identifies the manifest format. A different suite is rejected so
// an unrelated JSON file cannot be mistaken for a replay manifest.
const SuiteName = "otonashi-m0-contract-replay"

// Hard bounds for the first version. They are intentionally small: a
// contract-replay suite is a reviewed fixture set, not a bulk log dump.
const (
	MaxManifestBytes = 4 << 20 // 4 MiB
	MaxCases         = 64
	MaxEventBytes    = 256 << 10 // 256 KiB per raw event
	MaxActions       = 64
	MaxErrors        = 32
	MaxStoreOps      = 128
	MaxRules         = 32
	MaxFieldNames    = 64
	MaxBasis         = 16
	MaxDifferences   = 32
	MaxSettings      = 16
	MaxGroups        = 32
	MaxPolicyIDs     = 64
	MaxRandValues    = 32
	MaxEmojiAccounts = 16
	MaxSeedEntries   = 16
	MaxMessageSegs   = 16
	// MaxSetupMessages bounds the deterministic get_msg table injected as the
	// plugin query backend.
	MaxSetupMessages = 16
)

// Source kinds and references accepted by this schema version. Only a
// synthetic case with a static-spec reference is executable in v1; everything
// else is carried without defaults and reported as unsupported/not-run.
const (
	SourceSynthetic = "synthetic"
	SourceHistory   = "history"

	ReferenceStaticSpec        = "static-spec"
	ReferenceHistoricalExtract = "historical-extract"

	CoverageSyntheticComplete = "synthetic-complete"
	CoverageSyntheticPartial  = "synthetic-partial"
	CoverageHistoricalPartial = "historical-partial"
)

// Basis layers record where a case's static expectation came from.
const (
	BasisGoContract     = "go-contract"
	BasisGoEnhancement  = "go-enhancement"
	BasisJSStaticSource = "js-static-source"
	BasisDoc            = "doc"
)

// Difference statuses are a closed set: an unconfirmed difference may not be
// renamed to "pass".
const (
	DifferenceReserved          = "reserved"
	DifferenceIntentionalChange = "intentional-change"
	DifferenceUnresolved        = "unresolved"
)

// Transport modes separate the controlled in-memory sender from the real
// OneBot wire path, and the pure decoder cases that execute no plugin.
const (
	TransportDecoder = "decoder"
	TransportMemory  = "memory"
	TransportWire    = "wire"
)

// Trace modes: a controlled SDK plugin records only callbacks that actually
// ran. Built-in plugins have no observation hook yet, so their rule trace is
// explicitly N/A instead of being inferred from a command name.
const (
	TraceSDK           = "sdk"
	TraceNotApplicable = "n/a"
)

// Manifest is the strict outer document. Every field is required unless
// documented as optional; unknown fields fail the load.
type Manifest struct {
	Suite         string `json:"suite"`
	SchemaVersion int    `json:"schema_version"`
	GeneratedBy   string `json:"generated_by"`
	Cases         []Case `json:"cases"`
}

// Case is one replay fixture.
type Case struct {
	CaseID    string `json:"case_id"`
	Profile   string `json:"profile"`
	Transport string `json:"transport"`
	Trace     string `json:"trace"`
	Source    Source `json:"source"`

	Coverage        string       `json:"coverage"`
	SyntheticFields []string     `json:"synthetic_fields"`
	MissingFields   []string     `json:"missing_fields"`
	Differences     []Difference `json:"differences"`
	Setup           Setup        `json:"setup"`

	// Event is the untouched OneBot JSON input. It stays a raw message so
	// protocol extensions are decoded by the real adapter, not this schema.
	Event    json.RawMessage `json:"event"`
	Expected Expectation     `json:"expected"`
}

// Source records the evidence class of a case.
type Source struct {
	Kind      string  `json:"kind"`
	Reference string  `json:"reference"`
	Basis     []Basis `json:"basis"`
}

// Basis is one static reference used to review this case.
type Basis struct {
	Layer  string `json:"layer"`
	Path   string `json:"path"`
	Symbol string `json:"symbol,omitempty"`
}

// Difference is a known behavioural divergence with its reviewed status.
type Difference struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// Setup carries the controlled configuration and dependency options for one
// case. It never contains production credentials or real account data.
type Setup struct {
	Policy        *PolicySetup              `json:"policy,omitempty"`
	Settings      map[string]SettingsLayers `json:"settings,omitempty"`
	Rand          []float64                 `json:"rand,omitempty"`
	Text          *TextStub                 `json:"text,omitempty"`
	Emoji         *EmojiStub                `json:"emoji,omitempty"`
	EmojiAccounts map[string]EmojiStub      `json:"emoji_accounts,omitempty"`
	Seed          []SeedEntry               `json:"seed,omitempty"`
	// Messages is an optional deterministic get_msg table. When it is empty the
	// plugin query backend stays nil, so every existing case keeps its exact
	// "query unavailable" behaviour.
	Messages map[string]QueryMessageStub `json:"messages,omitempty"`
	// WireErrorRetcode makes the loopback OneBot server fail send_msg with
	// this retcode, so the transport error path is observed on the wire.
	WireErrorRetcode int64 `json:"wire_error_retcode,omitempty"`
}

// QueryMessageStub is one reviewed answer for sdk.Querier.GetMessage. It only
// carries the fields the grading rules read, so a case cannot smuggle message
// bodies or credentials into the fixture.
type QueryMessageStub struct {
	MessageType string `json:"message_type,omitempty"`
	UserID      int64  `json:"user_id"`
	GroupID     int64  `json:"group_id,omitempty"`
}

// PolicySetup mirrors the controllable parts of sdk.Policy. Masters is keyed
// by the bot account id as a decimal string so no id passes through float64.
type PolicySetup struct {
	Masters     map[string][]int64 `json:"masters,omitempty"`
	AllowUsers  []int64            `json:"allow_users,omitempty"`
	DenyUsers   []int64            `json:"deny_users,omitempty"`
	AllowGroups []int64            `json:"allow_groups,omitempty"`
	DenyGroups  []int64            `json:"deny_groups,omitempty"`
	CooldownMS  int64              `json:"cooldown_ms,omitempty"`
}

// SettingsLayers is the JSON form of pluginconfig.Layers.
type SettingsLayers struct {
	Defaults JSONObject            `json:"defaults,omitempty"`
	User     JSONObject            `json:"user,omitempty"`
	Groups   map[string]JSONObject `json:"groups,omitempty"`
}

// TextStub configures the deterministic text provider injected into poke.
type TextStub struct {
	Mode  string `json:"mode"` // ok | empty | error
	Value string `json:"value,omitempty"`
}

// EmojiStub configures the deterministic emoji provider injected into poke.
type EmojiStub struct {
	Mode string `json:"mode"` // image | invalid | error | none
}

// SeedEntry pre-loads one plugin storage key before execution. Seeding is
// applied directly to the backing store and is never recorded as a business
// write.
type SeedEntry struct {
	Plugin string `json:"plugin"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	TTLMS  int64  `json:"ttl_ms,omitempty"`
}

// Expectation is the hand-written canonical expectation.
type Expectation struct {
	// Event, when present, is a full canonical event JSON produced by the
	// reviewed decoder contract; every field participates in the comparison.
	Event      json.RawMessage `json:"event,omitempty"`
	EventError string          `json:"event_error,omitempty"`
	// MatchedRules is nil ("not observed") for built-in plugins and required
	// for controlled SDK plugins.
	MatchedRules *[]string     `json:"matched_rules,omitempty"`
	Actions      []Action      `json:"actions,omitempty"`
	Errors       []ErrorRecord `json:"errors,omitempty"`
	Store        []StoreRecord `json:"store,omitempty"`
	// Silent marks a case that must produce no action, error, or store write.
	// It is explicit so a forgotten expectation cannot read as "silence".
	Silent bool `json:"silent,omitempty"`
}

// Action is one canonical outbound protocol action. For the wire transport
// Result is the response data matched to this action by echo; for the memory
// transport it is ignored.
type Action struct {
	Action string     `json:"action"`
	Params JSONObject `json:"params"`
	// Echo is captured transport metadata, never hand-written in an
	// expectation: the wire transport verifies it against the response frame.
	Echo   string     `json:"echo,omitempty"`
	Result JSONObject `json:"result,omitempty"`
}

// ErrorRecord is a stable error class, never a raw payload. Stage is the
// manager stage ("rule <id>", "accept", "session", "permission reply").
type ErrorRecord struct {
	Category string `json:"category"`
	Plugin   string `json:"plugin,omitempty"`
	Stage    string `json:"stage,omitempty"`
	Retcode  *int64 `json:"retcode,omitempty"`
}

// StoreRecord is one observed storage operation. Value is exact UTF-8 text;
// Result distinguishes a completed write (ok), a read hit (found), a read
// miss (not_found), a lost atomic race (conflict), an unapplied SetNX
// (not_stored), and a backend failure (error).
type StoreRecord struct {
	Op        string `json:"op"` // get | set | setnx | cas | delete
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	Value     string `json:"value,omitempty"`
	TTLMS     int64  `json:"ttl_ms,omitempty"`
	Result    string `json:"result"`
}

// JSONObject is an open JSON object with exact number literals. It decodes
// nested values with json.Number so a message id above 2^53 never round-trips
// through float64.
type JSONObject map[string]any

func (o *JSONObject) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	if err := requireEOF(decoder); err != nil {
		return err
	}
	if value == nil {
		*o = nil
		return nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("expected a JSON object")
	}
	*o = JSONObject(object)
	return nil
}

func (o JSONObject) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any(o))
}

var caseIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{2,119}$`)

func requireEOF(decoder *json.Decoder) error {
	var trailing json.RawMessage
	err := decoder.Decode(&trailing)
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return fmt.Errorf("trailing JSON value")
	}
	return err
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func duplicateString(values []string) string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			return value
		}
		seen[value] = struct{}{}
	}
	return ""
}

func parsePositiveID(text string) (int64, bool) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != text {
		return 0, false
	}
	return id, true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

package contractreplay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// SchemaError is a stable, categorised manifest failure. It never carries a
// raw payload: Detail is a short structural description.
type SchemaError struct {
	Code   string
	Path   string
	Detail string
}

func (e *SchemaError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Detail)
	}
	return fmt.Sprintf("%s at %s: %s", e.Code, e.Path, e.Detail)
}

func schemaError(code, path, detail string) error {
	return &SchemaError{Code: code, Path: path, Detail: detail}
}

// Load reads and validates one manifest file with a hard byte budget.
func Load(path string) (*Manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open manifest: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read manifest: %w", err)
	}
	if len(data) > MaxManifestBytes {
		return nil, schemaError("schema.limit", "", fmt.Sprintf("manifest exceeds %d bytes", MaxManifestBytes))
	}
	return Parse(data)
}

// Parse decodes a manifest strictly and validates it. The outer document
// rejects unknown fields; the raw event stays opaque so legal OneBot
// extensions are still handled by the real adapter decoder.
func Parse(data []byte) (*Manifest, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, classifyDecodeError(err)
	}
	if err := requireEOF(decoder); err != nil {
		return nil, schemaError("schema.trailing_json", "", "manifest has trailing JSON")
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func classifyDecodeError(err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return schemaError("schema.syntax", "", "manifest is not valid JSON")
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return schemaError("schema.type", typeErr.Field, "unexpected JSON type")
	}
	if strings.Contains(err.Error(), "unknown field") {
		return schemaError("schema.unknown_field", "", "manifest contains an unknown field")
	}
	return schemaError("schema.syntax", "", "manifest could not be decoded")
}

// Validate enforces the full v1 schema. It is exported so an executor can
// re-check a manifest it constructed in memory.
func (m *Manifest) Validate() error {
	if m.Suite != SuiteName {
		return schemaError("schema.suite", "suite", "unexpected suite name")
	}
	if m.SchemaVersion != SchemaVersion {
		return schemaError("schema.version", "schema_version", fmt.Sprintf("only schema version %d is supported", SchemaVersion))
	}
	if strings.TrimSpace(m.GeneratedBy) == "" || len(m.GeneratedBy) > 200 {
		return schemaError("schema.required", "generated_by", "generated_by must be 1..200 characters")
	}
	if len(m.Cases) == 0 || len(m.Cases) > MaxCases {
		return schemaError("schema.limit", "cases", fmt.Sprintf("cases must contain 1..%d entries", MaxCases))
	}
	seen := make(map[string]struct{}, len(m.Cases))
	for index := range m.Cases {
		item := &m.Cases[index]
		path := fmt.Sprintf("cases[%d]", index)
		if err := item.validate(path); err != nil {
			return err
		}
		if _, ok := seen[item.CaseID]; ok {
			return schemaError("schema.duplicate_case", path+".case_id", "duplicate case_id")
		}
		seen[item.CaseID] = struct{}{}
	}
	return nil
}

func (c *Case) validate(path string) error {
	if !caseIDPattern.MatchString(c.CaseID) {
		return schemaError("schema.required", path+".case_id", "case_id must be 3..120 lowercase path characters")
	}
	if err := c.validateProfile(path); err != nil {
		return err
	}
	switch c.Transport {
	case TransportDecoder, TransportMemory, TransportWire:
	default:
		return schemaError("schema.enum", path+".transport", "transport must be decoder, memory, or wire")
	}
	switch c.Trace {
	case TraceSDK, TraceNotApplicable:
	default:
		return schemaError("schema.enum", path+".trace", "trace must be sdk or n/a")
	}
	if err := c.Source.validate(path + ".source"); err != nil {
		return err
	}
	switch c.Coverage {
	case CoverageSyntheticComplete, CoverageSyntheticPartial, CoverageHistoricalPartial:
	default:
		return schemaError("schema.enum", path+".coverage", "unknown coverage")
	}
	if err := validateFieldNames(c.SyntheticFields, path+".synthetic_fields"); err != nil {
		return err
	}
	if err := validateFieldNames(c.MissingFields, path+".missing_fields"); err != nil {
		return err
	}
	// synthetic-complete claims a complete synthetic coverage; declaring
	// missing fields at the same time is a contradiction, not a warning.
	if c.Coverage == CoverageSyntheticComplete && len(c.MissingFields) != 0 {
		return schemaError("schema.conflict", path+".missing_fields",
			"synthetic-complete coverage cannot declare missing fields")
	}
	if err := c.validateDifferences(path); err != nil {
		return err
	}
	if err := c.Setup.validate(path + ".setup"); err != nil {
		return err
	}
	if len(c.Event) == 0 || len(c.Event) > MaxEventBytes {
		return schemaError("schema.limit", path+".event", fmt.Sprintf("event must be 1..%d bytes", MaxEventBytes))
	}
	if err := validateRawEvent(c.Event, path+".event"); err != nil {
		return err
	}
	return c.Expected.validate(path+".expected", c.Transport, c.Trace)
}

func validProfile(profile string) bool {
	if profile == "" || len(profile) > 64 {
		return false
	}
	for _, char := range profile {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '.' && char != '-' && char != '_' {
			return false
		}
	}
	return true
}

func (s Source) validate(path string) error {
	switch s.Kind {
	case SourceSynthetic, SourceHistory:
	default:
		return schemaError("schema.enum", path+".kind", "kind must be synthetic or history")
	}
	switch s.Reference {
	case ReferenceStaticSpec, ReferenceHistoricalExtract:
	default:
		return schemaError("schema.enum", path+".reference", "reference must be static-spec or historical-extract")
	}
	if len(s.Basis) == 0 || len(s.Basis) > MaxBasis {
		return schemaError("schema.limit", path+".basis", fmt.Sprintf("basis must contain 1..%d entries", MaxBasis))
	}
	for index, basis := range s.Basis {
		itemPath := fmt.Sprintf("%s.basis[%d]", path, index)
		switch basis.Layer {
		case BasisGoContract, BasisGoEnhancement, BasisJSStaticSource, BasisDoc:
		default:
			return schemaError("schema.enum", itemPath+".layer", "unknown basis layer")
		}
		if strings.TrimSpace(basis.Path) == "" || len(basis.Path) > 256 {
			return schemaError("schema.required", itemPath+".path", "basis path must be 1..256 characters")
		}
		if len(basis.Symbol) > 128 {
			return schemaError("schema.limit", itemPath+".symbol", "basis symbol is too long")
		}
	}
	return nil
}

func validateFieldNames(values []string, path string) error {
	if len(values) > MaxFieldNames {
		return schemaError("schema.limit", path, fmt.Sprintf("at most %d names are allowed", MaxFieldNames))
	}
	if duplicate := duplicateString(values); duplicate != "" {
		return schemaError("schema.duplicate_value", path, "field names must be unique")
	}
	for index, value := range values {
		if strings.TrimSpace(value) == "" || len(value) > 64 {
			return schemaError("schema.required", fmt.Sprintf("%s[%d]", path, index), "field name must be 1..64 characters")
		}
	}
	return nil
}

func (c *Case) validateDifferences(path string) error {
	if len(c.Differences) > MaxDifferences {
		return schemaError("schema.limit", path+".differences", fmt.Sprintf("at most %d differences are allowed", MaxDifferences))
	}
	seen := make(map[string]struct{}, len(c.Differences))
	for index, difference := range c.Differences {
		itemPath := fmt.Sprintf("%s.differences[%d]", path, index)
		if strings.TrimSpace(difference.ID) == "" || len(difference.ID) > 64 {
			return schemaError("schema.required", itemPath+".id", "difference id must be 1..64 characters")
		}
		if _, ok := seen[difference.ID]; ok {
			return schemaError("schema.duplicate_value", itemPath+".id", "difference ids must be unique")
		}
		seen[difference.ID] = struct{}{}
		switch difference.Status {
		case DifferenceReserved, DifferenceIntentionalChange, DifferenceUnresolved:
		default:
			return schemaError("schema.enum", itemPath+".status", "status must be reserved, intentional-change, or unresolved")
		}
		if strings.TrimSpace(difference.Reason) == "" || len(difference.Reason) > 512 {
			return schemaError("schema.required", itemPath+".reason", "reason must be 1..512 characters")
		}
	}
	return nil
}

func (s *Setup) validate(path string) error {
	if s.Policy != nil {
		if err := s.Policy.validate(path + ".policy"); err != nil {
			return err
		}
	}
	if len(s.Settings) > MaxSettings {
		return schemaError("schema.limit", path+".settings", fmt.Sprintf("at most %d plugin settings are allowed", MaxSettings))
	}
	for _, id := range sortedKeys(s.Settings) {
		layers := s.Settings[id]
		itemPath := path + ".settings." + id
		if strings.TrimSpace(id) == "" || len(id) > 64 {
			return schemaError("schema.required", itemPath, "plugin id must be 1..64 characters")
		}
		if err := validateObject(layers.Defaults, itemPath+".defaults"); err != nil {
			return err
		}
		if err := validateObject(layers.User, itemPath+".user"); err != nil {
			return err
		}
		if len(layers.Groups) > MaxGroups {
			return schemaError("schema.limit", itemPath+".groups", fmt.Sprintf("at most %d group layers are allowed", MaxGroups))
		}
		for _, selector := range sortedKeys(layers.Groups) {
			if !validGroupSelector(selector) {
				return schemaError("schema.value", itemPath+".groups."+selector, "invalid settings group selector")
			}
			if err := validateObject(layers.Groups[selector], itemPath+".groups."+selector); err != nil {
				return err
			}
		}
	}
	if len(s.Rand) > MaxRandValues {
		return schemaError("schema.limit", path+".rand", fmt.Sprintf("at most %d random values are allowed", MaxRandValues))
	}
	for index, value := range s.Rand {
		if value < 0 || value > 1 {
			return schemaError("schema.value", fmt.Sprintf("%s.rand[%d]", path, index), "random value must be within [0,1]")
		}
	}
	if s.Text != nil {
		switch s.Text.Mode {
		case "ok", "empty", "error":
		default:
			return schemaError("schema.enum", path+".text.mode", "text mode must be ok, empty, or error")
		}
		if len(s.Text.Value) > 4096 {
			return schemaError("schema.limit", path+".text.value", "text value is too long")
		}
	}
	if s.Emoji != nil {
		if err := s.Emoji.validate(path + ".emoji"); err != nil {
			return err
		}
	}
	if len(s.EmojiAccounts) > MaxEmojiAccounts {
		return schemaError("schema.limit", path+".emoji_accounts", fmt.Sprintf("at most %d accounts are allowed", MaxEmojiAccounts))
	}
	for _, account := range sortedKeys(s.EmojiAccounts) {
		if _, ok := parsePositiveID(account); !ok {
			return schemaError("schema.value", path+".emoji_accounts."+account, "account id must be a positive decimal integer")
		}
		stub := s.EmojiAccounts[account]
		if err := stub.validate(path + ".emoji_accounts." + account); err != nil {
			return err
		}
	}
	if len(s.Seed) > MaxSeedEntries {
		return schemaError("schema.limit", path+".seed", fmt.Sprintf("at most %d seed entries are allowed", MaxSeedEntries))
	}
	for index, entry := range s.Seed {
		itemPath := fmt.Sprintf("%s.seed[%d]", path, index)
		if strings.TrimSpace(entry.Plugin) == "" || len(entry.Plugin) > 64 {
			return schemaError("schema.required", itemPath+".plugin", "seed plugin must be 1..64 characters")
		}
		if len(entry.Key) == 0 || len(entry.Key) > 1024 {
			return schemaError("schema.required", itemPath+".key", "seed key must be 1..1024 bytes")
		}
		if len(entry.Value) > 4096 {
			return schemaError("schema.limit", itemPath+".value", "seed value is too long")
		}
		if entry.TTLMS < 0 || entry.TTLMS > 86_400_000 {
			return schemaError("schema.value", itemPath+".ttl_ms", "ttl_ms must be within 0..86400000")
		}
	}
	if len(s.Messages) > MaxSetupMessages {
		return schemaError("schema.limit", path+".messages", fmt.Sprintf("at most %d message stubs are allowed", MaxSetupMessages))
	}
	for _, id := range sortedKeys(s.Messages) {
		itemPath := path + ".messages." + id
		if _, ok := parsePositiveID(id); !ok {
			return schemaError("schema.value", itemPath, "message id must be a positive decimal integer")
		}
		stub := s.Messages[id]
		if stub.UserID <= 0 {
			return schemaError("schema.value", itemPath+".user_id", "user_id must be a positive integer")
		}
		if stub.GroupID < 0 {
			return schemaError("schema.value", itemPath+".group_id", "group_id must not be negative")
		}
		switch stub.MessageType {
		case "", "group", "private":
		default:
			return schemaError("schema.enum", itemPath+".message_type", "message_type must be empty, group, or private")
		}
	}
	if s.WireErrorRetcode < 0 || s.WireErrorRetcode > 9999 {
		return schemaError("schema.value", path+".wire_error_retcode", "wire_error_retcode must be within 0..9999")
	}
	return nil
}

func (p *PolicySetup) validate(path string) error {
	if len(p.Masters) > MaxPolicyIDs {
		return schemaError("schema.limit", path+".masters", fmt.Sprintf("at most %d master accounts are allowed", MaxPolicyIDs))
	}
	for _, account := range sortedKeys(p.Masters) {
		if _, ok := parsePositiveID(account); !ok {
			return schemaError("schema.value", path+".masters."+account, "account id must be a positive decimal integer")
		}
		if len(p.Masters[account]) > MaxPolicyIDs {
			return schemaError("schema.limit", path+".masters."+account, "master list is too long")
		}
		for index, user := range p.Masters[account] {
			if user <= 0 {
				return schemaError("schema.value", fmt.Sprintf("%s.masters.%s[%d]", path, account, index), "master user id must be positive")
			}
		}
	}
	for name, list := range map[string][]int64{
		"allow_users": p.AllowUsers, "deny_users": p.DenyUsers,
		"allow_groups": p.AllowGroups, "deny_groups": p.DenyGroups,
	} {
		if len(list) > MaxPolicyIDs {
			return schemaError("schema.limit", path+"."+name, "policy list is too long")
		}
		for index, id := range list {
			if id <= 0 {
				return schemaError("schema.value", fmt.Sprintf("%s.%s[%d]", path, name, index), "policy ids must be positive")
			}
		}
	}
	if p.CooldownMS < 0 || p.CooldownMS > 3_600_000 {
		return schemaError("schema.value", path+".cooldown_ms", "cooldown_ms must be within 0..3600000")
	}
	return nil
}

func (e EmojiStub) validate(path string) error {
	switch e.Mode {
	case "image", "invalid", "error", "none":
		return nil
	default:
		return schemaError("schema.enum", path+".mode", "emoji mode must be image, invalid, error, or none")
	}
}

func validateObject(object JSONObject, path string) error {
	if len(object) > MaxFieldNames {
		return schemaError("schema.limit", path, fmt.Sprintf("at most %d setting keys are allowed", MaxFieldNames))
	}
	data, err := json.Marshal(map[string]any(object))
	if err != nil {
		return schemaError("schema.value", path, "settings must be JSON serializable")
	}
	if len(data) > 32<<10 {
		return schemaError("schema.limit", path, "settings object is too large")
	}
	return nil
}

func validGroupSelector(selector string) bool {
	parts := strings.Split(selector, ":")
	if len(parts) == 0 || len(parts) > 2 {
		return false
	}
	for index, part := range parts {
		if part == "default" && index == len(parts)-1 {
			continue
		}
		if _, ok := parsePositiveID(part); !ok {
			return false
		}
	}
	return true
}

func validateRawEvent(raw json.RawMessage, path string) error {
	var object map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil {
		return schemaError("schema.event_shape", path, "event must be a JSON object")
	}
	if err := requireEOF(decoder); err != nil {
		return schemaError("schema.event_shape", path, "event has trailing JSON")
	}
	if _, ok := object["post_type"]; !ok {
		return schemaError("schema.required", path+".post_type", "event requires post_type")
	}
	return nil
}

func (e *Expectation) validate(path, transport, trace string) error {
	if len(e.Event) > MaxEventBytes {
		return schemaError("schema.limit", path+".event", "expected event is too large")
	}
	if len(e.Event) != 0 {
		if err := validateRawEvent(e.Event, path+".event"); err != nil {
			return err
		}
		if e.EventError != "" {
			return schemaError("schema.conflict", path, "event and event_error are mutually exclusive")
		}
	}
	if e.EventError != "" && !knownEventError(e.EventError) {
		return schemaError("schema.enum", path+".event_error", "unknown event error category")
	}
	if e.MatchedRules != nil {
		if trace != TraceSDK {
			return schemaError("schema.conflict", path+".matched_rules", "matched_rules requires trace=sdk")
		}
		if len(*e.MatchedRules) > MaxRules {
			return schemaError("schema.limit", path+".matched_rules", fmt.Sprintf("at most %d rules are allowed", MaxRules))
		}
	}
	if trace == TraceSDK && e.MatchedRules == nil {
		return schemaError("schema.required", path+".matched_rules", "trace=sdk requires matched_rules (use an empty list for no match)")
	}
	if trace == TraceNotApplicable && e.MatchedRules != nil {
		return schemaError("schema.conflict", path+".matched_rules", "built-in trace is not observable; matched_rules must be absent")
	}
	if len(e.Actions) > MaxActions {
		return schemaError("schema.limit", path+".actions", fmt.Sprintf("at most %d actions are allowed", MaxActions))
	}
	for index := range e.Actions {
		if err := e.Actions[index].validate(fmt.Sprintf("%s.actions[%d]", path, index), transport); err != nil {
			return err
		}
	}
	if len(e.Errors) > MaxErrors {
		return schemaError("schema.limit", path+".errors", fmt.Sprintf("at most %d errors are allowed", MaxErrors))
	}
	for index := range e.Errors {
		if err := e.Errors[index].validate(fmt.Sprintf("%s.errors[%d]", path, index)); err != nil {
			return err
		}
	}
	if len(e.Store) > MaxStoreOps {
		return schemaError("schema.limit", path+".store", fmt.Sprintf("at most %d store operations are allowed", MaxStoreOps))
	}
	for index := range e.Store {
		if err := e.Store[index].validate(fmt.Sprintf("%s.store[%d]", path, index), transport); err != nil {
			return err
		}
	}
	if e.Silent {
		if len(e.Actions) != 0 || len(e.Errors) != 0 || len(e.Store) != 0 || len(e.Event) != 0 || e.EventError != "" {
			return schemaError("schema.conflict", path+".silent", "silent cannot be combined with observable expectations")
		}
	}
	if transport == TransportDecoder {
		// A decoder case proves the decode contract: it must assert the
		// canonical event or an explicit decode error. Silence cannot stand in
		// for that assertion.
		if e.Silent {
			return schemaError("schema.conflict", path+".silent",
				"decoder cases must assert the canonical event or an event_error")
		}
		if len(e.Event) == 0 && e.EventError == "" {
			return schemaError("schema.required", path, "decoder cases require event or event_error")
		}
		if len(e.Actions) != 0 || len(e.Errors) != 0 || len(e.Store) != 0 {
			return schemaError("schema.conflict", path, "decoder cases cannot declare actions, errors, or store writes")
		}
		return nil
	}
	if !e.Silent && len(e.Event) == 0 && e.EventError == "" && len(e.Actions) == 0 && len(e.Errors) == 0 && len(e.Store) == 0 && e.MatchedRules == nil {
		return schemaError("schema.required", path, "execution cases require an expectation or silent=true")
	}
	return nil
}

func (a Action) validate(path, transport string) error {
	if a.Action != "send_msg" && a.Action != "delete_msg" {
		return schemaError("schema.enum", path+".action", "only send_msg and delete_msg are replayable in v1")
	}
	if a.Params == nil {
		return schemaError("schema.required", path+".params", "action params are required")
	}
	required := []string{"message_id"}
	if a.Action == "send_msg" {
		required = []string{"message_type", "user_id", "group_id", "message"}
	}
	for _, key := range required {
		if _, ok := a.Params[key]; !ok {
			return schemaError("schema.required", path+".params."+key, "missing required action parameter")
		}
	}
	if a.Action == "send_msg" {
		message, ok := a.Params["message"].([]any)
		if !ok || len(message) == 0 || len(message) > MaxMessageSegs {
			return schemaError("schema.value", path+".params.message", fmt.Sprintf("message must contain 1..%d segments", MaxMessageSegs))
		}
	}
	if a.Result != nil && transport != TransportWire {
		return schemaError("schema.conflict", path+".result", "result is only comparable on the wire transport")
	}
	if a.Echo != "" {
		return schemaError("schema.conflict", path+".echo", "echo is transport-generated and must not be written into an expectation")
	}
	return nil
}

func (e ErrorRecord) validate(path string) error {
	if !knownErrorCategory(e.Category) {
		return schemaError("schema.enum", path+".category", "unknown error category")
	}
	if len(e.Plugin) > 64 || len(e.Stage) > 96 {
		return schemaError("schema.limit", path, "error metadata is too long")
	}
	if e.Retcode != nil && *e.Retcode == 0 {
		return schemaError("schema.value", path+".retcode", "retcode must be non-zero")
	}
	return nil
}

func (s StoreRecord) validate(path, transport string) error {
	switch s.Op {
	case "set", "delete", "get":
	default:
		return schemaError("schema.enum", path+".op", "store op must be set, delete, or get")
	}
	if strings.TrimSpace(s.Namespace) == "" || len(s.Namespace) > 128 {
		return schemaError("schema.required", path+".namespace", "store namespace must be 1..128 characters")
	}
	if len(s.Key) == 0 || len(s.Key) > 1024 {
		return schemaError("schema.required", path+".key", "store key must be 1..1024 bytes")
	}
	if len(s.Value) > 4096 {
		return schemaError("schema.limit", path+".value", "store value is too long")
	}
	if s.TTLMS < 0 || s.TTLMS > 86_400_000 {
		return schemaError("schema.value", path+".ttl_ms", "ttl_ms must be within 0..86400000")
	}
	switch s.Result {
	case "ok", "found", "not_found", "error":
	default:
		return schemaError("schema.enum", path+".result", "store result must be ok, found, not_found, or error")
	}
	switch s.Op {
	case "set", "delete":
		if s.Result != "ok" && s.Result != "error" {
			return schemaError("schema.value", path+".result", "set/delete result must be ok or error")
		}
	case "get":
		if s.Result != "found" && s.Result != "not_found" && s.Result != "error" {
			return schemaError("schema.value", path+".result", "get result must be found, not_found, or error")
		}
	}
	if transport == TransportDecoder {
		return schemaError("schema.conflict", path, "decoder cases cannot declare store writes")
	}
	return nil
}

func knownEventError(category string) bool {
	switch category {
	case "decode.invalid_json", "decode.message_required", "decode.message_empty", "decode.message_type", "decode.segment_shape", "decode.post_type":
		return true
	default:
		return false
	}
}

func knownErrorCategory(category string) bool {
	switch category {
	case "handler.error", "handler.panic", "sdk.capability_required", "sdk.not_running",
		"transport.api_error", "transport.timeout", "context.canceled", "context.deadline":
		return true
	default:
		return false
	}
}

// validateForRun applies the full schema to a case that may have been
// constructed in memory, then enforces runnability. RunCase calls it so a
// direct Case cannot bypass the gates that Parse and RunManifest enforce.
func (c *Case) validateForRun() error {
	if err := c.validate("case"); err != nil {
		return err
	}
	if !c.Runnable() {
		return fmt.Errorf("case %q is not runnable: %s", c.CaseID, c.NotRunReason())
	}
	return nil
}

// UnresolvedDifferenceIDs returns the declared differences whose status is
// still unresolved. An unresolved difference is carried evidence, never a
// passing assertion.
func (c *Case) UnresolvedDifferenceIDs() []string {
	var ids []string
	for _, difference := range c.Differences {
		if difference.Status == DifferenceUnresolved {
			ids = append(ids, difference.ID)
		}
	}
	return ids
}

// Runnable reports whether v1 may execute this case. Historical or partial
// evidence is carried but never counted as pass, and a case that still
// declares an unresolved difference is not runnable either.
func (c *Case) Runnable() bool {
	if c.Source.Kind != SourceSynthetic ||
		c.Source.Reference != ReferenceStaticSpec ||
		c.Coverage != CoverageSyntheticComplete {
		return false
	}
	return len(c.UnresolvedDifferenceIDs()) == 0
}

// NotRunReason explains why a carried case is not executed.
func (c *Case) NotRunReason() string {
	if ids := c.UnresolvedDifferenceIDs(); len(ids) != 0 {
		return "unresolved differences: " + strings.Join(ids, ", ")
	}
	switch {
	case c.Source.Kind != SourceSynthetic:
		return "source kind " + c.Source.Kind + " is not executed in v1"
	case c.Source.Reference != ReferenceStaticSpec:
		return "reference " + c.Source.Reference + " is not executed in v1"
	case c.Coverage != CoverageSyntheticComplete:
		return "coverage " + c.Coverage + " is not executed in v1"
	default:
		return ""
	}
}

package contractreplay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func minimalManifest(caseJSON string) string {
	return `{
  "suite": "otonashi-m0-contract-replay",
  "schema_version": 1,
  "generated_by": "unit fixture",
  "cases": [` + caseJSON + `]
}`
}

func silentCase(id string) string {
	return fmt.Sprintf(`{
  "case_id": %q,
  "profile": "b1.poke",
  "transport": "memory",
  "trace": "n/a",
  "source": {
    "kind": "synthetic",
    "reference": "static-spec",
    "basis": [{"layer": "go-contract", "path": "plugins/logier/poke.go", "symbol": "handlePoke"}]
  },
  "coverage": "synthetic-complete",
  "synthetic_fields": [],
  "missing_fields": [],
  "differences": [],
  "setup": {},
  "event": {
    "post_type": "notice",
    "notice_type": "notify",
    "sub_type": "poke",
    "self_id": 10,
    "user_id": 20,
    "target_id": 30
  },
  "expected": {"silent": true}
}`, id)
}

func TestParseAcceptsSilentSyntheticCase(t *testing.T) {
	manifest, err := Parse([]byte(minimalManifest(silentCase("unit/silent/poke"))))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	item := manifest.Cases[0]
	if !item.Runnable() {
		t.Fatalf("case should be runnable: %s", item.NotRunReason())
	}
}

func TestParseRejectsUnknownOuterField(t *testing.T) {
	data := `{
  "suite": "otonashi-m0-contract-replay",
  "schema_version": 1,
  "generated_by": "unit fixture",
  "extra": true,
  "cases": []
}`
	_, err := Parse([]byte(data))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.unknown_field" {
		t.Fatalf("Parse() error = %v, want schema.unknown_field", err)
	}
}

func TestParseRejectsUnknownCaseField(t *testing.T) {
	badCase := strings.Replace(silentCase("unit/silent/poke"), `"expected": {"silent": true}`, `"expected": {"silent": true}, "unknown": 1`, 1)
	_, err := Parse([]byte(minimalManifest(badCase)))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.unknown_field" {
		t.Fatalf("Parse() error = %v, want schema.unknown_field", err)
	}
}

func TestParseRejectsTrailingJSON(t *testing.T) {
	_, err := Parse([]byte(minimalManifest(silentCase("unit/silent/poke")) + `{"extra":true}`))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.trailing_json" {
		t.Fatalf("Parse() error = %v, want schema.trailing_json", err)
	}
}

func TestParseRejectsUnknownSchemaVersion(t *testing.T) {
	data := strings.Replace(minimalManifest(silentCase("unit/silent/poke")), `"schema_version": 1`, `"schema_version": 2`, 1)
	_, err := Parse([]byte(data))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.version" {
		t.Fatalf("Parse() error = %v, want schema.version", err)
	}
}

func TestParseRejectsDuplicateCaseID(t *testing.T) {
	cases := silentCase("unit/silent/poke") + "," + silentCase("unit/silent/poke")
	_, err := Parse([]byte(minimalManifest(cases)))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.duplicate_case" {
		t.Fatalf("Parse() error = %v, want schema.duplicate_case", err)
	}
}

func TestParseRejectsOversizedEvent(t *testing.T) {
	bigText := strings.Repeat("a", MaxEventBytes+1)
	badCase := strings.Replace(
		silentCase("unit/silent/poke"),
		`"target_id": 30`,
		fmt.Sprintf(`"target_id": 30, "padding": %q`, bigText),
		1,
	)
	_, err := Parse([]byte(minimalManifest(badCase)))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.limit" || schemaErr.Path != "cases[0].event" {
		t.Fatalf("Parse() error = %v, want schema.limit at cases[0].event", err)
	}
}

func TestParseRejectsSDKTraceWithoutRules(t *testing.T) {
	// A profile that really supports the sdk trace, so the matched_rules
	// requirement is the failure under test rather than the profile registry.
	badCase := strings.Replace(silentCase("unit/silent/poke"), `"profile": "b1.poke"`, `"profile": "core.order"`, 1)
	badCase = strings.Replace(badCase, `"trace": "n/a"`, `"trace": "sdk"`, 1)
	_, err := Parse([]byte(minimalManifest(badCase)))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.required" || schemaErr.Path != "cases[0].expected.matched_rules" {
		t.Fatalf("Parse() error = %v, want matched_rules requirement", err)
	}
}

func TestParseCarriesHistoryCaseAsNotRun(t *testing.T) {
	historyCase := strings.Replace(silentCase("unit/history/poke"), `"kind": "synthetic"`, `"kind": "history"`, 1)
	historyCase = strings.Replace(historyCase, `"reference": "static-spec"`, `"reference": "historical-extract"`, 1)
	manifest, err := Parse([]byte(minimalManifest(historyCase)))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	item := manifest.Cases[0]
	if item.Runnable() {
		t.Fatal("history case must not be runnable in v1")
	}
	if !strings.Contains(item.NotRunReason(), "not executed in v1") {
		t.Fatalf("NotRunReason() = %q", item.NotRunReason())
	}
}

func TestParseKeepsExactNumbersInSetup(t *testing.T) {
	preciseCase := strings.Replace(silentCase("unit/precision/poke"),
		`"setup": {}`,
		`"setup": {"settings": {"replay.config": {"defaults": {"big": 9007199254740993}}}}`,
		1)
	manifest, err := Parse([]byte(minimalManifest(preciseCase)))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	value := manifest.Cases[0].Setup.Settings["replay.config"].Defaults["big"]
	number, ok := value.(json.Number)
	if !ok {
		t.Fatalf("value type = %T, want json.Number", value)
	}
	if number.String() != "9007199254740993" {
		t.Fatalf("value = %s, want 9007199254740993", number)
	}
}

func TestParseRejectsSilentWithActions(t *testing.T) {
	badCase := strings.Replace(
		silentCase("unit/silent/poke"),
		`"expected": {"silent": true}`,
		`"expected": {"silent": true, "actions": [{"action": "delete_msg", "params": {"message_id": 1}}]}`,
		1,
	)
	_, err := Parse([]byte(minimalManifest(badCase)))
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) || schemaErr.Code != "schema.conflict" {
		t.Fatalf("Parse() error = %v, want schema.conflict", err)
	}
}

func TestLoadRejectsManifestOverBudget(t *testing.T) {
	path := t.TempDir() + "/big.json"
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", MaxManifestBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "schema.limit") {
		t.Fatalf("Load() error = %v, want schema.limit", err)
	}
}

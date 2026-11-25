package contractreplay

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// mutatedManifest loads one real manifest, keeps the first case, applies the
// mutation, and returns the re-serialised bytes so the parse-level gates are
// exercised instead of only the in-memory ones.
func mutatedManifest(t *testing.T, name string, mutate func(*Case)) []byte {
	t.Helper()
	manifest, err := Load(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("Load(%s) error = %v", name, err)
	}
	first := manifest.Cases[0]
	mutate(&first)
	manifest.Cases = []Case{first}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return data
}

func wantSchemaError(t *testing.T, err error, code, path string) {
	t.Helper()
	var schemaErr *SchemaError
	if !errors.As(err, &schemaErr) {
		t.Fatalf("error = %v, want *SchemaError", err)
	}
	if schemaErr.Code != code {
		t.Fatalf("error code = %s, want %s (%v)", schemaErr.Code, code, schemaErr)
	}
	if path != "" && schemaErr.Path != path {
		t.Fatalf("error path = %s, want %s (%v)", schemaErr.Path, path, schemaErr)
	}
}

func TestParseRejectsSyntheticCompleteWithMissingFields(t *testing.T) {
	data := mutatedManifest(t, "b1-core-manifest.json", func(c *Case) {
		c.MissingFields = []string{"event.message"}
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.conflict", "cases[0].missing_fields")
}

func TestUnresolvedDifferenceIsNotRunnable(t *testing.T) {
	data := mutatedManifest(t, "b1-core-manifest.json", func(c *Case) {
		c.Differences = []Difference{{
			ID: "review-unresolved", Status: DifferenceUnresolved,
			Reason: "unresolved compatibility difference must not count as strict pass",
		}}
	})
	manifest, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	item := manifest.Cases[0]
	if item.Runnable() {
		t.Fatal("a case with an unresolved difference must not be runnable")
	}
	if reason := item.NotRunReason(); !strings.Contains(reason, "review-unresolved") {
		t.Fatalf("NotRunReason() = %q, want the unresolved difference id", reason)
	}
}

func TestRunManifestReportsUnresolvedAsNotRun(t *testing.T) {
	data := mutatedManifest(t, "b1-core-manifest.json", func(c *Case) {
		c.Differences = []Difference{{
			ID: "review-unresolved", Status: DifferenceUnresolved,
			Reason: "unresolved compatibility difference must not count as strict pass",
		}}
	})
	manifest, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	result := RunManifest(context.Background(), manifest)[0]
	if result.Status != StatusNotRun {
		t.Fatalf("status = %s, want NOT_RUN", result.Status)
	}
	if !strings.Contains(result.Reason, "review-unresolved") {
		t.Fatalf("reason = %q, want the unresolved difference id", result.Reason)
	}
}

func TestRunCaseRejectsUnresolvedDifference(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Differences = append(fixture.Differences, Difference{
		ID: "review-direct", Status: DifferenceUnresolved, Reason: "direct RunCase must not bypass unresolved",
	})
	if _, err := RunCase(context.Background(), fixture); err == nil {
		t.Fatal("RunCase accepted a case with an unresolved difference")
	}
}

func TestReservedDifferenceDoesNotMaskFailingAssertion(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Differences = append(fixture.Differences, Difference{
		ID: "review-reserved", Status: DifferenceReserved, Reason: "status alone must not grant pass",
	})
	fixture.Expected.Actions[0].Params["message"] = []any{textSegment("X")}
	observation, err := RunCase(context.Background(), fixture)
	if err != nil {
		t.Fatalf("RunCase() error = %v", err)
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if len(diffs) == 0 {
		t.Fatal("reserved difference masked a failing assertion")
	}
	if !hasDiff(diffs, "actions[0].params.message[0].data.text", "value") {
		t.Fatalf("diffs = %v, want the text diff", diffs)
	}
}

func TestParseRejectsUnknownProfile(t *testing.T) {
	data := mutatedManifest(t, "decoder-manifest.json", func(c *Case) {
		c.Profile = "not.real"
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.profile_unknown", "cases[0].profile")
}

func TestParseRejectsProfileTransportMismatch(t *testing.T) {
	data := mutatedManifest(t, "decoder-manifest.json", func(c *Case) {
		c.Transport = TransportMemory
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.profile_transport", "cases[0].transport")
}

func TestParseRejectsProfileTraceMismatch(t *testing.T) {
	data := mutatedManifest(t, "b1-core-manifest.json", func(c *Case) {
		c.Trace = TraceNotApplicable
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.profile_trace", "cases[0].trace")
}

func TestParseRejectsSilentDecoder(t *testing.T) {
	data := mutatedManifest(t, "decoder-manifest.json", func(c *Case) {
		c.Expected = Expectation{Silent: true}
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.conflict", "cases[0].expected.silent")
}

func TestParseRejectsDecoderWithoutAssertion(t *testing.T) {
	data := mutatedManifest(t, "decoder-manifest.json", func(c *Case) {
		c.Expected = Expectation{}
	})
	_, err := Parse(data)
	wantSchemaError(t, err, "schema.required", "cases[0].expected")
}

func TestRunCaseRejectsEmptyAssertion(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Expected = Expectation{}
	if _, err := RunCase(context.Background(), fixture); err == nil {
		t.Fatal("RunCase accepted an empty expectation")
	}
}

func TestRunCaseRejectsProfileOutsideRegistry(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Profile = "not.real"
	if _, err := RunCase(context.Background(), fixture); err == nil {
		t.Fatal("RunCase accepted a profile outside the closed registry")
	}
}

func TestCompareRejectsEmptyExpectation(t *testing.T) {
	diffs := CompareObservation(Expectation{}, Observation{Completed: true}, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "expected", "assertion_missing") {
		t.Fatalf("diffs = %v, want assertion_missing", diffs)
	}
}

func TestCompareRejectsSilentDecoderExpectation(t *testing.T) {
	diffs := CompareObservation(Expectation{Silent: true}, Observation{Completed: true}, TransportDecoder, TraceNotApplicable)
	if !hasDiff(diffs, "expected.silent", "assertion_conflict") {
		t.Fatalf("diffs = %v, want assertion_conflict", diffs)
	}
}

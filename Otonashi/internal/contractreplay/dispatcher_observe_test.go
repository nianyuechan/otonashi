package contractreplay

import (
	"context"
	"errors"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
)

// faultHandler is an independent top-level dispatcher handler: it is not the
// plugin manager, so its failures must be observed on their own.
type faultHandler struct {
	mode string
}

func (h faultHandler) HandleEvent(context.Context, *event.Event) error {
	if h.mode == "panic" {
		panic("replay top-level panic")
	}
	return errors.New("replay top-level failure")
}

func newFaultHarness(t *testing.T, manifestName, caseID, mode string) (*caseHarness, Case) {
	t.Helper()
	fixture := loadFixture(t, manifestName, caseID)
	harness, err := newCaseHarness(context.Background(), fixture)
	if err != nil {
		t.Fatalf("newCaseHarness() error = %v", err)
	}
	harness.dispatcher.Register(faultHandler{mode: mode})
	return harness, fixture
}

func closeHarness(t *testing.T, harness *caseHarness) {
	t.Helper()
	if err := harness.close(); err != nil {
		t.Errorf("harness.close() error = %v", err)
	}
}

// TestManagerAggregateIsNotDoubleCounted pins the de-duplication boundary: the
// core.error case has one real plugin failure and must stay at exactly one
// record, never one per-plugin record plus one dispatcher echo.
func TestManagerAggregateIsNotDoubleCounted(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/error/handler-failure")
	harness, err := newCaseHarness(context.Background(), fixture)
	if err != nil {
		t.Fatalf("newCaseHarness() error = %v", err)
	}
	defer closeHarness(t, harness)
	observation := Observation{CaseID: fixture.CaseID}
	harness.observe(&observation)
	closeHarness(t, harness)

	if len(observation.Errors) != 1 {
		t.Fatalf("errors = %+v, want exactly one plugin failure", observation.Errors)
	}
	if observation.Errors[0].Stage == "dispatcher" || observation.Errors[0].Stage == "manager" {
		t.Fatalf("plugin failure was reported from the wrong layer: %+v", observation.Errors[0])
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if len(diffs) != 0 {
		t.Fatalf("diffs = %v, want none", diffs)
	}
}

// TestIndependentDispatcherErrorIsObserved proves a top-level handler error
// that is not the plugin manager is no longer hidden by the manager line.
func TestIndependentDispatcherErrorIsObserved(t *testing.T) {
	harness, fixture := newFaultHarness(t, "b1-plugin-manifest.json", "b1/logier/poke/other-target-silent", "error")
	observation := Observation{CaseID: fixture.CaseID}
	harness.observe(&observation)
	closeHarness(t, harness)

	if !observation.Completed {
		t.Fatalf("fault case did not complete: %+v", observation)
	}
	if len(observation.Errors) != 1 {
		t.Fatalf("errors = %+v, want one independent dispatcher failure", observation.Errors)
	}
	record := observation.Errors[0]
	if record.Stage != "dispatcher" || record.Category != "handler.error" {
		t.Fatalf("record = %+v, want a dispatcher-stage handler.error", record)
	}
}

func TestIndependentDispatcherPanicIsObserved(t *testing.T) {
	harness, fixture := newFaultHarness(t, "b1-plugin-manifest.json", "b1/logier/poke/other-target-silent", "panic")
	observation := Observation{CaseID: fixture.CaseID}
	harness.observe(&observation)
	closeHarness(t, harness)

	if !observation.Completed {
		t.Fatalf("fault case did not complete: %+v", observation)
	}
	if len(observation.Errors) != 1 {
		t.Fatalf("errors = %+v, want one recovered panic", observation.Errors)
	}
	record := observation.Errors[0]
	if record.Stage != "dispatcher" || record.Category != "handler.panic" {
		t.Fatalf("record = %+v, want a dispatcher-stage handler.panic", record)
	}
}

// TestPluginFailureAndIndependentFailureAreBothKept covers the mixed case:
// the manager aggregate stays de-duplicated while the independent handler
// failure survives.
func TestPluginFailureAndIndependentFailureAreBothKept(t *testing.T) {
	harness, fixture := newFaultHarness(t, "b1-core-manifest.json", "b1/core/error/handler-failure", "error")
	observation := Observation{CaseID: fixture.CaseID}
	harness.observe(&observation)
	closeHarness(t, harness)

	if len(observation.Errors) != 2 {
		t.Fatalf("errors = %+v, want the plugin failure plus the independent failure", observation.Errors)
	}
	if observation.Errors[0].Plugin != "replay.error" {
		t.Fatalf("first record = %+v, want the plugin failure", observation.Errors[0])
	}
	if observation.Errors[1].Stage != "dispatcher" {
		t.Fatalf("second record = %+v, want the independent dispatcher failure", observation.Errors[1])
	}
}

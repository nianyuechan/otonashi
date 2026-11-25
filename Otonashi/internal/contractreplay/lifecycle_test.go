package contractreplay

import (
	"context"
	"testing"
	"time"
)

func TestHarnessCloseJoinsClientByRealExitSignal(t *testing.T) {
	fixture := loadFixture(t, "b1-plugin-manifest.json", "b1/logier/poke/self-image-wire")
	harness, err := newCaseHarness(context.Background(), fixture)
	if err != nil {
		t.Fatalf("newCaseHarness() error = %v", err)
	}
	if !harness.clientStarted {
		t.Fatal("wire harness did not start the OneBot client")
	}
	start := time.Now()
	if err := harness.close(); err != nil {
		t.Fatalf("harness.close() error = %v", err)
	}
	elapsed := time.Since(start)
	select {
	case <-harness.clientExit:
	default:
		t.Fatal("close returned before the client's real exit signal")
	}
	// Auxiliary evidence only: the proof is the exit signal above, not a
	// timing threshold.
	t.Logf("wire harness close took %s", elapsed)
}

func TestHarnessCloseAfterParentCancellation(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	fixture := loadFixture(t, "b1-plugin-manifest.json", "b1/system/recall/master-wire")
	harness, err := newCaseHarness(parent, fixture)
	if err != nil {
		cancelParent()
		t.Fatalf("newCaseHarness() error = %v", err)
	}
	// Simulate an execution failure: the caller's context is gone before the
	// normal case boundary, so shutdown must still own cancellation and join.
	cancelParent()
	if err := harness.close(); err != nil {
		t.Fatalf("harness.close() after cancelled parent: %v", err)
	}
	select {
	case <-harness.clientExit:
	default:
		t.Fatal("client did not exit after the parent context was cancelled")
	}
}

func TestHarnessCloseIsIdempotent(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/wireerror/api-retcode")
	harness, err := newCaseHarness(context.Background(), fixture)
	if err != nil {
		t.Fatalf("newCaseHarness() error = %v", err)
	}
	if err := harness.close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	if err := harness.close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

func TestRunCaseReleasesWireClient(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/wireerror/api-retcode")
	start := time.Now()
	observation, err := RunCase(context.Background(), fixture)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunCase() error = %v", err)
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if len(diffs) != 0 {
		t.Fatalf("diffs = %v, want none", diffs)
	}
	t.Logf("wire case run+cleanup took %s", elapsed)
}

func closeParent(cancel context.CancelFunc) {
	if cancel != nil {
		cancel()
	}
}

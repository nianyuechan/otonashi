package contractreplay

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func loadFixture(t *testing.T, manifestName, caseID string) Case {
	t.Helper()
	manifest, err := Load(filepath.Join("testdata", manifestName))
	if err != nil {
		t.Fatalf("Load(%s) error = %v", manifestName, err)
	}
	for _, item := range manifest.Cases {
		if item.CaseID == caseID {
			return item
		}
	}
	t.Fatalf("case %s not found in %s", caseID, manifestName)
	return Case{}
}

func TestReplayDetectsChangedExpectedText(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Expected.Actions[0].Params["message"] = []any{textSegment("X")}
	observation, err := RunCase(context.Background(), fixture)
	if err != nil {
		t.Fatalf("RunCase() error = %v", err)
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if !hasDiff(diffs, "actions[0].params.message[0].data.text", "value") {
		t.Fatalf("diffs = %v, want text diff", diffs)
	}
}

func TestReplayWireVerifiesResponseResult(t *testing.T) {
	fixture := loadFixture(t, "b1-plugin-manifest.json", "b1/logier/poke/self-image-wire")
	fixture.Expected.Actions[0].Result = JSONObject{"message_id": json.Number("9002")}
	observation, err := RunCase(context.Background(), fixture)
	if err != nil {
		t.Fatalf("RunCase() error = %v", err)
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if !hasDiff(diffs, "actions[0].result.message_id", "number") {
		t.Fatalf("diffs = %v, want wire result diff", diffs)
	}
}

func TestReplaySilentCaseNeedsDeliveryEvidence(t *testing.T) {
	fixture := loadFixture(t, "b1-plugin-manifest.json", "b1/logier/poke/other-target-silent")
	fixture.Event = json.RawMessage(`{"post_type":"message","message_type":"group","self_id":10,"user_id":20,"group_id":100}`)
	observation, err := RunCase(context.Background(), fixture)
	if err != nil {
		t.Fatalf("RunCase() error = %v", err)
	}
	if observation.Completed {
		t.Fatal("undecodable event must not count as completed")
	}
	diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
	if !hasDiff(diffs, "execution", "not_completed") {
		t.Fatalf("diffs = %v, want not_completed", diffs)
	}
	if !hasDiff(diffs, "event_error", "event_error") {
		t.Fatalf("diffs = %v, want event_error", diffs)
	}
}

func TestReplayUnknownProfileIsError(t *testing.T) {
	fixture := loadFixture(t, "b1-core-manifest.json", "b1/core/order/next-stop")
	fixture.Profile = "unknown.profile"
	_, err := RunCase(context.Background(), fixture)
	if err == nil {
		t.Fatal("unknown profile must be an error, not a silent pass")
	}
}

package contractreplay

import (
	"encoding/json"
	"strings"
	"testing"
)

func textSegment(text string) map[string]any {
	return map[string]any{"type": "text", "data": map[string]any{"text": text}}
}

func sendMessageAction(groupID, text string) Action {
	return Action{
		Action: "send_msg",
		Params: JSONObject{
			"message_type": "group",
			"user_id":      json.Number("0"),
			"group_id":     json.Number(groupID),
			"message":      []any{textSegment(text)},
		},
	}
}

func TestCompareExactMatch(t *testing.T) {
	expectation := Expectation{Actions: []Action{sendMessageAction("100", "hello")}}
	actual := Observation{
		Completed: true,
		Actions:   []Action{sendMessageAction("100", "hello")},
	}
	if diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable); len(diffs) != 0 {
		t.Fatalf("expected no diffs, got %v", diffs)
	}
}

func TestCompareDetectsWrongTarget(t *testing.T) {
	expectation := Expectation{Actions: []Action{sendMessageAction("100", "hello")}}
	actual := Observation{Completed: true, Actions: []Action{sendMessageAction("101", "hello")}}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if len(diffs) == 0 {
		t.Fatal("wrong group_id was not detected")
	}
	if !hasDiff(diffs, "actions[0].params.group_id", "number") {
		t.Fatalf("diffs = %v, want number diff at group_id", diffs)
	}
}

func TestCompareDetectsSegmentOrder(t *testing.T) {
	expectation := Expectation{Actions: []Action{{Action: "send_msg", Params: JSONObject{
		"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
		"message": []any{textSegment("first"), textSegment("second")},
	}}}}
	actual := Observation{Completed: true, Actions: []Action{{Action: "send_msg", Params: JSONObject{
		"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
		"message": []any{textSegment("second"), textSegment("first")},
	}}}}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "actions[0].params.message[0].data.text", "value") {
		t.Fatalf("diffs = %v, want segment order diff", diffs)
	}
}

func TestCompareDetectsExtraAction(t *testing.T) {
	expectation := Expectation{Actions: []Action{sendMessageAction("100", "hello")}}
	actual := Observation{
		Completed: true,
		Actions:   []Action{sendMessageAction("100", "hello"), sendMessageAction("100", "extra")},
	}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "actions", "action_count") {
		t.Fatalf("diffs = %v, want action_count", diffs)
	}
	if !hasDiff(diffs, "actions[1]", "extra_action") {
		t.Fatalf("diffs = %v, want extra_action", diffs)
	}
}

func TestCompareDetectsExtraStoreWrite(t *testing.T) {
	set := StoreRecord{Op: "set", Namespace: "yzgo:replay.store:v1", Key: "k", Value: "v", Result: "ok"}
	expectation := Expectation{Store: []StoreRecord{set}}
	actual := Observation{Completed: true, Store: []StoreRecord{set, {Op: "delete", Namespace: set.Namespace, Key: "k", Result: "ok"}}}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "store", "store_count") {
		t.Fatalf("diffs = %v, want store_count", diffs)
	}
	if !hasDiff(diffs, "store[1]", "extra_store_write") {
		t.Fatalf("diffs = %v, want extra_store_write", diffs)
	}
}

func TestCompareDetectsMissingError(t *testing.T) {
	retcode := int64(100)
	expectation := Expectation{Errors: []ErrorRecord{{Category: "transport.api_error", Plugin: "logier.poke", Stage: "rule logier.poke.reply", Retcode: &retcode}}}
	actual := Observation{Completed: true}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "errors", "error_count") {
		t.Fatalf("diffs = %v, want error_count", diffs)
	}
	if !hasDiff(diffs, "errors[0]", "missing_error") {
		t.Fatalf("diffs = %v, want missing_error", diffs)
	}
}

func TestCompareDetectsIntegerPrecision(t *testing.T) {
	expectation := Expectation{Event: json.RawMessage(`{"message_id": 9007199254740993, "flag": ""}`)}
	actual := Observation{Completed: true, Event: json.RawMessage(`{"message_id": 9007199254740992, "flag": ""}`)}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "event.message_id", "number") {
		t.Fatalf("diffs = %v, want exact integer diff", diffs)
	}
}

func TestCompareDetectsExtraEventKey(t *testing.T) {
	expectation := Expectation{Event: json.RawMessage(`{"post_type": "notice"}`)}
	actual := Observation{Completed: true, Event: json.RawMessage(`{"post_type": "notice", "status": {}}`)}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "event.status", "extra_key") {
		t.Fatalf("diffs = %v, want extra_key", diffs)
	}
}

func TestCompareWireEchoCorrelationAndResult(t *testing.T) {
	expectation := Expectation{Actions: []Action{{
		Action: "send_msg", Params: JSONObject{
			"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
			"message": []any{textSegment("hello")},
		},
		Result: JSONObject{"message_id": json.Number("9001")},
	}}}
	actual := Observation{
		Completed: true,
		Actions: []Action{{
			Action: "send_msg", Echo: "m1-1", Params: JSONObject{
				"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
				"message": []any{textSegment("hello")},
			},
		}},
		Responses: []WireResponse{{Echo: "m1-2", Retcode: 0, Data: JSONObject{"message_id": json.Number("9001")}}},
	}
	diffs := CompareObservation(expectation, actual, TransportWire, TraceNotApplicable)
	if !hasDiff(diffs, "actions[0].echo", "echo_correlation") {
		t.Fatalf("diffs = %v, want echo_correlation", diffs)
	}
}

func TestCompareWireResultMismatch(t *testing.T) {
	expectation := Expectation{Actions: []Action{{
		Action: "send_msg", Params: JSONObject{
			"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
			"message": []any{textSegment("hello")},
		},
		Result: JSONObject{"message_id": json.Number("9001")},
	}}}
	actual := Observation{
		Completed: true,
		Actions: []Action{{
			Action: "send_msg", Echo: "m1-1", Params: JSONObject{
				"message_type": "group", "user_id": json.Number("0"), "group_id": json.Number("100"),
				"message": []any{textSegment("hello")},
			},
		}},
		Responses: []WireResponse{{Echo: "m1-1", Retcode: 0, Data: JSONObject{"message_id": json.Number("9002")}}},
	}
	diffs := CompareObservation(expectation, actual, TransportWire, TraceNotApplicable)
	if !hasDiff(diffs, "actions[0].result.message_id", "number") {
		t.Fatalf("diffs = %v, want response message_id diff", diffs)
	}
}

func TestCompareDetectsMissingCompletionEvidence(t *testing.T) {
	expectation := Expectation{Silent: true}
	actual := Observation{Completed: false}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "execution", "not_completed") {
		t.Fatalf("diffs = %v, want not_completed", diffs)
	}
}

func TestCompareDetectsUnexpectedBuiltinTrace(t *testing.T) {
	expectation := Expectation{Silent: true}
	actual := Observation{Completed: true, MatchedRules: []string{"logier.poke.reply"}}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceNotApplicable)
	if !hasDiff(diffs, "matched_rules", "unexpected_trace") {
		t.Fatalf("diffs = %v, want unexpected_trace", diffs)
	}
}

func TestCompareRuleSequence(t *testing.T) {
	rules := []string{"replay.a.rule", "replay.b.rule"}
	expectation := Expectation{MatchedRules: &rules}
	actual := Observation{Completed: true, MatchedRules: []string{"replay.b.rule", "replay.a.rule"}}
	diffs := CompareObservation(expectation, actual, TransportMemory, TraceSDK)
	if !hasDiff(diffs, "matched_rules[0]", "value") {
		t.Fatalf("diffs = %v, want rule order diff", diffs)
	}
}

func TestNumbersEqual(t *testing.T) {
	cases := []struct {
		left, right string
		want        bool
	}{
		{"1", "1.0", true},
		{"9007199254740993", "9007199254740992", false},
		{"1e3", "1000", true},
		{"-2", "-2.000", true},
	}
	for _, item := range cases {
		if got := numbersEqual(json.Number(item.left), json.Number(item.right)); got != item.want {
			t.Fatalf("numbersEqual(%s, %s) = %v, want %v", item.left, item.right, got, item.want)
		}
	}
}

func hasDiff(diffs []Diff, path, kind string) bool {
	for _, diff := range diffs {
		if diff.Path == path && diff.Kind == kind {
			return true
		}
	}
	return false
}

func TestRenderValueSummarisesBase64(t *testing.T) {
	rendered := renderValue("base64://" + strings.Repeat("A", 100))
	if strings.Contains(rendered, "AAAA") {
		t.Fatalf("renderValue leaked base64 payload: %s", rendered)
	}
}

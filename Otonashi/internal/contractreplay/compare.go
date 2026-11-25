package contractreplay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// Diff is one stable comparison failure. It names the JSON-ish path and a
// short rendered expected/actual pair; payloads are truncated and inline
// base64 is summarised instead of printed.
type Diff struct {
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

func (d Diff) String() string {
	return fmt.Sprintf("%s: %s (expected %s, actual %s)", d.Path, d.Kind, d.Expected, d.Actual)
}

// CompareObservation compares a hand-written expectation with the canonical
// observation. It is intentionally strict: every action, response, error, and
// store operation participates in the count, order, and content comparison.
func CompareObservation(expectation Expectation, actual Observation, transport, trace string) []Diff {
	var diffs []Diff
	diffs = append(diffs, compareAssertionPresence(expectation, transport)...)
	if !actual.Completed {
		diffs = append(diffs, Diff{
			Kind: "not_completed", Path: "execution",
			Expected: "dispatcher drained after handler completion",
			Actual:   "no completion evidence",
		})
	}
	diffs = append(diffs, compareEvent(expectation, actual)...)
	diffs = append(diffs, compareRules(expectation, actual, trace)...)
	diffs = append(diffs, compareActions(expectation, actual, transport)...)
	diffs = append(diffs, compareErrors(expectation, actual)...)
	diffs = append(diffs, compareStore(expectation, actual)...)
	return diffs
}

// compareAssertionPresence refuses an expectation that asserts nothing. It
// backstops the manifest validator for callers that compare an in-memory
// expectation directly: a decoder case must name the canonical event or a
// decode error, and an execution case must carry at least one observable
// assertion unless it is explicitly silent.
func compareAssertionPresence(expectation Expectation, transport string) []Diff {
	if transport == TransportDecoder {
		if expectation.Silent {
			return []Diff{{
				Kind: "assertion_conflict", Path: "expected.silent",
				Expected: "no silent decoder case", Actual: "silent=true",
			}}
		}
		if len(expectation.Event) == 0 && expectation.EventError == "" {
			return []Diff{{
				Kind: "assertion_missing", Path: "expected.event",
				Expected: "canonical event or event_error", Actual: "no decoder assertion",
			}}
		}
		return nil
	}
	if expectation.Silent {
		return nil
	}
	if len(expectation.Event) == 0 && expectation.EventError == "" &&
		len(expectation.Actions) == 0 && len(expectation.Errors) == 0 &&
		len(expectation.Store) == 0 && expectation.MatchedRules == nil {
		return []Diff{{
			Kind: "assertion_missing", Path: "expected",
			Expected: "at least one observable assertion", Actual: "empty expectation",
		}}
	}
	return nil
}

func compareEvent(expectation Expectation, actual Observation) []Diff {
	if expectation.EventError != "" {
		if actual.EventError != expectation.EventError {
			return []Diff{{
				Kind: "event_error", Path: "event_error",
				Expected: expectation.EventError, Actual: renderValue(actual.EventError),
			}}
		}
		return nil
	}
	if len(expectation.Event) == 0 {
		// Execution cases do not restate the decoded event; an unexpected
		// decode failure still fails because no actions can be observed.
		if actual.EventError != "" {
			return []Diff{{
				Kind: "event_error", Path: "event_error",
				Expected: "decodable", Actual: actual.EventError,
			}}
		}
		return nil
	}
	if actual.EventError != "" {
		return []Diff{{
			Kind: "event_error", Path: "event_error",
			Expected: "decodable", Actual: actual.EventError,
		}}
	}
	want, err := decodeJSONValue(expectation.Event)
	if err != nil {
		return []Diff{{Kind: "expectation_invalid", Path: "expected.event", Expected: "valid JSON", Actual: renderValue(err.Error())}}
	}
	got, err := decodeJSONValue(actual.Event)
	if err != nil {
		return []Diff{{Kind: "observation_invalid", Path: "event", Expected: "valid JSON", Actual: renderValue(err.Error())}}
	}
	return diffJSON("event", want, got)
}

func compareRules(expectation Expectation, actual Observation, trace string) []Diff {
	if trace == TraceNotApplicable {
		if len(actual.MatchedRules) != 0 {
			return []Diff{{
				Kind: "unexpected_trace", Path: "matched_rules",
				Expected: "not observed (n/a)", Actual: renderValue(actual.MatchedRules),
			}}
		}
		return nil
	}
	if expectation.MatchedRules == nil {
		if len(actual.MatchedRules) != 0 {
			return []Diff{{
				Kind: "unexpected_trace", Path: "matched_rules",
				Expected: "none", Actual: renderValue(actual.MatchedRules),
			}}
		}
		return nil
	}
	return diffStringSlice("matched_rules", *expectation.MatchedRules, actual.MatchedRules)
}

func compareActions(expectation Expectation, actual Observation, transport string) []Diff {
	want := expectation.Actions
	got := actual.Actions
	var diffs []Diff
	if len(got) != len(want) {
		diffs = append(diffs, Diff{
			Kind: "action_count", Path: "actions",
			Expected: fmt.Sprintf("%d actions", len(want)),
			Actual:   fmt.Sprintf("%d actions", len(got)),
		})
	}
	for index := 0; index < len(want) || index < len(got); index++ {
		path := fmt.Sprintf("actions[%d]", index)
		switch {
		case index >= len(got):
			diffs = append(diffs, Diff{
				Kind: "missing_action", Path: path,
				Expected: renderAction(want[index]), Actual: "absent",
			})
			continue
		case index >= len(want):
			diffs = append(diffs, Diff{
				Kind: "extra_action", Path: path,
				Expected: "absent", Actual: renderAction(got[index]),
			})
			continue
		}
		if got[index].Action != want[index].Action {
			diffs = append(diffs, Diff{
				Kind: "action_name", Path: path + ".action",
				Expected: want[index].Action, Actual: got[index].Action,
			})
		}
		diffs = append(diffs, diffJSON(path+".params", map[string]any(want[index].Params), map[string]any(got[index].Params))...)
		if transport == TransportWire {
			expectedResult := want[index].Result
			if index < len(actual.Responses) {
				response := actual.Responses[index]
				if got[index].Echo == "" || got[index].Echo != response.Echo {
					diffs = append(diffs, Diff{
						Kind: "echo_correlation", Path: path + ".echo",
						Expected: "non-empty echo matched by the response",
						Actual:   renderValue(map[string]any{"action_echo": got[index].Echo, "response_echo": response.Echo}),
					})
				}
				if expectedResult != nil {
					actualData := map[string]any(nil)
					if response.Data != nil {
						actualData = map[string]any(response.Data)
					}
					diffs = append(diffs, diffJSON(path+".result", map[string]any(expectedResult), actualData)...)
				}
			}
		}
	}
	if transport == TransportWire && len(actual.Responses) != len(actual.Actions) {
		diffs = append(diffs, Diff{
			Kind: "wire_response_count", Path: "responses",
			Expected: fmt.Sprintf("%d responses for %d actions", len(actual.Actions), len(actual.Actions)),
			Actual:   fmt.Sprintf("%d responses", len(actual.Responses)),
		})
	}
	return diffs
}

func compareErrors(expectation Expectation, actual Observation) []Diff {
	want := expectation.Errors
	got := actual.Errors
	var diffs []Diff
	if len(got) != len(want) {
		diffs = append(diffs, Diff{
			Kind: "error_count", Path: "errors",
			Expected: fmt.Sprintf("%d errors", len(want)),
			Actual:   fmt.Sprintf("%d errors", len(got)),
		})
	}
	for index := 0; index < len(want) || index < len(got); index++ {
		path := fmt.Sprintf("errors[%d]", index)
		switch {
		case index >= len(got):
			diffs = append(diffs, Diff{Kind: "missing_error", Path: path, Expected: renderError(want[index]), Actual: "absent"})
		case index >= len(want):
			diffs = append(diffs, Diff{Kind: "extra_error", Path: path, Expected: "absent", Actual: renderError(got[index])})
		default:
			if want[index].Category != got[index].Category {
				diffs = append(diffs, Diff{Kind: "error_category", Path: path + ".category", Expected: want[index].Category, Actual: got[index].Category})
			}
			if want[index].Plugin != got[index].Plugin {
				diffs = append(diffs, Diff{Kind: "error_plugin", Path: path + ".plugin", Expected: want[index].Plugin, Actual: got[index].Plugin})
			}
			if want[index].Stage != got[index].Stage {
				diffs = append(diffs, Diff{Kind: "error_stage", Path: path + ".stage", Expected: want[index].Stage, Actual: got[index].Stage})
			}
			diffs = append(diffs, diffRetcode(path+".retcode", want[index].Retcode, got[index].Retcode)...)
		}
	}
	return diffs
}

func compareStore(expectation Expectation, actual Observation) []Diff {
	want := expectation.Store
	got := actual.Store
	var diffs []Diff
	if len(got) != len(want) {
		diffs = append(diffs, Diff{
			Kind: "store_count", Path: "store",
			Expected: fmt.Sprintf("%d operations", len(want)),
			Actual:   fmt.Sprintf("%d operations", len(got)),
		})
	}
	for index := 0; index < len(want) || index < len(got); index++ {
		path := fmt.Sprintf("store[%d]", index)
		switch {
		case index >= len(got):
			diffs = append(diffs, Diff{Kind: "missing_store_write", Path: path, Expected: renderStore(want[index]), Actual: "absent"})
			continue
		case index >= len(want):
			diffs = append(diffs, Diff{Kind: "extra_store_write", Path: path, Expected: "absent", Actual: renderStore(got[index])})
			continue
		}
		pair := []struct{ name, want, got string }{
			{"op", want[index].Op, got[index].Op},
			{"namespace", want[index].Namespace, got[index].Namespace},
			{"key", want[index].Key, got[index].Key},
			{"value", want[index].Value, got[index].Value},
			{"result", want[index].Result, got[index].Result},
		}
		for _, item := range pair {
			if item.want != item.got {
				diffs = append(diffs, Diff{
					Kind: "store_" + item.name, Path: path + "." + item.name,
					Expected: renderValue(item.want), Actual: renderValue(item.got),
				})
			}
		}
		if want[index].TTLMS != got[index].TTLMS {
			diffs = append(diffs, Diff{
				Kind: "store_ttl", Path: path + ".ttl_ms",
				Expected: fmt.Sprintf("%d", want[index].TTLMS), Actual: fmt.Sprintf("%d", got[index].TTLMS),
			})
		}
	}
	return diffs
}

func diffStringSlice(path string, want, got []string) []Diff {
	var diffs []Diff
	if len(got) != len(want) {
		diffs = append(diffs, Diff{
			Kind: "list_count", Path: path,
			Expected: fmt.Sprintf("%d entries", len(want)), Actual: fmt.Sprintf("%d entries", len(got)),
		})
	}
	for index := 0; index < len(want) || index < len(got); index++ {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		switch {
		case index >= len(got):
			diffs = append(diffs, Diff{Kind: "missing_entry", Path: itemPath, Expected: want[index], Actual: "absent"})
		case index >= len(want):
			diffs = append(diffs, Diff{Kind: "extra_entry", Path: itemPath, Expected: "absent", Actual: got[index]})
		case want[index] != got[index]:
			diffs = append(diffs, Diff{Kind: "value", Path: itemPath, Expected: want[index], Actual: got[index]})
		}
	}
	return diffs
}

func diffRetcode(path string, want, got *int64) []Diff {
	if want == nil && got == nil {
		return nil
	}
	if want == nil || got == nil {
		return []Diff{{Kind: "retcode_presence", Path: path, Expected: renderPointer(want), Actual: renderPointer(got)}}
	}
	if *want != *got {
		return []Diff{{Kind: "retcode", Path: path, Expected: fmt.Sprintf("%d", *want), Actual: fmt.Sprintf("%d", *got)}}
	}
	return nil
}

func renderPointer(value *int64) string {
	if value == nil {
		return "absent"
	}
	return fmt.Sprintf("%d", *value)
}

func diffJSON(path string, want, got any) []Diff {
	switch wantTyped := want.(type) {
	case nil:
		if got == nil {
			return nil
		}
		return []Diff{{Kind: "type", Path: path, Expected: "null", Actual: renderValue(got)}}
	case map[string]any:
		gotMap, ok := got.(map[string]any)
		if !ok {
			return []Diff{{Kind: "type", Path: path, Expected: "object", Actual: renderValue(got)}}
		}
		var diffs []Diff
		keys := make([]string, 0, len(wantTyped))
		for key := range wantTyped {
			keys = append(keys, key)
		}
		sortStrings(keys)
		for _, key := range keys {
			gotValue, present := gotMap[key]
			itemPath := path + "." + key
			if !present {
				diffs = append(diffs, Diff{Kind: "missing_key", Path: itemPath, Expected: renderValue(wantTyped[key]), Actual: "absent"})
				continue
			}
			diffs = append(diffs, diffJSON(itemPath, wantTyped[key], gotValue)...)
		}
		extra := make([]string, 0)
		for key := range gotMap {
			if _, present := wantTyped[key]; !present {
				extra = append(extra, key)
			}
		}
		sortStrings(extra)
		for _, key := range extra {
			diffs = append(diffs, Diff{Kind: "extra_key", Path: path + "." + key, Expected: "absent", Actual: renderValue(gotMap[key])})
		}
		return diffs
	case []any:
		gotSlice, ok := got.([]any)
		if !ok {
			return []Diff{{Kind: "type", Path: path, Expected: "array", Actual: renderValue(got)}}
		}
		if len(wantTyped) != len(gotSlice) {
			return []Diff{{Kind: "array_length", Path: path, Expected: fmt.Sprintf("%d elements", len(wantTyped)), Actual: fmt.Sprintf("%d elements", len(gotSlice))}}
		}
		var diffs []Diff
		for index := range wantTyped {
			diffs = append(diffs, diffJSON(fmt.Sprintf("%s[%d]", path, index), wantTyped[index], gotSlice[index])...)
		}
		return diffs
	case json.Number:
		gotNumber, ok := got.(json.Number)
		if !ok {
			return []Diff{{Kind: "type", Path: path, Expected: renderValue(want), Actual: renderValue(got)}}
		}
		if !numbersEqual(wantTyped, gotNumber) {
			return []Diff{{Kind: "number", Path: path, Expected: wantTyped.String(), Actual: gotNumber.String()}}
		}
		return nil
	case string:
		gotString, ok := got.(string)
		if !ok || wantTyped != gotString {
			return []Diff{{Kind: "value", Path: path, Expected: renderValue(want), Actual: renderValue(got)}}
		}
		return nil
	case bool:
		gotBool, ok := got.(bool)
		if !ok || wantTyped != gotBool {
			return []Diff{{Kind: "value", Path: path, Expected: renderValue(want), Actual: renderValue(got)}}
		}
		return nil
	default:
		if fmt.Sprintf("%v", want) != fmt.Sprintf("%v", got) {
			return []Diff{{Kind: "value", Path: path, Expected: renderValue(want), Actual: renderValue(got)}}
		}
		return nil
	}
}

// numbersEqual compares two JSON number literals exactly. 1 and 1.0 are the
// same value; 9007199254740993 and 9007199254740992 are not.
func numbersEqual(left, right json.Number) bool {
	leftRat, okLeft := new(big.Rat).SetString(left.String())
	rightRat, okRight := new(big.Rat).SetString(right.String())
	if !okLeft || !okRight {
		return left.String() == right.String()
	}
	return leftRat.Cmp(rightRat) == 0
}

func decodeJSONValue(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := requireEOF(decoder); err != nil {
		return nil, err
	}
	return value, nil
}

func renderAction(action Action) string {
	data, err := json.Marshal(actionFields(action))
	if err != nil {
		return action.Action
	}
	return truncateRendered(string(data))
}

func actionFields(action Action) map[string]any {
	return map[string]any{"action": action.Action, "params": map[string]any(action.Params)}
}

func renderError(record ErrorRecord) string {
	fields := map[string]any{"category": record.Category}
	if record.Plugin != "" {
		fields["plugin"] = record.Plugin
	}
	if record.Stage != "" {
		fields["stage"] = record.Stage
	}
	if record.Retcode != nil {
		fields["retcode"] = *record.Retcode
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return record.Category
	}
	return truncateRendered(string(data))
}

func renderStore(record StoreRecord) string {
	data, err := json.Marshal(map[string]any{
		"op": record.Op, "namespace": record.Namespace, "key": record.Key,
		"value": record.Value, "ttl_ms": record.TTLMS, "result": record.Result,
	})
	if err != nil {
		return record.Op
	}
	return truncateRendered(string(data))
}

func renderValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		if strings.HasPrefix(typed, "base64://") {
			return fmt.Sprintf("<inline base64: %d chars>", len(typed)-len("base64://"))
		}
		return truncateRendered(typed)
	case json.Number:
		return typed.String()
	default:
		data, err := json.Marshal(typed)
		if err != nil {
			return truncateRendered(fmt.Sprintf("%v", typed))
		}
		return truncateRendered(string(data))
	}
}

func truncateRendered(text string) string {
	const limit = 160
	if len(text) <= limit {
		return text
	}
	return text[:limit-3] + "..."
}

func sortStrings(values []string) {
	sort.Strings(values)
}

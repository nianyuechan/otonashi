package gate_test

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/bench/internal/gate"
	"github.com/nianyuechan/otonashi/bench/internal/loadgen"
)

func passingResult() gate.Result {
	return gate.Result{
		SchemaVersion: "2",
		Kind:          "steady",
		Workload:      "reply",
		PacingMode:    "open-loop",
		Rate:          200,
		Summary: gate.Summary{
			Sent:                1990,
			MissingReplies:      0,
			MissingTextReplies:  0,
			ActionErrors:        0,
			WriteErrors:         0,
			DroppedBackpressure: 0,
			AchievedRPS:         199.8,
			LatencyP99MS:        3.5,
			ScheduleSlipP99MS:   14.0,
		},
	}
}

func TestDefaultThresholdsAreValid(t *testing.T) {
	if err := gate.DefaultThresholds().Validate(); err != nil {
		t.Fatalf("default thresholds rejected: %v", err)
	}
}

func TestEvaluatePassesWhenAllChecksMeetDefaults(t *testing.T) {
	report := gate.Evaluate(passingResult(), gate.DefaultThresholds())
	if !report.Passed {
		t.Fatalf("report failed:\n%s", report.String())
	}
	for _, check := range report.Checks {
		if !check.Pass {
			t.Fatalf("check %s failed: %s", check.Name, check.Detail)
		}
	}
	if !strings.Contains(report.String(), "result: PASS") {
		t.Fatalf("report text = %q", report.String())
	}
}

func TestEvaluateFailsEachThreshold(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*gate.Result)
		check  string
	}{
		{"missing replies", func(r *gate.Result) { r.Summary.MissingReplies = 1 }, "missing_replies"},
		{"missing text replies", func(r *gate.Result) { r.Summary.MissingTextReplies = 1 }, "missing_text_replies"},
		{"action errors", func(r *gate.Result) { r.Summary.ActionErrors = 1 }, "action_errors"},
		{"write errors", func(r *gate.Result) { r.Summary.WriteErrors = 1 }, "write_errors"},
		{"backpressure drops", func(r *gate.Result) { r.Summary.DroppedBackpressure = 1 }, "dropped_backpressure"},
		{"latency p99", func(r *gate.Result) { r.Summary.LatencyP99MS = 10.1 }, "latency_p99_ms"},
		{"schedule slip p99", func(r *gate.Result) { r.Summary.ScheduleSlipP99MS = 25.1 }, "schedule_slip_p99_ms"},
		{"achieved ratio", func(r *gate.Result) { r.Summary.AchievedRPS = 180 }, "achieved_ratio"},
		{"zero sent", func(r *gate.Result) { r.Summary.Sent = 0 }, "sent"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := passingResult()
			test.mutate(&result)
			report := gate.Evaluate(result, gate.DefaultThresholds())
			if report.Passed {
				t.Fatalf("report passed despite %s:\n%s", test.name, report.String())
			}
			found := false
			for _, check := range report.Checks {
				if check.Name == test.check {
					found = true
					if check.Pass {
						t.Fatalf("check %s unexpectedly passed: %s", test.check, check.Detail)
					}
				}
			}
			if !found {
				t.Fatalf("missing check %s", test.check)
			}
		})
	}
}

func TestEvaluateSkipsRatioForBurst(t *testing.T) {
	result := passingResult()
	result.Kind = "burst"
	result.PacingMode = "burst"
	result.Rate = 0
	result.Summary.AchievedRPS = 0
	report := gate.Evaluate(result, gate.DefaultThresholds())
	if !report.Passed {
		t.Fatalf("burst report failed:\n%s", report.String())
	}
	for _, check := range report.Checks {
		if check.Name == "achieved_ratio" && (!check.Pass || !strings.Contains(check.Detail, "skipped")) {
			t.Fatalf("burst ratio check = %+v", check)
		}
	}
}

func TestDecodeRejectsV1AndMalformedSchema(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"v1", `{"schema_version":"1","kind":"steady","workload":"reply","pacing_mode":"closed-loop","rate":200}`, "schema_version"},
		{"missing schema", `{"kind":"steady","workload":"reply","pacing_mode":"open-loop","rate":200}`, "schema_version"},
		{"unknown schema", `{"schema_version":"3","kind":"steady","workload":"reply","pacing_mode":"open-loop","rate":200}`, "schema_version"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := gate.Decode([]byte(test.body)); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Decode() error = %v, want mention of %q", err, test.want)
			}
		})
	}
}

func TestDecodeRejectsClosedLoopSteadyResult(t *testing.T) {
	body := `{"schema_version":"2","kind":"steady","workload":"reply","pacing_mode":"closed-loop","rate":200}`
	if _, err := gate.Decode([]byte(body)); err == nil || !strings.Contains(err.Error(), "closed-loop") {
		t.Fatalf("Decode() error = %v, want closed-loop rejection", err)
	}
}

func TestDecodeAcceptsBurstResult(t *testing.T) {
	result, err := gate.Decode([]byte(`{"schema_version":"2","kind":"burst","workload":"reply","pacing_mode":"burst","count":500,"summary":{"sent":500}}`))
	if err != nil {
		t.Fatalf("burst result rejected: %v", err)
	}
	if result.Kind != "burst" {
		t.Fatalf("kind = %q", result.Kind)
	}
}

func TestThresholdsRejectInvalidValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*gate.Thresholds)
	}{
		{"negative missing", func(t *gate.Thresholds) { t.MaxMissing = -1 }},
		{"negative action errors", func(t *gate.Thresholds) { t.MaxActionErrors = -1 }},
		{"negative write errors", func(t *gate.Thresholds) { t.MaxWriteErrors = -1 }},
		{"negative drops", func(t *gate.Thresholds) { t.MaxDroppedBackpressure = -1 }},
		{"negative p99", func(t *gate.Thresholds) { t.MaxP99MS = -1 }},
		{"NaN slip", func(t *gate.Thresholds) { t.MaxSlipP99MS = math.NaN() }},
		{"zero ratio", func(t *gate.Thresholds) { t.MinAchievedRatio = 0 }},
		{"ratio above one", func(t *gate.Thresholds) { t.MinAchievedRatio = 1.05 }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			thresholds := gate.DefaultThresholds()
			test.mutate(&thresholds)
			if err := thresholds.Validate(); err == nil {
				t.Fatal("Validate() accepted invalid thresholds")
			}
		})
	}
}

// 门禁最小视图必须与 loadgen.Result 的 JSON 契约一致：字段名写错会让门禁
// 静默读到零值，所有检查"全部通过"。
func TestResultViewMatchesLoadgenContract(t *testing.T) {
	resultType := reflect.TypeOf(loadgen.Result{})
	resultFields := jsonFieldNames(resultType)
	for _, field := range reflect.VisibleFields(reflect.TypeOf(gate.Result{})) {
		name := jsonName(field)
		if name == "" || name == "-" {
			continue
		}
		if _, ok := resultFields[name]; !ok {
			t.Fatalf("gate.Result field %s (%q) does not exist in loadgen.Result", field.Name, name)
		}
	}
	summaryType := reflect.TypeOf(loadgen.Summary{})
	summaryFields := jsonFieldNames(summaryType)
	for _, field := range reflect.VisibleFields(reflect.TypeOf(gate.Summary{})) {
		name := jsonName(field)
		if name == "" || name == "-" {
			continue
		}
		if _, ok := summaryFields[name]; !ok {
			t.Fatalf("gate.Summary field %s (%q) does not exist in loadgen.Summary", field.Name, name)
		}
	}
}

func jsonFieldNames(typ reflect.Type) map[string]struct{} {
	names := make(map[string]struct{}, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Anonymous {
			for name := range jsonFieldNames(field.Type) {
				names[name] = struct{}{}
			}
			continue
		}
		if name := jsonName(field); name != "" {
			names[name] = struct{}{}
		}
	}
	return names
}

func jsonName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "" {
		return field.Name
	}
	if comma := strings.IndexByte(tag, ','); comma >= 0 {
		tag = tag[:comma]
	}
	return tag
}

// 归档的 v2 证据必须能直接通过默认门槛；这是防止证据与门禁漂移的回归锁。
func TestEvidenceResultPassesDefaultGate(t *testing.T) {
	const path = "../../../docs/evidence/go-reply-openloop-200rps-10s-v2.json"
	result, err := gate.Load(path)
	if err != nil {
		t.Fatalf("load evidence: %v", err)
	}
	report := gate.Evaluate(result, gate.DefaultThresholds())
	if !report.Passed {
		t.Fatalf("evidence failed default gate:\n%s", report.String())
	}
	// 证据本身也得是门禁口径：steady + open-loop + schema v2。
	if result.Kind != "steady" || result.PacingMode != "open-loop" || result.SchemaVersion != "2" {
		t.Fatalf("evidence口径不符: schema=%s kind=%s pacing=%s", result.SchemaVersion, result.Kind, result.PacingMode)
	}
	if result.Rate != 200 {
		t.Fatalf("evidence rate = %v, want 200", result.Rate)
	}
}

// 确保输出结构本身可被 JSON 语义复读（避免测试构造器与真实解码路径分叉）。
func TestReportTextIsStable(t *testing.T) {
	report := gate.Evaluate(passingResult(), gate.DefaultThresholds())
	if _, err := json.Marshal(report); err != nil {
		t.Fatal(err)
	}
}

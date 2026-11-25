package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/bench/internal/gate"
)

func passingResult() gate.Result {
	return gate.Result{
		SchemaVersion: "2",
		Kind:          "steady",
		Workload:      "reply",
		PacingMode:    "open-loop",
		Rate:          200,
		Summary: gate.Summary{
			Sent:                2000,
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

func writeResult(t *testing.T, result gate.Result) string {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	path := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write result: %v", err)
	}
	return path
}

func runGate(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRunPassesWithDefaultThresholds(t *testing.T) {
	path := writeResult(t, passingResult())
	code, stdout, stderr := runGate(t, "-result", path)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "result: PASS") {
		t.Fatalf("stdout missing PASS:\n%s", stdout)
	}
	if !strings.Contains(stdout, "missing_text_replies") {
		t.Fatalf("stdout missing missing_text_replies check:\n%s", stdout)
	}
}

func TestRunFailsOnMissingTextReplies(t *testing.T) {
	result := passingResult()
	result.Summary.MissingTextReplies = 1
	path := writeResult(t, result)
	code, stdout, _ := runGate(t, "-result", path)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "FAIL missing_text_replies") {
		t.Fatalf("stdout missing failed check:\n%s", stdout)
	}
}

func TestRunThresholdFlagOverride(t *testing.T) {
	result := passingResult()
	result.Summary.MissingTextReplies = 2
	path := writeResult(t, result)

	if code, stdout, _ := runGate(t, "-result", path); code != 1 {
		t.Fatalf("default threshold exit code = %d, want 1\n%s", code, stdout)
	}
	code, stdout, _ := runGate(t, "-result", path, "-max-missing", "2")
	if code != 0 {
		t.Fatalf("overridden threshold exit code = %d, want 0\n%s", code, stdout)
	}

	result.Summary.MissingTextReplies = 0
	result.Summary.LatencyP99MS = 3.5
	path = writeResult(t, result)
	if code, _, _ := runGate(t, "-result", path, "-max-p99-ms", "3"); code != 1 {
		t.Fatalf("max-p99-ms override did not fail the run")
	}
}

func TestRunReturnsTwoForUsageAndInputErrors(t *testing.T) {
	passing := writeResult(t, passingResult())
	v1 := filepath.Join(t.TempDir(), "v1.json")
	if err := os.WriteFile(v1, []byte(`{"schema_version":"1","kind":"steady","workload":"reply","pacing_mode":"closed-loop"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	malformed := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(malformed, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"missing result flag", nil, "-result <path> is required"},
		{"missing file", []string{"-result", filepath.Join(t.TempDir(), "absent.json")}, "read result"},
		{"malformed json", []string{"-result", malformed}, "decode result"},
		{"v1 result", []string{"-result", v1}, "schema_version"},
		{"invalid threshold", []string{"-result", passing, "-max-missing", "-1"}, "invalid thresholds"},
		{"unknown flag", []string{"-result", passing, "-no-such-flag"}, "flag provided but not defined"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := runGate(t, test.args...)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			if !strings.Contains(stderr, test.want) {
				t.Fatalf("stderr = %q, want mention of %q", stderr, test.want)
			}
			if strings.Contains(stdout, "result: PASS") {
				t.Fatalf("input error printed a passing report:\n%s", stdout)
			}
		})
	}
}

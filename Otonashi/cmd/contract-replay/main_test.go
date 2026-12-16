package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// cliTempPrefix names the per-run directory that holds the compiled CLI.
const cliTempPrefix = "contract-replay-cli-"

// cliPath is a real contract-replay executable built once for this package's
// tests. Every assertion below reads the child process exit code and the two
// separated streams; none of them calls run() in-process and pretends that an
// int return value is a process exit status.
var cliPath string

func TestMain(m *testing.M) {
	environment := liveCLITestEnvironment()
	environment.runTests = m.Run
	os.Exit(runCLITestMain(environment))
}

// cliTestEnvironment collects the steps whose lifetime TestMain owns. The
// live implementations are used for a real run; tests replace single steps to
// reach build, test and cleanup failures without spawning a second go test
// process, writing to the shared toolchain, or poisoning process-wide env.
type cliTestEnvironment struct {
	createTempDir func(pattern string) (string, error)
	buildCLI      func(directory string) (string, error)
	useExecutable func(path string)
	runTests      func() int
	removeAll     func(path string) error
	logf          func(format string, args ...any)
}

func liveCLITestEnvironment() cliTestEnvironment {
	return cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			return os.MkdirTemp("", pattern)
		},
		buildCLI:      buildCLIExecutable,
		useExecutable: func(path string) { cliPath = path },
		runTests:      func() int { return 0 },
		removeAll:     os.RemoveAll,
		logf: func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		},
	}
}

// runCLITestMain creates the temporary directory, builds the real CLI once,
// runs the package tests and removes the directory. It returns the exit status
// instead of calling os.Exit, so success, build failure and test failure all
// reach the cleanup; only TestMain leaves the process. A cleanup failure keeps
// the original non-zero status when there is one, otherwise forces failure, and
// never passes silently.
func runCLITestMain(environment cliTestEnvironment) int {
	directory, err := environment.createTempDir(cliTempPrefix)
	if err != nil {
		environment.logf("cli test: create temp directory: %v", err)
		return 1
	}

	code := 1
	executable, buildErr := environment.buildCLI(directory)
	if buildErr != nil {
		environment.logf("cli test: build %s: %v", executable, buildErr)
	} else {
		environment.useExecutable(executable)
		code = environment.runTests()
	}

	if removeErr := environment.removeAll(directory); removeErr != nil {
		environment.logf("cli test: remove temp directory %s: %v", directory, removeErr)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// buildCLIExecutable compiles the package under test into the directory owned
// by runCLITestMain and returns the executable path.
func buildCLIExecutable(directory string) (string, error) {
	executable := filepath.Join(directory, "contract-replay")
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goTool += ".exe"
	}
	build := exec.Command(goTool, "build", "-o", executable, ".")
	build.Dir = "."
	if output, err := build.CombinedOutput(); err != nil {
		return executable, fmt.Errorf("%w\n%s", err, output)
	}
	return executable, nil
}

type cliCase struct {
	CaseID string `json:"case_id"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	Diffs  []struct {
		Kind     string `json:"kind"`
		Path     string `json:"path"`
		Expected string `json:"expected"`
		Actual   string `json:"actual"`
	} `json:"diffs"`
}

type cliReport struct {
	Suite   string `json:"suite"`
	Summary struct {
		Total  int `json:"total"`
		Pass   int `json:"pass"`
		Fail   int `json:"fail"`
		NotRun int `json:"not_run"`
		Error  int `json:"error"`
	} `json:"summary"`
	Cases []cliCase `json:"cases"`
}

func runCLI(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, cliPath, args...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	code := 0
	if command.ProcessState != nil {
		code = command.ProcessState.ExitCode()
	}
	if ctx.Err() != nil {
		t.Fatalf("contract-replay did not exit within 90s: %v", ctx.Err())
	}
	if err != nil && command.ProcessState == nil {
		t.Fatalf("run contract-replay: %v", err)
	}
	return stdout.String(), stderr.String(), code
}

func manifestPath(name string) string {
	return filepath.Join("..", "..", "internal", "contractreplay", "testdata", name)
}

func decodeReport(t *testing.T, stdout string) cliReport {
	t.Helper()
	var document cliReport
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		t.Fatalf("stdout is not a complete JSON report: %v\n%s", err, stdout)
	}
	return document
}

func findCase(t *testing.T, document cliReport, id string) cliCase {
	t.Helper()
	for _, item := range document.Cases {
		if item.CaseID == id {
			return item
		}
	}
	t.Fatalf("case %q missing from report", id)
	return cliCase{}
}

func loadManifestDocument(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return document
}

func mutateManifest(t *testing.T, document map[string]any) string {
	t.Helper()
	raw, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("encode mutated manifest: %v", err)
	}
	path := filepath.Join(t.TempDir(), "mutated-manifest.json")
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write mutated manifest: %v", err)
	}
	return path
}

func firstCase(t *testing.T, document map[string]any) map[string]any {
	t.Helper()
	cases, ok := document["cases"].([]any)
	if !ok || len(cases) == 0 {
		t.Fatalf("manifest has no cases")
	}
	item, ok := cases[0].(map[string]any)
	if !ok {
		t.Fatalf("case 0 is not an object")
	}
	return item
}

// TestCLIStableCaseMatrix pins the reviewed matrix the CLI aggregates: three
// manifests, 52 cases (6 decoder + 16 core + 30 plugin), all PASS.
func TestCLIStableCaseMatrix(t *testing.T) {
	args := []string{
		"-manifest", manifestPath("decoder-manifest.json"),
		"-manifest", manifestPath("b1-core-manifest.json"),
		"-manifest", manifestPath("b1-plugin-manifest.json"),
	}
	firstStdout, firstStderr, firstCode := runCLI(t, args...)
	secondStdout, secondStderr, secondCode := runCLI(t, args...)
	if firstCode != 0 || secondCode != 0 {
		t.Fatalf("exit codes = %d/%d, want 0/0\nstderr1:\n%s\nstderr2:\n%s", firstCode, secondCode, firstStderr, secondStderr)
	}
	if firstStdout != secondStdout {
		t.Fatalf("two independent runs produced different stdout")
	}
	document := decodeReport(t, firstStdout)
	if document.Summary.Total != 52 || document.Summary.Pass != 52 || document.Summary.Fail != 0 || document.Summary.NotRun != 0 || document.Summary.Error != 0 {
		t.Fatalf("summary = %+v, want 52 PASS", document.Summary)
	}
	if document.Suite != "otonashi-m0-contract-replay" {
		t.Fatalf("suite = %q", document.Suite)
	}
	if !strings.Contains(firstStderr, "contract-replay: 52 cases, 52 PASS, 0 FAIL, 0 NOT_RUN, 0 ERROR") {
		t.Fatalf("stderr summary missing:\n%s", firstStderr)
	}
	if strings.Contains(firstStdout, "contract-replay:") {
		t.Fatalf("diagnostics leaked into stdout")
	}
}

func TestCLIWrongExpectedFailsWithPath(t *testing.T) {
	document := loadManifestDocument(t, manifestPath("decoder-manifest.json"))
	item := firstCase(t, document)
	expected, ok := item["expected"].(map[string]any)
	if !ok {
		t.Fatalf("first decoder case has no expected object")
	}
	event, ok := expected["event"].(map[string]any)
	if !ok {
		t.Fatalf("first decoder case has no expected.event")
	}
	event["self_id"] = json.Number("11")

	path := mutateManifest(t, document)
	stdout, stderr, code := runCLI(t, "-manifest", path)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstderr:\n%s", code, stderr)
	}
	report := decodeReport(t, stdout)
	if report.Summary.Fail != 1 || report.Summary.Pass != len(report.Cases)-1 {
		t.Fatalf("summary = %+v", report.Summary)
	}
	var failed bool
	for _, item := range report.Cases {
		if item.Status != "FAIL" {
			continue
		}
		failed = true
		if item.CaseID != "decoder/group/text/exact-int64-id" {
			t.Fatalf("failed case = %q", item.CaseID)
		}
		var matched bool
		for _, diff := range item.Diffs {
			if diff.Path == "event.self_id" && (diff.Kind == "number" || diff.Kind == "value") {
				matched = true
			}
		}
		if !matched {
			t.Fatalf("diffs = %+v, want event.self_id value_mismatch", item.Diffs)
		}
		if !strings.Contains(stderr, "FAIL "+item.CaseID+": event.self_id") {
			t.Fatalf("stderr does not name case and path:\n%s", stderr)
		}
	}
	if !failed {
		t.Fatalf("no FAIL case in report")
	}
}

func TestCLIInvalidInputsExitTwo(t *testing.T) {
	t.Run("missing manifest", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.json")
		_, stderr, code := runCLI(t, "-manifest", missing)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "contract-replay:") || !strings.Contains(stderr, missing) {
			t.Fatalf("stderr does not identify the missing path:\n%s", stderr)
		}
	})
	t.Run("truncated JSON", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "truncated.json")
		if err := os.WriteFile(path, []byte(`{"suite":"otonashi-m0-contract-replay"`), 0o600); err != nil {
			t.Fatalf("write truncated manifest: %v", err)
		}
		_, stderr, code := runCLI(t, "-manifest", path)
		if code != 2 {
			t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "schema.") {
			t.Fatalf("stderr does not name a schema error:\n%s", stderr)
		}
	})
	t.Run("no manifest flag", func(t *testing.T) {
		stdout, stderr, code := runCLI(t)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "usage: contract-replay") {
			t.Fatalf("exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
		}
	})
}

func TestCLIMutatedMetadataNeverPasses(t *testing.T) {
	t.Run("unresolved difference is NOT_RUN", func(t *testing.T) {
		document := loadManifestDocument(t, manifestPath("b1-core-manifest.json"))
		item := firstCase(t, document)
		item["differences"] = append(item["differences"].([]any), map[string]any{
			"id": "review-unresolved", "status": "unresolved", "reason": "review fixture",
		})
		path := mutateManifest(t, document)
		stdout, stderr, code := runCLI(t, "-manifest", path)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1\nstderr:\n%s", code, stderr)
		}
		report := decodeReport(t, stdout)
		caseID := item["case_id"].(string)
		entry := findCase(t, report, caseID)
		if entry.Status != "NOT_RUN" {
			t.Fatalf("status = %q, want NOT_RUN", entry.Status)
		}
		if !strings.Contains(entry.Reason, "unresolved differences: review-unresolved") {
			t.Fatalf("reason = %q", entry.Reason)
		}
		if !strings.Contains(stderr, "NOT_RUN "+caseID) {
			t.Fatalf("stderr does not report NOT_RUN:\n%s", stderr)
		}
	})
	for _, testCase := range []struct {
		name   string
		mutate func(map[string]any)
		code   string
		path   string
	}{
		{
			name: "complete with missing fields",
			mutate: func(item map[string]any) {
				item["coverage"] = "synthetic-complete"
				item["missing_fields"] = []any{"review.missing"}
			},
			code: "schema.conflict",
			path: "missing_fields",
		},
		{
			name: "unknown profile",
			mutate: func(item map[string]any) {
				item["profile"] = "decoder.unknown"
			},
			code: "schema.profile_unknown",
			path: "profile",
		},
		{
			name: "decoder silent",
			mutate: func(item map[string]any) {
				item["profile"] = "decoder.static"
				item["transport"] = "decoder"
				item["trace"] = "n/a"
				item["expected"] = map[string]any{"silent": true}
			},
			code: "schema.conflict",
			path: "expected.silent",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			document := loadManifestDocument(t, manifestPath("decoder-manifest.json"))
			testCase.mutate(firstCase(t, document))
			path := mutateManifest(t, document)
			_, stderr, code := runCLI(t, "-manifest", path)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
			}
			if !strings.Contains(stderr, testCase.code) || !strings.Contains(stderr, testCase.path) {
				t.Fatalf("stderr lacks %q at %q:\n%s", testCase.code, testCase.path, stderr)
			}
		})
	}
}

func TestCLIExtraExpectedActionFails(t *testing.T) {
	document := loadManifestDocument(t, manifestPath("b1-core-manifest.json"))
	var target map[string]any
	for _, raw := range document["cases"].([]any) {
		item := raw.(map[string]any)
		expected, _ := item["expected"].(map[string]any)
		if actions, ok := expected["actions"].([]any); ok && len(actions) > 0 {
			target = item
			break
		}
	}
	if target == nil {
		t.Fatalf("no case with actions")
	}
	expected := target["expected"].(map[string]any)
	expected["actions"] = append(expected["actions"].([]any), map[string]any{
		"action": "delete_msg", "params": map[string]any{"message_id": json.Number("999")},
	})
	path := mutateManifest(t, document)
	stdout, stderr, code := runCLI(t, "-manifest", path)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstderr:\n%s", code, stderr)
	}
	report := decodeReport(t, stdout)
	caseID := target["case_id"].(string)
	entry := findCase(t, report, caseID)
	if entry.Status != "FAIL" {
		t.Fatalf("status = %q", entry.Status)
	}
	var matched bool
	for _, diff := range entry.Diffs {
		if (diff.Kind == "action_count" && diff.Path == "actions") ||
			(strings.HasPrefix(diff.Path, "actions[") && (diff.Kind == "missing_action" || diff.Kind == "extra_action")) {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("diffs = %+v, want extra_action/action_count", entry.Diffs)
	}
	if !strings.Contains(stderr, "FAIL "+caseID) {
		t.Fatalf("stderr does not report FAIL:\n%s", stderr)
	}
}

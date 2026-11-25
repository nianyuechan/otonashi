package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliTestLog captures the diagnostics that runCLITestMain would print on
// stderr, so the failure-path assertions read what a caller would observe.
type cliTestLog struct {
	lines []string
}

func (log *cliTestLog) logf(format string, args ...any) {
	log.lines = append(log.lines, fmt.Sprintf(format, args...))
}

func (log *cliTestLog) joined() string {
	return strings.Join(log.lines, "\n")
}

// cliLifecycleRoot returns a private parent so a test can prove that the
// directory it observes is the one runCLITestMain created.
func cliLifecycleRoot(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestRunCLITestMainRemovesTempDirectoryOnSuccess(t *testing.T) {
	root := cliLifecycleRoot(t)
	log := &cliTestLog{}
	var created, selected string
	builds := 0
	previousCLIPath := cliPath
	t.Cleanup(func() {
		if cliPath != previousCLIPath {
			t.Fatalf("runCLITestMain poisoned the real CLI path: %q -> %q", previousCLIPath, cliPath)
		}
	})

	environment := cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			directory, err := os.MkdirTemp(root, pattern)
			if err != nil {
				return "", err
			}
			if filepath.Dir(directory) != root {
				t.Fatalf("created %q outside private root %q", directory, root)
			}
			created = directory
			return directory, nil
		},
		buildCLI: func(directory string) (string, error) {
			builds++
			// A marker stands in for the compiled executable; the point of
			// this fake is the directory lifetime, not the build itself.
			executable := filepath.Join(directory, "contract-replay.fake")
			if err := os.WriteFile(executable, []byte("fake"), 0o600); err != nil {
				return executable, err
			}
			return executable, nil
		},
		useExecutable: func(path string) { selected = path },
		runTests: func() int {
			if created == "" {
				t.Fatalf("tests ran before a temp directory existed")
			}
			if _, err := os.Stat(filepath.Join(created, "contract-replay.fake")); err != nil {
				t.Fatalf("build output missing while tests run: %v", err)
			}
			return 0
		},
		removeAll: os.RemoveAll,
		logf:      log.logf,
	}

	if code := runCLITestMain(environment); code != 0 {
		t.Fatalf("exit code = %d, want 0\n%s", code, log.joined())
	}
	if builds != 1 {
		t.Fatalf("build ran %d times, want exactly one CLI build", builds)
	}
	if created == "" {
		t.Fatalf("no temp directory was created")
	}
	if selected != filepath.Join(created, "contract-replay.fake") {
		t.Fatalf("selected executable = %q, want the build output inside %q", selected, created)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("temp directory %q still exists after a successful run: %v", created, err)
	}
	if diagnostic := log.joined(); diagnostic != "" {
		t.Fatalf("successful run printed diagnostics:\n%s", diagnostic)
	}
}

func TestRunCLITestMainRemovesTempDirectoryOnBuildFailure(t *testing.T) {
	root := cliLifecycleRoot(t)
	log := &cliTestLog{}
	var created string

	environment := cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			directory, err := os.MkdirTemp(root, pattern)
			created = directory
			return directory, err
		},
		buildCLI: func(directory string) (string, error) {
			executable := filepath.Join(directory, "contract-replay.fake")
			if err := os.WriteFile(executable, []byte("partial"), 0o600); err != nil {
				return executable, err
			}
			return executable, errors.New("synthetic build failure")
		},
		useExecutable: func(string) {
			t.Fatalf("failed build selected an executable")
		},
		runTests: func() int {
			t.Fatalf("tests ran after a failed build")
			return 0
		},
		removeAll: os.RemoveAll,
		logf:      log.logf,
	}

	code := runCLITestMain(environment)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero after a build failure")
	}
	if created == "" {
		t.Fatalf("no temp directory was created")
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("temp directory %q survived a build failure: %v", created, err)
	}
	if diagnostic := log.joined(); !strings.Contains(diagnostic, "build") || !strings.Contains(diagnostic, "synthetic build failure") {
		t.Fatalf("build diagnostic missing:\n%s", diagnostic)
	}
}

func TestRunCLITestMainRemovesTempDirectoryOnTestFailure(t *testing.T) {
	root := cliLifecycleRoot(t)
	log := &cliTestLog{}
	var created string
	const testExit = 7

	environment := cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			directory, err := os.MkdirTemp(root, pattern)
			created = directory
			return directory, err
		},
		buildCLI: func(directory string) (string, error) {
			executable := filepath.Join(directory, "contract-replay.fake")
			if err := os.WriteFile(executable, []byte("fake"), 0o600); err != nil {
				return executable, err
			}
			return executable, nil
		},
		useExecutable: func(string) {},
		runTests:      func() int { return testExit },
		removeAll:     os.RemoveAll,
		logf:          log.logf,
	}

	if code := runCLITestMain(environment); code != testExit {
		t.Fatalf("exit code = %d, want %d", code, testExit)
	}
	if created == "" {
		t.Fatalf("no temp directory was created")
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Fatalf("temp directory %q survived a failing test run: %v", created, err)
	}
	if diagnostic := log.joined(); diagnostic != "" {
		t.Fatalf("test failure without cleanup failure printed diagnostics:\n%s", diagnostic)
	}
}

func TestRunCLITestMainReportsCleanupFailure(t *testing.T) {
	root := cliLifecycleRoot(t)
	log := &cliTestLog{}
	var created string
	removeErr := errors.New("synthetic cleanup failure")

	environment := cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			directory, err := os.MkdirTemp(root, pattern)
			created = directory
			return directory, err
		},
		buildCLI: func(directory string) (string, error) {
			executable := filepath.Join(directory, "contract-replay.fake")
			if err := os.WriteFile(executable, []byte("fake"), 0o600); err != nil {
				return executable, err
			}
			return executable, nil
		},
		useExecutable: func(string) {},
		runTests:      func() int { return 0 },
		removeAll:     func(string) error { return removeErr },
		logf:          log.logf,
	}

	code := runCLITestMain(environment)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero when cleanup fails")
	}
	if created == "" {
		t.Fatalf("no temp directory was created")
	}
	// The injected failure leaves the directory behind on purpose; this
	// proves the diagnostic below is about a real leftover, not a stale path.
	if _, err := os.Stat(created); err != nil {
		t.Fatalf("fake cleanup unexpectedly removed %q: %v", created, err)
	}
	diagnostic := log.joined()
	if !strings.Contains(diagnostic, "remove temp directory") || !strings.Contains(diagnostic, created) || !strings.Contains(diagnostic, removeErr.Error()) {
		t.Fatalf("cleanup diagnostic lacks path or cause:\n%s", diagnostic)
	}
}

func TestRunCLITestMainKeepsTestFailureCodeWhenCleanupFails(t *testing.T) {
	root := cliLifecycleRoot(t)
	log := &cliTestLog{}
	var created string
	const testExit = 5

	environment := cliTestEnvironment{
		createTempDir: func(pattern string) (string, error) {
			directory, err := os.MkdirTemp(root, pattern)
			created = directory
			return directory, err
		},
		buildCLI: func(directory string) (string, error) {
			executable := filepath.Join(directory, "contract-replay.fake")
			if err := os.WriteFile(executable, []byte("fake"), 0o600); err != nil {
				return executable, err
			}
			return executable, nil
		},
		useExecutable: func(string) {},
		runTests:      func() int { return testExit },
		removeAll:     func(string) error { return errors.New("synthetic cleanup failure") },
		logf:          log.logf,
	}

	if code := runCLITestMain(environment); code != testExit {
		t.Fatalf("exit code = %d, want the test failure code %d", code, testExit)
	}
	if created == "" {
		t.Fatalf("no temp directory was created")
	}
	if !strings.Contains(log.joined(), "remove temp directory") {
		t.Fatalf("cleanup failure was not reported:\n%s", log.joined())
	}
}

func TestRunCLITestMainSkipsCleanupWhenTempCreationFails(t *testing.T) {
	log := &cliTestLog{}
	removed := false

	environment := cliTestEnvironment{
		createTempDir: func(string) (string, error) {
			return "", errors.New("synthetic temp creation failure")
		},
		buildCLI: func(string) (string, error) {
			t.Fatalf("build ran without a temp directory")
			return "", nil
		},
		useExecutable: func(string) {
			t.Fatalf("failed build selected an executable")
		},
		runTests: func() int {
			t.Fatalf("tests ran without a temp directory")
			return 0
		},
		removeAll: func(string) error {
			removed = true
			return nil
		},
		logf: log.logf,
	}

	if code := runCLITestMain(environment); code == 0 {
		t.Fatalf("exit code = 0, want non-zero when temp creation fails")
	}
	if removed {
		t.Fatalf("cleanup ran without a created directory")
	}
	if !strings.Contains(log.joined(), "create temp directory") {
		t.Fatalf("creation failure was not reported:\n%s", log.joined())
	}
}

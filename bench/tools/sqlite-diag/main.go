// Diagnostic program: sequential single-connection measurement of SQLite per-commit service time (no queuing interference),
// comparing 4 durability combinations inside one isolated temporary subdirectory per caller-selected base directory.
package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func dbPath(dir, name string) string {
	return filepath.Join(dir, "diag-"+name+".db")
}

// dirLabel returns a short, rune-safe directory tag for the report line.
func dirLabel(dir string) string {
	if dir == "" {
		return ""
	}
	runes := []rune(dir)
	if len(runes) < 2 {
		return dir
	}
	return string(runes[:2])
}

func bench(dir, name string, pragmas []string, n int, out io.Writer) (retErr error) {
	if n <= 0 {
		return fmt.Errorf("%s iterations must be positive: %d", name, n)
	}
	path := dbPath(dir, name)
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s cleanup stale %s: %w", name, suffix, err)
		}
	}
	u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(path)}
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return fmt.Errorf("%s open: %w", name, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer func() {
		if closeErr := db.Close(); retErr == nil && closeErr != nil {
			retErr = fmt.Errorf("%s close: %w", name, closeErr)
		}
	}()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS t (k TEXT PRIMARY KEY, v TEXT) WITHOUT ROWID`); err != nil {
		return fmt.Errorf("%s create: %w", name, err)
	}
	durations := make([]time.Duration, 0, n)
	value := []byte("0123456789abcdef0123456789abcdef")
	for i := 0; i < n; i++ {
		key := fmt.Sprintf("k:%d", i%20000)
		start := time.Now()
		if _, err := db.Exec(`INSERT INTO t(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, key, value); err != nil {
			return fmt.Errorf("%s write: %w", name, err)
		}
		durations = append(durations, time.Since(start))
	}
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	total := time.Duration(0)
	for _, d := range durations {
		total += d
	}
	pct := func(p float64) float64 {
		return float64(sorted[int(float64(len(sorted)-1)*p)]) / 1e6
	}
	fmt.Fprintf(out, "%-12s %s: n=%d avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms => %.1f commits/s\n",
		name, dirLabel(dir), n, float64(total)/float64(n)/1e6, pct(0.5), pct(0.95), float64(sorted[len(sorted)-1])/1e6, float64(n)/total.Seconds())
	return nil
}

// runDiagnostics creates one isolated temporary subdirectory per base dir,
// removes it afterwards and joins any bench or cleanup error.
func runDiagnostics(baseDirs []string, iterations int, out, errOut io.Writer) (retErr error) {
	if iterations <= 0 {
		return fmt.Errorf("iterations must be positive: %d", iterations)
	}
	if len(baseDirs) == 0 {
		return errors.New("at least one base directory is required")
	}
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	runDirs := make([]string, 0, len(baseDirs))
	for _, baseDir := range baseDirs {
		baseDir = strings.TrimSpace(baseDir)
		if baseDir == "" {
			return errors.New("base directory is empty")
		}
		runDir, err := os.MkdirTemp(baseDir, "otonashi-sqlite-diag-*")
		if err != nil {
			return fmt.Errorf("create temp dir under %q: %w", baseDir, err)
		}
		runDirs = append(runDirs, runDir)
		dir := runDir
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("remove temp dir %q: %w", dir, err))
			}
		}()
	}
	common := []string{"busy_timeout(2500)"}
	modes := []struct {
		name    string
		pragmas []string
	}{
		{"full-del", append(append([]string{}, common...), "synchronous(FULL)")},
		{"normal-del", append(append([]string{}, common...), "synchronous(NORMAL)")},
		{"wal-normal", append(append([]string{}, common...), "synchronous(NORMAL)", "journal_mode(WAL)")},
		{"wal-full", append(append([]string{}, common...), "synchronous(FULL)", "journal_mode(WAL)")},
	}
	var errs []error
	for round := 1; round <= 2; round++ {
		fmt.Fprintf(out, "--- round %d ---\n", round)
		for _, dir := range runDirs {
			for _, m := range modes {
				if err := bench(dir, m.name, m.pragmas, iterations, out); err != nil {
					fmt.Fprintln(errOut, err)
					errs = append(errs, err)
				}
			}
		}
	}
	return errors.Join(errs...)
}

func main() {
	dirs := []string{os.TempDir()}
	if dir := strings.TrimSpace(os.Getenv("SQLITE_DIAG_DIR")); dir != "" {
		dirs = append([]string{dir}, dirs...)
	}
	if err := runDiagnostics(dirs, 100, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Command contract-replay runs the reviewed offline contract-replay suite and
// prints a deterministic JSON report. It contains no product wiring: the same
// internal/contractreplay executor is the only implementation.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/internal/contractreplay"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

type manifestPaths []string

func (m *manifestPaths) String() string { return strings.Join(*m, ",") }

func (m *manifestPaths) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		return errors.New("manifest path must not be empty")
	}
	*m = append(*m, value)
	return nil
}

type caseReport struct {
	CaseID    string                `json:"case_id"`
	Manifest  string                `json:"manifest"`
	Batch     string                `json:"batch"`
	Profile   string                `json:"profile"`
	Transport string                `json:"transport"`
	Trace     string                `json:"trace"`
	Source    contractreplay.Source `json:"source"`
	Coverage  string                `json:"coverage"`
	Runnable  bool                  `json:"runnable"`
	Status    string                `json:"status"`
	Reason    string                `json:"reason,omitempty"`
	Diffs     []contractreplay.Diff `json:"diffs,omitempty"`
}

type summary struct {
	Total  int `json:"total"`
	Pass   int `json:"pass"`
	Fail   int `json:"fail"`
	NotRun int `json:"not_run"`
	Error  int `json:"error"`
}

type report struct {
	Suite         string       `json:"suite"`
	SchemaVersion int          `json:"schema_version"`
	Manifests     []string     `json:"manifests"`
	Cases         []caseReport `json:"cases"`
	Summary       summary      `json:"summary"`
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("contract-replay", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var manifests manifestPaths
	flags.Var(&manifests, "manifest", "path to a replay manifest (repeatable)")
	jsonPath := flags.String("json", "", "also write the JSON report to this file")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: contract-replay -manifest <path> [-manifest <path>...] [-json <path>]")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if len(manifests) == 0 {
		flags.Usage()
		return 2
	}

	loaded := make([]*contractreplay.Manifest, 0, len(manifests))
	for _, path := range manifests {
		manifest, err := contractreplay.Load(path)
		if err != nil {
			fmt.Fprintf(stderr, "contract-replay: %s: %v\n", path, err)
			return 2
		}
		loaded = append(loaded, manifest)
	}
	suite := loaded[0].Suite
	version := loaded[0].SchemaVersion
	for _, manifest := range loaded {
		if manifest.Suite != suite || manifest.SchemaVersion != version {
			fmt.Fprintln(stderr, "contract-replay: manifests disagree on suite or schema version")
			return 2
		}
	}

	seen := make(map[string]struct{})
	for _, manifest := range loaded {
		for _, item := range manifest.Cases {
			if _, ok := seen[item.CaseID]; ok {
				fmt.Fprintf(stderr, "contract-replay: duplicate case_id %q across manifests\n", item.CaseID)
				return 2
			}
			seen[item.CaseID] = struct{}{}
		}
	}

	document := report{
		Suite: suite, SchemaVersion: version,
		Manifests: make([]string, 0, len(manifests)),
		Cases:     make([]caseReport, 0, len(seen)),
	}
	for _, path := range manifests {
		document.Manifests = append(document.Manifests, filepath.Base(path))
	}
	ctx := context.Background()
	for index, manifest := range loaded {
		results := contractreplay.RunManifest(ctx, manifest)
		if len(results) != len(manifest.Cases) {
			fmt.Fprintln(stderr, "contract-replay: executor returned a mismatched result count")
			return 2
		}
		manifestName := filepath.Base(manifests[index])
		batch := strings.TrimSuffix(manifestName, filepath.Ext(manifestName))
		for position, result := range results {
			item := manifest.Cases[position]
			document.Cases = append(document.Cases, caseReport{
				CaseID: item.CaseID, Manifest: manifestName, Batch: batch,
				Profile: item.Profile, Transport: item.Transport, Trace: item.Trace,
				Source: item.Source, Coverage: item.Coverage, Runnable: item.Runnable(),
				Status: result.Status, Reason: result.Reason, Diffs: result.Diffs,
			})
			document.Summary.Total++
			switch result.Status {
			case contractreplay.StatusPass:
				document.Summary.Pass++
			case contractreplay.StatusFail:
				document.Summary.Fail++
			case contractreplay.StatusNotRun:
				document.Summary.NotRun++
			default:
				document.Summary.Error++
			}
		}
	}

	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "contract-replay: encode report: %v\n", err)
		return 2
	}
	if _, err := stdout.Write(append(encoded, '\n')); err != nil {
		fmt.Fprintf(stderr, "contract-replay: write report: %v\n", err)
		return 2
	}
	if *jsonPath != "" {
		if err := os.WriteFile(*jsonPath, append(encoded, '\n'), 0o600); err != nil {
			fmt.Fprintf(stderr, "contract-replay: write %s: %v\n", *jsonPath, err)
			return 2
		}
	}

	fmt.Fprintf(stderr, "contract-replay: %d cases, %d PASS, %d FAIL, %d NOT_RUN, %d ERROR\n",
		document.Summary.Total, document.Summary.Pass, document.Summary.Fail,
		document.Summary.NotRun, document.Summary.Error)
	for _, entry := range document.Cases {
		switch entry.Status {
		case contractreplay.StatusPass:
			continue
		case contractreplay.StatusFail:
			for _, diff := range entry.Diffs {
				fmt.Fprintf(stderr, "FAIL %s: %s\n", entry.CaseID, diff.String())
			}
		default:
			fmt.Fprintf(stderr, "%s %s: %s\n", entry.Status, entry.CaseID, entry.Reason)
		}
	}
	if document.Summary.Pass != document.Summary.Total {
		return 1
	}
	return 0
}

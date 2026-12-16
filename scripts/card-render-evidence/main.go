// Command card-render-evidence validates the four exported card request sets and
// the PNGs produced by go-render's TestChromedpSmoke.
//
// It deliberately has no module or third-party dependency: the script build can
// run it with `go run` outside the four production modules.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxPNGBytes = 8 << 20

type renderOptions struct {
	Width             int     `json:"width,omitempty"`
	Height            int     `json:"height,omitempty"`
	DeviceScaleFactor float64 `json:"device_scale_factor,omitempty"`
	TimeoutMS         int     `json:"timeout_ms,omitempty"`
	WaitUntil         string  `json:"wait_until,omitempty"`
	WaitSelector      string  `json:"wait_selector,omitempty"`
}

type renderRequest struct {
	HTML    string        `json:"html"`
	Options renderOptions `json:"options"`
}

type smokeCase struct {
	Name    string        `json:"name"`
	Request renderRequest `json:"request"`
}

type groupSpec struct {
	Label    string
	Path     string
	Expected int
}

type groupResult struct {
	Label             string `json:"label"`
	RequestPath       string `json:"request_path"`
	ExpectedCards     int    `json:"expected_cards"`
	RequestFileBytes  int64  `json:"request_file_bytes"`
	RequestFileSHA256 string `json:"request_file_sha256"`
	Cards             []card `json:"cards"`
}

type card struct {
	Group           string  `json:"group"`
	Sequence        int     `json:"sequence"`
	Name            string  `json:"name"`
	RequestSHA256   string  `json:"request_sha256"`
	PNGPath         string  `json:"png_path"`
	PNGSHA256       string  `json:"png_sha256"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	Bytes           int64   `json:"bytes"`
	CSSWidth        int     `json:"css_width"`
	CSSHeight       int     `json:"css_height"`
	DeviceScaleFact float64 `json:"device_scale_factor"`
	ExpectedWidth   int     `json:"expected_width"`
	ExpectedHeight  int     `json:"expected_height"`
	HTMLBytes       int     `json:"html_bytes"`
}

type manifest struct {
	GeneratedAt        string        `json:"generated_at"`
	OutputDirectory    string        `json:"output_directory"`
	Head               string        `json:"head,omitempty"`
	Branch             string        `json:"branch,omitempty"`
	Worktree           string        `json:"worktree,omitempty"`
	ChromiumPath       string        `json:"chromium_path,omitempty"`
	ChromiumSHA256     string        `json:"chromium_sha256,omitempty"`
	ChromiumBytes      int64         `json:"chromium_bytes,omitempty"`
	RequestHashMethod  string        `json:"request_hash_method"`
	PNGHashMethod      string        `json:"png_hash_method"`
	MaxPNGBytes        int64         `json:"max_png_bytes"`
	Groups             []groupResult `json:"groups"`
	Cards              int           `json:"cards"`
	TotalPNGBytes      int64         `json:"total_png_bytes"`
	AllChecksPass      bool          `json:"all_checks_pass"`
	DimensionsObserved []string      `json:"dimensions_observed"`
}

type runMeta struct {
	Head           string
	Branch         string
	Worktree       string
	ChromiumPath   string
	ChromiumSHA256 string
	ChromiumBytes  int64
}

func main() {
	output := flag.String("output", "", "independent evidence output directory")
	logierPath := flag.String("logier", "", "exported logier request JSON")
	deerPath := flag.String("deer", "", "exported deer request JSON")
	helpPath := flag.String("help", "", "exported help request JSON")
	accountHelpPath := flag.String("account-help", "", "exported account-help request JSON")
	pluginHelpPath := flag.String("plugin-help", "", "exported plugin-help request JSON")
	rconsoleHelpPath := flag.String("rconsole-help", "", "exported rconsole-help request JSON")
	head := flag.String("head", "", "git HEAD")
	branch := flag.String("branch", "", "git branch")
	worktree := flag.String("worktree", "", "git worktree state")
	chromium := flag.String("chromium", "", "browser executable used for rendering")
	chromiumSHA := flag.String("chromium-sha256", "", "browser executable SHA-256")
	chromiumBytes := flag.Int64("chromium-bytes", 0, "browser executable size")
	flag.Parse()
	if *output == "" || *logierPath == "" || *deerPath == "" || *helpPath == "" || *accountHelpPath == "" {
		failf("-output and all four request paths are required")
	}
	if err := run(*output, runMeta{
		Head:           *head,
		Branch:         *branch,
		Worktree:       *worktree,
		ChromiumPath:   *chromium,
		ChromiumSHA256: *chromiumSHA,
		ChromiumBytes:  *chromiumBytes,
	}, groupSpec{Label: "logier", Path: *logierPath, Expected: 24},
		groupSpec{Label: "deer", Path: *deerPath, Expected: 12},
		groupSpec{Label: "help", Path: *helpPath, Expected: 7},
		groupSpec{Label: "help-account", Path: *accountHelpPath, Expected: 5},
		groupSpec{Label: "plugin-help", Path: *pluginHelpPath, Expected: 4},
		groupSpec{Label: "rconsole-help", Path: *rconsoleHelpPath, Expected: 2}); err != nil {
		failf("%v", err)
	}
}

func run(root string, meta runMeta, specs ...groupSpec) error {
	if len(specs) != 6 {
		return errors.New("internal: expected six groups")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if _, err := os.Stat(absRoot); err != nil {
		return fmt.Errorf("output directory is not readable: %w", err)
	}
	pngDir := filepath.Join(absRoot, "png")
	if _, err := os.Stat(pngDir); err != nil {
		return fmt.Errorf("PNG directory is not readable: %w", err)
	}

	manifestPath := filepath.Join(absRoot, "manifest.json")
	csvPath := filepath.Join(absRoot, "manifest.csv")
	// Keep the existing manifest if validation fails? No: the run.log is the
	// failure record, and a stale manifest must not be mistaken for this run.
	_ = os.Remove(manifestPath)
	_ = os.Remove(csvPath)

	seenNames := make(map[string]string)
	expectedFiles := make(map[string]string)
	groups := make([]groupResult, 0, len(specs))
	var cards []card
	var totalBytes int64
	for _, spec := range specs {
		payload, err := os.ReadFile(spec.Path)
		if err != nil {
			return fmt.Errorf("%s request file: %w", spec.Label, err)
		}
		fileSum := sha256.Sum256(payload)
		var cases []smokeCase
		if err := json.Unmarshal(payload, &cases); err != nil {
			return fmt.Errorf("%s request JSON: %w", spec.Label, err)
		}
		if len(cases) != spec.Expected {
			return fmt.Errorf("%s request count=%d, want %d (少导出/跳过)", spec.Label, len(cases), spec.Expected)
		}
		group := groupResult{
			Label:             spec.Label,
			RequestPath:       spec.Path,
			ExpectedCards:     spec.Expected,
			RequestFileBytes:  int64(len(payload)),
			RequestFileSHA256: hex.EncodeToString(fileSum[:]),
		}
		for index, testCase := range cases {
			if strings.TrimSpace(testCase.Name) == "" || filepath.Base(testCase.Name) != testCase.Name || strings.ContainsAny(testCase.Name, `/\\`) {
				return fmt.Errorf("%s case %d has unsafe name %q", spec.Label, index+1, testCase.Name)
			}
			if prior, exists := seenNames[testCase.Name]; exists {
				return fmt.Errorf("duplicate card name %q in %s and %s", testCase.Name, prior, spec.Label)
			}
			seenNames[testCase.Name] = spec.Label
			pngName := testCase.Name + ".png"
			expectedFiles[pngName] = spec.Label
			pngPath := filepath.Join(pngDir, pngName)
			data, err := os.ReadFile(pngPath)
			if err != nil {
				return fmt.Errorf("%s card %q: missing/unreadable PNG %s: %w", spec.Label, testCase.Name, pngPath, err)
			}
			if int64(len(data)) > maxPNGBytes {
				return fmt.Errorf("%s card %q: PNG is %d bytes, exceeds 8 MiB budget %d", spec.Label, testCase.Name, len(data), maxPNGBytes)
			}
			decoded, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				return fmt.Errorf("%s card %q: PNG decode failed: %w", spec.Label, testCase.Name, err)
			}
			actualWidth := decoded.Bounds().Dx()
			actualHeight := decoded.Bounds().Dy()
			wantWidth := int(math.Round(float64(testCase.Request.Options.Width) * testCase.Request.Options.DeviceScaleFactor))
			wantHeight := int(math.Round(float64(testCase.Request.Options.Height) * testCase.Request.Options.DeviceScaleFactor))
			if actualWidth != wantWidth || actualHeight != wantHeight {
				return fmt.Errorf("%s card %q: PNG dimensions=%dx%d, want %dx%d (CSS %dx%d scale %v)",
					spec.Label, testCase.Name, actualWidth, actualHeight, wantWidth, wantHeight,
					testCase.Request.Options.Width, testCase.Request.Options.Height, testCase.Request.Options.DeviceScaleFactor)
			}
			canonical, err := json.Marshal(testCase.Request)
			if err != nil {
				return fmt.Errorf("%s card %q: canonical request: %w", spec.Label, testCase.Name, err)
			}
			requestSum := sha256.Sum256(canonical)
			pngSum := sha256.Sum256(data)
			entry := card{
				Group:           spec.Label,
				Sequence:        index + 1,
				Name:            testCase.Name,
				RequestSHA256:   hex.EncodeToString(requestSum[:]),
				PNGPath:         filepath.ToSlash(filepath.Join("png", pngName)),
				PNGSHA256:       hex.EncodeToString(pngSum[:]),
				Width:           actualWidth,
				Height:          actualHeight,
				Bytes:           int64(len(data)),
				CSSWidth:        testCase.Request.Options.Width,
				CSSHeight:       testCase.Request.Options.Height,
				DeviceScaleFact: testCase.Request.Options.DeviceScaleFactor,
				ExpectedWidth:   wantWidth,
				ExpectedHeight:  wantHeight,
				HTMLBytes:       len([]byte(testCase.Request.HTML)),
			}
			group.Cards = append(group.Cards, entry)
			cards = append(cards, entry)
			totalBytes += entry.Bytes
		}
		groups = append(groups, group)
	}

	entries, err := os.ReadDir(pngDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".png") {
			continue
		}
		if _, ok := expectedFiles[entry.Name()]; !ok {
			return fmt.Errorf("unexpected PNG %s in output directory", entry.Name())
		}
	}
	if len(cards) != 54 {
		return fmt.Errorf("validated card count=%d, want 54", len(cards))
	}

	dimensions := make(map[string]bool)
	for _, c := range cards {
		dimensions[strconv.Itoa(c.Width)+"x"+strconv.Itoa(c.Height)] = true
	}
	dimensionList := make([]string, 0, len(dimensions))
	for value := range dimensions {
		dimensionList = append(dimensionList, value)
	}
	sort.Strings(dimensionList)

	manifest := manifest{
		GeneratedAt:        time.Now().Format(time.RFC3339Nano),
		OutputDirectory:    absRoot,
		Head:               meta.Head,
		Branch:             meta.Branch,
		Worktree:           meta.Worktree,
		ChromiumPath:       meta.ChromiumPath,
		ChromiumSHA256:     meta.ChromiumSHA256,
		ChromiumBytes:      meta.ChromiumBytes,
		RequestHashMethod:  "sha256(json.Marshal(request)) with fixed Go struct field order",
		PNGHashMethod:      "sha256(PNG file bytes)",
		MaxPNGBytes:        maxPNGBytes,
		Groups:             groups,
		Cards:              len(cards),
		TotalPNGBytes:      totalBytes,
		AllChecksPass:      true,
		DimensionsObserved: dimensionList,
	}
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(manifestPath, append(payload, '\n'), 0o644); err != nil {
		return err
	}
	if err := writeCSV(csvPath, cards); err != nil {
		return err
	}

	fmt.Printf("cards=%d groups=%d total_bytes=%d dimensions=%s\n", len(cards), len(groups), totalBytes, strings.Join(dimensionList, ","))
	for _, group := range groups {
		fmt.Printf("  %s cards=%d request_sha256=%s\n", group.Label, len(group.Cards), group.RequestFileSHA256)
	}
	fmt.Printf("manifest=%s\ncsv=%s\n", manifestPath, csvPath)
	return nil
}

func writeCSV(path string, cards []card) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	return writeCSVTo(file, cards)
}

func writeCSVTo(file io.WriteCloser, cards []card) (err error) {
	defer func() { err = errors.Join(err, file.Close()) }()
	writer := csv.NewWriter(file)
	header := []string{
		"group", "sequence", "name", "request_sha256", "png_path", "png_sha256",
		"width", "height", "bytes", "css_width", "css_height", "device_scale_factor",
		"expected_width", "expected_height", "html_bytes",
	}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, c := range cards {
		if err := writer.Write([]string{
			c.Group, strconv.Itoa(c.Sequence), c.Name, c.RequestSHA256, c.PNGPath, c.PNGSHA256,
			strconv.Itoa(c.Width), strconv.Itoa(c.Height), strconv.FormatInt(c.Bytes, 10),
			strconv.Itoa(c.CSSWidth), strconv.Itoa(c.CSSHeight), strconv.FormatFloat(c.DeviceScaleFact, 'f', -1, 64),
			strconv.Itoa(c.ExpectedWidth), strconv.Itoa(c.ExpectedHeight), strconv.Itoa(c.HTMLBytes),
		}); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func failf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "card-render-evidence: "+format+"\n", args...)
	os.Exit(1)
}

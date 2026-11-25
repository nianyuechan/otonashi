package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// The offline library is a startup-only, read-only snapshot. All filesystem
// access happens inside LoadEmojiLibrary; event handlers only receive the
// in-memory EmojiLibrary and have no filesystem capability of their own.
const (
	// EmojiLibraryManifestName is the only manifest name the loader opens.
	EmojiLibraryManifestName = "manifest.json"

	emojiLibraryVersion          = 1
	emojiLibraryMaxManifestBytes = 1 << 20  // 1 MiB JSON document
	emojiLibraryMaxFiles         = 256      // unique image files across categories
	emojiLibraryMaxTotalBytes    = 64 << 20 // raw bytes held by the whole snapshot
	emojiLibraryMaxCategoryRunes = 64
)

// EmojiLibraryBudgetBytes is the raw-image budget of one snapshot and the hard
// cap a caller may never raise. The application uses the same constant as the
// aggregate budget across every startup snapshot (default root and per-account
// overrides), so operator configuration cannot enlarge either limit.
const EmojiLibraryBudgetBytes int64 = emojiLibraryMaxTotalBytes

// ErrEmojiLibraryInvalid marks every load failure: an invalid root, manifest,
// path, budget or image. The wrapped detail names the file or field so an
// operator can fix the library; the error never becomes a user-facing reply.
var ErrEmojiLibraryInvalid = errors.New("logier: invalid emoji library")

// ErrEmojiCategoryEmpty marks a category the snapshot cannot serve. It is a
// runtime lookup miss, not a load failure, and lets emojihub answer with an
// accurate "no local material" text instead of the generic failure text.
var ErrEmojiCategoryEmpty = errors.New("logier: emoji category has no image")

// EmojiLibraryOptions configures the snapshot. Root must be an operator-supplied
// absolute local directory containing manifest.json.
type EmojiLibraryOptions struct {
	Root string
	// Rand is used only for per-request file selection. Nil falls back to the
	// concurrency-safe math/rand global source; an injected function must also
	// be safe for concurrent use.
	Rand func(n int) int
	// MaxTotalBytes narrows the raw-image budget of this load, so an application
	// can enforce an aggregate budget while loading several snapshots instead of
	// discovering an overrun after every library is already in memory. Zero keeps
	// the default EmojiLibraryBudgetBytes; a larger request is clamped to that
	// hard cap, so a caller can narrow the budget but never raise it.
	MaxTotalBytes int64
}

// totalByteLimit resolves the per-load budget.
func (o EmojiLibraryOptions) totalByteLimit() int64 {
	limit := o.MaxTotalBytes
	if limit <= 0 || limit > EmojiLibraryBudgetBytes {
		return EmojiLibraryBudgetBytes
	}
	return limit
}

// EmojiLibrary is an immutable, concurrency-safe EmojiProvider snapshot. It
// keeps every validated image in memory: after LoadEmojiLibrary returns, the
// snapshot never opens, stats or re-reads the source directory again. Updating
// the library therefore requires rebuilding the application (a restart); there
// is deliberately no watcher, downloader or configuration write-back.
type EmojiLibrary struct {
	categories map[string][]emojiLibraryAsset
	names      []string
	random     func(n int) int
	// bytes is the raw image payload this snapshot holds. It is counted once per
	// unique file and never changes after LoadEmojiLibrary returns.
	bytes int64
}

type emojiLibraryAsset struct {
	// data is validated image bytes. Every caller receives a freshly built
	// base64 segment, so the stored slice never escapes and is never mutated.
	data []byte
}

// LoadEmojiLibrary reads and validates one operator-provided library. Any
// invalid entry fails the whole load: there is no partial success and no silent
// fallback to placeholder images.
func LoadEmojiLibrary(opts EmojiLibraryOptions) (*EmojiLibrary, error) {
	rootPath, err := emojiLibraryRootPath(opts.Root)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("%w: open root %q: %v", ErrEmojiLibraryInvalid, rootPath, err)
	}
	defer func() {
		_ = root.Close()
	}()

	manifest, err := readEmojiLibraryManifest(root)
	if err != nil {
		return nil, err
	}
	declared, err := decodeEmojiLibraryManifest(manifest)
	if err != nil {
		return nil, err
	}
	assets, err := loadEmojiLibraryAssets(root, declared, opts.totalByteLimit())
	if err != nil {
		return nil, err
	}

	random := opts.Rand
	if random == nil {
		random = rand.Intn
	}
	library := &EmojiLibrary{
		categories: make(map[string][]emojiLibraryAsset, len(declared)),
		random:     random,
	}
	for category, files := range declared {
		items := make([]emojiLibraryAsset, 0, len(files))
		for _, file := range files {
			items = append(items, emojiLibraryAsset{data: assets[file]})
		}
		library.categories[category] = items
		library.names = append(library.names, category)
	}
	for _, data := range assets {
		library.bytes += int64(len(data))
	}
	sort.Strings(library.names)
	return library, nil
}

// RawImageBytes reports the raw image payload this immutable snapshot holds. It
// never stats or re-reads the source directory, so an application can account
// for the aggregate budget without any IO after startup.
func (l *EmojiLibrary) RawImageBytes() int64 {
	if l == nil {
		return 0
	}
	return l.bytes
}

// emojiLibraryRootPath enforces the operator contract: an absolute local
// directory, not a relative path, URL, device path or network share.
func emojiLibraryRootPath(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("%w: root is empty", ErrEmojiLibraryInvalid)
	}
	if strings.TrimSpace(root) != root {
		return "", fmt.Errorf("%w: root %q has surrounding whitespace", ErrEmojiLibraryInvalid, root)
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: root %q is not an absolute path", ErrEmojiLibraryInvalid, root)
	}
	if strings.HasPrefix(root, `\\`) || strings.HasPrefix(root, `//`) {
		return "", fmt.Errorf("%w: root %q is a network or device path, not a local directory", ErrEmojiLibraryInvalid, root)
	}
	return filepath.Clean(root), nil
}

// readEmojiLibraryManifest opens the fixed manifest name through the rooted
// handle and bounds the document before allocating its contents.
func readEmojiLibraryManifest(root *os.Root) ([]byte, error) {
	file, err := root.Open(EmojiLibraryManifestName)
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %v", ErrEmojiLibraryInvalid, EmojiLibraryManifestName, err)
	}
	defer func() {
		_ = file.Close()
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: stat %s: %v", ErrEmojiLibraryInvalid, EmojiLibraryManifestName, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrEmojiLibraryInvalid, EmojiLibraryManifestName)
	}
	if info.Size() <= 0 || info.Size() > emojiLibraryMaxManifestBytes {
		return nil, fmt.Errorf("%w: %s size %d is outside (0, %d]",
			ErrEmojiLibraryInvalid, EmojiLibraryManifestName, info.Size(), emojiLibraryMaxManifestBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, emojiLibraryMaxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrEmojiLibraryInvalid, EmojiLibraryManifestName, err)
	}
	if len(data) > emojiLibraryMaxManifestBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrEmojiLibraryInvalid, EmojiLibraryManifestName, emojiLibraryMaxManifestBytes)
	}
	return data, nil
}

// decodeEmojiLibraryManifest parses exactly one JSON object. Unknown fields,
// duplicate top-level fields and duplicate category keys are rejected instead
// of being silently overwritten; trailing JSON or garbage is rejected too.
func decodeEmojiLibraryManifest(data []byte) (map[string][]string, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	token, err := decoder.Token()
	if err != nil {
		return nil, emojiLibraryManifestError("read the opening token: %v", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return nil, emojiLibraryManifestError("manifest must be one JSON object")
	}
	seenVersion, seenCategories := false, false
	categories := map[string][]string{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, emojiLibraryManifestError("read a field name: %v", err)
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, emojiLibraryManifestError("field name is not a string")
		}
		switch key {
		case "version":
			if seenVersion {
				return nil, emojiLibraryManifestError("duplicate field %q", key)
			}
			valueToken, err := decoder.Token()
			if err != nil {
				return nil, emojiLibraryManifestError("read version: %v", err)
			}
			// Token, unlike Decode into json.Number, keeps the JSON type: a
			// quoted "1" is a string and must not be accepted as the version.
			number, ok := valueToken.(json.Number)
			if !ok {
				return nil, emojiLibraryManifestError("version must be the number %d", emojiLibraryVersion)
			}
			value, err := number.Int64()
			if err != nil || value != emojiLibraryVersion {
				return nil, emojiLibraryManifestError("unsupported version %q, want %d", number.String(), emojiLibraryVersion)
			}
			seenVersion = true
		case "categories":
			if seenCategories {
				return nil, emojiLibraryManifestError("duplicate field %q", key)
			}
			if err := decodeEmojiLibraryCategories(decoder, categories); err != nil {
				return nil, err
			}
			seenCategories = true
		default:
			return nil, emojiLibraryManifestError("unknown field %q", key)
		}
	}
	closing, err := decoder.Token()
	if err != nil {
		return nil, emojiLibraryManifestError("read the closing token: %v", err)
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return nil, emojiLibraryManifestError("manifest object is not closed")
	}
	if !seenVersion {
		return nil, emojiLibraryManifestError("missing version")
	}
	if !seenCategories {
		return nil, emojiLibraryManifestError("missing categories")
	}
	if len(categories) == 0 {
		return nil, emojiLibraryManifestError("categories is empty")
	}
	if token, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return nil, emojiLibraryManifestError("trailing content after the manifest object: %v", err)
		}
		return nil, emojiLibraryManifestError("trailing JSON value %v after the manifest object", token)
	}
	return categories, nil
}

func decodeEmojiLibraryCategories(decoder *json.Decoder, categories map[string][]string) error {
	token, err := decoder.Token()
	if err != nil {
		return emojiLibraryManifestError("read categories: %v", err)
	}
	if delim, ok := token.(json.Delim); !ok || delim != '{' {
		return emojiLibraryManifestError("categories must be a JSON object")
	}
	for decoder.More() {
		nameToken, err := decoder.Token()
		if err != nil {
			return emojiLibraryManifestError("read a category name: %v", err)
		}
		name, ok := nameToken.(string)
		if !ok {
			return emojiLibraryManifestError("category name is not a string")
		}
		if err := validateEmojiLibraryCategoryName(name); err != nil {
			return err
		}
		if _, exists := categories[name]; exists {
			return emojiLibraryManifestError("duplicate category %q", name)
		}
		var files []string
		if err := decoder.Decode(&files); err != nil {
			return emojiLibraryManifestError("category %q files: %v", name, err)
		}
		if len(files) == 0 {
			return emojiLibraryManifestError("category %q lists no files", name)
		}
		if len(files) > emojiLibraryMaxFiles {
			return emojiLibraryManifestError("category %q lists %d files, limit %d", name, len(files), emojiLibraryMaxFiles)
		}
		seen := make(map[string]bool, len(files))
		for _, file := range files {
			if seen[file] {
				return emojiLibraryManifestError("category %q repeats file %q", name, file)
			}
			seen[file] = true
		}
		categories[name] = files
	}
	closing, err := decoder.Token()
	if err != nil {
		return emojiLibraryManifestError("read the categories closing token: %v", err)
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return emojiLibraryManifestError("categories object is not closed")
	}
	return nil
}

func validateEmojiLibraryCategoryName(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return emojiLibraryManifestError("category name %q is blank or padded with whitespace", name)
	}
	if utf8.RuneCountInString(name) > emojiLibraryMaxCategoryRunes {
		return emojiLibraryManifestError("category name %q exceeds %d characters", name, emojiLibraryMaxCategoryRunes)
	}
	if emojiLibraryHasControl(name) {
		return emojiLibraryManifestError("category name %q contains a control character", name)
	}
	return nil
}

// loadEmojiLibraryAssets validates the path list, checks the aggregate budget
// before reading any image, and only then reads and fully decodes each unique
// file. Limit is the remaining budget the caller can still spend; it is bounded
// by EmojiLibraryBudgetBytes in LoadEmojiLibrary. Every handle is closed inside
// the loop; nothing is left open.
func loadEmojiLibraryAssets(root *os.Root, categories map[string][]string, limit int64) (map[string][]byte, error) {
	unique := make([]string, 0, emojiLibraryMaxFiles)
	seen := make(map[string]bool, emojiLibraryMaxFiles)
	for _, files := range categories {
		for _, file := range files {
			if err := validateEmojiLibraryPath(file); err != nil {
				return nil, err
			}
			if seen[file] {
				continue
			}
			if len(unique) >= emojiLibraryMaxFiles {
				return nil, fmt.Errorf("%w: more than %d unique image files", ErrEmojiLibraryInvalid, emojiLibraryMaxFiles)
			}
			seen[file] = true
			unique = append(unique, file)
		}
	}

	var total int64
	for _, name := range unique {
		size, err := statEmojiLibraryFile(root, name)
		if err != nil {
			return nil, err
		}
		total += size
		if total > limit {
			return nil, fmt.Errorf("%w: image files exceed the %d-byte snapshot budget at %q",
				ErrEmojiLibraryInvalid, limit, name)
		}
	}

	assets := make(map[string][]byte, len(unique))
	var readTotal int64
	for _, name := range unique {
		file, err := root.Open(name)
		if err != nil {
			return nil, fmt.Errorf("%w: open %q: %v", ErrEmojiLibraryInvalid, name, err)
		}
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("%w: stat %q: %v", ErrEmojiLibraryInvalid, name, err)
		}
		if !info.Mode().IsRegular() {
			_ = file.Close()
			return nil, fmt.Errorf("%w: %q is not a regular file", ErrEmojiLibraryInvalid, name)
		}
		data, readErr := io.ReadAll(io.LimitReader(file, emojiImageMaxBytes+1))
		closeErr := file.Close()
		if readErr != nil {
			return nil, fmt.Errorf("%w: read %q: %v", ErrEmojiLibraryInvalid, name, readErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("%w: close %q: %v", ErrEmojiLibraryInvalid, name, closeErr)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%w: %q is empty", ErrEmojiLibraryInvalid, name)
		}
		if len(data) > emojiImageMaxBytes {
			return nil, fmt.Errorf("%w: %q exceeds the %d-byte image budget",
				ErrEmojiLibraryInvalid, name, emojiImageMaxBytes)
		}
		readTotal += int64(len(data))
		if readTotal > limit {
			return nil, fmt.Errorf("%w: image files exceed the %d-byte snapshot budget at %q",
				ErrEmojiLibraryInvalid, limit, name)
		}
		if err := emojiImageValidateBytes(data); err != nil {
			return nil, fmt.Errorf("%w: image %q: %v", ErrEmojiLibraryInvalid, name, err)
		}
		assets[name] = data
	}
	return assets, nil
}

func statEmojiLibraryFile(root *os.Root, name string) (int64, error) {
	file, err := root.Open(name)
	if err != nil {
		return 0, fmt.Errorf("%w: open %q: %v", ErrEmojiLibraryInvalid, name, err)
	}
	defer func() {
		_ = file.Close()
	}()
	info, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("%w: stat %q: %v", ErrEmojiLibraryInvalid, name, err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%w: %q is not a regular file", ErrEmojiLibraryInvalid, name)
	}
	if info.Size() <= 0 {
		return 0, fmt.Errorf("%w: %q is empty", ErrEmojiLibraryInvalid, name)
	}
	if info.Size() > emojiImageMaxBytes {
		return 0, fmt.Errorf("%w: %q exceeds the %d-byte image budget",
			ErrEmojiLibraryInvalid, name, emojiImageMaxBytes)
	}
	return info.Size(), nil
}

// validateEmojiLibraryPath accepts only canonical forward-slash paths inside
// the library root. Absolute paths, drive/UNC/device syntax, URL or data
// schemes, Windows alternate data streams, traversal and directory entries are
// rejected before os.Root.Open is called; the rooted open then enforces the
// same boundary against symlinks and junctions.
func validateEmojiLibraryPath(name string) error {
	if name == "" {
		return emojiLibraryManifestError("image path is empty")
	}
	if strings.TrimSpace(name) != name {
		return emojiLibraryManifestError("image path %q has surrounding whitespace", name)
	}
	if strings.ContainsAny(name, "\x00\n\r") || emojiLibraryHasControl(name) {
		return emojiLibraryManifestError("image path %q contains a control character", name)
	}
	if strings.Contains(name, `\`) {
		return emojiLibraryManifestError("image path %q must use forward slashes", name)
	}
	if strings.Contains(name, ":") {
		return emojiLibraryManifestError("image path %q contains a drive, stream, device or URL scheme", name)
	}
	if strings.Contains(name, "://") {
		return emojiLibraryManifestError("image path %q is a URL, not a relative file", name)
	}
	if strings.HasPrefix(name, "/") || path.IsAbs(name) || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return emojiLibraryManifestError("image path %q is absolute", name)
	}
	if strings.HasPrefix(name, "~") {
		return emojiLibraryManifestError("image path %q starts with ~", name)
	}
	if cleaned := path.Clean(name); cleaned != name {
		return emojiLibraryManifestError("image path %q is not canonical (got %q)", name, cleaned)
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return emojiLibraryManifestError("image path %q contains a traversal or empty segment", name)
		}
		if emojiLibraryWindowsDeviceName(part) {
			return emojiLibraryManifestError("image path %q uses the reserved device name %q", name, part)
		}
	}
	return nil
}

// emojiLibraryWindowsDeviceName rejects CON, NUL, COM1..9 and LPT1..9 with or
// without an extension. os.Root already refuses these on Windows; the explicit
// check keeps the manifest portable and gives a clearer error.
func emojiLibraryWindowsDeviceName(part string) bool {
	base := part
	if index := strings.IndexByte(base, '.'); index >= 0 {
		base = base[:index]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL":
		return true
	case "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

func emojiLibraryHasControl(value string) bool {
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func emojiLibraryManifestError(format string, values ...any) error {
	return fmt.Errorf("%w: manifest: %s", ErrEmojiLibraryInvalid, fmt.Sprintf(format, values...))
}

// Emoji implements EmojiProvider on the immutable snapshot. A missing category
// returns ErrEmojiCategoryEmpty; cancellation is checked before selection and
// again before the segment is returned, so a cancelled request never yields a
// partial result.
func (l *EmojiLibrary) Emoji(ctx context.Context, category string) (sdk.Segment, error) {
	if l == nil || len(l.categories) == 0 {
		return sdk.Segment{}, fmt.Errorf("%w: %q", ErrEmojiCategoryEmpty, category)
	}
	if err := ctx.Err(); err != nil {
		return sdk.Segment{}, err
	}
	items, ok := l.categories[category]
	if !ok || len(items) == 0 {
		return sdk.Segment{}, fmt.Errorf("%w: %q", ErrEmojiCategoryEmpty, category)
	}
	index := emojiLibraryBoundedIndex(len(items), l.random(len(items)))
	if err := ctx.Err(); err != nil {
		return sdk.Segment{}, err
	}
	encoded := base64.StdEncoding.EncodeToString(items[index].data)
	return sdk.Segment{
		Type: "image",
		Data: map[string]any{"file": emojiImagePrefix + encoded},
	}, nil
}

// EmojiCategories implements the optional EmojiCategoryLister extension. The
// returned slice is a copy, so callers cannot mutate the snapshot's list.
func (l *EmojiLibrary) EmojiCategories() []string {
	if l == nil {
		return nil
	}
	names := make([]string, len(l.names))
	copy(names, l.names)
	return names
}

func emojiLibraryBoundedIndex(n int, value int) int {
	if n <= 0 {
		return 0
	}
	index := value % n
	if index < 0 {
		index += n
	}
	return index
}

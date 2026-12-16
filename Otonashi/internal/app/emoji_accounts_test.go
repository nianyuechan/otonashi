package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// newAccountTestLibrary builds one real on-disk library whose images use a
// distinct tint, so a cross-account leak is visible in the decoded bytes. It
// returns the root as well, so a test can replace or delete the source after the
// startup snapshot has been taken.
func newAccountTestLibrary(t *testing.T, tint color.RGBA, categories map[string][]string) (string, *logier.EmojiLibrary) {
	t.Helper()
	root := t.TempDir()
	files := make(map[string]bool, len(categories))
	for _, names := range categories {
		for _, name := range names {
			files[name] = true
		}
	}
	for name := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
		picture.Set(0, 0, tint)
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, picture); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, buffer.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	document, err := json.Marshal(map[string]any{"version": 1, "categories": categories})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, logier.EmojiLibraryManifestName), document, 0o644); err != nil {
		t.Fatal(err)
	}
	library, err := logier.LoadEmojiLibrary(logier.EmojiLibraryOptions{Root: root})
	if err != nil {
		t.Fatalf("LoadEmojiLibrary() error = %v", err)
	}
	return root, library
}

func providerImageBytes(t *testing.T, provider logier.EmojiProvider, category string) []byte {
	t.Helper()
	if provider == nil {
		t.Fatalf("provider for %q is nil", category)
	}
	segment, err := provider.Emoji(context.Background(), category)
	if err != nil {
		t.Fatalf("Emoji(%q) error = %v", category, err)
	}
	file, _ := segment.Data["file"].(string)
	index := strings.Index(file, "://")
	if index < 0 {
		t.Fatalf("segment file %q has no scheme", file)
	}
	data, err := base64.StdEncoding.DecodeString(file[index+3:])
	if err != nil {
		t.Fatalf("decode %q image: %v", category, err)
	}
	return data
}

func TestLoadEmojiAccountTableSelectsPerAccount(t *testing.T) {
	rootD, libraryD := newAccountTestLibrary(t, color.RGBA{R: 30, G: 30, B: 30, A: 255}, map[string][]string{"default": {"d.png"}})
	rootA, libraryA := newAccountTestLibrary(t, color.RGBA{R: 220, G: 40, B: 40, A: 255}, map[string][]string{"default": {"a.png"}})
	rootB, libraryB := newAccountTestLibrary(t, color.RGBA{R: 40, G: 220, B: 40, A: 255}, map[string][]string{"default": {"b.png"}})

	plugins := config.Plugins{
		EmojiLibraryRoot:  rootD,
		EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: rootA, 11: rootB, 12: ""},
	}
	table, err := loadEmojiAccountTable(plugins)
	if err != nil {
		t.Fatalf("loadEmojiAccountTable() error = %v", err)
	}
	if !table.mapped {
		t.Fatal("table did not record the configured account mapping")
	}

	if got, want := providerImageBytes(t, table.provider(10), "default"), providerImageBytes(t, libraryA, "default"); !bytes.Equal(got, want) {
		t.Fatal("account 10 did not resolve to library A")
	}
	if got, want := providerImageBytes(t, table.provider(11), "default"), providerImageBytes(t, libraryB, "default"); !bytes.Equal(got, want) {
		t.Fatal("account 11 did not resolve to library B")
	}
	if provider := table.provider(12); provider != nil {
		t.Fatalf("explicit empty account resolved to %T, want an authoritative nil", provider)
	}
	// Account 13 has no mapping, so it falls back to the legacy default root.
	if got, want := providerImageBytes(t, table.provider(13), "default"), providerImageBytes(t, libraryD, "default"); !bytes.Equal(got, want) {
		t.Fatal("unmapped account 13 did not fall back to the default root")
	}
	// Invalid and non-positive accounts never borrow the default root.
	for _, account := range []int64{0, -5} {
		if provider := table.provider(account); provider != nil {
			t.Fatalf("account %d resolved to material", account)
		}
	}
}

func TestLoadEmojiAccountTableWithoutDefault(t *testing.T) {
	rootA, libraryA := newAccountTestLibrary(t, color.RGBA{R: 10, G: 80, B: 200, A: 255}, map[string][]string{"default": {"a.png"}})
	plugins := config.Plugins{
		EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: rootA, 20: ""},
	}
	table, err := loadEmojiAccountTable(plugins)
	if err != nil {
		t.Fatalf("loadEmojiAccountTable() error = %v", err)
	}
	if got, want := providerImageBytes(t, table.provider(10), "default"), providerImageBytes(t, libraryA, "default"); !bytes.Equal(got, want) {
		t.Fatal("account 10 did not resolve to library A")
	}
	if provider := table.provider(20); provider != nil {
		t.Fatal("explicit empty account 20 resolved to material")
	}
	// With no default root, an unmapped account must never borrow A.
	if provider := table.provider(13); provider != nil {
		t.Fatalf("unmapped account borrowed %T", provider)
	}
}

func TestLoadEmojiAccountTableSharesOneRootSnapshot(t *testing.T) {
	rootD, libraryD := newAccountTestLibrary(t, color.RGBA{R: 90, G: 90, B: 20, A: 255}, map[string][]string{"default": {"d.png"}})
	plugins := config.Plugins{
		EmojiLibraryRoot:  rootD,
		EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: rootD},
	}
	// The budget admits exactly one copy of the shared snapshot. A second read
	// would exhaust it and fail, so success proves the snapshot is reused.
	table, err := loadEmojiAccountTableWithBudget(plugins, libraryD.RawImageBytes())
	if err != nil {
		t.Fatalf("loadEmojiAccountTableWithBudget() error = %v", err)
	}
	if table.provider(10) != table.defaultProvider {
		t.Fatal("account 10 loaded a second copy instead of sharing the default snapshot")
	}
}

func TestLoadEmojiAccountTableAggregateBudget(t *testing.T) {
	rootD, libraryD := newAccountTestLibrary(t, color.RGBA{R: 20, G: 20, B: 20, A: 255}, map[string][]string{"default": {"d.png"}})
	rootA, libraryA := newAccountTestLibrary(t, color.RGBA{R: 200, G: 20, B: 20, A: 255}, map[string][]string{"default": {"a.png"}})
	rootB, libraryB := newAccountTestLibrary(t, color.RGBA{R: 20, G: 200, B: 20, A: 255}, map[string][]string{"default": {"b.png"}})
	plugins := config.Plugins{
		EmojiLibraryRoot:  rootD,
		EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: rootA, 11: rootB},
	}
	total := libraryD.RawImageBytes() + libraryA.RawImageBytes() + libraryB.RawImageBytes()

	table, err := loadEmojiAccountTableWithBudget(plugins, total)
	if err != nil {
		t.Fatalf("exact budget rejected: %v", err)
	}
	if table.provider(10) == nil || table.provider(11) == nil {
		t.Fatal("exact budget assembly lost an account snapshot")
	}

	// One byte short must fail while loading account 11, not after every
	// snapshot is already in memory, and the error must name the entry.
	if _, err := loadEmojiAccountTableWithBudget(plugins, total-1); err == nil {
		t.Fatal("one byte below the aggregate budget was accepted")
	} else if !strings.Contains(err.Error(), "plugins.emoji_library_roots[11]") {
		t.Fatalf("budget error = %v, want the account 11 prefix", err)
	}

	// A budget that the default root alone exhausts rejects the first override
	// with the aggregate message instead of silently skipping it.
	if _, err := loadEmojiAccountTableWithBudget(plugins, libraryD.RawImageBytes()); err == nil {
		t.Fatal("exhausted aggregate budget was accepted")
	} else if !strings.Contains(err.Error(), "plugins.emoji_library_roots[10]") || !strings.Contains(err.Error(), "aggregate emoji library budget") {
		t.Fatalf("exhausted budget error = %v", err)
	}
}

func TestLoadEmojiAccountTableErrorsNameEntry(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-library")
	if _, err := loadEmojiAccountTable(config.Plugins{EmojiLibraryRoot: missing}); err == nil || !strings.Contains(err.Error(), "plugins.emoji_library_root") {
		t.Fatalf("missing default root error = %v", err)
	}
	if _, err := loadEmojiAccountTable(config.Plugins{EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: missing}}); err == nil || !strings.Contains(err.Error(), "plugins.emoji_library_roots[10]") {
		t.Fatalf("missing account root error = %v", err)
	}

	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, logier.EmojiLibraryManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadEmojiAccountTable(config.Plugins{EmojiLibraryRoots: config.EmojiLibraryAccountRoots{11: broken}}); err == nil || !strings.Contains(err.Error(), "plugins.emoji_library_roots[11]") {
		t.Fatalf("invalid manifest error = %v", err)
	}
}

// TestLoadEmojiAccountSnapshotSurvivesSourceDeletion pins the startup snapshot
// contract: once loaded, event material no longer depends on the files on disk.
func TestLoadEmojiAccountSnapshotSurvivesSourceDeletion(t *testing.T) {
	rootA, libraryA := newAccountTestLibrary(t, color.RGBA{R: 120, G: 20, B: 180, A: 255}, map[string][]string{"default": {"a.png"}})
	table, err := loadEmojiAccountTable(config.Plugins{EmojiLibraryRoots: config.EmojiLibraryAccountRoots{10: rootA}})
	if err != nil {
		t.Fatalf("loadEmojiAccountTable() error = %v", err)
	}
	before := providerImageBytes(t, libraryA, "default")
	if err := os.RemoveAll(rootA); err != nil {
		t.Fatal(err)
	}
	if after := providerImageBytes(t, table.provider(10), "default"); !bytes.Equal(before, after) {
		t.Fatal("event material changed after the source library was deleted")
	}
}

// TestBenchAssemblySkipsAccountLibraries keeps the bench path free of filesystem
// reads: a legal but missing root must not block the no-builtin assembly, while
// the ordinary assembly still refuses it.
func TestBenchAssemblySkipsAccountLibraries(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(sqliteTempDir(t), "plugins.sqlite")
	cfg.OneBot.AccessToken = "offline-test-token"
	cfg.Plugins.EmojiLibraryRoot = filepath.Join(t.TempDir(), "missing-default")
	cfg.Plugins.EmojiLibraryRoots = config.EmojiLibraryAccountRoots{10: filepath.Join(t.TempDir(), "missing-account")}
	cfg.Plugins.Settings = map[string]pluginconfig.Layers{}

	bench, err := NewWith(cfg, Options{DisableBuiltinDebug: true, DisableBuiltinPlugins: true})
	if err != nil {
		t.Fatalf("bench assembly read the account libraries: %v", err)
	}
	if err := bench.Close(); err != nil {
		t.Fatalf("close bench assembly: %v", err)
	}

	application, err := New(cfg)
	if err == nil {
		application.Close()
		t.Fatal("ordinary assembly accepted missing account libraries")
	}
	if !strings.Contains(err.Error(), "plugins.emoji_library_root") {
		t.Fatalf("ordinary assembly error = %v, want the config prefix", err)
	}
}

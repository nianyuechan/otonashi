package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// loadEmojiRootsDocument decodes one minimal document whose only optional field
// is plugins.emoji_library_roots. Keeping the fixture textual exercises the real
// YAML decoder (tags, quoting and key shapes), not a hand-built Go value.
func loadEmojiRootsDocument(t *testing.T, rootsBlock string) (Config, error) {
	t.Helper()
	document := "onebot:\n  access_token: emoji-library-roots-test-token\nplugins:\n" + rootsBlock
	path := filepath.Join(t.TempDir(), "emoji-library-roots.yaml")
	if err := os.WriteFile(path, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadEmojiLibraryRootsAcceptsCanonicalAccounts(t *testing.T) {
	rootA := filepath.ToSlash(t.TempDir())
	rootB := filepath.ToSlash(t.TempDir())
	cfg, err := loadEmojiRootsDocument(t, fmt.Sprintf(
		"  emoji_library_roots:\n    10: %q\n    \"11\": %q\n    12: \"\"\n", rootA, rootB))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Plugins.EmojiLibraryRoots[10]; got != rootA {
		t.Fatalf("account 10 root = %q, want %q", got, rootA)
	}
	if got := cfg.Plugins.EmojiLibraryRoots[11]; got != rootB {
		t.Fatalf("account 11 root = %q, want %q", got, rootB)
	}
	if root, ok := cfg.Plugins.EmojiLibraryRoots[12]; !ok || root != "" {
		t.Fatalf("account 12 = %q (present=%v), want an explicit empty value", root, ok)
	}
	if len(cfg.Plugins.EmojiLibraryRoots) != 3 {
		t.Fatalf("accounts = %v, want three entries", cfg.Plugins.EmojiLibraryRoots)
	}
}

func TestLoadEmojiLibraryRootsAbsentKeepsLegacyNil(t *testing.T) {
	cfg, err := loadEmojiRootsDocument(t, "")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Plugins.EmojiLibraryRoots != nil {
		t.Fatalf("emoji_library_roots = %v, want nil when the field is absent", cfg.Plugins.EmojiLibraryRoots)
	}
}

func TestLoadEmojiLibraryRootsRejectsNonMappingAndBadKeys(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	for _, testCase := range []struct {
		name  string
		block string
		want  string
	}{
		{"null", "  emoji_library_roots: null\n", "must be a mapping"},
		{"sequence", "  emoji_library_roots: []\n", "must be a mapping"},
		{"scalar", "  emoji_library_roots: yes\n", "must be a mapping"},
		{"zero", "  emoji_library_roots:\n    0: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"negative", "  emoji_library_roots:\n    -1: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"plus", "  emoji_library_roots:\n    +10: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"leading zero", "  emoji_library_roots:\n    01: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"float", "  emoji_library_roots:\n    1.0: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"exponent", "  emoji_library_roots:\n    1e1: " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"padded key", "  emoji_library_roots:\n    \" 10\": " + `"` + root + `"` + "\n", "canonical positive decimal"},
		{"overflow", "  emoji_library_roots:\n    99999999999999999999: " + `"` + root + `"` + "\n", "account id"},
		{"duplicate", "  emoji_library_roots:\n    10: " + `"` + root + `"` + "\n    \"10\": " + `"` + root + `"` + "\n", "repeats account id 10"},
		{"sequence key", "  emoji_library_roots:\n    ? [10]\n    : " + `"` + root + `"` + "\n", "keys must be decimal"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := loadEmojiRootsDocument(t, testCase.block)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Load() error = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestLoadEmojiLibraryRootsRejectsBadValues(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		value string
		want  string
	}{
		{"null", "~", "must be a YAML string"},
		{"boolean", "true", "must be a YAML string"},
		{"number", "12", "must be a YAML string"},
		{"sequence", "[a]", "must be a YAML string"},
		{"mapping", "{a: b}", "must be a YAML string"},
		{"whitespace only", `" "`, "surrounding whitespace"},
		{"padded", `"  F:/library"`, "surrounding whitespace"},
		{"relative", "relative/library", "absolute local directory"},
		{"unc", `'\\server\share'`, "not a network or device path"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := loadEmojiRootsDocument(t, "  emoji_library_roots:\n    10: "+testCase.value+"\n")
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("Load() error = %v, want %q", err, testCase.want)
			}
		})
	}
}

func TestLoadEmojiLibraryRootsEntryLimit(t *testing.T) {
	var block strings.Builder
	block.WriteString("  emoji_library_roots:\n")
	for account := 1; account <= MaxEmojiLibraryAccounts+1; account++ {
		fmt.Fprintf(&block, "    %d: \"\"\n", account)
	}
	if _, err := loadEmojiRootsDocument(t, block.String()); err == nil || !strings.Contains(err.Error(), "limit 16") {
		t.Fatalf("Load() error = %v, want the entry limit", err)
	}

	// Explicit empty values still count toward the limit.
	block.Reset()
	block.WriteString("  emoji_library_roots:\n")
	for account := 1; account <= MaxEmojiLibraryAccounts; account++ {
		fmt.Fprintf(&block, "    %d: \"\"\n", account)
	}
	if _, err := loadEmojiRootsDocument(t, block.String()); err != nil {
		t.Fatalf("Load() at the limit error = %v", err)
	}
}

func TestValidateProgrammaticEmojiLibraryRoots(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	valid := Default()
	valid.OneBot.AccessToken = "emoji-library-roots-test-token"
	valid.Plugins.EmojiLibraryRoots = EmojiLibraryAccountRoots{10: root, 11: "", 12: ""}
	if err := valid.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	tooMany := Default()
	tooMany.OneBot.AccessToken = "emoji-library-roots-test-token"
	tooMany.Plugins.EmojiLibraryRoots = make(EmojiLibraryAccountRoots, MaxEmojiLibraryAccounts+1)
	for account := 1; account <= MaxEmojiLibraryAccounts+1; account++ {
		tooMany.Plugins.EmojiLibraryRoots[int64(account)] = ""
	}
	if err := tooMany.Validate(); err == nil || !strings.Contains(err.Error(), "limit 16") {
		t.Fatalf("Validate() error = %v, want the entry limit", err)
	}

	nonPositive := Default()
	nonPositive.OneBot.AccessToken = "emoji-library-roots-test-token"
	nonPositive.Plugins.EmojiLibraryRoots = EmojiLibraryAccountRoots{0: root}
	if err := nonPositive.Validate(); err == nil || !strings.Contains(err.Error(), "account ids must be positive") {
		t.Fatalf("Validate() error = %v, want a positive account requirement", err)
	}

	for name, table := range map[string]EmojiLibraryAccountRoots{
		"relative": {10: "relative/library"},
		"padded":   {10: " " + root},
		"unc":      {10: `\\server\share`},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := Default()
			cfg.OneBot.AccessToken = "emoji-library-roots-test-token"
			cfg.Plugins.EmojiLibraryRoots = table
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate() accepted an invalid programmatic table")
			}
		})
	}
}

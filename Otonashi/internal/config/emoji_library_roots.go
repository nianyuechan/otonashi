package config

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// MaxEmojiLibraryAccounts bounds the optional per-account library table. Every
// mapping entry counts, including an explicit empty value that disables the
// account, because the limit exists to keep startup work bounded.
const MaxEmojiLibraryAccounts = 16

// EmojiLibraryAccountRoots maps one bot account (SelfID) to one absolute local
// library root. A zero-value (nil) map means the legacy single-root behaviour:
// every account uses plugins.emoji_library_root.
type EmojiLibraryAccountRoots map[int64]string

// UnmarshalYAML decodes the table strictly instead of relying on yaml's
// int64 key coercion, which would accept forms the operator contract rejects.
// Only canonical positive decimal account ids are accepted, in either the
// plain-scalar or quoted-string YAML form; values must be YAML strings.
func (r *EmojiLibraryAccountRoots) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("plugins.emoji_library_roots must be a mapping of account ids to absolute local directories")
	}
	entries := len(node.Content) / 2
	if entries > MaxEmojiLibraryAccounts {
		return fmt.Errorf("plugins.emoji_library_roots has %d entries, limit %d", entries, MaxEmojiLibraryAccounts)
	}
	decoded := make(EmojiLibraryAccountRoots, entries)
	seen := make(map[int64]bool, entries)
	for index := 0; index+1 < len(node.Content); index += 2 {
		account, err := decodeEmojiLibraryAccountKey(node.Content[index])
		if err != nil {
			return err
		}
		if seen[account] {
			return fmt.Errorf("plugins.emoji_library_roots repeats account id %d", account)
		}
		seen[account] = true
		root, err := decodeEmojiLibraryAccountRoot(account, node.Content[index+1])
		if err != nil {
			return err
		}
		decoded[account] = root
	}
	*r = decoded
	return nil
}

func decodeEmojiLibraryAccountKey(node *yaml.Node) (int64, error) {
	if node.Kind != yaml.ScalarNode {
		return 0, fmt.Errorf("plugins.emoji_library_roots keys must be decimal account ids")
	}
	switch node.Tag {
	case "!!int", "!!str":
	default:
		return 0, fmt.Errorf("plugins.emoji_library_roots key %q is not a canonical positive decimal account id", node.Value)
	}
	// Reject every non-canonical spelling before parsing: a leading zero, a
	// sign, whitespace, a float or an exponent must never be interpreted. The
	// digit check also covers hex/octal/binary forms that yaml tags as !!int.
	if node.Value == "" || node.Value[0] < '1' || node.Value[0] > '9' {
		return 0, fmt.Errorf("plugins.emoji_library_roots key %q is not a canonical positive decimal account id", node.Value)
	}
	for _, char := range node.Value {
		if char < '0' || char > '9' {
			return 0, fmt.Errorf("plugins.emoji_library_roots key %q is not a canonical positive decimal account id", node.Value)
		}
	}
	account, err := strconv.ParseInt(node.Value, 10, 64)
	if err != nil || account <= 0 {
		return 0, fmt.Errorf("plugins.emoji_library_roots key %q is outside the int64 account range", node.Value)
	}
	return account, nil
}

func decodeEmojiLibraryAccountRoot(account int64, node *yaml.Node) (string, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", fmt.Errorf("plugins.emoji_library_roots[%d] must be a YAML string path or an empty string", account)
	}
	if node.Value == "" {
		// The only spelling that disables material for this account.
		return "", nil
	}
	if err := validateEmojiLibraryRootValue(node.Value); err != nil {
		return "", fmt.Errorf("plugins.emoji_library_roots[%d] %w", account, err)
	}
	return node.Value, nil
}

// Validate re-checks a programmatic table, which did not pass the YAML decoder.
// Account ids are visited in ascending order so the first error is deterministic.
func (r EmojiLibraryAccountRoots) Validate() error {
	if len(r) > MaxEmojiLibraryAccounts {
		return fmt.Errorf("has %d entries, limit %d", len(r), MaxEmojiLibraryAccounts)
	}
	accounts := make([]int64, 0, len(r))
	for account := range r {
		accounts = append(accounts, account)
	}
	sort.Slice(accounts, func(left, right int) bool { return accounts[left] < accounts[right] })
	for _, account := range accounts {
		if account <= 0 {
			return fmt.Errorf("[%d] account ids must be positive", account)
		}
		root := r[account]
		if root == "" {
			continue
		}
		if err := validateEmojiLibraryRootValue(root); err != nil {
			return fmt.Errorf("[%d] %w", account, err)
		}
	}
	return nil
}

// validateEmojiLibraryRootValue is the shared path contract of the default root
// and the per-account roots: empty means disabled; otherwise an absolute local
// directory without surrounding whitespace, never a network or device path.
func validateEmojiLibraryRootValue(root string) error {
	if strings.TrimSpace(root) != root {
		return fmt.Errorf("must not have surrounding whitespace")
	}
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(root) {
		return fmt.Errorf("must be an absolute local directory")
	}
	if strings.HasPrefix(root, `\\`) || strings.HasPrefix(root, `//`) {
		return fmt.Errorf("must be an absolute local directory, not a network or device path")
	}
	return nil
}

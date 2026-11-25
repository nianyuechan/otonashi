package app

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// emojiAccountTable is the startup-only, read-only account → emoji snapshot
// table. It is built once by NewWith and never consults the filesystem again:
// events only read immutable snapshots, so a later edit, rename or deletion of
// the source library cannot change what a handler sends.
type emojiAccountTable struct {
	// mapped records whether plugins.emoji_library_roots was configured at all.
	// When it is false the legacy single-root wiring stays in charge and the
	// poke placeholder remains reachable.
	mapped          bool
	defaultProvider logier.EmojiProvider
	byAccount       map[int64]logier.EmojiProvider
}

// loadEmojiAccountTable resolves the default root and every account override
// with the fixed selection rule. Errors name the configuration item and account
// so an operator can fix the exact entry; the path never reaches a user reply.
func loadEmojiAccountTable(plugins config.Plugins) (emojiAccountTable, error) {
	return loadEmojiAccountTableWithBudget(plugins, logier.EmojiLibraryBudgetBytes)
}

// loadEmojiAccountTableWithBudget is the testable core. Budget is the aggregate
// raw-image budget for all distinct snapshots; production always passes the
// hard cap, and only an internal test narrows it to exercise the arithmetic
// without building large libraries.
func loadEmojiAccountTableWithBudget(plugins config.Plugins, budget int64) (emojiAccountTable, error) {
	table := emojiAccountTable{
		mapped:    len(plugins.EmojiLibraryRoots) > 0,
		byAccount: make(map[int64]logier.EmojiProvider, len(plugins.EmojiLibraryRoots)),
	}
	if plugins.EmojiLibraryRoot == "" && !table.mapped {
		return table, nil
	}

	// One snapshot per normalized root: the default root and any account that
	// names the same directory share the same immutable snapshot and are billed
	// once. Physical aliases that filepath.Clean cannot recognise stay
	// conservatively separate, which can only over-count, never under-count.
	shared := make(map[string]*logier.EmojiLibrary)
	var loadedBytes int64
	loadRoot := func(label, root string) (*logier.EmojiLibrary, error) {
		key := filepath.Clean(root)
		if library, ok := shared[key]; ok {
			return library, nil
		}
		remaining := budget - loadedBytes
		if remaining <= 0 {
			return nil, fmt.Errorf("%s: the %d-byte aggregate emoji library budget is already used", label, budget)
		}
		library, err := logier.LoadEmojiLibrary(logier.EmojiLibraryOptions{
			Root: root,
			// The loader enforces this while it stats and reads, so the
			// aggregate limit fails before another snapshot is read into memory.
			MaxTotalBytes: remaining,
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		shared[key] = library
		loadedBytes += library.RawImageBytes()
		return library, nil
	}

	// Deterministic order: the default root first, then account ids ascending.
	// The order decides which entry reports an exhausted aggregate budget.
	if root := plugins.EmojiLibraryRoot; root != "" {
		library, err := loadRoot("plugins.emoji_library_root", root)
		if err != nil {
			return emojiAccountTable{}, err
		}
		table.defaultProvider = library
	}
	accounts := make([]int64, 0, len(plugins.EmojiLibraryRoots))
	for account := range plugins.EmojiLibraryRoots {
		accounts = append(accounts, account)
	}
	sort.Slice(accounts, func(left, right int) bool { return accounts[left] < accounts[right] })
	for _, account := range accounts {
		root := plugins.EmojiLibraryRoots[account]
		label := fmt.Sprintf("plugins.emoji_library_roots[%d]", account)
		if root == "" {
			// Explicit empty is an authoritative "this account has no material".
			// The nil interface value is deliberate: it must not become a typed
			// nil that a provider call would dereference.
			table.byAccount[account] = nil
			continue
		}
		library, err := loadRoot(label, root)
		if err != nil {
			return emojiAccountTable{}, err
		}
		table.byAccount[account] = library
	}
	return table, nil
}

// provider resolves one account for an event. A positive mapped account always
// wins (including an explicit empty answer); an unmapped account falls back to
// the legacy default root; an invalid or non-positive account has no material
// and never borrows the default root.
func (t emojiAccountTable) provider(accountID int64) logier.EmojiProvider {
	if accountID <= 0 {
		return nil
	}
	if provider, ok := t.byAccount[accountID]; ok {
		return provider
	}
	return t.defaultProvider
}

// hasMaterial reports whether the account owns any snapshot. It is the narrow
// answer the help menu consumes; it exposes no path or identity.
func (t emojiAccountTable) hasMaterial(accountID int64) bool {
	return t.provider(accountID) != nil
}

package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

var errUnknownCharacter = errors.New("unknown character")

type characterMatch struct {
	ID   string
	Name string
	Game string
}

type characterCatalog struct {
	records map[string]characterMatch
	names   map[string]string
	abbrs   map[string]string
	aliases map[string]string
}

type characterCatalogLoad struct {
	once    sync.Once
	catalog *characterCatalog
	err     error
}

type characterResolver struct {
	resourceRoot string
	mu           sync.Mutex
	loads        map[string]*characterCatalogLoad
}

func newCharacterResolver(resourceRoot string) *characterResolver {
	return &characterResolver{resourceRoot: resourceRoot, loads: make(map[string]*characterCatalogLoad)}
}

func normalizeCharacterKey(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func (r *characterResolver) load(game string) (*characterCatalog, error) {
	r.mu.Lock()
	entry := r.loads[game]
	if entry == nil {
		entry = &characterCatalogLoad{}
		r.loads[game] = entry
	}
	r.mu.Unlock()
	entry.once.Do(func() {
		entry.catalog, entry.err = readCharacterCatalog(r.resourceRoot, game)
	})
	return entry.catalog, entry.err
}

// Resolve mirrors Meta.matchGame: an explicit game is only the first search
// location, not a restriction; without one Genshin precedes Star Rail.
func (r *characterResolver) Resolve(input, preferredGame string) (characterMatch, error) {
	key := normalizeCharacterKey(input)
	if key == "" {
		return characterMatch{}, fmt.Errorf("%w %q", errUnknownCharacter, input)
	}
	games := []string{"gs", "sr"}
	if strings.EqualFold(strings.TrimSpace(preferredGame), "sr") {
		games[0], games[1] = games[1], games[0]
	}
	for _, game := range games {
		catalog, err := r.load(game)
		if err != nil {
			return characterMatch{}, err
		}
		if match, ok := catalog.records[key]; ok {
			return match, nil
		}
		for _, index := range []map[string]string{catalog.names, catalog.abbrs, catalog.aliases} {
			if id, ok := index[key]; ok {
				return catalog.records[id], nil
			}
		}
	}
	return characterMatch{}, fmt.Errorf("%w %q", errUnknownCharacter, strings.TrimSpace(input))
}

func readCharacterCatalog(resourceRoot, game string) (*characterCatalog, error) {
	root := filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources", "meta-"+game, "character")
	raw, err := os.ReadFile(filepath.Join(root, "data.json"))
	if err != nil {
		return nil, fmt.Errorf("read character catalog: %w", err)
	}
	var entries map[string]struct {
		ID   json.RawMessage `json:"id"`
		Name string          `json:"name"`
		Abbr string          `json:"abbr"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("decode character catalog: %w", err)
	}
	catalog := &characterCatalog{
		records: make(map[string]characterMatch, len(entries)),
		names:   make(map[string]string, len(entries)),
		abbrs:   make(map[string]string, len(entries)),
		aliases: make(map[string]string),
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		entry := entries[key]
		id := characterCatalogID(entry.ID, key)
		name := strings.TrimSpace(entry.Name)
		if id == "" || name == "" {
			continue
		}
		recordKey := normalizeCharacterKey(id)
		catalog.records[recordKey] = characterMatch{ID: id, Name: name, Game: game}
		catalog.names[normalizeCharacterKey(name)] = recordKey
		if abbr := normalizeCharacterKey(entry.Abbr); abbr != "" {
			catalog.abbrs[abbr] = recordKey
		}
	}

	aliasPath := filepath.Join(root, "alias.js")
	aliasRaw, err := os.ReadFile(aliasPath)
	if errors.Is(err, os.ErrNotExist) {
		return catalog, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read character aliases: %w", err)
	}
	module, err := jsmini.RunModule(string(aliasRaw), nil)
	if err != nil {
		return nil, fmt.Errorf("decode character aliases: %w", err)
	}
	if exported, ok := module.Exports["abbr"].(*jsmini.Object); ok {
		for _, key := range exported.Keys() {
			id := catalog.characterID(key)
			value, _ := exported.Get(key)
			text, _ := value.(string)
			if id != "" && normalizeCharacterKey(text) != "" {
				catalog.abbrs[normalizeCharacterKey(text)] = id
			}
		}
	}
	if exported, ok := module.Exports["alias"].(*jsmini.Object); ok {
		for _, key := range exported.Keys() {
			id := catalog.characterID(key)
			value, _ := exported.Get(key)
			text, _ := value.(string)
			if id == "" {
				continue
			}
			for _, alias := range strings.Split(text, ",") {
				if normalized := normalizeCharacterKey(alias); normalized != "" {
					catalog.aliases[normalized] = id
				}
			}
		}
	}
	return catalog, nil
}

func characterCatalogID(raw json.RawMessage, fallback string) string {
	if len(raw) == 0 {
		return strings.TrimSpace(fallback)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		return number.String()
	}
	return strings.TrimSpace(fallback)
}

func (c *characterCatalog) characterID(key string) string {
	normalized := normalizeCharacterKey(key)
	if _, ok := c.records[normalized]; ok {
		return normalized
	}
	if id, ok := c.names[normalized]; ok {
		return id
	}
	return ""
}

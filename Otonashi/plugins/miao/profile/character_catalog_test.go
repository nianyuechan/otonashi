package profile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func writeCharacterAlias(t *testing.T, root, game, source string) {
	t.Helper()
	path := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-"+game, "character", "alias.js")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCharacterResolverResolvesIDAbbrAndAliasJS(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"id":10000052,"name":"雷电将军","abbr":"雷神"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"1407":{"id":1407,"name":"遐蝶"}}`)
	writeCharacterAlias(t, root, "gs", `export const alias = { 雷电将军: 'Raiden,将军' }`)
	writeCharacterAlias(t, root, "sr", `export const alias = { 遐蝶: '瑕蝶,蝶' }; export const abbr = { 遐蝶: '蝶宝' }`)
	resolver := newCharacterResolver(root)
	for _, test := range []struct {
		input, preferred, id, name, game string
	}{
		{input: "10000052", id: "10000052", name: "雷电将军", game: "gs"},
		{input: " 雷神 ", id: "10000052", name: "雷电将军", game: "gs"},
		{input: "RAIDEN", id: "10000052", name: "雷电将军", game: "gs"},
		{input: " 瑕蝶 ", preferred: "sr", id: "1407", name: "遐蝶", game: "sr"},
		{input: "蝶宝", preferred: "sr", id: "1407", name: "遐蝶", game: "sr"},
	} {
		match, err := resolver.Resolve(test.input, test.preferred)
		if err != nil {
			t.Fatalf("Resolve(%q, %q): %v", test.input, test.preferred, err)
		}
		if match.ID != test.id || match.Name != test.name || match.Game != test.game {
			t.Errorf("Resolve(%q, %q) = %+v, want id=%q name=%q game=%q", test.input, test.preferred, match, test.id, test.name, test.game)
		}
	}
	if _, err := resolver.Resolve("普通闲聊", ""); !errors.Is(err, errUnknownCharacter) {
		t.Fatalf("unknown character error = %v", err)
	}
}

func TestCharacterResolverUsesPreferredGameThenFallback(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"1":{"id":1,"name":"共同"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{"2":{"id":2,"name":"星星"}}`)
	writeCharacterAlias(t, root, "gs", `export const alias = { 共同: '同名' }`)
	writeCharacterAlias(t, root, "sr", `export const alias = { 星星: '同名' }`)
	resolver := newCharacterResolver(root)
	for _, test := range []struct {
		preferred, name, game string
	}{{"", "共同", "gs"}, {"sr", "星星", "sr"}, {"gs", "共同", "gs"}} {
		match, err := resolver.Resolve("同名", test.preferred)
		if err != nil || match.Name != test.name || match.Game != test.game {
			t.Fatalf("Resolve(同名, %q) = %+v, %v; want %s/%s", test.preferred, match, err, test.game, test.name)
		}
	}
	match, err := resolver.Resolve("遐蝶", "sr")
	if err == nil || match.Game != "" {
		t.Fatalf("unknown preferred-game fallback = %+v, %v", match, err)
	}
}

func TestCharacterResolverStandardNameWinsOverAlias(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"1":{"id":1,"name":"雷神"},"10000052":{"id":10000052,"name":"雷电将军"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{}`)
	writeCharacterAlias(t, root, "gs", `export const alias = { 雷电将军: '雷神' }`)
	match, err := newCharacterResolver(root).Resolve("雷神", "")
	if err != nil || match.Name != "雷神" || match.ID != "1" {
		t.Fatalf("standard-name resolution = %+v, %v; want canonical 雷神", match, err)
	}
}

func TestCharacterResolverWithoutAliasFileAndConcurrentLazyLoad(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{"10000052":{"id":10000052,"name":"雷电将军","abbr":"雷神"}}`)
	writePublicCharacterCatalog(t, root, "sr", `{}`)
	resolver := newCharacterResolver(root)
	var wait sync.WaitGroup
	errorsCh := make(chan error, 16)
	for index := 0; index < 16; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			match, err := resolver.Resolve("雷神", "")
			if err != nil {
				errorsCh <- err
				return
			}
			if match.Name != "雷电将军" || match.Game != "gs" {
				errorsCh <- fmt.Errorf("unexpected match: %+v", match)
			}
		}()
	}
	wait.Wait()
	close(errorsCh)
	for err := range errorsCh {
		t.Error(err)
	}
}

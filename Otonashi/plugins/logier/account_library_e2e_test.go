package logier_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/app"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
)

// writeAccountE2ELibrary builds one real on-disk library per account. Every
// category holds exactly one synthetic, fully decodable PNG so a test can
// compare the exact bytes of the send_msg, not just the selected pointer.
func writeAccountE2ELibrary(t *testing.T, prefix string, categories map[string][]byte) (string, map[string][]byte) {
	t.Helper()
	root := t.TempDir()
	manifest := make(map[string][]string, len(categories))
	index := 0
	for category, data := range categories {
		name := fmt.Sprintf("images/%s-%d.png", prefix, index)
		index++
		writeEmojiLibraryTestFile(t, root, name, data)
		manifest[category] = []string{name}
	}
	document, err := json.Marshal(map[string]any{"version": 1, "categories": manifest})
	if err != nil {
		t.Fatal(err)
	}
	writeEmojiLibraryTestFile(t, root, "manifest.json", document)
	held := make(map[string][]byte, len(categories))
	for category, data := range categories {
		held[category] = data
	}
	return root, held
}

// accountE2EFixtures is the three-library set used by the ordinary assembly
// tests. D is the legacy default root, A and B are account overrides. They
// deliberately share the same category names with different bytes, so any
// cross-account leak is visible.
type accountE2EFixtures struct {
	rootD string
	rootA string
	rootB string
	d     map[string][]byte
	a     map[string][]byte
	b     map[string][]byte
}

func newAccountE2EFixtures(t *testing.T) accountE2EFixtures {
	t.Helper()
	fixtures := accountE2EFixtures{}
	fixtures.rootD, fixtures.d = writeAccountE2ELibrary(t, "d", map[string][]byte{
		"default": emojiLibraryE2EPNG(t, 30, 30, 30),
		"猫图":      emojiLibraryE2EPNG(t, 200, 30, 30),
		"阿夸":      emojiLibraryE2EPNG(t, 30, 200, 30),
		"独有":      emojiLibraryE2EPNG(t, 30, 30, 200),
	})
	fixtures.rootA, fixtures.a = writeAccountE2ELibrary(t, "a", map[string][]byte{
		"default": emojiLibraryE2EPNG(t, 36, 36, 36),
		"猫图":      emojiLibraryE2EPNG(t, 230, 40, 40),
		"阿夸":      emojiLibraryE2EPNG(t, 40, 230, 40),
		"独有":      emojiLibraryE2EPNG(t, 40, 40, 230),
	})
	fixtures.rootB, fixtures.b = writeAccountE2ELibrary(t, "b", map[string][]byte{
		"default": emojiLibraryE2EPNG(t, 42, 42, 42),
		"猫图":      emojiLibraryE2EPNG(t, 240, 50, 50),
		"阿夸":      emojiLibraryE2EPNG(t, 50, 240, 50),
	})
	return fixtures
}

func (f accountE2EFixtures) configDocument(harness *fakeOneBotHarness, storagePath, rootsBlock, settingsBlock string) string {
	return fmt.Sprintf(`onebot:
  url: %q
  access_token: "account-library-e2e"
storage:
  path: %q
render:
  url: %q
  timeout: 2s
  max_retries: 0
plugins:
%s
%s
`, harness.url(), storagePath, harness.renderURL(), rootsBlock, settingsBlock)
}

func newAccountE2EApplication(t *testing.T, document string) *app.App {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "account-library.yaml")
	if err := os.WriteFile(configPath, []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	withOfflineMemes(t, &cfg)
	application, err := app.New(cfg)
	if err != nil {
		t.Fatalf("app.New() error = %v", err)
	}
	return application
}

func expectAccountImage(t *testing.T, harness *fakeOneBotHarness, selfID, groupID, userID int64, text string, want []byte) {
	t.Helper()
	harness.sendText(t, selfID, groupID, userID, text)
	reply := harness.expectSend(t, 15*time.Second)
	if groupID > 0 {
		if reply.Params.MessageType != "group" || reply.Params.GroupID != groupID {
			t.Fatalf("reply to %q target = %+v", text, reply.Params)
		}
	} else if reply.Params.MessageType != "private" || reply.Params.UserID != userID {
		t.Fatalf("private reply to %q target = %+v", text, reply.Params)
	}
	if got := harness.imageBytes(t, reply); !bytes.Equal(got, want) {
		t.Fatalf("%q for account %d sent %d bytes from another library", text, selfID, len(got))
	}
}

func expectAccountText(t *testing.T, harness *fakeOneBotHarness, selfID, groupID, userID int64, text, want string) {
	t.Helper()
	harness.sendText(t, selfID, groupID, userID, text)
	reply := harness.expectSend(t, 15*time.Second)
	if groupID > 0 {
		if reply.Params.MessageType != "group" || reply.Params.GroupID != groupID {
			t.Fatalf("reply to %q target = %+v", text, reply.Params)
		}
	} else if reply.Params.MessageType != "private" || reply.Params.UserID != userID {
		t.Fatalf("private reply to %q target = %+v", text, reply.Params)
	}
	assertTextReply(t, reply, want)
}

// expectAccountPokeText checks a no-material poke through the real send_msg:
// the reply must go to the asking group and carry exactly one text segment, so
// no placeholder image can hide behind a callback return value.
func expectAccountPokeText(t *testing.T, harness *fakeOneBotHarness, selfID, groupID, userID int64, want string) {
	t.Helper()
	harness.sendPoke(t, selfID, groupID, userID, selfID)
	reply := harness.expectSend(t, 15*time.Second)
	if reply.Params.MessageType != "group" || reply.Params.GroupID != groupID {
		t.Fatalf("poke reply target = %+v, want group %d", reply.Params, groupID)
	}
	assertTextReply(t, reply, want)
}

// assertHelpPagesCarry checks every rendered page of one help card against the
// notice of its account state. A single correct page must not mask a stale
// footer on another page.
func assertHelpPagesCarry(t *testing.T, pages []string, wantNotice string, forbidden ...string) {
	t.Helper()
	if len(pages) == 0 {
		t.Fatal("help card produced no page")
	}
	for index, page := range pages {
		if !strings.Contains(page, wantNotice) {
			t.Fatalf("help page %d does not carry the expected notice", index+1)
		}
		for _, stale := range forbidden {
			if strings.Contains(page, stale) {
				t.Fatalf("help page %d kept stale copy %q", index+1, stale)
			}
		}
	}
}

// assertHelpFallbackText checks the rendered-failure fallback shape: one group
// At+text reply, no image segment and no embedded image data.
func assertHelpFallbackText(t *testing.T, action actionEnvelope, groupID int64) string {
	t.Helper()
	if action.Params.MessageType != "group" || action.Params.GroupID != groupID {
		t.Fatalf("help fallback target = %+v, want group %d", action.Params, groupID)
	}
	if len(action.Params.Message) != 2 ||
		action.Params.Message[0].Type != "at" || action.Params.Message[1].Type != "text" {
		t.Fatalf("help fallback segments = %+v, want one at and one text", action.Params.Message)
	}
	text, _ := action.Params.Message[1].Data["text"].(string)
	if strings.Contains(text, "base64://") {
		t.Fatalf("help fallback carries image data: %q", text)
	}
	return text
}

// TestAccountLibrariesThroughOrdinaryConfigAndFakeOneBot is the ordinary
// assembly proof: real YAML through config.Load, app.New with the default Go
// plugin set, and a fake OneBot connection. Default root D serves unmapped
// account 13, accounts 10/11 select A/B, account 12 is explicitly empty.
func TestAccountLibrariesThroughOrdinaryConfigAndFakeOneBot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	fixtures := newAccountE2EFixtures(t)
	harness := newFakeOneBotHarness(t, ctx)

	roots := fmt.Sprintf(`  emoji_library_root: %q
  emoji_library_roots:
    "10": %q
    "11": %q
    "12": ""`, filepath.ToSlash(fixtures.rootD), filepath.ToSlash(fixtures.rootA), filepath.ToSlash(fixtures.rootB))
	settings := `  settings:
    logier.emojihub:
      defaults:
        blacklist:
          - group: '500'
            categories: ['阿夸']
    logier.customapi:
      defaults:
        enabled: true
        commands:
          - command: '#猫图'
            category: '猫图'
          - command: '#阿夸图'
            category: '阿夸'
          - command: '#独有图'
            category: '独有'
          # Owned by the built-in greeting: the reservation check must keep the
          # custom slice silent, so exactly one greeting is sent.
          - command: '早上好'
            category: '猫图'`
	application := newAccountE2EApplication(t, fixtures.configDocument(
		harness, filepath.ToSlash(filepath.Join(tempStoreDir(t), "account-library.sqlite")), roots, settings))
	defer application.Close()
	harness.start(t, application)
	defer harness.stop(t, cancel)

	// 1. Same literal, same group, three accounts: each account's own library.
	expectAccountImage(t, harness, 10, 600, 20, "#猫图", fixtures.a["猫图"])
	expectAccountImage(t, harness, 11, 600, 21, "#猫图", fixtures.b["猫图"])
	expectAccountImage(t, harness, 13, 600, 22, "#猫图", fixtures.d["猫图"])

	// 2. Explicit empty: accurate account text, never another library.
	expectAccountText(t, harness, 12, 600, 23, "#猫图", "当前账号没有可用的图片指令素材。")

	// 3. Private chat uses the same per-account snapshot.
	expectAccountImage(t, harness, 10, 0, 24, "#猫图", fixtures.a["猫图"])

	// 4. Poke: the image branch is deterministic (rate 0.7 with no text provider
	// always picks emoji), and the target is the bot itself.
	harness.sendPoke(t, 10, 600, 25, 10)
	pokeA := harness.expectSend(t, 15*time.Second)
	if got := harness.imageBytes(t, pokeA); !bytes.Equal(got, fixtures.a["default"]) {
		t.Fatalf("account 10 poke used %d bytes, want library A default", len(got))
	}
	harness.sendPoke(t, 11, 600, 26, 11)
	pokeB := harness.expectSend(t, 15*time.Second)
	if got := harness.imageBytes(t, pokeB); !bytes.Equal(got, fixtures.b["default"]) {
		t.Fatalf("account 11 poke used %d bytes, want library B default", len(got))
	}
	expectAccountPokeText(t, harness, 12, 600, 27, "[logier] 当前账号没有可用的表情素材")

	// 5. Emojihub: the sparse list and the image come from one account snapshot.
	expectAccountImage(t, harness, 10, 600, 28, "#阿夸", fixtures.a["阿夸"])
	expectAccountImage(t, harness, 11, 600, 29, "#阿夸", fixtures.b["阿夸"])
	expectAccountImage(t, harness, 13, 600, 30, "#阿夸", fixtures.d["阿夸"])
	expectAccountText(t, harness, 12, 600, 31, "#阿夸", "当前账号没有可用的表情素材。")

	// Repository pool: A advertises only 阿夸 among the built-in categories, so
	// the chosen image must be A's 阿夸 and never B's.
	expectAccountImage(t, harness, 10, 600, 32, "#表情包", fixtures.a["阿夸"])
	expectAccountImage(t, harness, 11, 600, 33, "#表情包", fixtures.b["阿夸"])

	// 6. The group blacklist still wins over material.
	expectAccountText(t, harness, 10, 500, 34, "#阿夸", "该表情分类已被禁用。")

	// 7. Custom commands: an owned category works, a missing one is accurate.
	expectAccountImage(t, harness, 10, 600, 35, "#独有图", fixtures.a["独有"])
	expectAccountText(t, harness, 11, 600, 36, "#独有图", "该图片指令的素材分类暂无可用图片。")
	expectAccountImage(t, harness, 13, 600, 37, "#独有图", fixtures.d["独有"])

	// 8. The bounded directory follows the asking account, not the build.
	harness.sendText(t, 10, 600, 38, "#图片指令")
	directoryA, _ := expectDirectoryReply(t, harness)
	for _, command := range []string{"#猫图", "#阿夸图", "#独有图"} {
		if !strings.Contains(directoryA, "· "+command) {
			t.Fatalf("account 10 directory misses %q: %q", command, directoryA)
		}
	}
	if strings.Contains(directoryA, "早上好") || !strings.Contains(directoryA, "共 3 条") {
		t.Fatalf("account 10 directory = %q", directoryA)
	}
	harness.sendText(t, 11, 600, 39, "#图片指令")
	directoryB, _ := expectDirectoryReply(t, harness)
	if !strings.Contains(directoryB, "· #猫图") || strings.Contains(directoryB, "#独有图") || !strings.Contains(directoryB, "共 2 条") {
		t.Fatalf("account 11 directory = %q", directoryB)
	}
	harness.sendText(t, 12, 600, 40, "#图片指令")
	emptyDirectory, _ := expectDirectoryReply(t, harness)
	// Account 12 has no material, and one literal is also owned by the greeting:
	// the directory states both blocking reasons instead of advertising anything.
	if emptyDirectory != "已配置的图片指令暂不可用：部分与现有消息命令重名，部分素材分类没有可用图片。" {
		t.Fatalf("account 12 directory = %q", emptyDirectory)
	}

	// 9. Batch 11 regression: a configured literal owned by the greeting stays
	// silent in the custom slice, so the group gets one At+text greeting and no
	// image.
	harness.sendText(t, 10, 600, 41, "早上好")
	greeting := harness.expectSend(t, 15*time.Second)
	if len(greeting.Params.Message) != 2 ||
		greeting.Params.Message[0].Type != "at" || greeting.Params.Message[1].Type != "text" {
		t.Fatalf("greeting reply = %+v, want one at and one text segment", greeting.Params.Message)
	}
	harness.expectNoSend(t, 700*time.Millisecond)

	// 10. Help follows the account: library copy and custom entry for accounts
	// with material, the account-no-material copy without the entry for account 12.
	pagesA := expectHelpPages(t, harness, 10, 600, 42, "#鸢尾花帮助")
	assertHelpPagesCarry(t, pagesA, helpLibraryNotice, helpAccountNoMaterialNotice, helpDefaultNotice)
	helpA := strings.Join(pagesA, "\n")
	if !strings.Contains(helpA, "表情素材仅来自本地图库只读快照") || !strings.Contains(helpA, "随机发送本地图库分类") || !strings.Contains(helpA, "#图片指令") {
		t.Fatalf("account 10 help card does not describe library material")
	}

	pagesEmpty := expectHelpPages(t, harness, 12, 600, 43, "#鸢尾花帮助")
	assertHelpPagesCarry(t, pagesEmpty, helpAccountNoMaterialNotice,
		helpLibraryNotice, helpDefaultNotice, "默认构建无真实素材", "回复离线占位表情")
	helpEmpty := strings.Join(pagesEmpty, "\n")
	if !strings.Contains(helpEmpty, helpAccountNoMaterialDesc) || !strings.Contains(helpEmpty, helpAccountNoMaterialPokeDesc) {
		t.Fatalf("account 12 help card does not describe the account's missing material")
	}
	if strings.Contains(helpEmpty, "#图片指令") {
		t.Fatalf("account 12 help card advertises a command it cannot serve")
	}

	// Account 13 is unmapped and therefore gets the same library HTML as account
	// 10. The second request must be served from the bounded image cache without
	// another render; the HTML equality is what the cache key proves.
	expectCachedHelpPages(t, harness, 13, 600, 44, "#鸢尾花帮助", len(pagesA))
	pagesD := pagesA
	assertHelpPagesCarry(t, pagesD, helpLibraryNotice, helpAccountNoMaterialNotice, helpDefaultNotice)
	helpD := strings.Join(pagesD, "\n")
	if !strings.Contains(helpD, "表情素材仅来自本地图库只读快照") || !strings.Contains(helpD, "#图片指令") {
		t.Fatalf("unmapped account 13 help card does not describe the default library")
	}

	// 10b. Render service failure on a fresh process (empty image cache): account
	// 12 must degrade to one complete text menu with the account-scoped notice,
	// not a partial image or a stale whole-build claim. The request body still
	// carries the account copy.
	failureHarness := newFakeOneBotHarness(t, ctx)
	failureApplication := newAccountE2EApplication(t, fixtures.configDocument(
		failureHarness, filepath.ToSlash(filepath.Join(tempStoreDir(t), "account-library-failure.sqlite")), roots, settings))
	defer failureApplication.Close()
	failureHarness.start(t, failureApplication)
	defer failureHarness.stop(t, cancel)
	failureHarness.failRender()
	failureHarness.sendText(t, 12, 600, 46, "#鸢尾花帮助")
	request := failureHarness.expectRenderHTML(t, 15*time.Second)
	if !strings.Contains(request, helpAccountNoMaterialNotice) || !strings.Contains(request, helpAccountNoMaterialDesc) {
		t.Fatalf("failed render request does not carry the account-no-material copy")
	}
	if strings.Contains(request, "回复离线占位表情") || strings.Contains(request, helpDefaultNotice) {
		t.Fatalf("failed render request kept stale whole-build copy")
	}
	fallback := failureHarness.expectSend(t, 15*time.Second)
	failureText := assertHelpFallbackText(t, fallback, 600)
	for _, want := range []string{"【鸢尾花帮助】", "今日系列", "表情包", "返回 #音无帮助", helpAccountNoMaterialNotice, helpAccountNoMaterialDesc} {
		if !strings.Contains(failureText, want) {
			t.Fatalf("account 12 render-failure text misses %q\n%s", want, failureText)
		}
	}
	for _, stale := range []string{helpLibraryNotice, helpDefaultNotice, "默认构建无真实素材", "回复离线占位表情", "#图片指令"} {
		if strings.Contains(failureText, stale) {
			t.Fatalf("account 12 render-failure text kept %q\n%s", stale, failureText)
		}
	}
	failureHarness.expectNoSend(t, 700*time.Millisecond)
	select {
	case <-failureHarness.renderBodies:
		t.Fatal("account 12 render failure requested an extra help page")
	case <-time.After(200 * time.Millisecond):
	}

	// 11. The startup snapshot is independent of the source: replace A's files
	// after the application has started and the next event keeps the old bytes.
	if err := os.RemoveAll(fixtures.rootA); err != nil {
		t.Fatal(err)
	}
	expectAccountImage(t, harness, 10, 600, 45, "#猫图", fixtures.a["猫图"])
	harness.expectNoSend(t, 700*time.Millisecond)
}

func isImageReply(t *testing.T, action actionEnvelope) bool {
	t.Helper()
	if len(action.Params.Message) == 0 {
		return false
	}
	for _, segment := range action.Params.Message {
		if segment.Type == "image" {
			return true
		}
	}
	return false
}

// helpPageLabelPattern reads the "page/total" footer of a rendered help card so
// a test can drain every page before asserting, instead of mistaking the next
// page of one card for the first page of the next account's card.
var helpPageLabelPattern = regexp.MustCompile(`([0-9]+)/([0-9]+)</span>`)

// expectCachedHelpPages proves the bounded image cache serves a repeated menu:
// the same number of images arrives and the renderer sees no new request. A
// cache miss would block on expectRenderHTML and fail the test.
func expectCachedHelpPages(t *testing.T, harness *fakeOneBotHarness, selfID, groupID, userID int64, text string, pages int) {
	t.Helper()
	harness.sendText(t, selfID, groupID, userID, text)
	for page := 0; page < pages; page++ {
		if !isImageReply(t, harness.expectSend(t, 15*time.Second)) {
			t.Fatal("cached help did not send a rendered card image")
		}
	}
	select {
	case <-harness.renderBodies:
		t.Fatal("identical help menu unexpectedly reached the renderer")
	case <-time.After(300 * time.Millisecond):
	}
}

func expectHelpPages(t *testing.T, harness *fakeOneBotHarness, selfID, groupID, userID int64, text string) []string {
	t.Helper()
	harness.sendText(t, selfID, groupID, userID, text)
	var pages []string
	for {
		html := harness.expectRenderHTML(t, 15*time.Second)
		pages = append(pages, html)
		match := helpPageLabelPattern.FindStringSubmatch(html)
		// A single-page card prints only the version; multi-page cards append
		// "n/m". Treat the absent label as a complete one-page card.
		if match == nil {
			if !isImageReply(t, harness.expectSend(t, 15*time.Second)) {
				t.Fatal("help did not send a rendered card image")
			}
			return pages
		}
		page, errPage := strconv.Atoi(match[1])
		total, errTotal := strconv.Atoi(match[2])
		if errPage != nil || errTotal != nil || page != len(pages) || total < page {
			t.Fatalf("help page label = %q after %d pages", match[0], len(pages))
		}
		if !isImageReply(t, harness.expectSend(t, 15*time.Second)) {
			t.Fatal("help did not send a rendered card image")
		}
		if page == total {
			return pages
		}
	}
}

// TestAccountLibrariesWithoutDefaultNeverBorrow covers the other assembly: no
// legacy default root, accounts 10/11 mapped, 12 explicitly empty, 13 unmapped.
// The unmapped account must have no material at all and never borrow A or B.
func TestAccountLibrariesWithoutDefaultNeverBorrow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	fixtures := newAccountE2EFixtures(t)
	harness := newFakeOneBotHarness(t, ctx)

	roots := fmt.Sprintf(`  emoji_library_roots:
    "10": %q
    "11": %q
    "12": ""`, filepath.ToSlash(fixtures.rootA), filepath.ToSlash(fixtures.rootB))
	settings := `  settings:
    logier.customapi:
      defaults:
        enabled: true
        commands:
          - command: '#猫图'
            category: '猫图'`
	application := newAccountE2EApplication(t, fixtures.configDocument(
		harness, filepath.ToSlash(filepath.Join(tempStoreDir(t), "account-no-default.sqlite")), roots, settings))
	defer application.Close()
	harness.start(t, application)
	defer harness.stop(t, cancel)

	// Mapped accounts still work.
	expectAccountImage(t, harness, 10, 601, 20, "#猫图", fixtures.a["猫图"])
	expectAccountImage(t, harness, 11, 601, 21, "#猫图", fixtures.b["猫图"])
	harness.sendPoke(t, 10, 601, 22, 10)
	if got := harness.imageBytes(t, harness.expectSend(t, 15*time.Second)); !bytes.Equal(got, fixtures.a["default"]) {
		t.Fatal("account 10 poke lost its library")
	}
	expectAccountImage(t, harness, 10, 601, 23, "#阿夸", fixtures.a["阿夸"])

	// Unmapped account 13: every surface answers the accurate no-material state.
	expectAccountPokeText(t, harness, 13, 601, 24, "[logier] 当前账号没有可用的表情素材")
	expectAccountText(t, harness, 13, 601, 25, "#阿夸", "当前账号没有可用的表情素材。")
	expectAccountText(t, harness, 13, 601, 26, "#猫图", "当前账号没有可用的图片指令素材。")
	harness.sendText(t, 13, 601, 27, "#图片指令")
	directory, _ := expectDirectoryReply(t, harness)
	if directory != "已配置的图片指令暂无可发送素材。" {
		t.Fatalf("unmapped account directory = %q", directory)
	}

	pages := expectHelpPages(t, harness, 13, 601, 28, "#鸢尾花帮助")
	assertHelpPagesCarry(t, pages, helpAccountNoMaterialNotice,
		helpLibraryNotice, helpDefaultNotice, "默认构建无真实素材", "回复离线占位表情")
	help := strings.Join(pages, "\n")
	if strings.Contains(help, "表情素材仅来自本地图库只读快照") || strings.Contains(help, "#图片指令") {
		t.Fatalf("unmapped account help borrowed another account's material")
	}
	if !strings.Contains(help, helpAccountNoMaterialNotice) || !strings.Contains(help, helpAccountNoMaterialDesc) {
		t.Fatalf("unmapped account help does not describe the account's missing material")
	}
	harness.expectNoSend(t, 700*time.Millisecond)
}

// TestLegacySingleRootAndZeroConfigHelpStayUnchanged pins the two ordinary
// assemblies that predate the account table: one process-wide root keeps the
// library copy for every account, and a build with no library keeps the
// zero-config copy, including the placeholder sentence that is still true there.
func TestLegacySingleRootAndZeroConfigHelpStayUnchanged(t *testing.T) {
	fixtures := newAccountE2EFixtures(t)

	t.Run("single-root", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		harness := newFakeOneBotHarness(t, ctx)
		roots := fmt.Sprintf("  emoji_library_root: %q", filepath.ToSlash(fixtures.rootD))
		application := newAccountE2EApplication(t, fixtures.configDocument(
			harness, filepath.ToSlash(filepath.Join(tempStoreDir(t), "legacy-single-root.sqlite")), roots, ""))
		defer application.Close()
		harness.start(t, application)
		defer harness.stop(t, cancel)

		pages := expectHelpPages(t, harness, 10, 602, 30, "#鸢尾花帮助")
		assertHelpPagesCarry(t, pages, helpLibraryNotice, helpAccountNoMaterialNotice, helpDefaultNotice)
		help := strings.Join(pages, "\n")
		if !strings.Contains(help, helpLibraryDesc) {
			t.Fatalf("legacy single-root help lost the library copy")
		}
		if strings.Contains(help, "#图片指令") {
			t.Fatalf("legacy single-root help advertised an unconfigured custom command")
		}
		harness.expectNoSend(t, 400*time.Millisecond)
	})

	t.Run("zero-config", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		harness := newFakeOneBotHarness(t, ctx)
		roots := `  emoji_library_root: ""`
		application := newAccountE2EApplication(t, fixtures.configDocument(
			harness, filepath.ToSlash(filepath.Join(tempStoreDir(t), "legacy-zero-config.sqlite")), roots, ""))
		defer application.Close()
		harness.start(t, application)
		defer harness.stop(t, cancel)

		pages := expectHelpPages(t, harness, 10, 603, 31, "#鸢尾花帮助")
		assertHelpPagesCarry(t, pages, helpDefaultNotice, helpLibraryNotice, helpAccountNoMaterialNotice)
		help := strings.Join(pages, "\n")
		if !strings.Contains(help, helpDefaultDesc) || !strings.Contains(help, "回复离线占位表情") {
			t.Fatal("legacy zero-config help lost the offline placeholder copy")
		}
		harness.expectNoSend(t, 400*time.Millisecond)
	})
}

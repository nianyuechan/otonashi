package logier_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

const (
	helpLibraryNotice             = "表情素材仅来自本地图库只读快照"
	helpDefaultNotice             = "默认构建不含真实表情素材"
	helpAccountNoMaterialNotice   = "当前账号没有可用表情素材，相关表情命令只返回文字说明"
	helpLibraryDesc               = "随机发送本地图库分类"
	helpDefaultDesc               = "默认构建无真实素材，只返回说明"
	helpAccountNoMaterialDesc     = "当前账号没有可用素材；命令只返回文字说明"
	helpAccountNoMaterialPokeDesc = "当前账号没有可用素材；戳一戳只回复文字说明"
)

func newAccountHelpManager(t *testing.T, sender *captureSender, renderer sdk.Renderer, opts logier.HelpOptions, defaults map[string]any) *pluginmanager.Manager {
	t.Helper()
	registry, err := pluginconfig.New(map[string]pluginconfig.Layers{
		logier.HelpPluginID: {Defaults: defaults},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := pluginmanager.NewWithOptions(sender, slog.New(slog.NewTextHandler(io.Discard, nil)), pluginmanager.Options{
		Config: registry, Render: renderer,
	})
	if err := manager.Register(logier.NewHelp(opts)); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Stop(ctx); err != nil {
			t.Errorf("Stop() error = %v", err)
		}
	})
	return manager
}

// accountHelpRenderer records every rendered help request. The per-account tests
// need all requests, not only the latest one.
type accountHelpRenderer struct {
	mu       sync.Mutex
	requests []sdk.RenderRequest
	image    []byte
	err      error
}

func (r *accountHelpRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.record(request)
	if r.err != nil {
		return sdk.RenderImage{}, r.err
	}
	return sdk.RenderImage{Data: r.image, Width: 640, Height: 700}, nil
}

func (r *accountHelpRenderer) RenderWithFallback(_ context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.record(request)
	if r.err != nil {
		return sdk.RenderOutcome{Text: "渲染失败", Err: r.err}
	}
	image := sdk.RenderImage{Data: r.image, Width: 640, Height: 700}
	return sdk.RenderOutcome{Image: &image}
}

func (r *accountHelpRenderer) record(request sdk.RenderRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, request)
}

func (r *accountHelpRenderer) lastHTML() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return ""
	}
	return r.requests[len(r.requests)-1].HTML
}

func (r *accountHelpRenderer) htmls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.requests))
	for index, request := range r.requests {
		out[index] = request.HTML
	}
	return out
}

// helpAccountMaterial is the narrow per-account entry the app injects. It is a
// pure function, so a test can decide the answer without any library on disk.
func helpAccountMaterial(accounts ...int64) func(int64) bool {
	set := make(map[int64]bool, len(accounts))
	for _, account := range accounts {
		set[account] = true
	}
	return func(accountID int64) bool { return set[accountID] }
}

func TestHelpFollowsAccountMaterial(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:                  &helpActive{enabled: allHelpFeatures()},
		EmojiMaterialForAccount: helpAccountMaterial(10),
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.lastHTML()
	if !strings.Contains(html, helpLibraryNotice) || !strings.Contains(html, helpLibraryDesc) {
		t.Fatalf("account 10 help is not the library variant")
	}
	if strings.Contains(html, helpDefaultNotice) || strings.Contains(html, helpDefaultDesc) {
		t.Fatalf("account 10 help kept the no-material copy")
	}

	if err := manager.HandleEvent(context.Background(), accountTextEvent(11, 100, 21, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html = renderer.lastHTML()
	if !strings.Contains(html, helpAccountNoMaterialNotice) ||
		!strings.Contains(html, helpAccountNoMaterialDesc) ||
		!strings.Contains(html, helpAccountNoMaterialPokeDesc) {
		t.Fatalf("account 11 help is not the account-no-material variant")
	}
	for _, stale := range []string{
		helpLibraryNotice, helpLibraryDesc,
		helpDefaultNotice, helpDefaultDesc,
		"回复离线占位表情",
	} {
		if strings.Contains(html, stale) {
			t.Fatalf("account 11 help kept stale copy %q", stale)
		}
	}
}

// TestHelpAccountMaterialDoesNotCrossConcurrentRequests checks the aggregate
// result of interleaved requests: every rendered menu carries exactly the copy
// of its own account, so no shared catalog/notice was rewritten.
func TestHelpAccountMaterialDoesNotCrossConcurrentRequests(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:                  &helpActive{enabled: allHelpFeatures()},
		EmojiMaterialForAccount: helpAccountMaterial(10, 11),
	}, nil)

	const rounds = 4
	var wait sync.WaitGroup
	for _, account := range []int64{10, 11, 12} {
		wait.Add(1)
		go func(account int64) {
			defer wait.Done()
			for round := 0; round < rounds; round++ {
				if err := manager.HandleEvent(context.Background(), accountTextEvent(account, 100, 20+account, "#鸢尾花帮助")); err != nil {
					t.Error(err)
					return
				}
			}
		}(account)
	}
	wait.Wait()

	libraryCopies, accountCopies, legacyCopies := 0, 0, 0
	for _, html := range renderer.htmls() {
		switch {
		case strings.Contains(html, helpLibraryNotice):
			libraryCopies++
		case strings.Contains(html, helpAccountNoMaterialNotice):
			accountCopies++
		case strings.Contains(html, helpDefaultNotice):
			legacyCopies++
		default:
			t.Fatalf("a help card carried no recognized notice variant")
		}
	}
	// Identical HTML may be rendered more than once under concurrency, but only
	// the two account variants may ever appear: the image cache is keyed by the
	// finished HTML, so account 12 cannot reuse a library-notice image.
	if libraryCopies < 1 || accountCopies < 1 {
		t.Fatalf("library cards = %d, account cards = %d; both variants must be rendered", libraryCopies, accountCopies)
	}
	if libraryCopies+accountCopies != len(renderer.htmls()) {
		t.Fatalf("unclassified help cards: %d", len(renderer.htmls())-libraryCopies-accountCopies)
	}
	// A non-nil selector is authoritative: the zero-config whole-build claim
	// must never reappear for an account-mapped deployment.
	if legacyCopies != 0 {
		t.Fatalf("account-mapped help reused the legacy default copy %d times", legacyCopies)
	}
}

func TestHelpTextFallbackUsesAccountNotice(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{err: context.DeadlineExceeded}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:                  &helpActive{enabled: allHelpFeatures()},
		EmojiMaterialForAccount: helpAccountMaterial(10),
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	if got := latestReplyText(t, sender); !strings.Contains(got, helpLibraryNotice) || !strings.Contains(got, helpLibraryDesc) {
		t.Fatalf("account 10 text fallback = %q", got)
	}
	if err := manager.HandleEvent(context.Background(), accountTextEvent(11, 100, 21, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	if got := latestReplyText(t, sender); !strings.Contains(got, helpAccountNoMaterialNotice) ||
		!strings.Contains(got, helpAccountNoMaterialDesc) ||
		strings.Contains(got, helpDefaultNotice) ||
		strings.Contains(got, "回复离线占位表情") {
		t.Fatalf("account 11 text fallback = %q", got)
	}
}

func TestHelpCustomCatalogKeepsItsOwnDescriptions(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:                  &helpActive{enabled: allHelpFeatures()},
		EmojiMaterialForAccount: helpAccountMaterial(10),
		Catalog: []logier.HelpGroup{{
			Name: "测试组",
			Items: []logier.HelpItem{{
				Title: "测试条目", Desc: "测试描述", PluginID: logier.EmojiHubPluginID,
			}},
		}},
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.lastHTML()
	if !strings.Contains(html, "测试描述") || strings.Contains(html, helpLibraryDesc) {
		t.Fatalf("custom catalog descriptions were replaced")
	}
	// The notice still reflects the account, because it is not part of the
	// catalog contract.
	if !strings.Contains(html, helpLibraryNotice) {
		t.Fatalf("custom catalog lost the account notice")
	}

	if err := manager.HandleEvent(context.Background(), accountTextEvent(11, 100, 21, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html = renderer.lastHTML()
	if !strings.Contains(html, "测试描述") || strings.Contains(html, helpLibraryDesc) {
		t.Fatalf("custom catalog descriptions were replaced for a material-free account")
	}
	if !strings.Contains(html, helpAccountNoMaterialNotice) || strings.Contains(html, helpDefaultNotice) {
		t.Fatalf("custom catalog lost the account-no-material notice")
	}
}

func TestHelpLegacyEmojiLibraryFlagStaysProcessWide(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:       &helpActive{enabled: allHelpFeatures()},
		EmojiLibrary: true,
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	if html := renderer.lastHTML(); !strings.Contains(html, helpLibraryNotice) || !strings.Contains(html, helpLibraryDesc) {
		t.Fatal("legacy EmojiLibrary=true no longer selects the library copy")
	}
}

// TestHelpLegacyZeroConfigKeepsDefaultCopy pins the first state: a deployment
// that never configured an emoji library keeps the old whole-build copy byte
// for byte, including the placeholder-image sentence that is still true there.
func TestHelpLegacyZeroConfigKeepsDefaultCopy(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active: &helpActive{enabled: allHelpFeatures()},
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(10, 100, 20, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.lastHTML()
	if !strings.Contains(html, helpDefaultNotice) || !strings.Contains(html, helpDefaultDesc) ||
		!strings.Contains(html, "回复离线占位表情") {
		t.Fatal("legacy zero-config build no longer describes the offline placeholder")
	}
	for _, forbidden := range []string{helpLibraryNotice, helpLibraryDesc, helpAccountNoMaterialNotice, helpAccountNoMaterialDesc} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("legacy zero-config help borrowed %q", forbidden)
		}
	}
}

// TestHelpAccountSelectorOverridesLegacyLibraryFlag proves the authority order:
// when the app supplies a per-account selector, an account answer of false must
// win even if the old process-wide EmojiLibrary flag is still true. It must not
// quietly fall back to the library copy.
func TestHelpAccountSelectorOverridesLegacyLibraryFlag(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		Active:                  &helpActive{enabled: allHelpFeatures()},
		EmojiLibrary:            true,
		EmojiMaterialForAccount: helpAccountMaterial(10),
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(12, 100, 21, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.lastHTML()
	if !strings.Contains(html, helpAccountNoMaterialNotice) || !strings.Contains(html, helpAccountNoMaterialDesc) {
		t.Fatalf("selector=false did not select the account-no-material copy")
	}
	if strings.Contains(html, helpLibraryNotice) || strings.Contains(html, helpLibraryDesc) {
		t.Fatalf("selector=false silently fell back to the legacy library copy")
	}
}

// TestHelpEmptyMenuUsesAccountNoMaterialNotice checks the empty page: the
// per-page notice override must reach the empty state too, so a material-free
// account with nothing running does not show the library or zero-config notice.
func TestHelpEmptyMenuUsesAccountNoMaterialNotice(t *testing.T) {
	sender := &captureSender{}
	renderer := &accountHelpRenderer{image: emojiHubTestImage()}
	manager := newAccountHelpManager(t, sender, renderer, logier.HelpOptions{
		EmojiMaterialForAccount: helpAccountMaterial(10),
	}, nil)

	if err := manager.HandleEvent(context.Background(), accountTextEvent(11, 100, 21, "#鸢尾花帮助")); err != nil {
		t.Fatal(err)
	}
	html := renderer.lastHTML()
	if !strings.Contains(html, "当前没有已运行且启用的功能") {
		t.Fatal("empty help card lost its empty text")
	}
	if !strings.Contains(html, helpAccountNoMaterialNotice) {
		t.Fatal("empty help card did not use the account-no-material notice")
	}
	for _, forbidden := range []string{helpLibraryNotice, helpDefaultNotice, "回复离线占位表情"} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("empty account help kept %q", forbidden)
		}
	}
}

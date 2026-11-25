package logier_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	htmlpkg "html"
	"image"
	_ "image/jpeg"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

type artworkAvatarFunc func(context.Context, logier.AvatarRequest) (logier.Illustration, error)

func (f artworkAvatarFunc) Avatar(ctx context.Context, request logier.AvatarRequest) (logier.Illustration, error) {
	return f(ctx, request)
}

type artworkQuoteFunc func(context.Context) (string, error)

func (f artworkQuoteFunc) Quote(ctx context.Context) (string, error) { return f(ctx) }

type artworkInspectionRenderer struct {
	base    *fakePluginRenderer
	inspect func()
}

func (r artworkInspectionRenderer) Render(ctx context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.inspect()
	return r.base.Render(ctx, request)
}

func (r artworkInspectionRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	r.inspect()
	return r.base.RenderWithFallback(ctx, request)
}

func requireArtworkContextsCancelled(t *testing.T, contexts <-chan context.Context) {
	t.Helper()
	// Inspect before the manager's deferred cancellation can conceal retained
	// child contexts after otherwise completed asset work.
	for range 2 {
		select {
		case ctx := <-contexts:
			if ctx.Err() == nil {
				t.Error("completed asset work retained its child context at render entry")
			}
		default:
			t.Error("asset provider context was not captured")
		}
	}
}

func requireArtworkImageURI(t *testing.T, escapedURI, expectedURI, asset string) {
	t.Helper()
	actualURI := htmlpkg.UnescapeString(escapedURI)
	if actualURI != expectedURI {
		t.Fatalf("%s data URI differs from the expected asset", asset)
	}
	actualHeader, actualBase64, ok := strings.Cut(actualURI, ",")
	if !ok || !strings.HasPrefix(actualHeader, "data:image/") || !strings.HasSuffix(actualHeader, ";base64") {
		t.Fatalf("%s is not an inline image data URI", asset)
	}
	actual, err := base64.StdEncoding.DecodeString(actualBase64)
	if err != nil {
		t.Fatalf("decode %s: %v", asset, err)
	}
	expectedHeader, expectedBase64, ok := strings.Cut(expectedURI, ",")
	if !ok || actualHeader != expectedHeader {
		t.Fatalf("%s media type differs", asset)
	}
	expected, err := base64.StdEncoding.DecodeString(expectedBase64)
	if err != nil {
		t.Fatalf("decode expected %s: %v", asset, err)
	}
	if !bytes.Equal(actual, expected) {
		t.Fatalf("%s image bytes differ", asset)
	}
}

func requireArtworkJPEGURI(t *testing.T, escapedURI, asset string) {
	t.Helper()
	actualURI := htmlpkg.UnescapeString(escapedURI)
	header, payload, ok := strings.Cut(actualURI, ",")
	if !ok || header != "data:image/jpeg;base64" {
		t.Fatalf("%s is not a JPEG data URI", asset)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode %s: %v", asset, err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		t.Fatalf("%s JPEG cannot be decoded: %+v err=%v", asset, config, err)
	}
}

func requireArtworkInlineURI(t *testing.T, escapedURI, asset string) {
	t.Helper()
	actualURI := htmlpkg.UnescapeString(escapedURI)
	header, payload, ok := strings.Cut(actualURI, ",")
	if !ok || (header != "data:image/jpeg;base64" && header != "data:image/svg+xml;base64") {
		t.Fatalf("%s is not an approved inline image URI: %q", asset, header)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(raw) == 0 {
		t.Fatalf("decode %s: %v", asset, err)
	}
	if header == "data:image/jpeg;base64" {
		config, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || config.Width <= 0 || config.Height <= 0 {
			t.Fatalf("%s JPEG cannot be decoded: %+v err=%v", asset, config, err)
		}
	}
}

func awaitArtworkSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func awaitArtworkHandler(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("sign handler did not finish")
		return nil
	}
}

func artworkSignOptions(illustration logier.IllustrationProvider, avatar logier.AvatarProvider) logier.SignOptions {
	return logier.SignOptions{
		Now:      func() time.Time { return time.Date(2026, 11, 20, 10, 0, 0, 0, time.Local) },
		RandIntn: fixedGain(3), Quote: fixedQuote{text: "固定寄语"},
		Illustration: illustration, Avatar: avatar,
	}
}

func TestSignArtworkOverlapsIndependentProviders(t *testing.T) {
	illustration := logier.Illustration{Data: signStylePNG(t, 20, 10), MIME: "image/png", Width: 20, Height: 10}
	avatar := logier.Illustration{Data: signStylePNG(t, 8, 8), MIME: "image/png", Width: 8, Height: 8}
	illustrationEntered, avatarEntered, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseAll)
	gotIllustrationRequest := make(chan logier.IllustrationRequest, 1)
	gotAvatarRequest := make(chan logier.AvatarRequest, 1)
	providerContexts := make(chan context.Context, 2)
	renderer := &fakePluginRenderer{image: []byte{1}}
	sender := &captureSender{}
	manager, _ := newSignManager(t, sender, artworkSignOptions(
		artworkIllustrationFunc(func(ctx context.Context, request logier.IllustrationRequest) (logier.Illustration, error) {
			providerContexts <- ctx
			gotIllustrationRequest <- request
			close(illustrationEntered)
			select {
			case <-release:
				return illustration, nil
			case <-ctx.Done():
				return logier.Illustration{}, ctx.Err()
			}
		}),
		artworkAvatarFunc(func(ctx context.Context, request logier.AvatarRequest) (logier.Illustration, error) {
			providerContexts <- ctx
			gotAvatarRequest <- request
			close(avatarEntered)
			select {
			case <-release:
				return avatar, nil
			case <-ctx.Done():
				return logier.Illustration{}, ctx.Err()
			}
		}),
	), nil, artworkInspectionRenderer{base: renderer, inspect: func() { requireArtworkContextsCancelled(t, providerContexts) }}, true)
	done := make(chan error, 1)
	go func() { done <- manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")) }()
	// Both entries must occur while neither provider can return. This proves
	// overlap using a barrier, independently of machine performance.
	awaitArtworkSignal(t, illustrationEntered, "illustration provider entry")
	awaitArtworkSignal(t, avatarEntered, "avatar provider entry")
	if renderer.count() != 0 || len(sender.snapshot()) != 0 {
		t.Fatal("rendered before the asset barrier was released")
	}
	releaseAll()
	if err := awaitArtworkHandler(t, done); err != nil {
		t.Fatal(err)
	}
	if got := <-gotIllustrationRequest; got.Kind != "sign" || got.AccountID != 10 || got.GroupID != 100 {
		t.Fatalf("illustration request = %+v", got)
	}
	if got := <-gotAvatarRequest; got.AccountID != 10 || got.GroupID != 100 || got.UserID != 20 {
		t.Fatalf("avatar request = %+v", got)
	}
	if renderer.count() != 1 || len(sender.snapshot()) != 1 {
		t.Fatal("sign did not render and reply exactly once")
	}

	// A separate manager with synchronous fixed results gives the established
	// card expectation. Scheduling must not change any HTML or render option.
	expectedRenderer := &fakePluginRenderer{image: []byte{1}}
	expected, _ := newSignManager(t, &captureSender{}, artworkSignOptions(
		artworkIllustrationFunc(func(context.Context, logier.IllustrationRequest) (logier.Illustration, error) {
			return illustration, nil
		}),
		fixedAvatar{image: avatar},
	), nil, expectedRenderer, true)
	if err := expected.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	if got, want := renderer.last(), expectedRenderer.last(); got.HTML != want.HTML || got.Options != want.Options {
		t.Fatal("provider overlap changed the fixed-asset render request")
	}
}

func TestSignArtworkFailuresStayIndependent(t *testing.T) {
	illustration := logier.Illustration{Data: signStylePNG(t, 20, 10), MIME: "image/png", Width: 20, Height: 10}
	avatar := logier.Illustration{Data: signStylePNG(t, 8, 8), MIME: "image/png", Width: 8, Height: 8}
	for _, test := range []struct {
		name                           string
		illustrationFails, avatarFails bool
	}{
		{name: "illustration failure", illustrationFails: true},
		{name: "avatar failure", avatarFails: true},
		{name: "both fail", illustrationFails: true, avatarFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			illustrationEntered, avatarEntered := make(chan struct{}), make(chan struct{})
			providerContexts := make(chan context.Context, 2)
			renderer := &fakePluginRenderer{image: []byte{1}}
			sender := &captureSender{}
			manager, _ := newSignManager(t, sender, artworkSignOptions(
				artworkIllustrationFunc(func(ctx context.Context, _ logier.IllustrationRequest) (logier.Illustration, error) {
					providerContexts <- ctx
					close(illustrationEntered)
					select {
					case <-avatarEntered:
					case <-ctx.Done():
						return logier.Illustration{}, ctx.Err()
					}
					if test.illustrationFails {
						return logier.Illustration{}, errors.New("illustration unavailable")
					}
					if err := ctx.Err(); err != nil {
						return logier.Illustration{}, err
					}
					return illustration, nil
				}),
				artworkAvatarFunc(func(ctx context.Context, _ logier.AvatarRequest) (logier.Illustration, error) {
					providerContexts <- ctx
					close(avatarEntered)
					select {
					case <-illustrationEntered:
					case <-ctx.Done():
						return logier.Illustration{}, ctx.Err()
					}
					if test.avatarFails {
						return logier.Illustration{}, errors.New("avatar unavailable")
					}
					if err := ctx.Err(); err != nil {
						return logier.Illustration{}, err
					}
					return avatar, nil
				}),
			), nil, artworkInspectionRenderer{base: renderer, inspect: func() { requireArtworkContextsCancelled(t, providerContexts) }}, true)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			t.Cleanup(cancel)
			done := make(chan error, 1)
			go func() { done <- manager.HandleEvent(ctx, signGroupEvent(20, "#签到")) }()
			awaitArtworkSignal(t, illustrationEntered, "illustration provider entry")
			awaitArtworkSignal(t, avatarEntered, "avatar provider entry")
			if err := awaitArtworkHandler(t, done); err != nil {
				t.Fatal(err)
			}
			html := renderer.last().HTML
			illustrationMatches := regexp.MustCompile(`(?s)<div id="content">.*?<img src="([^"]+)"`).FindAllStringSubmatch(html, -1)
			if test.illustrationFails {
				if len(illustrationMatches) != 0 {
					t.Fatal("failed illustration retained an image element")
				}
			} else {
				if len(illustrationMatches) != 1 {
					t.Fatalf("illustration elements = %d, want 1", len(illustrationMatches))
				}
				requireArtworkInlineURI(t, illustrationMatches[0][1], "illustration")
			}
			avatarMatches := regexp.MustCompile(`<img class="avatar" src="([^"]+)"`).FindAllStringSubmatch(html, -1)
			if test.avatarFails {
				if len(avatarMatches) != 0 {
					t.Fatal("failed avatar retained an image element")
				}
			} else {
				if len(avatarMatches) != 1 {
					t.Fatalf("avatar elements = %d, want 1", len(avatarMatches))
				}
				requireArtworkImageURI(t, avatarMatches[0][1], avatar.DataURI(), "avatar")
			}
			if test.avatarFails && !strings.Contains(html, `<div class="avatar">签</div>`) {
				t.Fatal("avatar placeholder disappeared")
			}
			if renderer.count() != 1 || len(sender.snapshot()) != 1 {
				t.Fatal("asset fallback must render and reply once")
			}
		})
	}
}

func TestSignArtworkCancellationDrainsBothProviders(t *testing.T) {
	illustrationEntered, avatarEntered := make(chan struct{}), make(chan struct{})
	illustrationExited, avatarExited := make(chan struct{}), make(chan struct{})
	manager, _ := newSignManager(t, &captureSender{}, artworkSignOptions(
		artworkIllustrationFunc(func(ctx context.Context, _ logier.IllustrationRequest) (logier.Illustration, error) {
			close(illustrationEntered)
			defer close(illustrationExited)
			<-ctx.Done()
			return logier.Illustration{}, ctx.Err()
		}),
		artworkAvatarFunc(func(ctx context.Context, _ logier.AvatarRequest) (logier.Illustration, error) {
			close(avatarEntered)
			defer close(avatarExited)
			<-ctx.Done()
			return logier.Illustration{}, ctx.Err()
		}),
	), nil, &fakePluginRenderer{image: []byte{1}}, true)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- manager.HandleEvent(ctx, signGroupEvent(20, "#签到")) }()
	awaitArtworkSignal(t, illustrationEntered, "illustration provider entry")
	awaitArtworkSignal(t, avatarEntered, "avatar provider entry")
	cancel()
	awaitArtworkSignal(t, illustrationExited, "illustration cancellation drain")
	awaitArtworkSignal(t, avatarExited, "avatar cancellation drain")
	_ = awaitArtworkHandler(t, done)
}

func TestSignArtworkPanicCancelsAndJoinsSibling(t *testing.T) {
	for _, panicSide := range []string{"illustration", "avatar"} {
		t.Run(panicSide, func(t *testing.T) {
			illustrationEntered, avatarEntered := make(chan struct{}), make(chan struct{})
			siblingCancelled, releaseSibling, siblingExited := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseSibling) }) }
			t.Cleanup(release)
			const privatePayload = "private-provider-panic-payload"
			sibling := func(ctx context.Context) (logier.Illustration, error) {
				<-ctx.Done()
				close(siblingCancelled)
				<-releaseSibling
				close(siblingExited)
				return logier.Illustration{}, ctx.Err()
			}
			renderer, sender := &fakePluginRenderer{image: []byte{1}}, &captureSender{}
			manager, _ := newSignManager(t, sender, artworkSignOptions(
				artworkIllustrationFunc(func(ctx context.Context, _ logier.IllustrationRequest) (logier.Illustration, error) {
					close(illustrationEntered)
					if panicSide == "illustration" {
						<-avatarEntered
						panic(privatePayload)
					}
					return sibling(ctx)
				}),
				artworkAvatarFunc(func(ctx context.Context, _ logier.AvatarRequest) (logier.Illustration, error) {
					close(avatarEntered)
					if panicSide == "avatar" {
						<-illustrationEntered
						panic(privatePayload)
					}
					return sibling(ctx)
				}),
			), nil, renderer, true)
			done := make(chan error, 1)
			go func() { done <- manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")) }()
			awaitArtworkSignal(t, siblingCancelled, "sibling cancellation after provider panic")
			select {
			case err := <-done:
				t.Fatalf("handler returned before sibling drained: %v", err)
			default:
			}
			release()
			err := awaitArtworkHandler(t, done)
			awaitArtworkSignal(t, siblingExited, "panicking provider sibling exit")
			if err == nil || !strings.Contains(err.Error(), "plugin handler panicked") || strings.Contains(err.Error(), privatePayload) {
				t.Fatalf("panic isolation error = %v", err)
			}
			if renderer.count() != 0 || len(sender.snapshot()) != 0 {
				t.Fatal("panicking request must not render or send")
			}
		})
	}
}

func TestSignArtworkStartsAfterQuote(t *testing.T) {
	quoteEntered, releaseQuote := make(chan struct{}), make(chan struct{})
	assetEntered := make(chan struct{}, 2)
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseQuote) }) }
	t.Cleanup(release)
	opts := artworkSignOptions(
		artworkIllustrationFunc(func(context.Context, logier.IllustrationRequest) (logier.Illustration, error) {
			assetEntered <- struct{}{}
			return logier.Illustration{}, errors.New("no illustration")
		}),
		artworkAvatarFunc(func(context.Context, logier.AvatarRequest) (logier.Illustration, error) {
			assetEntered <- struct{}{}
			return logier.Illustration{}, errors.New("no avatar")
		}),
	)
	opts.Quote = artworkQuoteFunc(func(context.Context) (string, error) { close(quoteEntered); <-releaseQuote; return "固定寄语", nil })
	manager, _ := newSignManager(t, &captureSender{}, opts, nil, &fakePluginRenderer{image: []byte{1}}, true)
	done := make(chan error, 1)
	go func() { done <- manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")) }()
	awaitArtworkSignal(t, quoteEntered, "quote entry")
	select {
	case <-assetEntered:
		t.Fatal("asset retrieval moved ahead of quote")
	default:
	}
	release()
	if err := awaitArtworkHandler(t, done); err != nil {
		t.Fatal(err)
	}
	if len(assetEntered) != 2 {
		t.Fatalf("asset provider calls = %d, want 2", len(assetEntered))
	}
}

func TestSignArtworkWithoutAvatarKeepsSynchronousContext(t *testing.T) {
	var quoteContext, illustrationContext context.Context
	opts := artworkSignOptions(artworkIllustrationFunc(func(ctx context.Context, _ logier.IllustrationRequest) (logier.Illustration, error) {
		illustrationContext = ctx
		return logier.Illustration{}, errors.New("use built-in illustration")
	}), nil)
	opts.Quote = artworkQuoteFunc(func(ctx context.Context) (string, error) { quoteContext = ctx; return "固定寄语", nil })
	renderer := &fakePluginRenderer{image: []byte{1}}
	manager, _ := newSignManager(t, &captureSender{}, opts, nil, renderer, true)
	if err := manager.HandleEvent(context.Background(), signGroupEvent(20, "#签到")); err != nil {
		t.Fatal(err)
	}
	if quoteContext == nil || illustrationContext != quoteContext {
		t.Fatal("nil-avatar path changed the original synchronous handler context")
	}
	if renderer.count() != 1 {
		t.Fatalf("render calls = %d, want 1", renderer.count())
	}
}

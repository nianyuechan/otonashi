package memes

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func captureMemeLogs(p *plugin) *bytes.Buffer {
	var buffer bytes.Buffer
	p.logger = slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &buffer
}

func TestAcceptPrprprReplyFailureFallsBackToAtTarget(t *testing.T) {
	t.Run("get_msg fails", func(t *testing.T) {
		f := newMemeFixture(t)
		logs := captureMemeLogs(f.plugin)
		// fakeQuerier with zero MessageID returns an error from GetMessage.
		ctx := f.segmentsContext(sdk.Reply(-555), sdk.At(30), sdk.Text(" prprpr"))
		result, err := f.plugin.accept(context.Background(), ctx)
		if err != nil || result != sdk.AcceptReturn {
			t.Fatalf("accept = %v/%v, want generated meme", result, err)
		}
		f.mu.Lock()
		ids := append([]int64(nil), f.avatarIDs...)
		formImages := f.formImages
		f.mu.Unlock()
		if len(ids) != 1 || ids[0] != 30 {
			t.Fatalf("avatar downloads = %v, want only @target 30 (never sender 20)", ids)
		}
		if formImages != 1 {
			t.Fatalf("generator images = %d, want 1", formImages)
		}
		output := logs.String()
		for _, want := range []string{"stage=quoted_lookup", "error_kind=get_msg_failed", "key=prpr"} {
			if !strings.Contains(output, want) {
				t.Fatalf("log missing %q:\n%s", want, output)
			}
		}
		for _, forbidden := range []string{"prprpr", "/avatar/", "127.0.0.1", "群名片", "发送者"} {
			if strings.Contains(output, forbidden) {
				t.Fatalf("log leaked %q:\n%s", forbidden, output)
			}
		}
	})

	t.Run("quoted image download fails", func(t *testing.T) {
		f := newMemeFixture(t)
		logs := captureMemeLogs(f.plugin)
		f.query.message = sdk.MessageRecord{
			MessageID: -555,
			Message: []sdk.Segment{{
				Type: "image",
				Data: map[string]any{"url": f.server.URL + "/avatar/99?token=supersecret"},
			}},
		}
		f.failAvatars = map[int64]bool{99: true}
		ctx := f.segmentsContext(sdk.Reply(-555), sdk.At(30), sdk.Text(" prprpr"))
		result, err := f.plugin.accept(context.Background(), ctx)
		if err != nil || result != sdk.AcceptReturn {
			t.Fatalf("accept = %v/%v, want generated meme", result, err)
		}
		f.mu.Lock()
		ids := append([]int64(nil), f.avatarIDs...)
		f.mu.Unlock()
		if len(ids) != 2 || ids[0] != 99 || ids[1] != 30 {
			t.Fatalf("avatar downloads = %v, want [99 30] (quoted then @target, never sender 20)", ids)
		}
		output := logs.String()
		for _, want := range []string{"stage=quoted_image", "error_kind=http_status", "status=500", "key=prpr"} {
			if !strings.Contains(output, want) {
				t.Fatalf("log missing %q:\n%s", want, output)
			}
		}
		for _, forbidden := range []string{"supersecret", "token=", "/avatar/", "127.0.0.1", "prprpr"} {
			if strings.Contains(output, forbidden) {
				t.Fatalf("log leaked %q:\n%s", forbidden, output)
			}
		}
	})

	t.Run("quoted message has no usable image", func(t *testing.T) {
		f := newMemeFixture(t)
		logs := captureMemeLogs(f.plugin)
		f.query.message = sdk.MessageRecord{
			MessageID: -555,
			Message: []sdk.Segment{{
				Type: "mface",
				Data: map[string]any{"url": f.server.URL + "/avatar/99?token=hidden"},
			}},
		}
		ctx := f.segmentsContext(sdk.Reply(-555), sdk.At(30), sdk.Text(" prprpr"))
		result, err := f.plugin.accept(context.Background(), ctx)
		if err != nil || result != sdk.AcceptReturn {
			t.Fatalf("accept = %v/%v, want generated meme", result, err)
		}
		f.mu.Lock()
		ids := append([]int64(nil), f.avatarIDs...)
		f.mu.Unlock()
		if len(ids) != 1 || ids[0] != 30 {
			t.Fatalf("avatar downloads = %v, want [30]", ids)
		}
		output := logs.String()
		for _, want := range []string{"stage=quoted_lookup", "error_kind=no_usable_image", "key=prpr"} {
			if !strings.Contains(output, want) {
				t.Fatalf("log missing %q:\n%s", want, output)
			}
		}
		if strings.Contains(output, "hidden") || strings.Contains(output, "/avatar/") {
			t.Fatalf("log leaked quoted URL material:\n%s", output)
		}
	})
}

func TestQuotedImageURLDistinguishesNoReplyFromFailures(t *testing.T) {
	f := newMemeFixture(t)
	if got, err := f.plugin.quotedImageURL(context.Background(), f.context("prpr")); got != "" || err != nil {
		t.Fatalf("no reply = %q/%v, want empty/nil", got, err)
	}
	if got, err := f.plugin.quotedImageURL(context.Background(), f.segmentsContext(sdk.Reply(-555))); got != "" || !errors.Is(err, errMemeQuotedQueryFailed) {
		t.Fatalf("get_msg failure = %q/%v, want errMemeQuotedQueryFailed", got, err)
	}
	f.query.message = sdk.MessageRecord{MessageID: -555, Message: []sdk.Segment{sdk.Text("no image")}}
	if got, err := f.plugin.quotedImageURL(context.Background(), f.segmentsContext(sdk.Reply(-555))); got != "" || !errors.Is(err, errMemeQuotedNoImage) {
		t.Fatalf("no image = %q/%v, want errMemeQuotedNoImage", got, err)
	}
	quotedURL := f.server.URL + "/avatar/99?token=secret"
	f.query.message = sdk.MessageRecord{MessageID: -555, Message: []sdk.Segment{{Type: "image", Data: map[string]any{"url": quotedURL}}}}
	if got, err := f.plugin.quotedImageURL(context.Background(), f.segmentsContext(sdk.Reply(-555))); got != quotedURL || err != nil {
		t.Fatalf("valid quoted image = %q/%v, want %q", got, err, quotedURL)
	}
}

func TestAcceptNumericExtraStillBeatsAtTarget(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"spaced", "prpr 123456"},
		{"glued", "prpr123456"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemeFixture(t)
			ctx := f.context(tc.text, sdk.At(30))
			result, err := f.plugin.accept(context.Background(), ctx)
			if err != nil || result != sdk.AcceptReturn {
				t.Fatalf("accept = %v/%v, want generated meme", result, err)
			}
			f.mu.Lock()
			ids := append([]int64(nil), f.avatarIDs...)
			f.mu.Unlock()
			if len(ids) != 1 || ids[0] != 123456 {
				t.Fatalf("avatar downloads = %v, want numeric target [123456] over @30/sender", ids)
			}
		})
	}
}

func TestFetchImageWithLimitSeparatesAvatarAndMessageBudgets(t *testing.T) {
	mid := bytes.Repeat([]byte{0x11}, (2<<20)+(512<<10)) // 2.5 MiB
	big := bytes.Repeat([]byte{0x22}, (10<<20)+1)        // just over 10 MiB
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mid.png":
			_, _ = w.Write(mid)
		case "/big.png":
			_, _ = w.Write(big)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := newMemeClient(memeClientOptions{BaseURL: server.URL + "/memes/", Now: time.Now})
	ctx := context.Background()

	if _, err := client.fetchImage(ctx, server.URL+"/mid.png"); err == nil {
		t.Fatal("2.5 MiB avatar passed the 2 MiB avatar budget")
	} else if kind, _ := memeImageErrorDetails(err); kind != "too_large" {
		t.Fatalf("avatar limit error kind = %q, want too_large", kind)
	}

	data, err := client.fetchImageWithLimit(ctx, server.URL+"/mid.png", memeMessageImageMaxBytes)
	if err != nil || !bytes.Equal(data, mid) {
		t.Fatalf("2.5 MiB message image = len %d err %v, want accepted", len(data), err)
	}

	if _, err := client.fetchImageWithLimit(ctx, server.URL+"/big.png", memeMessageImageMaxBytes); err == nil {
		t.Fatal("over-10MiB message image was accepted")
	} else if kind, _ := memeImageErrorDetails(err); kind != "too_large" {
		t.Fatalf("message limit error kind = %q, want too_large", kind)
	}
}

func TestCollectImagesUsesMessageLimitAndKeepsAvatarLimit(t *testing.T) {
	mid := bytes.Repeat([]byte{0x33}, (2<<20)+(512<<10))
	entry := &memeEntry{Key: "prpr", MinImages: 1}

	t.Run("quoted image 2.5MiB passes", func(t *testing.T) {
		f := newMemeFixture(t)
		f.avatarBytes = mid
		f.query.message = sdk.MessageRecord{
			MessageID: -555,
			Message:   []sdk.Segment{{Type: "image", Data: map[string]any{"url": f.server.URL + "/avatar/99"}}},
		}
		c := f.segmentsContext(sdk.Reply(-555))
		images := f.plugin.collectImages(context.Background(), c, entry, 30)
		if len(images) != 1 || !bytes.Equal(images[0], mid) {
			t.Fatalf("quoted images = %d len %d, want 2.5MiB quoted image", len(images), len(images[0]))
		}
		f.mu.Lock()
		ids := append([]int64(nil), f.avatarIDs...)
		f.mu.Unlock()
		if len(ids) != 1 || ids[0] != 99 {
			t.Fatalf("image downloads = %v, want quoted [99] only", ids)
		}
	})

	t.Run("inline message image 2.5MiB passes", func(t *testing.T) {
		f := newMemeFixture(t)
		f.avatarBytes = mid
		c := f.segmentsContext(sdk.Segment{Type: "image", Data: map[string]any{"url": f.server.URL + "/avatar/98"}})
		images := f.plugin.collectImages(context.Background(), c, entry, 30)
		if len(images) != 1 || !bytes.Equal(images[0], mid) {
			t.Fatalf("inline images = %d len %d, want 2.5MiB inline image", len(images), len(images[0]))
		}
		f.mu.Lock()
		ids := append([]int64(nil), f.avatarIDs...)
		f.mu.Unlock()
		if len(ids) != 1 || ids[0] != 98 {
			t.Fatalf("image downloads = %v, want inline [98] only", ids)
		}
	})

	t.Run("avatar over 2MiB stays rejected", func(t *testing.T) {
		f := newMemeFixture(t)
		f.avatarBytes = mid
		images := f.plugin.collectImages(context.Background(), f.context("prpr"), entry, 20)
		if len(images) != 0 {
			t.Fatalf("avatar images = %d, want 0 (2.5MiB avatar must exceed 2MiB budget)", len(images))
		}
	})

	t.Run("oversized quoted and inline images fall back with sanitized logs", func(t *testing.T) {
		big := bytes.Repeat([]byte{0x44}, (10<<20)+1)
		bigServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/quoted.png":
				_, _ = w.Write(big)
			case "/inline.png":
				_, _ = w.Write(big)
			default:
				http.NotFound(w, r)
			}
		}))
		defer bigServer.Close()

		for _, tc := range []struct {
			name      string
			message   []sdk.Segment
			wantStage string
			record    sdk.MessageRecord
		}{
			{
				name:      "quoted",
				message:   []sdk.Segment{sdk.Reply(-555)},
				wantStage: "stage=quoted_image",
				record: sdk.MessageRecord{
					MessageID: -555,
					Message:   []sdk.Segment{{Type: "image", Data: map[string]any{"url": bigServer.URL + "/quoted.png?token=quotedsecret"}}},
				},
			},
			{
				name:      "inline",
				message:   []sdk.Segment{{Type: "image", Data: map[string]any{"url": bigServer.URL + "/inline.png?token=inlinesecret"}}},
				wantStage: "stage=inline_image",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := newMemeFixture(t)
				logs := captureMemeLogs(f.plugin)
				f.query.message = tc.record
				c := f.segmentsContext(tc.message...)
				images := f.plugin.collectImages(context.Background(), c, entry, 30)
				if len(images) != 1 || !bytes.Equal(images[0], f.avatarBytes) {
					t.Fatalf("fallback images = %d, want target avatar 30 fallback", len(images))
				}
				f.mu.Lock()
				ids := append([]int64(nil), f.avatarIDs...)
				f.mu.Unlock()
				if len(ids) != 1 || ids[0] != 30 {
					t.Fatalf("image downloads = %v, want target avatar [30]", ids)
				}
				output := logs.String()
				for _, want := range []string{tc.wantStage, "error_kind=too_large", "key=prpr"} {
					if !strings.Contains(output, want) {
						t.Fatalf("log missing %q:\n%s", want, output)
					}
				}
				for _, forbidden := range []string{"quotedsecret", "inlinesecret", "token=", "/quoted.png", "/inline.png", "127.0.0.1"} {
					if strings.Contains(output, forbidden) {
						t.Fatalf("log leaked %q:\n%s", forbidden, output)
					}
				}
			})
		}
	})
}

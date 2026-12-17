package musiccard

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateURLWhitelistAndPrivateBlock(t *testing.T) {
	validateNetease := validatePlatformURL(PlatformNetEase)
	for _, raw := range []string{
		"https://music.163.com/song?id=186016",
		"https://y.music.163.com/m/song?id=186016",
		"https://163cn.tv/abc123",
	} {
		if _, err := validateNetease(raw); err != nil {
			t.Fatalf("valid NetEase URL rejected: %q -> %v", raw, err)
		}
	}
	validateQQ := validatePlatformURL(PlatformQQ)
	for _, raw := range []string{
		"https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
		"https://c6.y.qq.com/base/fcgi-bin/u?__=abc123",
	} {
		if _, err := validateQQ(raw); err != nil {
			t.Fatalf("valid QQ URL rejected: %q -> %v", raw, err)
		}
	}
	if _, err := validateNetease("http://music.163.com/song?id=1"); !errors.Is(err, errURLInsecure) {
		t.Fatalf("http URL error = %v, want insecure", err)
	}
	for _, raw := range []string{
		"https://evil.example/song?id=1",
		"https://music.163.com.evil.example/song?id=1",
		"https://user:pass@music.163.com/song?id=1",
		"https://music.163.com:8443/song?id=1",
		"https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV",
	} {
		if _, err := validateNetease(raw); !errors.Is(err, errURLNotAllowed) {
			t.Fatalf("validateNetease(%q) error = %v, want not allowed", raw, err)
		}
	}
	for _, raw := range []string{
		"https://p1.music.126.net/a.jpg",
		"https://p2.music.126.net/b.png",
		"https://p3.music.126.net/c.webp",
		"https://p4.music.126.net/d.jpg",
		"https://y.gtimg.cn/music/photo_new/a.jpg",
	} {
		if _, err := validateImageURL(raw); err != nil {
			t.Fatalf("valid image URL rejected: %q -> %v", raw, err)
		}
	}
	for _, raw := range []string{
		"https://evil.example/a.jpg",
		"https://p1.music.126.net.evil.example/a.jpg",
		"https://127.0.0.1/a.jpg",
		"http://p1.music.126.net/a.jpg",
	} {
		if _, err := validateImageURL(raw); err == nil {
			t.Fatalf("unsafe image URL accepted: %q", raw)
		}
	}
}

func TestSafeDialRejectsPrivateAndLoopbackIPs(t *testing.T) {
	addresses := []string{
		"127.0.0.1:443",
		"[::1]:443",
		"10.0.0.8:443",
		"172.16.0.1:443",
		"192.168.1.1:443",
		"169.254.169.254:443",
		"100.64.0.1:443",
		"198.18.0.1:443",
		"[2001:db8::1]:443",
		"0.0.0.0:443",
	}
	for _, address := range addresses {
		if _, err := safeDialContext(context.Background(), "tcp", address); !errors.Is(err, errURLPrivate) {
			t.Fatalf("safeDialContext(%q) error = %v, want errURLPrivate", address, err)
		}
	}
}

func TestExpandShortLinkNetEaseAndQQ(t *testing.T) {
	t.Run("netease GET Range and browser UA", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/abc123" {
				http.NotFound(writer, request)
				return
			}
			if request.Method != http.MethodGet || request.Header.Get("Range") != "bytes=0-0" ||
				!strings.Contains(request.Header.Get("User-Agent"), "Mozilla/5.0") {
				http.Error(writer, "bad short-link request", http.StatusBadRequest)
				return
			}
			http.Redirect(writer, request, "https://music.163.com/song?id=186016", http.StatusFound)
		}))
		defer server.Close()
		client := newMusicClient(Options{HTTPClient: newRewriteClient(t, server)}, slog.Default())
		resolved, err := client.expandShortLink(context.Background(), songRef{
			Platform: PlatformNetEase, URL: "https://163cn.tv/abc123", Short: true,
			CardTitle: "卡片标题", CardArtist: "卡片歌手",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resolved.ID != "186016" || resolved.URL != "https://music.163.com/song?id=186016" || resolved.CardTitle != "卡片标题" {
			t.Fatalf("resolved = %#v", resolved)
		}
	})

	t.Run("qq short link to song mid", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != "/base/fcgi-bin/u" {
				http.NotFound(writer, request)
				return
			}
			http.Redirect(writer, request, "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV", http.StatusFound)
		}))
		defer server.Close()
		client := newMusicClient(Options{HTTPClient: newRewriteClient(t, server)}, slog.Default())
		resolved, err := client.expandShortLink(context.Background(), songRef{
			Platform: PlatformQQ, URL: "https://c6.y.qq.com/base/fcgi-bin/u?__=abc123", Short: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resolved.Mid != "0039MnYb0qxYhV" || resolved.URL != "https://y.qq.com/n/ryqq/songDetail/0039MnYb0qxYhV" {
			t.Fatalf("resolved = %#v", resolved)
		}
	})

	t.Run("evil redirect rejected before second request", func(t *testing.T) {
		var requests int
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			requests++
			http.Redirect(writer, request, "https://evil.example/song?id=1", http.StatusFound)
		}))
		defer server.Close()
		rewrite := &rewriteTransport{target: mustURL(t, server.URL), base: server.Client().Transport}
		client := newMusicClient(Options{HTTPClient: &http.Client{Transport: rewrite}}, slog.Default())
		if _, err := client.expandShortLink(context.Background(), songRef{
			Platform: PlatformNetEase, URL: "https://163cn.tv/evil", Short: true,
		}); !errors.Is(err, errURLNotAllowed) {
			t.Fatalf("expand error = %v, want errURLNotAllowed", err)
		}
		if requests != 1 || len(rewrite.snapshot()) != 1 {
			t.Fatalf("requests = %d/%d, want one rejected hop", requests, len(rewrite.snapshot()))
		}
	})
}

func TestFetchCoverMagicBytesAndLimits(t *testing.T) {
	pngBytes := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/cover.png":
			_, _ = writer.Write(pngBytes)
		case "/cover.html":
			_, _ = writer.Write([]byte("<html>not an image</html>"))
		case "/cover-big.jpg":
			writer.Header().Set("Content-Length", "5242881")
			writer.WriteHeader(http.StatusOK)
		default:
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	client := newMusicClient(Options{HTTPClient: newRewriteClient(t, server)}, slog.Default())

	image, err := client.fetchCover(context.Background(), "https://p1.music.126.net/cover.png")
	if err != nil || image.ContentType != "image/png" || len(image.Data) != len(pngBytes) {
		t.Fatalf("cover = %q %d bytes err=%v", image.ContentType, len(image.Data), err)
	}
	if _, err := client.fetchCover(context.Background(), "https://p1.music.126.net/cover.html"); !errors.Is(err, errNotImage) {
		t.Fatalf("HTML image error = %v, want errNotImage", err)
	}
	if _, err := client.fetchCover(context.Background(), "https://p1.music.126.net/cover-big.jpg"); !errors.Is(err, errBodyTooLarge) {
		t.Fatalf("oversize cover error = %v, want errBodyTooLarge", err)
	}
	if sniffImageMedia(testJPEG(t)) != "image/jpeg" || sniffImageMedia(testWebP()) != "image/webp" {
		t.Fatal("JPEG/WebP magic detection failed")
	}
}

func TestFetchJSONBodyLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write(make([]byte, maxJSONBytes+1))
	}))
	defer server.Close()
	client := newMusicClient(Options{HTTPClient: newRewriteClient(t, server)}, slog.Default())
	var payload map[string]any
	err := client.getJSON(context.Background(), "https://music.163.com/api/song/detail/?id=1", validatePlatformURL(PlatformNetEase), &payload)
	if !errors.Is(err, errBodyTooLarge) {
		t.Fatalf("oversize JSON error = %v, want errBodyTooLarge", err)
	}
}

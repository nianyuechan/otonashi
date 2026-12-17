package pluginkit

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type miyousheRoundTripFunc func(*http.Request) (*http.Response, error)

func (f miyousheRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestMiyousheHostWhitelist(t *testing.T) {
	for _, host := range []string{"upload.miyoushe.com", "bbs-api.mihoyo.com", "api-takumi.mihoyo.com", "upload-static.mihoyo.com"} {
		if !IsMiyousheOfficialHost(host) || !IsMiyousheImageHost(host) {
			t.Fatalf("official host %q rejected", host)
		}
	}
	for _, host := range []string{"evilmiyoushe.com", "miyoushe.com.evil.example", "127.0.0.1", "evilmyqcloud.com"} {
		if IsMiyousheOfficialHost(host) || IsMiyousheImageHost(host) {
			t.Fatalf("lookalike host %q accepted", host)
		}
	}
	if !IsMiyousheVideoHost("vod2.myqcloud.com") || IsMiyousheImageHost("vod2.myqcloud.com") {
		t.Fatal("video CDN host policy mismatch")
	}
}

func TestNormalizeMiyousheMediaURL(t *testing.T) {
	for _, raw := range []string{
		"https://upload.miyoushe.com/bfs/a.jpg?x=1&y=2",
		"http://upload-static.mihoyo.com/bfs/a.png",
		"//upload.miyoushe.com/bfs/a.webp",
	} {
		got := NormalizeMiyousheMediaURL(raw)
		if !strings.HasPrefix(got, "https://upload") {
			t.Fatalf("normalize(%q) = %q", raw, got)
		}
	}
	for _, raw := range []string{
		"https://evilmiyoushe.com/bfs/a.jpg",
		"https://127.0.0.1/a.jpg",
		"https://upload.miyoushe.com:8443/a.jpg",
		"data:image/png;base64,AAAA",
		"",
	} {
		if got := NormalizeMiyousheMediaURL(raw); got != "" {
			t.Fatalf("normalize(%q) accepted as %q", raw, got)
		}
	}
	if got := NormalizeMiyousheVideoURL("https://vod2.myqcloud.com/a/720.mp4"); got != "https://vod2.myqcloud.com/a/720.mp4" {
		t.Fatalf("video normalize = %q", got)
	}
}

func TestMiyousheDSAndHeaders(t *testing.T) {
	now := time.Unix(1764172800, 0)
	ds, err := MiyousheDS(now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(ds, ",")
	if len(parts) != 3 || parts[0] != fmt.Sprintf("%d", now.Unix()) || len(parts[1]) != 6 {
		t.Fatalf("DS = %q", ds)
	}
	hash := md5.Sum([]byte(fmt.Sprintf("salt=%s&t=%d&r=%s", MiyousheDSSalt, now.Unix(), parts[1])))
	if parts[2] != fmt.Sprintf("%x", hash) {
		t.Fatalf("DS signature = %q", parts[2])
	}

	request, err := http.NewRequest(http.MethodGet, "https://bbs-api.miyoushe.com/post/wapi/getPostFull", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetMiyousheHeaders(request, "application/json", true, now); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Accept", "Accept-Language", "User-Agent", "Referer", "x-rpc-app_version", "x-rpc-client_type", "DS"} {
		if request.Header.Get(key) == "" {
			t.Fatalf("missing header %q", key)
		}
	}
	if request.Header.Get("x-rpc-app_version") != "2.87.0" || request.Header.Get("x-rpc-client_type") != "4" {
		t.Fatalf("x-rpc headers = %v", request.Header)
	}

	imageRequest, _ := http.NewRequest(http.MethodGet, "https://upload.miyoushe.com/bfs/a.jpg", nil)
	if err := SetMiyousheHeaders(imageRequest, "image/jpeg", false, now); err != nil {
		t.Fatal(err)
	}
	if imageRequest.Header.Get("DS") != "" || imageRequest.Header.Get("User-Agent") != MiyousheUserAgent {
		t.Fatalf("image headers = %v", imageRequest.Header)
	}
}

func TestMiyousheRedirectAndClientPolicy(t *testing.T) {
	allowed, _ := url.Parse("https://upload.miyoushe.com/bfs/a.jpg")
	if !MiyousheRedirectAllowed(allowed) {
		t.Fatal("official redirect rejected")
	}
	for _, raw := range []string{
		"https://evil.example/a", "https://www.miyoushe.com:8443/ys/article/1",
		"http://127.0.0.1/a", "https://user:pass@www.miyoushe.com/a", "javascript:alert(1)",
	} {
		parsed, err := url.Parse(raw)
		if err == nil && MiyousheRedirectAllowed(parsed) {
			t.Fatalf("redirect %q accepted", raw)
		}
	}
	if MiyoushePublicIP(nil) || MiyoushePublicIP([]byte{127, 0, 0, 1}) || !MiyoushePublicIP([]byte{8, 8, 8, 8}) {
		t.Fatal("public IP gate mismatch")
	}
	client := NewMiyousheHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport = %T", client.Transport)
	}
	if transport.MaxIdleConns != 64 || transport.MaxIdleConnsPerHost != 16 ||
		transport.IdleConnTimeout != 60*time.Second || transport.TLSHandshakeTimeout != 5*time.Second ||
		!transport.ForceAttemptHTTP2 {
		t.Fatalf("pool = %+v", transport)
	}
	if client.Jar == nil || client.CheckRedirect == nil {
		t.Fatal("client lacks jar or redirect policy")
	}
}

func TestDownloadMiyousheImage(t *testing.T) {
	var seen atomic.Int32
	client := &http.Client{Transport: miyousheRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		seen.Add(1)
		if request.Header.Get("Referer") != MiyousheReferer {
			t.Errorf("referer = %q", request.Header.Get("Referer"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader([]byte("image-bytes"))),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})}
	data, err := DownloadMiyousheImage(context.Background(), client, "https://upload.miyoushe.com/bfs/a.jpg")
	if err != nil || string(data) != "image-bytes" {
		t.Fatalf("download = %q, %v", data, err)
	}
	if _, err := DownloadMiyousheImage(context.Background(), client, "https://evil.example/a.jpg"); err == nil {
		t.Fatal("non-allowlisted image host accepted")
	}
	if seen.Load() != 1 {
		t.Fatalf("request count = %d, want 1", seen.Load())
	}

	bigClient := &http.Client{Transport: miyousheRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte{0x11}, MiyousheImageLimit+1))),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})}
	if _, err := DownloadMiyousheImage(context.Background(), bigClient, "https://upload.miyoushe.com/bfs/big.jpg"); !errors.Is(err, ErrMiyousheImageTooBig) {
		t.Fatalf("oversized image error = %v", err)
	}
}

func TestCleanMiyousheTextAndGalleryNodes(t *testing.T) {
	if got := CleanMiyousheText(`<div>正文&nbsp;内容 &amp; <a href="x">链接</a></div>`); got != "正文 内容 & 链接" {
		t.Fatalf("clean = %q", got)
	}
	if nodes := BuildMiyousheGalleryNodes("title", nil, 1, time.Unix(100, 0), MiyousheGalleryOptions{}); nodes != nil {
		t.Fatalf("empty frames produced %d nodes", len(nodes))
	}
	frames := [][]byte{[]byte("a"), []byte("b")}
	nodes := BuildMiyousheGalleryNodes("<b>标题</b>", frames, 42, time.Unix(100, 0), MiyousheGalleryOptions{})
	if len(nodes) != 3 || nodes[0].Name != "OTONASHI" || nodes[1].Name != "MIYOUSHE" {
		t.Fatalf("default nodes = %+v", nodes)
	}
	text, _ := nodes[0].Content[0].Data["text"].(string)
	if text != "【米游社图集】标题\n共 2 张" {
		t.Fatalf("intro = %q", text)
	}
	custom := BuildMiyousheGalleryNodes("t", frames, 0, time.Unix(100, 0), MiyousheGalleryOptions{
		HeaderName: "H", NodeName: "N", TitlePrefix: "P:",
	})
	if custom[0].Name != "H" || custom[0].UserID != 1 || custom[1].Name != "N" {
		t.Fatalf("custom nodes = %+v", custom)
	}
	encoded, err := json.Marshal(nodes[1].Content[0])
	if err != nil || len(encoded) == 0 {
		t.Fatalf("encode node = %v", err)
	}
}

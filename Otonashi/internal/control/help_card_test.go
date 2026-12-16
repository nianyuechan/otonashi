package control

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"testing"
	"time"
)

func testHelpPNG(t *testing.T) []byte {
	t.Helper()
	tile := image.NewRGBA(image.Rect(0, 0, 2, 2))
	tile.Set(0, 0, color.RGBA{R: 240, G: 245, B: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, tile); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

func loginControlClient(t *testing.T, server *Server) *http.Client {
	t.Helper()
	client := sessionClient(t)
	login := doRequest(t, client, http.MethodPost, baseURL(server)+"/api/auth/login", map[string]string{"token": testControlToken}, nil)
	if login.status != http.StatusOK {
		t.Fatalf("login = %d: %s", login.status, login.body)
	}
	return client
}

func TestHelpCardRequiresAuthentication(t *testing.T) {
	server := startTestServer(t, Options{HelpCard: func(context.Context) (HelpCard, error) {
		return HelpCard{Text: "菜单"}, nil
	}})
	result := doRequest(t, sessionClient(t), http.MethodGet, baseURL(server)+"/api/help/card?format=json", nil, nil)
	if result.status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated help card = %d, want 401", result.status)
	}
}

func TestHelpCardServesJSONAndPNG(t *testing.T) {
	imageBytes := testHelpPNG(t)
	server := startTestServer(t, Options{HelpCard: func(context.Context) (HelpCard, error) {
		return HelpCard{
			Image: imageBytes, Text: "音无帮助\n  #音无帮助 查看菜单", Reason: "",
			Cached: true, Elapsed: 12 * time.Millisecond,
		}, nil
	}})
	client := loginControlClient(t, server)

	meta := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card?format=json", nil, nil)
	if meta.status != http.StatusOK {
		t.Fatalf("help json = %d: %s", meta.status, meta.body)
	}
	if meta.decoded["image"] != true || meta.decoded["cached"] != true {
		t.Fatalf("help json flags = %v", meta.decoded)
	}
	if meta.decoded["text"] == "" || meta.decoded["elapsed_ms"] != float64(12) {
		t.Fatalf("help json payload = %v", meta.decoded)
	}

	picture := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card?format=image", nil, nil)
	if picture.status != http.StatusOK {
		t.Fatalf("help image = %d: %s", picture.status, picture.body)
	}
	if got := picture.headers.Get("Content-Type"); got != "image/png" {
		t.Fatalf("help image content-type = %q", got)
	}
	if got := picture.headers.Get("X-Otonashi-Help-Cached"); got != "1" {
		t.Fatalf("help image cached header = %q", got)
	}
	if got := picture.headers.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("help image cache-control = %q", got)
	}
	if !bytes.Equal(picture.body, imageBytes) {
		t.Fatal("help image bytes changed in transit")
	}
}

func TestHelpCardDegradesToTextAndReportsTimeout(t *testing.T) {
	server := startTestServer(t, Options{HelpCard: func(context.Context) (HelpCard, error) {
		return HelpCard{Text: "音无帮助\n  文本菜单", Reason: "渲染服务未返回图片"}, nil
	}})
	client := loginControlClient(t, server)
	meta := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card?format=json", nil, nil)
	if meta.status != http.StatusOK || meta.decoded["image"] != false {
		t.Fatalf("degraded json = %d %v", meta.status, meta.decoded)
	}
	if meta.decoded["reason"] != "渲染服务未返回图片" || meta.decoded["text"] == "" {
		t.Fatalf("degraded payload = %v", meta.decoded)
	}
	picture := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card", nil, nil)
	if picture.status != http.StatusServiceUnavailable {
		t.Fatalf("degraded image = %d, want 503", picture.status)
	}
	if picture.decoded["error"].(map[string]any)["code"] != "help_degraded" {
		t.Fatalf("degraded image body = %s", picture.body)
	}

	timeout := startTestServer(t, Options{HelpCard: func(context.Context) (HelpCard, error) {
		return HelpCard{}, context.DeadlineExceeded
	}})
	timeoutClient := loginControlClient(t, timeout)
	result := doRequest(t, timeoutClient, http.MethodGet, baseURL(timeout)+"/api/help/card?format=json", nil, nil)
	if result.status != http.StatusGatewayTimeout {
		t.Fatalf("timeout status = %d, want 504", result.status)
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(result.body, &envelope); err != nil || envelope.Error.Code != "help_timeout" {
		t.Fatalf("timeout body = %s", result.body)
	}
}

func TestHelpCardUnavailableAndInvalidFormat(t *testing.T) {
	server := startTestServer(t, Options{})
	client := loginControlClient(t, server)
	unavailable := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card?format=json", nil, nil)
	if unavailable.status != http.StatusServiceUnavailable {
		t.Fatalf("unwired help card = %d, want 503", unavailable.status)
	}
	if unavailable.decoded["error"].(map[string]any)["code"] != "help_unavailable" {
		t.Fatalf("unwired help body = %s", unavailable.body)
	}
	invalid := doRequest(t, client, http.MethodGet, baseURL(server)+"/api/help/card?format=xml", nil, nil)
	if invalid.status != http.StatusBadRequest {
		t.Fatalf("invalid format = %d, want 400", invalid.status)
	}
}

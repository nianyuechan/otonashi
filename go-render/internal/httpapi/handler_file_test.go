package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nianyuechan/otonashi/go-render/pkg/render/api"
)

func TestRenderFilePathRequiresConfiguredRoot(t *testing.T) {
	handler := newTestHandler(t, rendererFunc(func(_ context.Context, _ api.Request) ([]byte, error) {
		return []byte("png"), nil
	}))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewBufferString(`{"file_path":"/tmp/card.html"}`))
	request.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 when file root is not configured", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "file_path rendering is disabled") {
		t.Fatalf("body = %s", recorder.Body.String())
	}
}

func TestRenderFilePathAllowlist(t *testing.T) {
	root := t.TempDir()
	card := filepath.Join(root, "card.html")
	if err := os.WriteFile(card, []byte("<html><body>ok</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	handler, got := newFilePathHandler(t, root)
	post := func(payload string) *httptest.ResponseRecorder {
		return postRender(handler, payload)
	}

	recorder := post(fmt.Sprintf(`{"file_path":%q}`, card))
	if recorder.Code != http.StatusOK {
		t.Fatalf("valid file_path status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got.FilePath != card || got.FileRoot != root {
		t.Fatalf("renderer received FilePath=%q FileRoot=%q", got.FilePath, got.FileRoot)
	}

	for _, payload := range []string{
		fmt.Sprintf(`{"file_path":%q}`, filepath.Join(root, "..", "win.ini")),
		fmt.Sprintf(`{"file_path":%q}`, filepath.Join(root, "card.txt")),
		fmt.Sprintf(`{"file_path":%q}`, filepath.Join(root, "missing.html")),
		fmt.Sprintf(`{"file_path":%q}`, "relative/card.html"),
	} {
		recorder := post(payload)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("payload %s status = %d, want 400", payload, recorder.Code)
		}
	}
}

// TestRenderFilePathRejectsSymlinkEscape covers what the lexical check cannot
// see: a link inside the allowlisted root that points at a file outside it. The
// handler must resolve both sides before comparing, otherwise an operator-owned
// directory is enough to read any local HTML.
func TestRenderFilePathRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.html")
	if err := os.WriteFile(outside, []byte("<html><body>secret</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape.html")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	handler, got := newFilePathHandler(t, root)
	recorder := postRender(handler, fmt.Sprintf(`{"file_path":%q}`, link))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("symlink escape status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got.FilePath != "" {
		t.Fatalf("symlink escape reached the renderer: %+v", got)
	}
}

// TestRenderFilePathResolvesSymlinkedRoot proves the root itself may be a link:
// both sides are resolved, so the accepted request carries real paths and the
// renderer's subresource allowlist compares the same locations.
func TestRenderFilePathResolvesSymlinkedRoot(t *testing.T) {
	realRoot := t.TempDir()
	card := filepath.Join(realRoot, "card.html")
	if err := os.WriteFile(card, []byte("<html><body>ok</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkRoot := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlink creation is unavailable: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(realRoot)
	if err != nil {
		t.Fatal(err)
	}
	handler, got := newFilePathHandler(t, linkRoot)
	recorder := postRender(handler, fmt.Sprintf(`{"file_path":%q}`, filepath.Join(linkRoot, "card.html")))
	if recorder.Code != http.StatusOK {
		t.Fatalf("symlinked root status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got.FileRoot != resolvedRoot || got.FilePath != filepath.Join(resolvedRoot, "card.html") {
		t.Fatalf("renderer received FilePath=%q FileRoot=%q, want resolved paths under %q", got.FilePath, got.FileRoot, resolvedRoot)
	}
}

// newFilePathHandler builds a handler with a configured file root and records
// the request that reaches the renderer.
func newFilePathHandler(t *testing.T, root string) (http.Handler, *api.Request) {
	t.Helper()
	got := &api.Request{}
	handler := NewHandler(rendererFunc(func(_ context.Context, req api.Request) ([]byte, error) {
		*got = req
		return []byte("png-data"), nil
	}), Config{
		MaxTimeout: 30 * time.Second,
		BodyLimit:  4096,
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Registry:   prometheus.NewRegistry(),
		FileRoot:   root,
	})
	return handler, got
}

func postRender(handler http.Handler, payload string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/render", bytes.NewBufferString(payload))
	request.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recorder, request)
	return recorder
}

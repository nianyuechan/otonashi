package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFileURLRoundTrip pins the symmetry between the URL handed to Chromium and
// the path the subresource allowlist compares: CJK names, spaces and the '#',
// '?' and '%' characters must survive as path elements instead of turning into
// a fragment, a query or a broken escape.
func TestFileURLRoundTrip(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"card.html", "中文 卡片 #1.html", "100% ?ok.html", "a+b&c.html"} {
		path := filepath.Join(base, name)
		rawURL := fileURLFromPath(path)
		if !strings.HasPrefix(rawURL, "file:///") {
			t.Fatalf("fileURLFromPath(%q) = %q, want an absolute file:/// URL", path, rawURL)
		}
		decoded, ok := fileURLToPath(rawURL)
		if !ok || decoded != path {
			t.Fatalf("round trip %q -> %q -> %q (ok=%v)", path, rawURL, decoded, ok)
		}
	}
	// url.Parse lowercases the scheme, so a browser-normalized URL is accepted.
	rawURL := fileURLFromPath(filepath.Join(base, "card.html"))
	if _, ok := fileURLToPath("FILE" + strings.TrimPrefix(rawURL, "file")); !ok {
		t.Fatalf("uppercase scheme rejected: %q", rawURL)
	}
}

// TestFileURLToPathRejectsForeignHosts keeps Windows from opening an SMB
// connection: a UNC-style host can carry a path that looks allowlisted while
// the request actually leaves the machine.
func TestFileURLToPathRejectsForeignHosts(t *testing.T) {
	for _, rawURL := range []string{
		"file://attacker.example/share/card.html",
		"file://192.168.1.10/c$/card.html",
		"https://example.com/card.html",
		"about:blank",
		"data:text/html,ok",
		"file:relative.html",
	} {
		if path, ok := fileURLToPath(rawURL); ok {
			t.Fatalf("fileURLToPath(%q) accepted as %q", rawURL, path)
		}
	}
}

// TestPathWithinRootResolvesSymlinks covers the lexical gap: a link inside the
// root that points outside it must be rejected, while real files and a
// symlinked root keep working.
func TestPathWithinRootResolvesSymlinks(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "img.png")
	if err := os.WriteFile(inside, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !pathWithinRoot(root, inside) {
		t.Fatalf("real file inside the root was rejected: %q", inside)
	}
	if pathWithinRoot(root, filepath.Join(root, "missing.png")) {
		t.Fatal("missing subresource was allowed")
	}
	if pathWithinRoot(root, filepath.Join(root, "..", "escape.png")) {
		t.Fatal("lexical escape was allowed")
	}

	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.png")
	if err := os.WriteFile(outside, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.png")
	if err := os.Symlink(outside, link); err != nil {
		t.Logf("symlink creation is unavailable, skipping the escape case: %v", err)
	} else if pathWithinRoot(root, link) {
		t.Fatalf("symlink %q escaped the allowlisted root", link)
	}

	linkRoot := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(root, linkRoot); err != nil {
		t.Logf("symlink creation is unavailable, skipping the symlinked root case: %v", err)
		return
	}
	if !pathWithinRoot(linkRoot, inside) {
		t.Fatalf("file under the real root was rejected for symlinked root %q", linkRoot)
	}
}

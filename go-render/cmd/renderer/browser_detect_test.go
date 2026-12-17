package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeFileInfo struct {
	name  string
	isDir bool
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.isDir }
func (f fakeFileInfo) Sys() any           { return nil }
func (f fakeFileInfo) Mode() os.FileMode {
	if f.isDir {
		return os.ModeDir | 0o755
	}
	return 0o755
}

type fakeDirEntry struct {
	name  string
	isDir bool
}

func (e fakeDirEntry) Name() string { return e.name }
func (e fakeDirEntry) IsDir() bool  { return e.isDir }
func (e fakeDirEntry) Type() os.FileMode {
	if e.isDir {
		return os.ModeDir
	}
	return 0
}
func (e fakeDirEntry) Info() (os.FileInfo, error) { return fakeFileInfo{e.name, e.isDir}, nil }

type fakeBrowserHost struct {
	goos      string
	env       map[string]string
	fileKinds map[string]bool // path -> isDir; missing means os.ErrNotExist
	dirs      map[string][]os.DirEntry
	lookPaths map[string]string
}

func newFakeBrowserHost(goos string) *fakeBrowserHost {
	return &fakeBrowserHost{
		goos:      goos,
		env:       map[string]string{},
		fileKinds: map[string]bool{},
		dirs:      map[string][]os.DirEntry{},
		lookPaths: map[string]string{},
	}
}

func (h *fakeBrowserHost) withFile(path string) *fakeBrowserHost {
	h.fileKinds[path] = false
	return h
}

func (h *fakeBrowserHost) withDir(path string) *fakeBrowserHost {
	h.fileKinds[path] = true
	return h
}

func (h *fakeBrowserHost) probe() browserProbe {
	return browserProbe{
		goos: h.goos,
		getenv: func(key string) string {
			return h.env[key]
		},
		stat: func(path string) (os.FileInfo, error) {
			isDir, ok := h.fileKinds[path]
			if !ok {
				return nil, os.ErrNotExist
			}
			return fakeFileInfo{name: "fake", isDir: isDir}, nil
		},
		readDir: func(dir string) ([]os.DirEntry, error) {
			entries, ok := h.dirs[dir]
			if !ok {
				return nil, os.ErrNotExist
			}
			return entries, nil
		},
		lookPath: func(name string) (string, error) {
			path, ok := h.lookPaths[name]
			if !ok {
				return "", fmt.Errorf("executable file not found: %s", name)
			}
			return path, nil
		},
	}
}

func TestDetectBrowserWindowsFindsSystemEdge(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		path string
	}{
		{
			name: "program files x86 edge",
			env: map[string]string{
				"ProgramFiles":      `D:\Program Files`,
				"ProgramFiles(x86)": `D:\Program Files (x86)`,
			},
			path: `D:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		},
		{
			name: "program files edge with default fallback",
			env:  map[string]string{},
			path: `C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		},
		{
			name: "x86 default fallback edge",
			env:  map[string]string{},
			path: `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		},
		{
			name: "local app data edge",
			env: map[string]string{
				"LocalAppData": `D:\Users\tester\AppData\Local`,
			},
			path: `D:\Users\tester\AppData\Local\Microsoft\Edge\Application\msedge.exe`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host := newFakeBrowserHost("windows")
			host.env = tc.env
			host.withFile(tc.path)
			got, err := detectBrowser(host.probe())
			if err != nil {
				t.Fatalf("detectBrowser() error = %v", err)
			}
			if got != tc.path {
				t.Fatalf("detectBrowser() = %q, want %q", got, tc.path)
			}
		})
	}
}

func TestDetectBrowserWindowsChromePrecedesEdge(t *testing.T) {
	host := newFakeBrowserHost("windows")
	host.env["ProgramFiles"] = `D:\Program Files`
	host.env["ProgramFiles(x86)"] = `D:\Program Files (x86)`
	edge := `D:\Program Files\Microsoft\Edge\Application\msedge.exe`
	chrome := `D:\Program Files\Google\Chrome\Application\chrome.exe`
	host.withFile(edge).withFile(chrome)
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if got != chrome {
		t.Fatalf("detectBrowser() = %q, want Chrome %q over Edge %q", got, chrome, edge)
	}
}

func TestDetectBrowserWindowsEdgeCorePrefersHighestVersion(t *testing.T) {
	base := `D:\Program Files\Microsoft\EdgeCore`
	dirEntries := []os.DirEntry{
		fakeDirEntry{name: "99.0.0.0", isDir: true},
		fakeDirEntry{name: "100.0.0.0", isDir: true},
		fakeDirEntry{name: "120.0.2210.91", isDir: true},
		fakeDirEntry{name: "README.txt", isDir: false},
	}
	host := newFakeBrowserHost("windows")
	host.env["ProgramFiles"] = `D:\Program Files`
	host.env["ProgramFiles(x86)"] = `D:\Program Files (x86)`
	host.dirs[base] = dirEntries
	host.withFile(base + `\120.0.2210.91\msedge.exe`)
	host.withFile(base + `\100.0.0.0\msedge.exe`)
	host.withFile(base + `\99.0.0.0\msedge.exe`)
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := base + `\120.0.2210.91\msedge.exe`; got != want {
		t.Fatalf("detectBrowser() = %q, want %q", got, want)
	}

	// Missing executables in the highest version directories must fall through
	// to the next highest version, comparing components numerically.
	delete(host.fileKinds, base+`\120.0.2210.91\msedge.exe`)
	got, err = detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := base + `\100.0.0.0\msedge.exe`; got != want {
		t.Fatalf("detectBrowser() = %q, want %q", got, want)
	}
}

func TestDetectBrowserWindowsEdgeCoreFallsBackToX86Directory(t *testing.T) {
	base := `D:\Program Files (x86)\Microsoft\EdgeCore`
	host := newFakeBrowserHost("windows")
	host.env["ProgramFiles"] = `D:\Program Files`
	host.env["ProgramFiles(x86)"] = `D:\Program Files (x86)`
	host.dirs[base] = []os.DirEntry{fakeDirEntry{name: "121.0.0.0", isDir: true}}
	host.withFile(base + `\121.0.0.0\msedge.exe`)
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := base + `\121.0.0.0\msedge.exe`; got != want {
		t.Fatalf("detectBrowser() = %q, want %q", got, want)
	}
}

func TestDetectBrowserWindowsPathFallback(t *testing.T) {
	host := newFakeBrowserHost("windows")
	host.lookPaths["chrome.exe"] = `D:\tools\chrome-as-dir`
	host.withDir(`D:\tools\chrome-as-dir`)
	host.lookPaths["msedge.exe"] = `D:\tools\msedge.exe`
	host.withFile(`D:\tools\msedge.exe`)
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := `D:\tools\msedge.exe`; got != want {
		t.Fatalf("detectBrowser() = %q, want PATH fallback %q", got, want)
	}

	host.lookPaths["chromium.exe"] = `D:\tools\chromium.exe`
	host.withFile(`D:\tools\chromium.exe`)
	delete(host.lookPaths, "msedge.exe")
	got, err = detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := `D:\tools\chromium.exe`; got != want {
		t.Fatalf("detectBrowser() = %q, want chromium PATH fallback %q", got, want)
	}
}

func TestDetectBrowserWindowsRejectsDirectoryCandidate(t *testing.T) {
	host := newFakeBrowserHost("windows")
	host.env["ProgramFiles"] = `D:\Program Files`
	chrome := `D:\Program Files\Google\Chrome\Application\chrome.exe`
	edge := `D:\Program Files\Microsoft\Edge\Application\msedge.exe`
	host.withDir(chrome)
	host.withFile(edge)
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if got != edge {
		t.Fatalf("detectBrowser() = %q, want %q after rejecting directory", got, edge)
	}
}

func TestDetectBrowserNoCandidatesReturnsClearError(t *testing.T) {
	host := newFakeBrowserHost("windows")
	host.withDir(`C:\Program Files\Google\Chrome\Application\chrome.exe`)
	got, err := detectBrowser(host.probe())
	if got != "" {
		t.Fatalf("detectBrowser() = %q, want empty string", got)
	}
	if err == nil {
		t.Fatal("detectBrowser() error = nil, want clear error")
	}
	for _, want := range []string{"Chrome/Edge/Chromium", "-chromium", "CHROMIUM_PATH"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestDetectBrowserLinuxPathOrder(t *testing.T) {
	host := newFakeBrowserHost("linux")
	host.withFile(`C:\Program Files\Microsoft\Edge\Application\msedge.exe`)
	host.lookPaths["chromium-browser"] = "/usr/bin/chromium-browser"
	host.withFile("/usr/bin/chromium-browser")
	host.lookPaths["microsoft-edge"] = "/usr/bin/microsoft-edge"
	host.withFile("/usr/bin/microsoft-edge")
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := "/usr/bin/chromium-browser"; got != want {
		t.Fatalf("detectBrowser() = %q, want %q", got, want)
	}

	host.lookPaths["google-chrome"] = "/opt/google/chrome/chrome"
	host.withFile("/opt/google/chrome/chrome")
	got, err = detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if want := "/opt/google/chrome/chrome"; got != want {
		t.Fatalf("detectBrowser() = %q, want %q", got, want)
	}

	empty := newFakeBrowserHost("linux")
	got, err = detectBrowser(empty.probe())
	if got != "" || err == nil {
		t.Fatalf("detectBrowser() on empty linux = %q, %v; want empty path and error", got, err)
	}
}

func TestDetectBrowserDarwinAppPathsAndFallback(t *testing.T) {
	chromeApp := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	edgeApp := "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge"

	host := newFakeBrowserHost("darwin")
	host.withFile(chromeApp)
	host.lookPaths["google-chrome"] = "/usr/local/bin/google-chrome"
	host.withFile("/usr/local/bin/google-chrome")
	got, err := detectBrowser(host.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if got != chromeApp {
		t.Fatalf("detectBrowser() = %q, want %q", got, chromeApp)
	}

	edgeHost := newFakeBrowserHost("darwin")
	edgeHost.withFile(edgeApp)
	got, err = detectBrowser(edgeHost.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if got != edgeApp {
		t.Fatalf("detectBrowser() = %q, want %q", got, edgeApp)
	}

	fallbackHost := newFakeBrowserHost("darwin")
	fallbackHost.lookPaths["microsoft-edge"] = "/usr/local/bin/microsoft-edge"
	fallbackHost.withFile("/usr/local/bin/microsoft-edge")
	got, err = detectBrowser(fallbackHost.probe())
	if err != nil {
		t.Fatalf("detectBrowser() error = %v", err)
	}
	if got != "/usr/local/bin/microsoft-edge" {
		t.Fatalf("detectBrowser() = %q, want PATH fallback", got)
	}
}

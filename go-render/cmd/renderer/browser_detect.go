package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// browserProbe bundles the host dependencies used by browser auto-detection.
// Every dependency is injectable so unit tests can exercise all platform
// branches on any host without touching the real filesystem.
type browserProbe struct {
	goos     string
	getenv   func(string) string
	stat     func(string) (os.FileInfo, error)
	readDir  func(string) ([]os.DirEntry, error)
	lookPath func(string) (string, error)
}

func defaultBrowserProbe() browserProbe {
	return browserProbe{
		goos:     runtime.GOOS,
		getenv:   os.Getenv,
		stat:     os.Stat,
		readDir:  os.ReadDir,
		lookPath: exec.LookPath,
	}
}

func (p browserProbe) withDefaults() browserProbe {
	if p.goos == "" {
		p.goos = runtime.GOOS
	}
	if p.getenv == nil {
		p.getenv = os.Getenv
	}
	if p.stat == nil {
		p.stat = os.Stat
	}
	if p.readDir == nil {
		p.readDir = os.ReadDir
	}
	if p.lookPath == nil {
		p.lookPath = exec.LookPath
	}
	return p
}

// isExecutableFile reports whether path resolves to an existing non-directory
// entry according to the probe's stat function.
func (p browserProbe) isExecutableFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := p.stat(path)
	return err == nil && info != nil && !info.IsDir()
}

// detectBrowser searches for a locally installed Chrome, Edge, or Chromium
// executable. It returns an empty string and an explanatory error when no
// candidate is found.
func detectBrowser(p browserProbe) (string, error) {
	p = p.withDefaults()
	var found string
	switch p.goos {
	case "windows":
		found = p.detectWindowsBrowser()
	case "darwin":
		found = p.detectDarwinBrowser()
	default:
		found = p.detectPathBrowser()
	}
	if found != "" {
		return found, nil
	}
	return "", errors.New(`no local Chrome/Edge/Chromium executable detected; install Chrome, Edge, or Chromium, or specify the executable path with -chromium or the CHROMIUM_PATH environment variable`)
}

func (p browserProbe) detectWindowsBrowser() string {
	programFiles := strings.TrimSpace(p.getenv("ProgramFiles"))
	if programFiles == "" {
		programFiles = `C:\Program Files`
	}
	programFilesX86 := strings.TrimSpace(p.getenv("ProgramFiles(x86)"))
	if programFilesX86 == "" {
		programFilesX86 = `C:\Program Files (x86)`
	}
	localAppData := strings.TrimSpace(p.getenv("LocalAppData"))

	candidates := []string{
		joinWindowsPath(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
		joinWindowsPath(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
	}
	if localAppData != "" {
		candidates = append(candidates, joinWindowsPath(localAppData, "Google", "Chrome", "Application", "chrome.exe"))
	}
	candidates = append(candidates,
		joinWindowsPath(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
		joinWindowsPath(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
	)
	if localAppData != "" {
		candidates = append(candidates, joinWindowsPath(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	candidates = append(candidates,
		joinWindowsPath(programFiles, "Chromium", "Application", "chrome.exe"),
		joinWindowsPath(programFilesX86, "Chromium", "Application", "chrome.exe"),
	)
	if localAppData != "" {
		candidates = append(candidates, joinWindowsPath(localAppData, "Chromium", "Application", "chrome.exe"))
	}

	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		if p.isExecutableFile(candidate) {
			return candidate
		}
	}

	for _, base := range []string{
		joinWindowsPath(programFiles, "Microsoft", "EdgeCore"),
		joinWindowsPath(programFilesX86, "Microsoft", "EdgeCore"),
	} {
		if candidate := p.findVersionedEdge(base); candidate != "" {
			return candidate
		}
	}

	for _, name := range []string{"chrome.exe", "msedge.exe", "chromium.exe"} {
		if candidate, err := p.lookPath(name); err == nil && p.isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

// findVersionedEdge scans EdgeCore version directories, preferring the highest
// version name first, and returns the first directory containing msedge.exe.
func (p browserProbe) findVersionedEdge(base string) string {
	entries, err := p.readDir(base)
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry != nil && entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		return versionNameGreater(names[i], names[j])
	})
	for _, name := range names {
		candidate := joinWindowsPath(base, name, "msedge.exe")
		if p.isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func (p browserProbe) detectDarwinBrowser() string {
	for _, candidate := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	} {
		if p.isExecutableFile(candidate) {
			return candidate
		}
	}
	return p.detectPathBrowser()
}

func (p browserProbe) detectPathBrowser() string {
	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
		if candidate, err := p.lookPath(name); err == nil && p.isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func joinWindowsPath(base string, parts ...string) string {
	result := strings.TrimRight(base, `\/`)
	for _, part := range parts {
		part = strings.Trim(part, `\/`)
		if part == "" {
			continue
		}
		result += `\` + part
	}
	return result
}

func versionNameGreater(a, b string) bool {
	left, okLeft := parseVersionParts(a)
	right, okRight := parseVersionParts(b)
	if okLeft && okRight {
		length := len(left)
		if len(right) > length {
			length = len(right)
		}
		for i := 0; i < length; i++ {
			var l, r int
			if i < len(left) {
				l = left[i]
			}
			if i < len(right) {
				r = right[i]
			}
			if l != r {
				return l > r
			}
		}
	}
	return a > b
}

func parseVersionParts(name string) ([]int, bool) {
	if name == "" {
		return nil, false
	}
	parts := strings.Split(name, ".")
	values := make([]int, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, false
		}
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

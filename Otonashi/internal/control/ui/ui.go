// Package ui embeds the built-in control plane's static front end.
//
// The assets are deliberately plain HTML, CSS and JavaScript compiled into the
// Otonashi binary. There is no Node build, no package manager and no runtime
// CDN: a control-plane binary carries exactly the bytes served here.
package ui

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
)

//go:embed assets
var embedded embed.FS

// Asset is one immutable embedded file plus the metadata the HTTP layer needs.
type Asset struct {
	Name        string
	Body        []byte
	ContentType string
	ETag        string
}

var assets = mustLoad()

// Index returns the single-page shell.
func Index() Asset { return assets["index.html"] }

// AssetByName returns a flat asset name such as "app.css". Names containing a
// slash or traversal segment are rejected; the HTTP handler never maps a
// request path directly onto the filesystem.
func AssetByName(name string) (Asset, bool) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return Asset{}, false
	}
	asset, ok := assets[name]
	return asset, ok
}

func mustLoad() map[string]Asset {
	entries, err := embedded.ReadDir("assets")
	if err != nil {
		panic(fmt.Sprintf("control ui: read embedded assets: %v", err))
	}
	loaded := make(map[string]Asset, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if path.Base(name) != name {
			panic("control ui: nested assets are not supported")
		}
		body, err := embedded.ReadFile("assets/" + name)
		if err != nil {
			panic(fmt.Sprintf("control ui: read %s: %v", name, err))
		}
		sum := sha256.Sum256(body)
		loaded[name] = Asset{
			Name:        name,
			Body:        body,
			ContentType: contentType(name),
			ETag:        `"` + hex.EncodeToString(sum[:12]) + `"`,
		}
	}
	for _, required := range []string{
		"index.html",
		"app.css",
		"app.js",
		"app-core.js",
		"app-modals.js",
		"app-view-overview.js",
		"app-view-plugins.js",
		"app-view-help.js",
		"app-view-logs.js",
		"app-view-diagnostics.js",
		"app-view-system.js",
		"favicon.svg",
		"control-bg.webp",
	} {
		if _, ok := loaded[required]; !ok {
			panic("control ui: missing embedded asset " + required)
		}
	}
	return loaded
}

func contentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	default:
		return "application/octet-stream"
	}
}

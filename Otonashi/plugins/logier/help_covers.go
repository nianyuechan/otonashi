package logier

// help_covers.go resolves one 32 px cover per PluginID without opening a
// network path. The precedence is fixed: an explicit local override from
// logier.help's plugin_covers map, then a build-time embedded file under
// assets/covers, then the existing help-icon.png sprite. Every failure is a
// fallback, never an empty icon or a broken card.
//
// The cover bytes live inside the rendered HTML as a data: URI. helpImageKey
// hashes the finished HTML, so replacing a cover naturally invalidates the
// cached PNG without a separate version counter.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	helpCoverMaxBytes     = 512 << 10
	helpCoverMaxDimension = 2048
	helpCoverReadTimeout  = 250 * time.Millisecond
	helpCoverCacheTTL     = time.Minute
	helpLocalCoverLimit   = 64 // 512 KiB per input, at most ~43 MiB of base64.
)

// helpEmbeddedPluginCovers is built once from the //go:embed directory. It is a
// variable rather than a function so package tests can inject a fixture without
// writing an image into the repository.
var helpEmbeddedPluginCovers = loadHelpEmbeddedCovers(helpCoverAssets)

type helpCoverLocalEntry struct {
	modTime time.Time
	size    int64
	dataURI string
	reason  string
	checked time.Time
}

type helpCoverResolver struct {
	logger   *slog.Logger
	embedded map[string]string

	mu     sync.Mutex
	order  *lruIndex
	local  map[string]helpCoverLocalEntry
	warned map[string]time.Time
	now    func() time.Time
}

func newHelpCoverResolver(logger *slog.Logger) *helpCoverResolver {
	return &helpCoverResolver{
		logger:   logger,
		embedded: helpEmbeddedPluginCovers,
		local:    make(map[string]helpCoverLocalEntry),
		order:    newLRUIndex(helpLocalCoverLimit),
		warned:   make(map[string]time.Time),
		now:      time.Now,
	}
}

// loadHelpEmbeddedCovers indexes assets/covers by the filename stem, which is
// the PluginID. README.md and unknown extensions are deliberately ignored.
func loadHelpEmbeddedCovers(fsys fs.FS) map[string]string {
	covers := make(map[string]string)
	entries, err := fs.ReadDir(fsys, "assets/covers")
	if err != nil {
		return covers
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		mime, ok := helpEmbeddedCoverMIME(name)
		if !ok {
			continue
		}
		data, err := fs.ReadFile(fsys, "assets/covers/"+name)
		if err != nil || len(data) == 0 || len(data) > helpCoverMaxBytes {
			continue
		}
		if mime != "image/svg+xml" {
			if err := validateHelpRasterCover(data); err != nil {
				continue
			}
		}
		covers[strings.TrimSuffix(name, filepath.Ext(name))] = helpCoverDataURI(data, mime)
	}
	return covers
}

func helpEmbeddedCoverMIME(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".webp":
		return "image/webp", true
	case ".svg":
		return "image/svg+xml", true
	default:
		return "", false
	}
}

func helpLocalCoverExtension(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		return true
	default:
		return false
	}
}

func helpCoverDataURI(data []byte, mime string) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func validateHelpRasterCover(data []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if config.Width <= 0 || config.Height <= 0 ||
		config.Width > helpCoverMaxDimension || config.Height > helpCoverMaxDimension {
		return fmt.Errorf("cover dimensions %dx%d exceed the 2048 px bound", config.Width, config.Height)
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return err
	}
	if format != "png" && format != "jpeg" && format != "webp" {
		return fmt.Errorf("cover format %q is not a supported raster image", format)
	}
	return nil
}

func helpRasterMIME(format string) string {
	switch format {
	case "png":
		return "image/png"
	case "jpeg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	default:
		return ""
	}
}

// helpCoverOverrides reads the help plugin's own config view. The control plane
// declares plugin_covers as a list of pluginID=path entries, while existing
// YAML files may still contain the legacy map form; both shapes resolve to the
// same overrides map. Invalid entries are ignored individually so one bad value
// cannot disable every cover.
func helpCoverOverrides(view sdk.ConfigView) map[string]string {
	if view == nil {
		return nil
	}
	raw, ok := view.Get("plugin_covers")
	if !ok {
		return nil
	}
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	switch typed := payload.(type) {
	case map[string]any:
		return helpCoverMapOverrides(typed)
	case []any:
		return helpCoverListOverrides(typed)
	default:
		return nil
	}
}

func helpCoverMapOverrides(values map[string]any) map[string]string {
	overrides := make(map[string]string, len(values))
	for pluginID, value := range values {
		pluginID = strings.TrimSpace(pluginID)
		text, ok := value.(string)
		if !ok {
			continue
		}
		text = strings.TrimSpace(text)
		if pluginID == "" || text == "" {
			continue
		}
		overrides[pluginID] = text
	}
	return overrides
}

func helpCoverListOverrides(values []any) map[string]string {
	overrides := make(map[string]string, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok {
			continue
		}
		pluginID, rawPath, ok := strings.Cut(text, "=")
		if !ok {
			continue
		}
		pluginID = strings.TrimSpace(pluginID)
		rawPath = strings.TrimSpace(rawPath)
		if pluginID == "" || rawPath == "" {
			continue
		}
		// Later duplicate entries win, matching map assignment semantics.
		overrides[pluginID] = rawPath
	}
	return overrides
}

func (p *helpPlugin) coverURI(ctx context.Context, pluginID string, overrides map[string]string) template.URL {
	if p == nil || p.covers == nil {
		return ""
	}
	return p.covers.resolve(ctx, pluginID, overrides)
}

func (p *helpPlugin) applyCoverURIs(ctx context.Context, view sdk.ConfigView, pages []helpCardData) {
	if p == nil || p.covers == nil || len(pages) == 0 {
		return
	}
	overrides := helpCoverOverrides(view)
	for pageIndex := range pages {
		for groupIndex := range pages[pageIndex].Groups {
			items := pages[pageIndex].Groups[groupIndex].Items
			for itemIndex := range items {
				items[itemIndex].IconURI = p.coverURI(ctx, items[itemIndex].PluginID, overrides)
			}
		}
	}
}

func (r *helpCoverResolver) resolve(ctx context.Context, pluginID string, overrides map[string]string) template.URL {
	pluginID = strings.TrimSpace(pluginID)
	if r == nil || pluginID == "" {
		return ""
	}
	if raw, ok := overrides[pluginID]; ok {
		dataURI, reason, fresh := r.resolveLocal(ctx, pluginID, raw)
		if dataURI != "" {
			return template.URL(dataURI)
		}
		if fresh {
			r.warn(pluginID, reason)
		}
	}
	if dataURI, ok := r.embedded[pluginID]; ok && dataURI != "" {
		return template.URL(dataURI)
	}
	return ""
}

func (r *helpCoverResolver) resolveLocal(ctx context.Context, pluginID, raw string) (string, string, bool) {
	path, reason := helpCoverLocalPath(raw)
	if reason != "" {
		return "", reason, true
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", helpCoverReason(err), true
	}
	if info.IsDir() || !helpLocalCoverExtension(path) {
		return "", "本地封面不是受支持的图片", true
	}
	if info.Size() <= 0 || info.Size() > helpCoverMaxBytes {
		return "", "本地封面超过 512 KiB", true
	}

	now := r.now()
	r.mu.Lock()
	cached, ok := r.local[path]
	if ok {
		r.order.touch(path)
	}
	r.mu.Unlock()
	if ok && cached.modTime.Equal(info.ModTime()) && cached.size == info.Size() &&
		now.Sub(cached.checked) < helpCoverCacheTTL {
		return cached.dataURI, cached.reason, false
	}

	data, err := readHelpCoverFile(ctx, path)
	if err != nil {
		reason := helpCoverReason(err)
		r.storeLocal(path, info.ModTime(), info.Size(), "", reason, now)
		return "", reason, true
	}
	if len(data) == 0 || len(data) > helpCoverMaxBytes {
		reason := "本地封面超过 512 KiB"
		r.storeLocal(path, info.ModTime(), info.Size(), "", reason, now)
		return "", reason, true
	}
	if err := validateHelpRasterCover(data); err != nil {
		reason := "本地封面不是有效图片"
		r.storeLocal(path, info.ModTime(), info.Size(), "", reason, now)
		return "", reason, true
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		reason := "本地封面不是有效图片"
		r.storeLocal(path, info.ModTime(), info.Size(), "", reason, now)
		return "", reason, true
	}
	mime := helpRasterMIME(format)
	if mime == "" || config.Width > helpCoverMaxDimension || config.Height > helpCoverMaxDimension {
		reason := "本地封面尺寸超出 2048 px"
		r.storeLocal(path, info.ModTime(), info.Size(), "", reason, now)
		return "", reason, true
	}
	dataURI := helpCoverDataURI(data, mime)
	r.storeLocal(path, info.ModTime(), info.Size(), dataURI, "", now)
	return dataURI, "", true
}

func (r *helpCoverResolver) storeLocal(path string, modTime time.Time, size int64, dataURI, reason string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, entry := range r.local {
		if now.Sub(entry.checked) >= helpCoverCacheTTL {
			delete(r.local, key)
			r.order.remove(key)
		}
	}
	r.order.add(path)
	if r.order.len() > helpLocalCoverLimit {
		victim, _ := r.order.front()
		r.order.remove(victim)
		delete(r.local, victim)
	}
	r.local[path] = helpCoverLocalEntry{
		modTime: modTime,
		size:    size,
		dataURI: dataURI,
		reason:  reason,
		checked: now,
	}
}

func (r *helpCoverResolver) warn(pluginID, reason string) {
	if r.logger == nil || reason == "" {
		return
	}
	key := pluginID + "\x00" + reason
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	r.mu.Lock()
	if last, ok := r.warned[key]; ok && now.Sub(last) < helpCoverCacheTTL {
		r.mu.Unlock()
		return
	}
	r.warned[key] = now
	r.mu.Unlock()
	// Deliberately no path, URL, query string or image bytes: only the plugin id
	// and a fixed reason may reach the log.
	r.logger.Warn("帮助卡封面已回落", "plugin", pluginID, "reason", reason)
}

func helpCoverLocalPath(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "本地封面路径为空"
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(trimmed, "://") || strings.HasPrefix(lower, "file:") {
		return "", "远程封面未启用"
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, `//`) {
		return "", "本地封面不支持 UNC 或设备路径"
	}
	path := filepath.Clean(trimmed)
	if path == "." || path == "" {
		return "", "本地封面路径无效"
	}
	if !filepath.IsAbs(path) {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return "", "本地封面路径无效"
		}
		path = absolute
	}
	return path, ""
}

func readHelpCoverFile(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	child, cancel := context.WithTimeout(ctx, helpCoverReadTimeout)
	defer cancel()

	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		file, err := os.Open(path)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, helpCoverMaxBytes+1))
		done <- result{data: data, err: err}
	}()

	select {
	case <-child.Done():
		return nil, child.Err()
	case value := <-done:
		return value.data, value.err
	}
}

func helpCoverReason(err error) string {
	switch {
	case err == nil:
		return ""
	case err == context.DeadlineExceeded:
		return "本地封面读取超时"
	case os.IsNotExist(err):
		return "本地封面不存在"
	case os.IsPermission(err):
		return "本地封面不可读"
	default:
		return "本地封面不可用"
	}
}

package profile

import (
	"bytes"
	"container/list"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	maxNativeAssetBytes       = 2 << 20
	nativeAssetCacheMaxItems  = 64
	nativeAssetCacheMaxBytes  = 24 << 20
	nativeAssetCacheTTL       = 30 * time.Minute
	nativeAssetMaxDimension   = 1400
	nativeAssetMaxSourcePixel = 48 << 20
)

type nativeAssetEntry struct {
	key       string
	uri       string
	expiresAt time.Time
	element   *list.Element
}

// nativeAssetCache is a small path-keyed LRU. Entries store only public image
// bytes encoded as data URIs; no player data or account identity enters the key.
type nativeAssetCache struct {
	mu      sync.Mutex
	entries map[string]*nativeAssetEntry
	lru     *list.List
	bytes   int
}

func newNativeAssetCache() *nativeAssetCache {
	return &nativeAssetCache{entries: map[string]*nativeAssetEntry{}, lru: list.New()}
}

func (c *nativeAssetCache) URI(resourceRoot, ref string) (string, error) {
	cacheKey, err := nativeAssetCacheKey(resourceRoot, ref)
	if err != nil {
		return "", err
	}
	if cached, ok := c.get(cacheKey); ok {
		return cached, nil
	}
	path, err := nativeAssetPath(resourceRoot, ref)
	if err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("native image is not a regular file")
	}
	if info.Size() <= 0 || info.Size() > maxNativeAssetBytes {
		return "", fmt.Errorf("native image size %d exceeds the %d byte budget", info.Size(), maxNativeAssetBytes)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxNativeAssetBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) == 0 || len(content) > maxNativeAssetBytes {
		return "", errors.New("native image exceeds the byte budget")
	}
	mime := "image/webp"
	if strings.EqualFold(filepath.Ext(path), ".png") {
		mime = "image/png"
	}
	content, mime = optimizeNativeAsset(content, mime)
	uri := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(content)
	c.set(cacheKey, uri)
	return uri, nil
}

// optimizeNativeAsset bounds the embedded illustration width/height to 1400px.
// It keeps alpha and only adopts the re-encode when the result is smaller, so
// already-small WebP portraits and lossless PNG faces pass through untouched.
func optimizeNativeAsset(content []byte, mime string) ([]byte, string) {
	config, _, err := image.DecodeConfig(bytes.NewReader(content))
	if err != nil || config.Width <= 0 || config.Height <= 0 {
		return content, mime
	}
	if config.Width <= nativeAssetMaxDimension && config.Height <= nativeAssetMaxDimension {
		return content, mime
	}
	if config.Width*config.Height > nativeAssetMaxSourcePixel {
		return content, mime
	}
	source, _, err := image.Decode(bytes.NewReader(content))
	if err != nil {
		return content, mime
	}
	width, height := config.Width, config.Height
	scale := float64(nativeAssetMaxDimension) / float64(width)
	if height > width {
		scale = float64(nativeAssetMaxDimension) / float64(height)
	}
	targetWidth := int(float64(width)*scale + 0.5)
	targetHeight := int(float64(height)*scale + 0.5)
	if targetWidth < 1 {
		targetWidth = 1
	}
	if targetHeight < 1 {
		targetHeight = 1
	}
	target := image.NewNRGBA(image.Rect(0, 0, targetWidth, targetHeight))
	xdraw.CatmullRom.Scale(target, target.Bounds(), source, source.Bounds(), xdraw.Over, nil)
	var encoded bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := encoder.Encode(&encoded, target); err != nil {
		return content, mime
	}
	if encoded.Len() == 0 || encoded.Len() >= len(content) {
		return content, mime
	}
	return encoded.Bytes(), "image/png"
}

func nativeAssetCacheKey(resourceRoot, ref string) (string, error) {
	clean, err := nativeAssetReference(ref)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources"))
	if err != nil {
		return "", err
	}
	return root + "|" + clean, nil
}

func nativeAssetReference(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsAny(ref, "?#\x00") || strings.Contains(ref, "://") {
		return "", fmt.Errorf("invalid native image reference %q", ref)
	}
	decoded, err := url.PathUnescape(ref)
	if err != nil {
		return "", fmt.Errorf("decode native image reference: %w", err)
	}
	decoded = strings.ReplaceAll(decoded, "\\", "/")
	for _, segment := range strings.Split(decoded, "/") {
		if segment == ".." {
			return "", errors.New("native image path traversal is rejected")
		}
	}
	clean := strings.TrimLeft(decoded, "/")
	if clean == "" || filepath.IsAbs(filepath.FromSlash(clean)) || filepath.VolumeName(filepath.FromSlash(clean)) != "" {
		return "", errors.New("native image must be relative to the resource root")
	}
	extension := strings.ToLower(filepath.Ext(filepath.FromSlash(clean)))
	if extension != ".webp" && extension != ".png" {
		return "", fmt.Errorf("native image extension %q is not allowed", extension)
	}
	return clean, nil
}

func nativeAssetPath(resourceRoot, ref string) (string, error) {
	clean, err := nativeAssetReference(ref)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(filepath.Join(resourceRoot, "plugins", "miao-plugin", "resources"))
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	candidate, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(clean)))
	if err != nil {
		return "", err
	}
	candidate, err = filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("native image escapes the resource root")
	}
	return candidate, nil
}

func (c *nativeAssetCache) get(path string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[path]
	if !ok {
		return "", false
	}
	if time.Now().After(entry.expiresAt) {
		c.removeLocked(entry)
		return "", false
	}
	c.lru.MoveToFront(entry.element)
	return entry.uri, true
}

func (c *nativeAssetCache) set(path, uri string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[path]; ok {
		c.removeLocked(existing)
	}
	if len(uri) > nativeAssetCacheMaxBytes {
		return
	}
	entry := &nativeAssetEntry{key: path, uri: uri, expiresAt: time.Now().Add(nativeAssetCacheTTL)}
	entry.element = c.lru.PushFront(path)
	c.entries[path] = entry
	c.bytes += len(uri)
	for len(c.entries) > nativeAssetCacheMaxItems || c.bytes > nativeAssetCacheMaxBytes {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.removeLocked(c.entries[oldest.Value.(string)])
	}
}

func (c *nativeAssetCache) removeLocked(entry *nativeAssetEntry) {
	if entry == nil {
		return
	}
	delete(c.entries, entry.key)
	c.bytes -= len(entry.uri)
	if entry.element != nil {
		c.lru.Remove(entry.element)
	}
}

func (c *nativeAssetCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*nativeAssetEntry{}
	c.lru.Init()
	c.bytes = 0
}

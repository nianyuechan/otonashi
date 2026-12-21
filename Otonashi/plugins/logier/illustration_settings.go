package logier

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// illustrationSettings is the per-account view of the shared settings block.
type illustrationSettings struct {
	LocalPaths    []string
	LocalDir      string
	LocalDirSet   bool
	RemoteSources []string
	// pluginRemote marks entries that came from illustration_urls and must be
	// downloaded and resized through pluginkit. The legacy sources list keeps
	// logier's existing validated HTTP path.
	pluginRemote  map[string]bool
	RemoteEnabled bool
	// RemoteFirst marks the new illustration_urls mode: when enabled, a live
	// remote request is attempted before the local gallery, then local images are
	// the fallback. Legacy remote_enabled+sources keep the old local-first path.
	RemoteFirst  bool
	AllowPrivate bool
	// BatchInterval overrides the 48h remote batch rotation. Zero means the
	// default; values are clamped by normalizeIllustrationBatchInterval.
	BatchInterval time.Duration
	AvatarEnabled bool
	AvatarSource  string
}

// localPaths merges the default/custom gallery directory with explicitly
// configured files. The directory is resolved once per lookup; a missing
// directory simply contributes no pictures.
func (s illustrationSettings) localPaths(defaultDir string) []string {
	dir := defaultDir
	if s.LocalDirSet {
		dir = s.LocalDir
	}
	if strings.TrimSpace(dir) == "" {
		return s.LocalPaths
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return s.LocalPaths
	}
	clean := filepath.Clean(absolute)
	if !illustrationLocalPathAllowed(clean) {
		return s.LocalPaths
	}
	paths := make([]string, 0, len(s.LocalPaths)+1)
	paths = append(paths, clean)
	for _, path := range s.LocalPaths {
		if path != clean {
			paths = append(paths, path)
		}
	}
	return paths
}

func (s illustrationSettings) usesPluginRemote(source string) bool {
	return s.pluginRemote[source]
}

func illustrationSettingsFrom(view sdk.ConfigView) illustrationSettings {
	if view == nil {
		return illustrationSettings{}
	}
	var settings illustrationSettings
	if raw, ok := view.Get("illustration_dir"); ok {
		var dir string
		if err := json.Unmarshal(raw, &dir); err == nil {
			settings.LocalDir = strings.TrimSpace(dir)
			settings.LocalDirSet = true
		}
	}
	if raw, ok := view.Get("sources"); ok {
		for _, entry := range illustrationStringList(raw) {
			trimmed := strings.TrimSpace(entry)
			if trimmed == "" {
				continue
			}
			if isIllustrationRemoteSource(trimmed) {
				if len(settings.RemoteSources) < illustrationMaxSources {
					settings.RemoteSources = append(settings.RemoteSources, trimmed)
				}
				continue
			}
			if len(settings.LocalPaths) < illustrationMaxLocalPaths && illustrationLocalPathAllowed(trimmed) {
				settings.LocalPaths = append(settings.LocalPaths, filepath.Clean(trimmed))
			}
		}
	}
	if raw, ok := view.Get("illustration_urls"); ok {
		for _, entry := range illustrationStringList(raw) {
			trimmed := strings.TrimSpace(entry)
			if !isIllustrationRemoteSource(trimmed) {
				continue
			}
			if len(settings.RemoteSources) >= illustrationMaxSources {
				break
			}
			duplicate := false
			for _, existing := range settings.RemoteSources {
				if existing == trimmed {
					duplicate = true
					break
				}
			}
			if !duplicate {
				if settings.pluginRemote == nil {
					settings.pluginRemote = make(map[string]bool)
				}
				settings.RemoteSources = append(settings.RemoteSources, trimmed)
				settings.pluginRemote[trimmed] = true
			}
		}
	}
	if raw, ok := view.Get("remote_illustration_enabled"); ok {
		if value, valid := illustrationBool(raw); valid {
			settings.RemoteEnabled = value
			settings.RemoteFirst = value
		}
	} else if raw, ok := view.Get("remote_enabled"); ok {
		if value, valid := illustrationBool(raw); valid {
			settings.RemoteEnabled = value
		}
	}
	if raw, ok := view.Get("allow_private_hosts"); ok {
		if value, valid := illustrationBool(raw); valid {
			settings.AllowPrivate = value
		}
	}
	if raw, ok := view.Get("remote_batch_interval"); ok {
		settings.BatchInterval = illustrationBatchInterval(raw)
	}
	if raw, ok := view.Get("avatar_enabled"); ok {
		if value, valid := illustrationBool(raw); valid {
			settings.AvatarEnabled = value
		}
	}
	if raw, ok := view.Get("avatar_source"); ok {
		var source string
		if err := json.Unmarshal(raw, &source); err == nil {
			settings.AvatarSource = strings.TrimSpace(source)
		}
	}
	return settings
}

// illustrationAllowedSources hashes the configured sources once per call. The
// cache never compares URLs, so a query string never becomes part of a key.
func illustrationAllowedSources(sources []string) map[string]bool {
	allowed := make(map[string]bool, len(sources))
	for _, source := range sources {
		allowed[illustrationSourceKey(source)] = true
	}
	return allowed
}

func illustrationStringList(raw json.RawMessage) []string {
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}
	}
	return nil
}

func illustrationBool(raw json.RawMessage) (bool, bool) {
	var value bool
	if err := json.Unmarshal(raw, &value); err == nil {
		return value, true
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "yes", "on", "1":
			return true, true
		case "false", "no", "off", "0":
			return false, true
		}
	}
	return false, false
}

// illustrationBatchInterval accepts a Go duration string ("48h", "90m") or a
// JSON number of seconds. Invalid values return zero so the caller falls back to
// the 48h default instead of silently disabling rotation.
func illustrationBatchInterval(raw json.RawMessage) time.Duration {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		text = strings.TrimSpace(text)
		duration, err := time.ParseDuration(text)
		if err == nil {
			return duration
		}
		// The control plane stores this field as a JSON string, while older YAML
		// may use a number of seconds. Accept a numeric string too so editing the
		// form does not silently fall back to the 48h default.
		if seconds, err := strconv.ParseFloat(text, 64); err == nil && seconds > 0 {
			return time.Duration(seconds * float64(time.Second))
		}
		return 0
	}
	var seconds float64
	if err := json.Unmarshal(raw, &seconds); err == nil && seconds > 0 {
		return time.Duration(seconds * float64(time.Second))
	}
	return 0
}

func isIllustrationRemoteSource(source string) bool {
	lower := strings.ToLower(source)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// illustrationLocalPathAllowed accepts only absolute, non-UNC local paths. A
// relative path is rejected instead of being resolved against the process
// working directory, which would silently read an unintended file.
func illustrationLocalPathAllowed(path string) bool {
	if strings.ContainsRune(path, 0) {
		return false
	}
	if strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return false
	}
	return filepath.IsAbs(path)
}

// illustrationSourceKey hashes one source URL. Logs and diagnostics use the
// host; this key is only a cache/flight identifier.
func illustrationSourceKey(source string) string {
	return illustrationKey([]byte(source))
}

// illustrationSourceLabel returns only the host for diagnostics; a full URL can
// carry tokens or query parameters and must never reach a log or a card.
func illustrationSourceLabel(source string) string {
	parsed, err := url.Parse(source)
	if err != nil || parsed.Host == "" {
		return "remote"
	}
	return parsed.Host
}

func illustrationFlightKey(sourceKey string, allowPrivate bool) string {
	if allowPrivate {
		return "private|" + sourceKey
	}
	return "public|" + sourceKey
}

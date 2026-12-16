package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"gopkg.in/yaml.v3"
)

// FileStore writes plugin settings back to the YAML file the application was
// started with. It never invents a filename: an empty path means every write
// fails with ErrNoConfigFile.
//
// The store serializes the read-modify-write cycle, so two concurrent saves for
// different plugins cannot drop each other's layer. It validates the complete
// resulting file with config.Load before replacing the original and keeps the
// previous bytes in <path>.bak.
type FileStore struct {
	path string
	mu   sync.Mutex
}

// NewFileStore returns a store for path. path may be empty; writes then report
// ErrNoConfigFile.
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Path returns the configured file path ("" when writes are disabled).
func (f *FileStore) Path() string {
	if f == nil {
		return ""
	}
	return f.path
}

// SavePluginLayers replaces one plugin's layers, validates the whole file,
// atomically swaps it in and then calls apply with the newly loaded settings
// map. apply failures restore the previous file bytes; the caller's settings
// registry is still on the old revision because pluginconfig.Registry.Replace
// publishes atomically.
func (f *FileStore) SavePluginLayers(
	ctx context.Context,
	pluginID string,
	layers pluginconfig.Layers,
	apply func(map[string]pluginconfig.Layers) (uint64, error),
) (uint64, error) {
	if f == nil || strings.TrimSpace(f.path) == "" {
		return 0, ErrNoConfigFile
	}
	if strings.TrimSpace(pluginID) == "" {
		return 0, errors.New("plugin id is required")
	}
	if apply == nil {
		return 0, errors.New("settings apply callback is required")
	}
	// Validate the submitted layers with the same JSON/group rules the loader
	// uses before touching YAML. Besides rejecting invalid selectors early, this
	// turns non-serializable Go values into an error instead of a yaml panic.
	if _, err := pluginconfig.New(map[string]pluginconfig.Layers{pluginID: layers}); err != nil {
		return 0, fmt.Errorf("invalid plugin settings: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	original, err := os.ReadFile(f.path)
	if err != nil {
		return 0, fmt.Errorf("read configuration: %w", withoutPath(err))
	}
	updated, err := replacePluginLayers(original, pluginID, layers)
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	tempName, err := writeTempFile(f.path, updated)
	if err != nil {
		return 0, fmt.Errorf("stage configuration: %w", withoutPath(err))
	}
	defer os.Remove(tempName)
	loaded, err := config.Load(tempName)
	if err != nil {
		return 0, fmt.Errorf("configuration refused: %w", withoutPath(err))
	}
	if err := writeFileAtomic(f.path+".bak", original); err != nil {
		return 0, fmt.Errorf("write configuration backup: %w", withoutPath(err))
	}
	if err := renameWithRetry(tempName, f.path); err != nil {
		return 0, fmt.Errorf("replace configuration: %w", withoutPath(err))
	}

	revision, err := apply(loaded.Plugins.Settings)
	if err != nil {
		return 0, f.restore(original, fmt.Errorf("apply plugin settings: %w", err))
	}
	return revision, nil
}

func (f *FileStore) restore(original []byte, cause error) error {
	if err := writeFileAtomic(f.path, original); err != nil {
		return errors.Join(cause, fmt.Errorf("restore configuration: %w", err))
	}
	return cause
}

// withoutPath keeps OS failure details (permission denied, disk full) while
// dropping the absolute filename. Control-plane errors may be returned by the
// API or written to logs, and neither may disclose a full local path.
func withoutPath(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err
	}
	return err
}

func writeTempFile(target string, data []byte) (string, error) {
	dir := filepath.Dir(target)
	file, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return "", err
	}
	name := file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(name)
	}
	if err := file.Chmod(0o600); err != nil {
		cleanup()
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return "", err
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

var renameRetryDelays = [...]time.Duration{
	25 * time.Millisecond,
	50 * time.Millisecond,
	100 * time.Millisecond,
}

// renameWithRetry swaps src into dst, retrying the transient Windows sharing
// and permission failures that antivirus or indexing services can cause. Any
// other error is returned immediately.
func renameWithRetry(src, dst string) error {
	return renameWithRetryFunc(src, dst, os.Rename, time.Sleep)
}

func renameWithRetryFunc(src, dst string, rename func(string, string) error, sleep func(time.Duration)) error {
	err := rename(src, dst)
	if err == nil || !isRetryableRenameError(err) {
		return err
	}
	for _, delay := range renameRetryDelays {
		sleep(delay)
		err = rename(src, dst)
		if err == nil || !isRetryableRenameError(err) {
			return err
		}
	}
	return err
}

func isRetryableRenameError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	// ERROR_ACCESS_DENIED, ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION.
	return errno == 5 || errno == 32 || errno == 33
}

func writeFileAtomic(target string, data []byte) error {
	name, err := writeTempFile(target, data)
	if err != nil {
		return err
	}
	if err := renameWithRetry(name, target); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// replacePluginLayers edits only plugins.settings.<pluginID> in the YAML node
// tree. Every other key, comment and value stays as the operator wrote it.
func replacePluginLayers(original []byte, pluginID string, layers pluginconfig.Layers) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(original, &document); err != nil {
		return nil, fmt.Errorf("parse configuration: %w", err)
	}
	if document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
		return nil, errors.New("configuration is empty")
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("configuration root must be a mapping")
	}
	plugins, err := ensureMapping(root, "plugins")
	if err != nil {
		return nil, err
	}
	settings, err := ensureMapping(plugins, "settings")
	if err != nil {
		return nil, err
	}
	value, keep, err := layersNode(layers)
	if err != nil {
		return nil, err
	}
	index := -1
	for i := 0; i+1 < len(settings.Content); i += 2 {
		if settings.Content[i].Value == pluginID {
			index = i
			break
		}
	}
	switch {
	case !keep && index >= 0:
		settings.Content = append(settings.Content[:index], settings.Content[index+2:]...)
	case !keep:
		// Nothing to remove.
	case index >= 0:
		previous := settings.Content[index+1]
		value.HeadComment = previous.HeadComment
		value.LineComment = previous.LineComment
		value.FootComment = previous.FootComment
		settings.Content[index+1] = value
	default:
		settings.Content = append(settings.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: pluginID}, value)
	}
	output, err := yaml.Marshal(&document)
	if err != nil {
		return nil, fmt.Errorf("serialize configuration: %w", err)
	}
	return output, nil
}

func ensureMapping(parent *yaml.Node, key string) (*yaml.Node, error) {
	for i := 0; i+1 < len(parent.Content); i += 2 {
		if parent.Content[i].Value != key {
			continue
		}
		value := parent.Content[i+1]
		switch {
		case value.Kind == yaml.MappingNode:
			return value, nil
		case value.Kind == yaml.ScalarNode && (value.Tag == "!!null" || value.Value == ""):
			replacement := &yaml.Node{Kind: yaml.MappingNode}
			parent.Content[i+1] = replacement
			return replacement, nil
		default:
			return nil, fmt.Errorf("%s must be a mapping", key)
		}
	}
	mapping := &yaml.Node{Kind: yaml.MappingNode}
	parent.Content = append(parent.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, mapping)
	return mapping, nil
}

func layersNode(layers pluginconfig.Layers) (*yaml.Node, bool, error) {
	mapping := &yaml.Node{Kind: yaml.MappingNode}
	fields := 0
	appendLayer := func(key string, value any, empty bool) error {
		if empty {
			return nil
		}
		encoded := &yaml.Node{}
		if err := encoded.Encode(value); err != nil {
			return fmt.Errorf("encode %s: %w", key, err)
		}
		mapping.Content = append(mapping.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, encoded)
		fields++
		return nil
	}
	if err := appendLayer("defaults", layers.Defaults, len(layers.Defaults) == 0); err != nil {
		return nil, false, err
	}
	if err := appendLayer("user", layers.User, len(layers.User) == 0); err != nil {
		return nil, false, err
	}
	if err := appendLayer("groups", layers.Groups, len(layers.Groups) == 0); err != nil {
		return nil, false, err
	}
	return mapping, fields > 0, nil
}

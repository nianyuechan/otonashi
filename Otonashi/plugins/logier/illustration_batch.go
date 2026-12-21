package logier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// batchBucket resolves <localDir>/.remote-batch/<policy-key>. The key hashes the
// effective remote source list together with allow_private_hosts, so an account
// that allowed a private host can never leave bytes in a bucket a public-only
// account will read.
func (p *illustrationProvider) batchBucket(settings illustrationSettings) (string, bool) {
	if !settings.RemoteFirst || !settings.RemoteEnabled || len(settings.RemoteSources) == 0 {
		return "", false
	}
	dir := p.localDir
	if settings.LocalDirSet {
		dir = settings.LocalDir
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", false
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	clean := filepath.Clean(absolute)
	if !illustrationLocalPathAllowed(clean) {
		return "", false
	}
	return filepath.Join(clean, illustrationRemoteBatchDirName, illustrationBatchPolicyKey(settings)), true
}

func illustrationBatchPolicyKey(settings illustrationSettings) string {
	hash := sha256.New()
	_, _ = hash.Write([]byte("otonashi.illustration.batch.v1\n"))
	if settings.AllowPrivate {
		_, _ = hash.Write([]byte("private=1\n"))
	} else {
		_, _ = hash.Write([]byte("private=0\n"))
	}
	for _, source := range settings.RemoteSources {
		if settings.usesPluginRemote(source) {
			_, _ = hash.Write([]byte("pluginkit:"))
		} else {
			_, _ = hash.Write([]byte("source:"))
		}
		_, _ = hash.Write([]byte(source))
		_, _ = hash.Write([]byte{'\n'})
	}
	return hex.EncodeToString(hash.Sum(nil))[:32]
}

func (p *illustrationProvider) batchImages(ctx context.Context, bucket string) []Illustration {
	if p.batchCache == nil {
		return nil
	}
	images, err := p.batchCache.load(ctx, "batch:"+bucket, func() ([]Illustration, error) {
		return loadIllustrationBatch(bucket)
	})
	if err != nil {
		return nil
	}
	return images
}

// illustrationBatchState is the in-memory view of one bucket manifest. The
// manifest itself is the durable timestamp; losing this map on restart simply
// re-reads it once.
type illustrationBatchState struct {
	bucket      string
	loaded      bool
	lastSuccess time.Time
	nextAttempt time.Time
}

func (s *illustrationBatchState) load(bucket string) {
	s.loaded = true
	manifest, err := readIllustrationBatchManifest(bucket)
	if err != nil || manifest == nil {
		return
	}
	if info, err := os.Stat(filepath.Join(bucket, manifest.Batch)); err != nil || !info.IsDir() {
		// A manifest whose batch directory vanished must not suppress a repair
		// for a whole interval.
		return
	}
	s.lastSuccess = manifest.Updated
}

// maybeBatchRefresh starts at most one detached batch refresh when the current
// policy is due. It is called on the request path but performs no network IO;
// the card is already being served from the old batch.
func (p *illustrationProvider) maybeBatchRefresh(settings illustrationSettings) {
	bucket, ok := p.batchBucket(settings)
	if !ok {
		return
	}
	interval := normalizeIllustrationBatchInterval(settings.BatchInterval)
	now := p.now()
	p.batchMu.Lock()
	state := p.batches[bucket]
	if state == nil {
		state = &illustrationBatchState{bucket: bucket}
		p.batches[bucket] = state
	}
	if !state.loaded {
		state.load(bucket)
	}
	if p.batchBusy || p.bgCtx.Err() != nil || now.Before(state.nextAttempt) {
		p.batchMu.Unlock()
		return
	}
	if !state.lastSuccess.IsZero() && now.Sub(state.lastSuccess) < interval {
		p.batchMu.Unlock()
		return
	}
	p.batchBusy = true
	exit := make(chan struct{})
	p.batchExit = exit
	p.batchMu.Unlock()

	// Register the worker under refillMu, the same lock Close uses to publish
	// closed/cancel: either the count is visible before Wait starts, or the new
	// worker observes closed and never starts.
	p.refillMu.Lock()
	if p.closed || p.bgCtx.Err() != nil {
		p.refillMu.Unlock()
		p.batchMu.Lock()
		p.batchBusy = false
		p.batchExit = nil
		close(exit)
		p.batchCond.Broadcast()
		p.batchMu.Unlock()
		return
	}
	p.bgWork.Add(1)
	p.refillMu.Unlock()

	go func() {
		defer p.bgWork.Done()
		defer func() {
			p.batchMu.Lock()
			p.batchBusy = false
			p.batchExit = nil
			close(exit)
			p.batchCond.Broadcast()
			p.batchMu.Unlock()
		}()
		err := p.refreshBatch(bucket, settings)
		finished := p.now()
		p.batchMu.Lock()
		if err != nil {
			state.nextAttempt = finished.Add(illustrationRemoteBatchRetry)
		} else {
			state.lastSuccess = finished
			state.nextAttempt = finished.Add(interval)
		}
		p.batchMu.Unlock()
		if err != nil && p.bgCtx.Err() == nil {
			p.logger.Warn("illustration batch refresh failed",
				"reason", illustrationErrorReason(err),
			)
		}
	}()
}

// refreshBatch downloads into a hidden staging directory and only publishes the
// new batch after at least one complete picture exists. A failed run removes the
// staging directory and leaves the live manifest untouched, so the previous
// batch keeps serving.
func (p *illustrationProvider) refreshBatch(bucket string, settings illustrationSettings) error {
	if err := os.MkdirAll(bucket, 0o700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(bucket, ".staging-")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(staging)
		}
	}()

	target := illustrationRemoteBatchTarget
	if len(settings.RemoteSources) > 1 && len(settings.RemoteSources) < target {
		// Several fixed URLs each contribute at most one picture. A single URL may
		// return a different picture per request, so it is allowed to fill the
		// whole batch.
		target = len(settings.RemoteSources)
	}
	if target < 1 {
		target = 1
	}
	if target > illustrationRemoteBatchMax {
		target = illustrationRemoteBatchMax
	}
	order := p.sourceOrder(settings.RemoteSources)
	attempts := target
	if len(order) == 1 {
		// A single random-image endpoint may return the same picture twice; a
		// bounded second pass still fills a useful batch without hammering it.
		attempts = target * 2
	}
	if attempts < len(order) {
		attempts = len(order)
	}
	if attempts > illustrationRemoteBatchMax*2 {
		attempts = illustrationRemoteBatchMax * 2
	}

	seen := make(map[string]bool)
	files := make([]string, 0, target)
	var total int64
	for attempt := 0; attempt < attempts && len(files) < target; attempt++ {
		if p.bgCtx.Err() != nil {
			return p.bgCtx.Err()
		}
		source := order[attempt%len(order)]
		viaPluginkit := settings.usesPluginRemote(source)
		policy := p.fetchPolicyKey(source, settings.AllowPrivate, viaPluginkit)
		if !p.backoff.available(policy) {
			continue
		}
		p.probes.mark(policy)
		image, err := p.fetchOne(p.bgCtx, source, settings.AllowPrivate, viaPluginkit)
		if err != nil {
			if p.bgCtx.Err() != nil {
				return p.bgCtx.Err()
			}
			p.backoff.fail(policy)
			p.logFailure(source, err)
			continue
		}
		p.backoff.success(policy)
		normalized, err := normalizeIllustrationJPEG(image)
		if err != nil {
			p.logFailure(source, err)
			continue
		}
		if seen[normalized.ID] {
			continue
		}
		if total+int64(len(normalized.Data)) > illustrationRemoteBatchBytes {
			break
		}
		name := fmt.Sprintf("%03d.jpg", len(files)+1)
		if err := os.WriteFile(filepath.Join(staging, name), normalized.Data, 0o600); err != nil {
			return err
		}
		seen[normalized.ID] = true
		files = append(files, name)
		total += int64(len(normalized.Data))
	}
	if len(files) == 0 {
		return errIllustrationUnavailable
	}

	batchName := fmt.Sprintf("batch-%d", p.now().UnixNano())
	final := filepath.Join(bucket, batchName)
	if err := os.Rename(staging, final); err != nil {
		return err
	}
	committed = true
	manifest := illustrationBatchManifest{
		Version: illustrationRemoteBatchVersion,
		Policy:  filepath.Base(bucket),
		Updated: p.now(),
		Batch:   batchName,
		Files:   files,
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		_ = os.RemoveAll(final)
		return err
	}
	if err := writeIllustrationBatchManifest(bucket, encoded); err != nil {
		_ = os.RemoveAll(final)
		return err
	}
	if p.batchCache != nil {
		p.batchCache.invalidate("batch:" + bucket)
	}
	cleanupIllustrationBatchDirs(bucket, batchName)
	return nil
}

type illustrationBatchManifest struct {
	Version int       `json:"version"`
	Policy  string    `json:"policy"`
	Updated time.Time `json:"updated"`
	Batch   string    `json:"batch"`
	Files   []string  `json:"files"`
}

func readIllustrationBatchManifest(bucket string) (*illustrationBatchManifest, error) {
	data, err := os.ReadFile(filepath.Join(bucket, illustrationRemoteBatchManifest))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var manifest illustrationBatchManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("%w: batch manifest", errIllustrationInvalid)
	}
	if manifest.Version != illustrationRemoteBatchVersion || manifest.Updated.IsZero() {
		return nil, errIllustrationInvalid
	}
	if manifest.Policy != filepath.Base(bucket) {
		return nil, errIllustrationInvalid
	}
	if manifest.Batch == "" || manifest.Batch != filepath.Base(manifest.Batch) || !strings.HasPrefix(manifest.Batch, "batch-") {
		return nil, errIllustrationInvalid
	}
	if len(manifest.Files) == 0 || len(manifest.Files) > illustrationRemoteBatchMax {
		return nil, errIllustrationInvalid
	}
	return &manifest, nil
}

func writeIllustrationBatchManifest(bucket string, encoded []byte) error {
	file, err := os.CreateTemp(bucket, ".state-*.json")
	if err != nil {
		return err
	}
	name := file.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := file.Write(encoded); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(bucket, illustrationRemoteBatchManifest))
}

// cleanupIllustrationBatchDirs removes staging leftovers and superseded batch
// directories. It never touches files outside the policy bucket, and therefore
// never touches the operator's gallery or its hand-placed 01..08.webp.
func cleanupIllustrationBatchDirs(bucket, current string) {
	entries, err := os.ReadDir(bucket)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == current {
			continue
		}
		if strings.HasPrefix(name, ".staging-") || strings.HasPrefix(name, "batch-") {
			_ = os.RemoveAll(filepath.Join(bucket, name))
		}
	}
}

// loadIllustrationBatch reads the live manifest and validates every referenced
// file again. A missing or malformed entry is skipped; when nothing usable is
// left the caller falls back to the gallery and the next refresh repairs it.
func loadIllustrationBatch(bucket string) ([]Illustration, error) {
	manifest, err := readIllustrationBatchManifest(bucket)
	if err != nil || manifest == nil {
		return nil, errIllustrationUnavailable
	}
	batchDir := filepath.Join(bucket, manifest.Batch)
	var images []Illustration
	var total int64
	for _, name := range manifest.Files {
		if len(images) >= illustrationRemoteBatchMax {
			break
		}
		if !illustrationBatchFileName(name) {
			continue
		}
		path := filepath.Join(batchDir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		image, err := loadIllustrationFile(path)
		if err != nil {
			continue
		}
		if total+int64(len(image.Data)) > illustrationRemoteBatchBytes {
			break
		}
		total += int64(len(image.Data))
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, errIllustrationUnavailable
	}
	return images, nil
}

func illustrationBatchFileName(name string) bool {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return false
	}
	return strings.EqualFold(filepath.Ext(name), ".jpg")
}

// normalizeIllustrationJPEG applies the same re-encoding as the inline card
// path before anything lands on disk: bounded width, bounded bytes, and a real
// decode so a corrupt download cannot poison a later restart.
func normalizeIllustrationJPEG(source Illustration) (Illustration, error) {
	if len(source.Data) == 0 {
		return Illustration{}, errIllustrationInvalid
	}
	decoded, _, err := image.Decode(bytes.NewReader(source.Data))
	if err != nil {
		return Illustration{}, fmt.Errorf("%w: batch decode", errIllustrationInvalid)
	}
	normalized := decoded
	if width := decoded.Bounds().Dx(); width > illustrationRemoteMaxWidth {
		normalized = scaleIllustration(decoded, float64(illustrationRemoteMaxWidth)/float64(width))
	}
	data, mime, err := encodeIllustrationJPEGWithin(normalized, illustrationMaxInlineBytes)
	if err != nil {
		return Illustration{}, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Illustration{}, fmt.Errorf("%w: batch header", errIllustrationInvalid)
	}
	return Illustration{
		Data:   data,
		MIME:   mime,
		Width:  config.Width,
		Height: config.Height,
		ID:     illustrationKey(data),
		Source: "local",
	}, nil
}

func normalizeIllustrationBatchInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return illustrationRemoteBatchInterval
	}
	if interval < illustrationRemoteBatchMinInterval {
		return illustrationRemoteBatchMinInterval
	}
	if interval > illustrationRemoteBatchMaxInterval {
		return illustrationRemoteBatchMaxInterval
	}
	return interval
}

// waitBatchRefresh blocks until the current detached batch refresh finished.
// Production never calls it; tests use it as a completion barrier.
func (p *illustrationProvider) waitBatchRefresh() {
	p.batchMu.Lock()
	for p.batchBusy {
		p.batchCond.Wait()
	}
	p.batchMu.Unlock()
}

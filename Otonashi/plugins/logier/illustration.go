package logier

// illustration.go holds the reusable card illustration provider. Otonashi
// keeps every source explicit:
//
//  1. remote sources, but only when remote_illustration_enabled is true and
//     illustration_urls/sources contain a URL;
//  2. local material from illustration_dir plus a still valid validated remote
//     cache, used both in local mode and as the remote-failure fallback;
//  3. an explicit real Default supplied by an embedding, if any.
//
// There is deliberately no self-drawn SVG/PNG fallback. When no real picture is
// available the provider returns an empty Illustration and the card renders only
// its theme gradient and journal frame. The provider never downloads unless a
// remote source is configured and explicitly enabled, so the default build stays
// fully offline. Remote images are validated with the illustration byte,
// side, pixel and decode budget (8192 side / 16M pixels, 1 MiB inline body) and
// are passed to go-render as inline data
// URIs; the renderer never needs network egress.
//
// Two 2026-11-18 review findings shape the remote path:
//
//   - One shared http.Transport let an account that allowed private hosts fill
//     the idle pool with a loopback connection another account then reused
//     without any dial (and therefore without any address check). Connection
//     reuse, single-flight merges and cached bytes are now keyed by the
//     effective network policy, and every cached entry remembers whether its
//     bytes arrived over a non-public peer.
//   - A warm cache pinned one picture for the whole TTL. The remote side now
//     keeps a small bounded pool (illustrationRemotePoolTarget) that a coalesced,
//     cancellable background refill tops up, so a group sees a handful of
//     pictures rotate without one download per command.
//
// 2026-12-03 separates "fetch now" from "serve now" for the remote-first mode:
// a validated on-disk batch (<localDir>/.remote-batch/<policy-key>/, refreshed
// every 48h by one detached worker) is merged with the hand-managed gallery and
// served immediately. A card never waits for t.mwm.moe; the synchronous fetch
// survives only when no local material exists at all.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// IllustrationConfigID is the plugin-settings namespace shared by every
	// card that needs an illustration. It is resolved per account and group, so
	// one account's sources are never borrowed by another.
	IllustrationConfigID = "logier.illustration"

	// illustrationMaxInlineBytes keeps the base64 data URI inside the renderer
	// request body budget (go-render defaults to 4 MiB). It is stricter than
	// sdk.MaxRenderImageBytes on purpose: that budget covers a sent image,
	// while this one is embedded in an HTML document.
	illustrationMaxInlineBytes = 1 << 20
	// illustrationOriginalMaxBytes bounds the unscaled bytes retained for
	// #查看原图. It matches the SDK send budget: a larger source is transcoded or
	// progressively reduced before it enters the message record.
	illustrationOriginalMaxBytes = sdk.MaxRenderImageBytes
	// cardPosterArtWidth is the paper width after the 14 px sheet gutter on both
	// sides. A wide poster foreground sizes itself from this width so the mask
	// feather ends exactly at the rendered picture edge.
	cardPosterArtWidth = 672
	// illustrationMaxSources bounds the per-request source list. Only the first
	// entries are considered, matching the original plugin's short lists.
	illustrationMaxSources = 8
	// illustrationMaxLocalPaths bounds how many local entries one settings
	// revision may declare.
	illustrationMaxLocalPaths = 4
	// illustrationMaxLocalImages and illustrationMaxLocalBytes bound one
	// configured path.
	illustrationMaxLocalImages = 16
	illustrationMaxLocalBytes  = 16 << 20
	// illustrationLocalTTL re-scans local entries so an operator can add or
	// replace material without restarting the process.
	illustrationLocalTTL = 5 * time.Minute
	// illustrationLocalCachePaths and illustrationLocalCacheBytes bound the
	// process-wide local snapshot cache, not one path. Four accounts may each
	// configure four directories; without a shared budget their snapshots would
	// add up to far more than one path's allowance.
	illustrationLocalCachePaths = 8
	illustrationLocalCacheBytes = 24 << 20
	// illustrationCacheEntries and illustrationCacheBytes bound the validated
	// remote-image cache (the random rotation pool). The byte budget counts the
	// card JPEG and the retained original together, so a full-resolution entry
	// cannot silently double the process footprint.
	illustrationCacheEntries     = 8
	illustrationCacheBytes       = 32 << 20
	illustrationCacheSourceLimit = 8
	// illustrationCacheTTL keeps a downloaded picture valid for a short while.
	// Once it expires the source is consulted again.
	illustrationCacheTTL = 10 * time.Minute
	// illustrationRemotePoolTarget is how many distinct pictures the remote
	// rotation aims for per policy/source set. A single random-image URL may
	// return a different picture on every request, so one source can fill the
	// whole pool; several fixed URLs each contribute one picture. Every picture
	// is a separate download, so the pool stays small.
	illustrationRemotePoolTarget = 3
	// illustrationRefillInterval is the shortest gap between two probes of one
	// source under one network policy. Together with illustrationBackoffWindow
	// it keeps a broken or duplicate-producing endpoint from being probed on
	// every command, while still letting a single random URL rotate inside the
	// ten-minute cache TTL.
	illustrationRefillInterval = 1 * time.Minute
	// illustrationRemoteBatch* describe the on-disk prefetch batch used by
	// remote-first mode. A request never waits for these downloads: the batch is
	// filled by one detached worker and swapped in atomically only after at
	// least one new picture passed validation. The bucket directory is keyed by
	// the effective source list plus allow_private_hosts, so an internal source
	// can never fill the bucket another account later reads.
	illustrationRemoteBatchTarget      = 10
	illustrationRemoteBatchMax         = 12
	illustrationRemoteBatchBytes       = 24 << 20
	illustrationRemoteBatchDirName     = ".remote-batch"
	illustrationRemoteBatchManifest    = "state.json"
	illustrationRemoteBatchVersion     = 1
	illustrationRemoteBatchInterval    = 48 * time.Hour
	illustrationRemoteBatchMinInterval = 1 * time.Hour
	illustrationRemoteBatchMaxInterval = 30 * 24 * time.Hour
	// illustrationRemoteBatchRetry is the backoff after a failed batch refresh.
	// The old batch keeps serving during the wait; a transient outage must not
	// turn into one download storm per card.
	illustrationRemoteBatchRetry = 15 * time.Minute
	// illustrationBatchCacheTTL keeps a loaded batch in memory between card
	// renders. A successful swap invalidates the entry immediately, so this TTL
	// only bounds idle memory and does not delay the day-to-day rotation.
	illustrationBatchCacheTTL = 12 * time.Hour
	illustrationAttemptLimit  = 64
	// illustrationFailureLimit bounds the live backoff entries. The map is
	// normally one entry per configured source, but policy-specific keys and
	// foreign settings revisions make a hard active-entry cap necessary.
	illustrationFailureLimit = 2*illustrationMaxSources + 4
	// illustrationFetchTimeout bounds one download including the body.
	illustrationFetchTimeout = 4 * time.Second
	// illustrationConnTimeout bounds one dial, and illustrationRedirectLimit
	// bounds a redirect chain.
	illustrationConnTimeout   = 2 * time.Second
	illustrationRedirectLimit = 2
	// illustrationBackoff skips a source that just failed, so one broken
	// endpoint cannot slow every following command.
	illustrationBackoffWindow = 30 * time.Second
	// illustrationMaxLocalDepth bounds directory traversal.
	illustrationMaxLocalDepth = 3
	// illustrationDefaultDir is scanned when the settings block does not name a
	// directory. It is resolved against the process working directory, so the
	// default deployment reads ./data/illustrations without any config edit.
	illustrationDefaultDir = "./data/illustrations"
	// illustrationLastTTL keeps the per-user rotation memory long enough to
	// avoid a same-day repeat without retaining user identifiers indefinitely.
	illustrationLastTTL = 7 * 24 * time.Hour
	// illustrationRemoteMaxWidth is the hero width used when a remote source is
	// resized through pluginkit before it becomes an inline JPEG. It matches the
	// 700 px poster so the card never upscales the downloaded picture.
	illustrationRemoteMaxWidth = 700
	// illustrationMaxSide and illustrationMaxPixels are the card-illustration
	// budgets. They must not reuse the stricter emoji limits: real photo
	// endpoints can return 8-11M pixel WebP files that are safe to decode, while
	// emoji output keeps its 4096/8Mi contract unchanged.
	illustrationMaxSide   = 8192
	illustrationMaxPixels = 16_000_000
	illustrationMaxFrames = 64
)

var (
	// errIllustrationInvalid marks a malformed or non-image body. Dimension
	// overruns use errIllustrationDimensions so logs can distinguish them.
	errIllustrationInvalid = fmt.Errorf("%w: illustration", errEmojiImageInvalid)
	// errIllustrationBlockedAddress marks a host resolved to a local, private,
	// link-local or otherwise non-public address.
	errIllustrationBlockedAddress = errors.New("logier.illustration: blocked address")
	// errIllustrationTooLarge marks a response or file over the inline budget.
	errIllustrationTooLarge = errors.New("logier.illustration: image too large")
	// errIllustrationDimensions marks an image whose side or pixel count exceeds
	// the illustration budget. It is deliberately separate from a malformed body
	// so logs can distinguish "too many pixels" from "not an image".
	errIllustrationDimensions = errors.New("logier.illustration: image dimensions exceed budget")
	// errIllustrationUnsupportedType marks a non-image content type.
	errIllustrationUnsupportedType = errors.New("logier.illustration: unsupported content type")
	// errIllustrationTooManyRedirects marks a redirect chain over the limit.
	errIllustrationTooManyRedirects = errors.New("logier.illustration: too many redirects")
	// errIllustrationUnsupportedSource marks a source entry that is neither an
	// absolute local path nor an http(s) URL.
	errIllustrationUnsupportedSource = errors.New("logier.illustration: unsupported source")
	// errIllustrationUnavailable means every remote/local source was empty or
	// failed; cards deliberately render a gradient-only hero in that case.
	errIllustrationUnavailable = errors.New("logier.illustration: no real picture available")
)

// Illustration is one validated card picture. Data is the inline, card-sized
// JPEG or source image. Original keeps the unscaled bytes used by #查看原图 when
// the source was a remote illustration; local material falls back to Data.
type Illustration struct {
	Data   []byte
	MIME   string
	Width  int
	Height int
	// Original is the unscaled image payload retained for #查看原图. It is always
	// a JPEG, PNG or GIF and never exceeds sdk.MaxRenderImageBytes. When it is
	// nil, OriginalImage falls back to Data.
	Original     []byte
	OriginalMIME string
	// ID is a stable, non-user-visible identifier used only to avoid repeating
	// the same picture for one account+user. It is the content hash for local and
	// remote material.
	ID string
	// Source is a diagnostic label (host or "local"); it is never a full URL and
	// never reaches a user-visible field.
	Source string
	// privateOnly marks a download that arrived over a non-public peer address.
	// It is provenance, not a rendered field: the cache refuses to hand such
	// bytes to an account that did not allow private hosts.
	privateOnly bool
}

// DataURI returns the inline representation understood by both the card
// templates and go-render's default egress policy.
func (i Illustration) DataURI() string {
	if len(i.Data) == 0 {
		return ""
	}
	return "data:" + i.MIME + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

// OriginalImage returns the unscaled payload and its MIME type. Older local and
// legacy-remote entries only carry Data; that data is already the validated
// source image, so it remains a valid original.
func (i Illustration) OriginalImage() ([]byte, string) {
	if len(i.Original) > 0 {
		return i.Original, i.OriginalMIME
	}
	if len(i.Data) > 0 {
		return i.Data, i.MIME
	}
	return nil, ""
}

// IllustrationRequest identifies the card asking for a picture. AccountID and
// GroupID resolve the per-account settings view. UserID and Store are optional;
// when both are present, the provider records the last picture for that user
// and avoids repeating it while the pool has at least two entries.
type IllustrationRequest struct {
	Kind      string
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// IllustrationProvider returns one picture for one card render. An error means
// no picture at all is available; cards degrade to their text form instead of
// showing a broken image.
type IllustrationProvider interface {
	Illustration(context.Context, IllustrationRequest) (Illustration, error)
}

// IllustrationOptions wires the provider to the application settings registry.
// ConfigFor may be nil in tests that never read settings; it must return the
// view for IllustrationConfigID. Default is an optional real image supplied by
// an embedding; there is no self-drawn picture fallback. ConfigFor, Now and
// RandIntn must support concurrent calls. The order of injected random draws
// across independent lookups is not guaranteed.
type IllustrationOptions struct {
	ConfigFor func(accountID, groupID int64) sdk.ConfigView
	Default   Illustration
	// LocalDir is scanned when the settings block has no illustration_dir. An
	// empty value uses ./data/illustrations. Set DisableDefaultLocalDir to keep
	// tests or embeddings fully independent from the working directory.
	LocalDir               string
	DisableDefaultLocalDir bool
	Now                    func() time.Time
	RandIntn               func(n int) int
	Logger                 *slog.Logger
}

type illustrationProvider struct {
	configFor func(accountID, groupID int64) sdk.ConfigView
	fallback  Illustration
	fullPool  []Illustration
	localDir  string
	now       func() time.Time
	rnd       func(n int) int
	logger    *slog.Logger

	cache      *illustrationCache
	local      *illustrationLocalCache
	batchCache *illustrationLocalCache
	flights    *illustrationFlights
	backoff    *illustrationFailures
	probes     *illustrationAttempts
	client     *httpDoer

	// bgCtx parents every detached download and the refill worker, so Close can
	// stop work that no caller is waiting for any more.
	bgCtx    context.Context
	bgCancel context.CancelFunc

	refillMu   sync.Mutex
	refillCond *sync.Cond
	refilling  bool
	// refillExit is closed when the current refill goroutine has returned. Close
	// waits on it, so a closed provider owns no background work; tests observe
	// the same channel instead of adding their own sleep after Close.
	refillExit chan struct{}
	closed     bool
	closeDone  chan struct{}

	// batchMu holds the per-policy refresh bookkeeping. batchBusy is a single-
	// flight latch across all policies: one detached worker at a time, and Close
	// waits for it through bgWork before returning.
	batchMu   sync.Mutex
	batchCond *sync.Cond
	batches   map[string]*illustrationBatchState
	batchBusy bool
	batchExit chan struct{}
	bgWork    sync.WaitGroup
}

// NewIllustrationProvider builds the provider. It performs no IO at
// construction time.
func NewIllustrationProvider(opts IllustrationOptions) IllustrationProvider {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	rnd := opts.RandIntn
	if rnd == nil {
		rnd = rand.Intn
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	fallback := opts.Default
	var fullPool []Illustration
	if len(fallback.Data) > 0 {
		fullPool = []Illustration{fallback}
	}
	localDir := strings.TrimSpace(opts.LocalDir)
	if localDir == "" && !opts.DisableDefaultLocalDir {
		localDir = illustrationDefaultDir
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &illustrationProvider{
		configFor: opts.ConfigFor,
		fallback:  fallback,
		fullPool:  fullPool,
		localDir:  localDir,
		now:       now,
		rnd:       rnd,
		logger:    logger,
		cache:     newIllustrationCache(now),
		flights:   newFlightGroup[Illustration](ctx),
		backoff:   newIllustrationBackoff(now),
		probes:    newIllustrationAttempts(now),
		bgCtx:     ctx,
		bgCancel:  cancel,
	}
	p.local = newIllustrationLocalCache(now, ctx)
	p.batchCache = newIllustrationBatchCache(now, ctx)
	p.client = newIllustrationClient()
	p.refillCond = sync.NewCond(&p.refillMu)
	p.batchCond = sync.NewCond(&p.batchMu)
	p.batches = make(map[string]*illustrationBatchState)
	return p
}

// Close stops detached downloads and the background refill. It is safe to call
// twice and safe to call while a card is rendering: in-flight callers keep their
// own results, only unclaimed work is cancelled.
//
// Close owns the refill goroutine and waits for it to return. The work contexts
// are children of bgCtx and every download has its own timeout, so the wait is
// bounded by the fetch deadline rather than by the remote server. A second Close
// observes the same closeDone channel and cannot return before the first one
// finished joining.
func (p *illustrationProvider) Close() error {
	p.refillMu.Lock()
	if p.closed {
		done := p.closeDone
		p.refillMu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	p.closed = true
	p.closeDone = make(chan struct{})
	exit := p.refillExit
	p.bgCancel()
	p.refillCond.Broadcast()
	p.refillMu.Unlock()

	if exit != nil {
		<-exit
	}
	// The batch worker is parented by bgCtx and each download has its own
	// deadline, so this wait is bounded by the fetch deadline rather than by the
	// remote server. A transport that ignores context cancellation is not owned
	// by this provider; only the worker that started the fetch is joined.
	p.bgWork.Wait()
	p.refillMu.Lock()
	for p.refilling {
		p.refillCond.Wait()
	}
	done := p.closeDone
	p.refillMu.Unlock()
	close(done)
	return nil
}

func resolveIllustration(ctx context.Context, provider IllustrationProvider, request IllustrationRequest) Illustration {
	var image Illustration
	if provider != nil {
		if resolved, err := provider.Illustration(ctx, request); err == nil && len(resolved.Data) > 0 {
			image = resolved
		}
	}
	return image
}

// IllustrationURL returns the inline data URI for one card, or an empty URL when
// no real picture is available so the card can keep its gradient-only hero.
func IllustrationURL(ctx context.Context, provider IllustrationProvider, request IllustrationRequest) template.URL {
	return template.URL(resolveIllustration(ctx, provider, request).DataURI())
}

// IllustrationJPEGURL returns a width-bounded JPEG data URI for a hero frame.
// JPEG keeps a photographic illustration far smaller than a lossless PNG and
// matches the shared card renderer's 256 KiB outbound budget. If the payload
// cannot be decoded, the original validated data URI is kept so the card still
// renders rather than showing a broken image.
func IllustrationJPEGURL(ctx context.Context, provider IllustrationProvider, request IllustrationRequest, maxWidth int) template.URL {
	image := resolveIllustration(ctx, provider, request)
	if encoded, err := pluginkit.ImageDataURI(image.Data, maxWidth); err == nil {
		return template.URL(encoded)
	}
	return template.URL(image.DataURI())
}

// CardPoster is one full-bleed card backdrop. CSS declares the encoded picture
// once as a custom property so a wide picture can reuse the same bytes for the
// blurred backing and the feathered foreground without doubling the HTML.
type CardPoster struct {
	URL       template.URL
	Class     string
	CSS       template.CSS
	ArtHeight int
	// Original and OriginalMIME are the unscaled payload behind this poster.
	// They never enter the HTML; replyCard uses them for the #查看原图 receipt.
	Original     []byte
	OriginalMIME string
}

// IllustrationJPEGPoster resolves a picture at the full poster width and
// classifies its composition. Portrait and near-square pictures are cropped to
// cover; wide pictures keep the complete frame in the upper clear area over a
// blurred copy. No picture leaves every field empty so the template can fall
// back to its theme gradient.
func IllustrationJPEGPoster(ctx context.Context, provider IllustrationProvider, request IllustrationRequest, maxWidth int) CardPoster {
	image := resolveIllustration(ctx, provider, request)
	if len(image.Data) == 0 {
		return CardPoster{}
	}
	original, originalMIME := image.OriginalImage()
	uri := image.DataURI()
	if encoded, err := pluginkit.ImageDataURI(image.Data, maxWidth); err == nil {
		uri = encoded
	}
	class := "poster--portrait"
	artHeight := 0
	if image.Width > 0 && image.Height > 0 && float64(image.Width)/float64(image.Height) >= 1.15 {
		class = "poster--wide"
		artHeight = int(math.Round(float64(cardPosterArtWidth) * float64(image.Height) / float64(image.Width)))
		if artHeight < 120 {
			artHeight = 120
		}
		if artHeight > 820 {
			artHeight = 820
		}
	}
	return CardPoster{
		URL:          template.URL(uri),
		Class:        class,
		CSS:          template.CSS(fmt.Sprintf(".poster{--poster:url(%q)}", uri)),
		ArtHeight:    artHeight,
		Original:     original,
		OriginalMIME: originalMIME,
	}
}

// IllustrationJPEGBox is IllustrationJPEGURL plus the bounded display height
// used by the check-in hero. The height follows the source aspect at the card's
// content width and is clamped so unusual images cannot grow the viewport.
func IllustrationJPEGBox(ctx context.Context, provider IllustrationProvider, request IllustrationRequest, width, minHeight, maxHeight int) (template.URL, int) {
	image := resolveIllustration(ctx, provider, request)
	height := maxHeight
	if image.Width > 0 {
		height = int(math.Round(float64(image.Height) * float64(width) / float64(image.Width)))
	}
	if height < minHeight {
		height = minHeight
	}
	if height > maxHeight {
		height = maxHeight
	}
	if encoded, err := pluginkit.ImageDataURI(image.Data, width); err == nil {
		return template.URL(encoded), height
	}
	return template.URL(image.DataURI()), height
}

// IllustrationBox is the display box for one card's illustration slot. The
// height follows the picture's aspect ratio at the card's inner width and is
// clamped so an unusual aspect cannot push the rest of the card out of the
// fixed render viewport.
func IllustrationBox(ctx context.Context, provider IllustrationProvider, request IllustrationRequest, width, minHeight, maxHeight int) (template.URL, int) {
	image := resolveIllustration(ctx, provider, request)
	height := maxHeight
	if image.Width > 0 {
		height = int(math.Round(float64(image.Height) * float64(width) / float64(image.Width)))
	}
	if height < minHeight {
		height = minHeight
	}
	if height > maxHeight {
		height = maxHeight
	}
	return template.URL(image.DataURI()), height
}

func (p *illustrationProvider) view(accountID, groupID int64) sdk.ConfigView {
	if p.configFor == nil {
		return nil
	}
	return p.configFor(accountID, groupID)
}

func (p *illustrationProvider) Illustration(ctx context.Context, request IllustrationRequest) (Illustration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	settings := illustrationSettingsFrom(p.view(request.AccountID, request.GroupID))

	// New remote mode (remote_illustration_enabled + illustration_urls) serves
	// from the hand-managed gallery plus the validated on-disk batch. It never
	// waits for a download while any local material exists: the batch refresh is
	// detached and a due swap is picked up by the next render. Only a completely
	// empty pool pays one bounded, ctx-aware fetch, so a fresh install still gets
	// a picture on its first card.
	if settings.RemoteFirst && settings.RemoteEnabled && len(settings.RemoteSources) > 0 {
		p.maybeBatchRefresh(settings)
		pool := p.localPool(ctx, settings)
		if len(pool) == 0 {
			allowed := illustrationAllowedSources(settings.RemoteSources)
			if cached, ok := p.cache.randomSource(p.now(), p.rnd, allowed, settings.AllowPrivate); ok {
				pool = []Illustration{cached}
			}
		}
		if len(pool) > 0 {
			return p.pickForUser(ctx, request, pool), nil
		}
		if image, err := p.fetchRemote(ctx, settings); err == nil {
			return image, nil
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return Illustration{}, ctxErr
		}
		if len(p.fullPool) > 0 && len(p.fullPool[0].Data) > 0 {
			return p.pickForUser(ctx, request, p.fullPool), nil
		}
		return Illustration{}, errIllustrationUnavailable
	}

	local := p.local.images(ctx, settings.localPaths(p.localDir))
	allowed := illustrationAllowedSources(settings.RemoteSources)
	cached, hasCached := p.cache.randomSource(p.now(), p.rnd, allowed, settings.AllowPrivate)
	pool := make([]Illustration, 0, len(local)+1)
	pool = append(pool, local...)
	if len(local) == 0 && hasCached {
		pool = append(pool, cached)
	}
	if len(pool) > 0 {
		// Legacy local-first mode only tops up the remote cache in the background.
		if len(local) == 0 && !settings.RemoteFirst {
			p.maybeRefill(settings)
		}
		return p.pickForUser(ctx, request, pool), nil
	}

	// Legacy sources keep their original local-first behavior. The new
	// illustration_urls path already attempted remote above.
	if !settings.RemoteFirst && settings.RemoteEnabled && len(settings.RemoteSources) > 0 {
		if image, err := p.fetchRemote(ctx, settings); err == nil {
			p.maybeRefill(settings)
			return image, nil
		} else if ctxErr := ctx.Err(); ctxErr != nil {
			return Illustration{}, ctxErr
		}
	}

	if len(p.fullPool) > 0 && len(p.fullPool[0].Data) > 0 {
		return p.pickForUser(ctx, request, p.fullPool), nil
	}
	return Illustration{}, errIllustrationUnavailable
}

// localPool merges the operator's gallery with this policy's validated remote
// batch. The batch is a hidden sibling of the gallery, never part of the generic
// recursive scan: the merge happens here so one account cannot read another
// policy's bucket through illustration_dir.
func (p *illustrationProvider) localPool(ctx context.Context, settings illustrationSettings) []Illustration {
	local := p.local.images(ctx, settings.localPaths(p.localDir))
	bucket, ok := p.batchBucket(settings)
	if !ok {
		return local
	}
	batch := p.batchImages(ctx, bucket)
	if len(batch) == 0 {
		return local
	}
	pool := make([]Illustration, 0, len(local)+len(batch))
	seen := make(map[string]bool, len(local)+len(batch))
	for _, group := range [][]Illustration{local, batch} {
		for _, image := range group {
			key := illustrationID(image)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			pool = append(pool, image)
		}
	}
	return pool
}

func (p *illustrationProvider) pick(n int) int {
	if n <= 1 {
		return 0
	}
	value := p.rnd(n)
	value %= n
	if value < 0 {
		value += n
	}
	return value
}

// pickForUser avoids the picture this account+user received last time while the
// pool has at least two entries. The rotation marker lives in the plugin-scoped
// KV store, so it survives process restarts and is never keyed by a global QQ
// id alone.
func (p *illustrationProvider) pickForUser(ctx context.Context, request IllustrationRequest, pool []Illustration) Illustration {
	if len(pool) == 0 {
		return p.fallback
	}
	lastKey := ""
	last := ""
	if request.Store != nil && request.UserID > 0 && request.AccountID > 0 {
		lastKey = illustrationLastKey(request.AccountID, request.UserID)
		if raw, err := request.Store.Get(ctx, lastKey); err == nil {
			last = strings.TrimSpace(string(raw))
		}
	}
	candidates := pool
	if last != "" && len(pool) > 1 {
		filtered := make([]Illustration, 0, len(pool)-1)
		for _, image := range pool {
			if illustrationID(image) != last {
				filtered = append(filtered, image)
			}
		}
		if len(filtered) > 0 {
			candidates = filtered
		}
	}
	chosen := candidates[p.pick(len(candidates))]
	if lastKey != "" {
		_ = request.Store.Set(ctx, lastKey, []byte(illustrationID(chosen)), illustrationLastTTL)
	}
	return chosen
}

func illustrationLastKey(accountID, userID int64) string {
	return fmt.Sprintf("illustration:last:%d:%d", accountID, userID)
}

func illustrationID(image Illustration) string {
	if image.ID != "" {
		return image.ID
	}
	if len(image.Data) == 0 {
		return ""
	}
	return illustrationKey(image.Data)
}

// sourceOrder starts at a random offset and walks the whole list, so a failing
// first source does not always pin the second one.
func (p *illustrationProvider) sourceOrder(sources []string) []string {
	if len(sources) <= 1 {
		return sources
	}
	start := p.pick(len(sources))
	ordered := make([]string, 0, len(sources))
	ordered = append(ordered, sources[start:]...)
	ordered = append(ordered, sources[:start]...)
	return ordered
}

// illustrationPoolTarget is how many distinct remote pictures this settings
// revision should keep available. A single URL may serve a random picture per
// request, so it is allowed to fill the whole pool; with several fixed URLs the
// pool never exceeds the number of sources.
func illustrationPoolTarget(settings illustrationSettings) int {
	if !settings.RemoteEnabled || len(settings.RemoteSources) == 0 {
		return 0
	}
	if len(settings.RemoteSources) == 1 {
		return illustrationRemotePoolTarget
	}
	if len(settings.RemoteSources) < illustrationRemotePoolTarget {
		return len(settings.RemoteSources)
	}
	return illustrationRemotePoolTarget
}

// maybeRefill starts at most one background top-up for this policy/source set.
// A hit never waits for it: the card is already complete.
func (p *illustrationProvider) maybeRefill(settings illustrationSettings) {
	target := illustrationPoolTarget(settings)
	if target == 0 {
		return
	}
	if p.cache.usableCount(p.now(), illustrationAllowedSources(settings.RemoteSources), settings.AllowPrivate) >= target {
		return
	}
	p.refillMu.Lock()
	if p.closed || p.refilling || p.bgCtx.Err() != nil {
		p.refillMu.Unlock()
		return
	}
	p.refilling = true
	exit := make(chan struct{})
	p.refillExit = exit
	p.refillMu.Unlock()

	go func() {
		defer func() {
			p.refillMu.Lock()
			p.refilling = false
			p.refillExit = nil
			close(exit)
			p.refillCond.Broadcast()
			p.refillMu.Unlock()
		}()
		p.refill(settings, target)
	}()
}

// refill fetches the missing pictures one source at a time until the pool
// reaches its target, a source stops being eligible, or Close cancels the
// provider.
func (p *illustrationProvider) refill(settings illustrationSettings, target int) {
	allowed := illustrationAllowedSources(settings.RemoteSources)
	for {
		if p.bgCtx.Err() != nil {
			return
		}
		if p.cache.usableCount(p.now(), allowed, settings.AllowPrivate) >= target {
			return
		}
		source, viaPluginkit, ok := p.nextRefillSource(settings, allowed, settings.AllowPrivate)
		if !ok {
			return
		}
		policy := p.fetchPolicyKey(source, settings.AllowPrivate, viaPluginkit)
		p.probes.mark(policy)
		image, err := p.fetchOne(p.bgCtx, source, settings.AllowPrivate, viaPluginkit)
		if err != nil {
			p.backoff.fail(policy)
			if p.bgCtx.Err() != nil {
				return
			}
			p.logFailure(source, err)
			continue
		}
		p.backoff.success(policy)
		p.cache.add(image, illustrationSourceKey(source))
	}
}

// nextRefillSource first picks a source that has no pooled picture for this
// policy. When every source is already represented, it re-probes the least
// recently attempted one, but only after illustrationRefillInterval: that is
// how one random-image URL can fill a multi-picture pool while a fixed picture
// still costs at most one download per interval instead of one per command.
func (p *illustrationProvider) nextRefillSource(settings illustrationSettings, allowed map[string]bool, allowPrivate bool) (string, bool, bool) {
	now := p.now()
	order := p.sourceOrder(settings.RemoteSources)
	for _, source := range order {
		key := illustrationSourceKey(source)
		viaPluginkit := settings.usesPluginRemote(source)
		if !allowed[key] {
			continue
		}
		policy := p.fetchPolicyKey(source, allowPrivate, viaPluginkit)
		if !p.backoff.available(policy) || p.probes.recent(policy, now) {
			continue
		}
		if p.cache.hasSourceFor(now, key, allowPrivate) {
			continue
		}
		return source, viaPluginkit, true
	}
	for _, source := range order {
		key := illustrationSourceKey(source)
		viaPluginkit := settings.usesPluginRemote(source)
		if !allowed[key] {
			continue
		}
		policy := p.fetchPolicyKey(source, allowPrivate, viaPluginkit)
		if !p.backoff.available(policy) || p.probes.recent(policy, now) {
			continue
		}
		return source, viaPluginkit, true
	}
	return "", false, false
}

// waitRefills blocks until the current background top-up finished. Production
// code never calls it; tests use it as the completion barrier so a rotation
// assertion does not depend on a sleep.
func (p *illustrationProvider) waitRefills() {
	p.refillMu.Lock()
	for p.refilling {
		p.refillCond.Wait()
	}
	p.refillMu.Unlock()
}

// logFailure never logs the source URL: query strings may contain tokens, and
// the error text from net/http embeds the full URL.
func (p *illustrationProvider) logFailure(source string, err error) {
	p.logger.Warn("card illustration source failed",
		"host", illustrationHost(source),
		"reason", illustrationErrorReason(err),
	)
}

func illustrationErrorReason(err error) string {
	switch {
	case errors.Is(err, errIllustrationBlockedAddress):
		return "blocked address"
	case errors.Is(err, errIllustrationDimensions):
		return "dimensions over budget"
	case errors.Is(err, errIllustrationTooLarge):
		return "too large"
	case errors.Is(err, errIllustrationUnsupportedType):
		return "unsupported content type"
	case errors.Is(err, errIllustrationTooManyRedirects):
		return "too many redirects"
	case errors.Is(err, errIllustrationInvalid):
		return "invalid image"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, errIllustrationUnsupportedSource):
		return "unsupported source"
	default:
		return "network error"
	}
}

// illustrationHost returns only the host name; userinfo, path and query never
// reach the log or a user-visible field.
func illustrationHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
			return "local"
		}
		return "unknown"
	}
	return parsed.Hostname()
}

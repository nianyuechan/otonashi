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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"golang.org/x/image/draw"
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

// fetchRemote walks the configured sources with the per-policy backoff and
// returns the first validated picture. It never leaks a URL into an error.
func (p *illustrationProvider) fetchRemote(ctx context.Context, settings illustrationSettings) (Illustration, error) {
	for _, source := range p.sourceOrder(settings.RemoteSources) {
		if err := ctx.Err(); err != nil {
			return Illustration{}, err
		}
		// Backoff and probe records are scoped by the network policy: a
		// public-only account's blocked dial must not delay an account that
		// explicitly allowed the same private source.
		policy := p.fetchPolicyKey(source, settings.AllowPrivate, settings.usesPluginRemote(source))
		if !p.backoff.available(policy) {
			continue
		}
		p.probes.mark(policy)
		image, err := p.fetchOne(ctx, source, settings.AllowPrivate, settings.usesPluginRemote(source))
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return Illustration{}, ctxErr
			}
			p.backoff.fail(policy)
			p.logFailure(source, err)
			continue
		}
		p.backoff.success(policy)
		p.cache.add(image, illustrationSourceKey(source))
		return image, nil
	}
	return Illustration{}, errIllustrationUnavailable
}

// fetchOne merges callers that want the same source under the same network
// policy. The key includes allowPrivate: two accounts with the same URL but
// different policies must never share one download, because the permissive
// account's bytes may come from a private peer.
func (p *illustrationProvider) fetchOne(ctx context.Context, source string, allowPrivate, viaPluginkit bool) (Illustration, error) {
	key := p.fetchPolicyKey(source, allowPrivate, viaPluginkit)
	return p.flights.do(ctx, key, func(fetchCtx context.Context) (Illustration, error) {
		if viaPluginkit {
			return p.fetchWithPluginkit(fetchCtx, source, allowPrivate)
		}
		return p.fetch(fetchCtx, source, allowPrivate)
	})
}

func (p *illustrationProvider) fetchPolicyKey(source string, allowPrivate, viaPluginkit bool) string {
	key := illustrationFlightKey(illustrationSourceKey(source), allowPrivate)
	if viaPluginkit {
		key += "|pluginkit"
	}
	return key
}

// fetch validates the source again and delegates to the hardened client. The
// caller has already established that the entry is an http(s) URL.
func (p *illustrationProvider) fetch(ctx context.Context, source string, allowPrivate bool) (Illustration, error) {
	if !isIllustrationRemoteSource(source) {
		return Illustration{}, errIllustrationUnsupportedSource
	}
	return p.client.get(ctx, source, allowPrivate)
}

// fetchWithPluginkit handles illustration_urls: the shared pluginkit header
// policy and the caller's hardened client download the original picture once,
// under the same private-address policy and redirect limit as the legacy
// sources path. The card receives a 700 px JPEG; the unscaled bytes stay on the
// same Illustration for the #查看原图 receipt, so a random-image URL is never
// requested a second time.
func (p *illustrationProvider) fetchWithPluginkit(ctx context.Context, source string, allowPrivate bool) (Illustration, error) {
	if !isIllustrationRemoteSource(source) {
		return Illustration{}, errIllustrationUnsupportedSource
	}
	// download owns the allow-private context value and the connection trace.
	raw, privateOnly, err := p.client.download(ctx, source, allowPrivate, illustrationOriginalMaxBytes, true, false)
	if err != nil {
		return Illustration{}, err
	}
	validated, err := illustrationValidate(raw)
	if err != nil {
		return Illustration{}, err
	}
	original, originalMIME, err := illustrationOriginalBytes(validated)
	if err != nil {
		return Illustration{}, err
	}
	uri, err := pluginkit.ImageDataURI(original, illustrationRemoteMaxWidth)
	if err != nil {
		return Illustration{}, err
	}
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return Illustration{}, errIllustrationUnsupportedType
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil || len(data) == 0 || len(data) > illustrationMaxInlineBytes {
		return Illustration{}, errIllustrationInvalid
	}
	return Illustration{
		Data:         data,
		MIME:         "image/jpeg",
		Width:        validated.Width,
		Height:       validated.Height,
		Original:     original,
		OriginalMIME: originalMIME,
		ID:           illustrationKey(original),
		Source:       illustrationSourceLabel(source),
		privateOnly:  privateOnly,
	}, nil
}

// illustrationOriginalBytes returns the unscaled payload accepted by the image
// message path. JPEG, PNG and GIF bytes are kept verbatim when they fit the SDK
// budget. WebP is decoded and re-encoded because OneBot displays it
// inconsistently; anything over the budget follows the same safe JPEG path.
func illustrationOriginalBytes(validated Illustration) ([]byte, string, error) {
	if len(validated.Data) == 0 {
		return nil, "", errIllustrationInvalid
	}
	if validated.MIME != "image/webp" && len(validated.Data) <= illustrationOriginalMaxBytes {
		return validated.Data, validated.MIME, nil
	}
	source, _, err := image.Decode(bytes.NewReader(validated.Data))
	if err != nil {
		return nil, "", fmt.Errorf("%w: unreadable original", errIllustrationInvalid)
	}
	return encodeIllustrationJPEGWithin(source, illustrationOriginalMaxBytes)
}

// encodeIllustrationJPEGWithin preserves the full frame while stepping quality
// and, only if necessary, proportional dimensions until the payload fits. The
// white flattening keeps transparent WebP/PNG material from turning black in
// JPEG.
func encodeIllustrationJPEGWithin(source image.Image, maxBytes int) ([]byte, string, error) {
	current := flattenIllustrationOnWhite(source)
	for {
		for _, quality := range []int{92, 88, 84, 78, 72, 64, 56} {
			var buffer bytes.Buffer
			if err := jpeg.Encode(&buffer, current, &jpeg.Options{Quality: quality}); err != nil {
				return nil, "", fmt.Errorf("%w: encode original", errIllustrationInvalid)
			}
			if buffer.Len() <= maxBytes {
				return buffer.Bytes(), "image/jpeg", nil
			}
		}
		if current.Bounds().Dx() <= 64 || current.Bounds().Dy() <= 64 {
			break
		}
		current = scaleIllustration(current, 0.8)
	}
	return nil, "", errIllustrationTooLarge
}

func flattenIllustrationOnWhite(source image.Image) *image.NRGBA {
	bounds := source.Bounds()
	target := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(target, target.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(target, target.Bounds(), source, bounds.Min, draw.Over)
	return target
}

func scaleIllustration(source image.Image, factor float64) *image.NRGBA {
	bounds := source.Bounds()
	width := max(1, int(math.Round(float64(bounds.Dx())*factor)))
	height := max(1, int(math.Round(float64(bounds.Dy())*factor)))
	target := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(target, target.Bounds(), source, bounds, draw.Src, nil)
	return target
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

// illustrationCache is a bounded LRU of validated pictures keyed by content
// hash. It never holds a rendered card, a nickname, or any business field.
//
// Content and provenance are separate: one picture may have been produced by
// several configured sources (and by several accounts), and the same bytes may
// be acceptable to one account while another did not opt into private hosts.
// The entry therefore keeps a bounded per-source map instead of one sourceKey.
type illustrationCache struct {
	mu         sync.Mutex
	entries    map[string]*illustrationCacheEntry
	index      *lruIndex
	bytes      int64
	maxEntries int
	maxBytes   int64
	ttl        time.Duration
	now        func() time.Time
}

type illustrationCacheEntry struct {
	image Illustration
	// sources maps a source key to whether its bytes arrived over a non-public
	// peer address. A non-private account may only reuse an entry whose source
	// says false.
	sources     map[string]bool
	sourceOrder []string
	expires     time.Time
	bytes       int64
}

func newIllustrationCache(now func() time.Time) *illustrationCache {
	return &illustrationCache{
		entries:    map[string]*illustrationCacheEntry{},
		index:      newLRUIndex(illustrationCacheEntries),
		maxEntries: illustrationCacheEntries,
		maxBytes:   illustrationCacheBytes,
		ttl:        illustrationCacheTTL,
		now:        now,
	}
}

func illustrationKey(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// add stores one validated picture and merges its provenance with any existing
// entry for the same bytes. The byte accounting includes the retained original,
// not only the card JPEG, so the LRU budget tracks the real memory footprint.
func (c *illustrationCache) add(image Illustration, sourceKey string) {
	if len(image.Data) == 0 || len(image.Data) > illustrationMaxInlineBytes || sourceKey == "" {
		return
	}
	key := illustrationID(image)
	if key == "" {
		key = illustrationKey(image.Data)
	}
	retained := int64(len(image.Data)) + int64(len(image.Original))
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.prune(now)
	if existing, ok := c.entries[key]; ok {
		existing.expires = now.Add(c.ttl)
		existing.mergeSource(sourceKey, image.privateOnly)
		c.index.touch(key)
		return
	}
	entry := &illustrationCacheEntry{
		image:       image,
		sources:     map[string]bool{sourceKey: image.privateOnly},
		sourceOrder: []string{sourceKey},
		expires:     now.Add(c.ttl),
		bytes:       retained,
	}
	c.entries[key] = entry
	c.index.add(key)
	c.bytes += entry.bytes
	c.evict()
}

// mergeSource records that this picture is reachable through sourceKey. The
// private flag is sticky: if any fetch of that source arrived over a private
// peer, the source is treated as private forever.
func (e *illustrationCacheEntry) mergeSource(sourceKey string, privateOnly bool) {
	if existing, ok := e.sources[sourceKey]; ok {
		e.sources[sourceKey] = existing || privateOnly
		return
	}
	if len(e.sourceOrder) >= illustrationCacheSourceLimit {
		oldest := e.sourceOrder[0]
		e.sourceOrder = e.sourceOrder[1:]
		delete(e.sources, oldest)
	}
	e.sources[sourceKey] = privateOnly
	e.sourceOrder = append(e.sourceOrder, sourceKey)
}

// allowedFor reports whether this entry may be served to a caller whose
// configured sources are `allowed` and whose policy is `allowPrivate`.
func (e *illustrationCacheEntry) allowedFor(allowed map[string]bool, allowPrivate bool) bool {
	for _, sourceKey := range e.sourceOrder {
		if !allowed[sourceKey] {
			continue
		}
		if private, ok := e.sources[sourceKey]; ok && private && !allowPrivate {
			continue
		}
		return true
	}
	return false
}

func (c *illustrationCache) randomSource(now time.Time, rnd func(int) int, allowed map[string]bool, allowPrivate bool) (Illustration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	candidates := c.candidates(allowed, allowPrivate)
	if len(candidates) == 0 {
		return Illustration{}, false
	}
	pick := 0
	if len(candidates) > 1 {
		pick = rnd(len(candidates)) % len(candidates)
		if pick < 0 {
			pick += len(candidates)
		}
	}
	key := candidates[pick]
	c.index.touch(key)
	return c.entries[key].image, true
}

// usableCount is the size of the pool a caller may actually be served from.
func (c *illustrationCache) usableCount(now time.Time, allowed map[string]bool, allowPrivate bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	return len(c.candidates(allowed, allowPrivate))
}

// hasSourceFor reports whether a pooled picture already covers this source for
// the caller's network policy. Bytes that arrived over a private peer do not
// count for a public-only caller: that caller must be allowed to fetch the
// source itself instead of being starved by another account's provenance.
func (c *illustrationCache) hasSourceFor(now time.Time, sourceKey string, allowPrivate bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prune(now)
	for key := range c.entries {
		entry := c.entries[key]
		private, ok := entry.sources[sourceKey]
		if !ok {
			continue
		}
		if private && !allowPrivate {
			continue
		}
		return true
	}
	return false
}

func (c *illustrationCache) candidates(allowed map[string]bool, allowPrivate bool) []string {
	if len(c.entries) == 0 || len(allowed) == 0 {
		return nil
	}
	keys := make([]string, 0, len(c.entries))
	for _, key := range c.index.keys() {
		entry, ok := c.entries[key]
		if !ok {
			continue
		}
		if entry.allowedFor(allowed, allowPrivate) {
			keys = append(keys, key)
		}
	}
	return keys
}

func (c *illustrationCache) prune(now time.Time) {
	for key, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.remove(key, entry)
		}
	}
}

func (c *illustrationCache) evict() {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		victim, ok := c.index.front()
		if !ok {
			return
		}
		entry, ok := c.entries[victim]
		if !ok {
			c.index.remove(victim)
			continue
		}
		c.remove(victim, entry)
	}
}

// remove drops the picture, its derived index key, its provenance and its byte
// accounting in one place.
func (c *illustrationCache) remove(key string, entry *illustrationCacheEntry) {
	delete(c.entries, key)
	c.index.remove(key)
	c.bytes -= entry.bytes
}

func (c *illustrationCache) size() (entries int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// metadata reports data, bytes, index and provenance sizes so tests can assert
// that every dimension stays bounded together.
func (c *illustrationCache) metadata() (entries int, bytes int64, index int, sources int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.entries {
		sources += len(entry.sources)
	}
	return len(c.entries), c.bytes, c.index.len(), sources
}

// illustrationLocalCache caches the snapshot of one configured path for a
// short TTL. The process-wide cache is bounded by both a path count and a byte
// budget: a per-path limit alone lets every account's directories add up.
type illustrationLocalCache struct {
	mu         sync.Mutex
	entries    map[string]illustrationLocalEntry
	flights    *illustrationLocalFlights
	now        func() time.Time
	ttl        time.Duration
	maxEntries int
	maxBytes   int64
	bytes      int64
}

type illustrationLocalEntry struct {
	images  []Illustration
	expires time.Time
	used    time.Time
	bytes   int64
}

func newIllustrationLocalCache(now func() time.Time, parent context.Context) *illustrationLocalCache {
	if parent == nil {
		parent = context.Background()
	}
	return &illustrationLocalCache{
		entries:    map[string]illustrationLocalEntry{},
		flights:    newFlightGroup[[]Illustration](parent),
		now:        now,
		ttl:        illustrationLocalTTL,
		maxEntries: illustrationLocalCachePaths,
		maxBytes:   illustrationLocalCacheBytes,
	}
}

// newIllustrationBatchCache is a second, policy-bucketed snapshot cache for
// .remote-batch. It has its own byte budget so a full gallery cannot evict the
// live batch on every render.
func newIllustrationBatchCache(now func() time.Time, parent context.Context) *illustrationLocalCache {
	cache := newIllustrationLocalCache(now, parent)
	cache.ttl = illustrationBatchCacheTTL
	cache.maxEntries = illustrationLocalCachePaths
	cache.maxBytes = illustrationRemoteBatchBytes
	return cache
}

func (c *illustrationLocalCache) images(ctx context.Context, paths []string) []Illustration {
	if len(paths) == 0 {
		return nil
	}
	c.sweep()
	var collected []Illustration
	seen := make(map[string]bool)
	for _, path := range paths {
		images := c.imagesForPath(ctx, path)
		for _, image := range images {
			key := illustrationKey(image.Data)
			if seen[key] {
				continue
			}
			seen[key] = true
			collected = append(collected, image)
			if len(collected) >= illustrationMaxLocalImages {
				return collected
			}
		}
	}
	return collected
}

func (c *illustrationLocalCache) imagesForPath(ctx context.Context, path string) []Illustration {
	images, err := c.load(ctx, path, func() ([]Illustration, error) {
		return loadIllustrationPath(path)
	})
	if err != nil {
		return nil
	}
	return images
}

// load is the shared snapshot path. cacheKey may be a filesystem path or a
// namespaced pseudo-key such as "batch:<abs bucket>"; the loader owns the actual
// read so the same TTL, single-flight and byte budget cover both galleries and
// policy batches.
func (c *illustrationLocalCache) load(ctx context.Context, cacheKey string, loader func() ([]Illustration, error)) ([]Illustration, error) {
	now := c.now()
	c.mu.Lock()
	if entry, ok := c.entries[cacheKey]; ok && now.Before(entry.expires) {
		entry.used = now
		c.entries[cacheKey] = entry
		c.mu.Unlock()
		return entry.images, nil
	}
	c.mu.Unlock()
	images, err := c.flights.do(ctx, cacheKey, func(context.Context) ([]Illustration, error) {
		return loader()
	})
	if err != nil {
		return nil, err
	}
	c.store(cacheKey, images)
	return images, nil
}

// invalidate drops one snapshot so the next request reloads it. A successful
// batch swap calls this instead of waiting for the TTL.
func (c *illustrationLocalCache) invalidate(cacheKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[cacheKey]; ok {
		c.removeLocked(cacheKey, entry)
	}
}

// store replaces one path's snapshot and then brings the shared cache back
// inside its budgets.
func (c *illustrationLocalCache) store(path string, images []Illustration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	c.sweepLocked(now)
	bytes := int64(0)
	for _, image := range images {
		bytes += int64(len(image.Data))
	}
	if previous, ok := c.entries[path]; ok {
		c.bytes -= previous.bytes
	}
	c.entries[path] = illustrationLocalEntry{images: images, expires: now.Add(c.ttl), used: now, bytes: bytes}
	c.bytes += bytes
	c.enforceLocked(path)
}

func (c *illustrationLocalCache) sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(c.now())
}

// sweepLocked drops every expired snapshot, not only the paths this call
// mentions: other accounts' material must not keep the shared budget.
func (c *illustrationLocalCache) sweepLocked(now time.Time) {
	for path, entry := range c.entries {
		if !now.Before(entry.expires) {
			c.removeLocked(path, entry)
		}
	}
	c.enforceLocked("")
}

// enforceLocked evicts the least recently used snapshot until the path count
// and the byte budget both hold. keep (when non-empty) is never the victim.
func (c *illustrationLocalCache) enforceLocked(keep string) {
	for len(c.entries) > c.maxEntries || c.bytes > c.maxBytes {
		victim := ""
		var oldest time.Time
		for path, entry := range c.entries {
			if path == keep {
				continue
			}
			if victim == "" || entry.used.Before(oldest) {
				victim, oldest = path, entry.used
			}
		}
		if victim == "" {
			return
		}
		c.removeLocked(victim, c.entries[victim])
	}
}

func (c *illustrationLocalCache) removeLocked(path string, entry illustrationLocalEntry) {
	delete(c.entries, path)
	c.bytes -= entry.bytes
}

func (c *illustrationLocalCache) size() (paths int, bytes int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes
}

// loadIllustrationPath reads one configured file or directory. Symlinks are
// skipped, traversal is depth-bounded, and every image goes through the
// illustration validator with the stricter inline byte budget applied.
func loadIllustrationPath(path string) ([]Illustration, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return nil, errIllustrationUnsupportedSource
		}
		image, err := loadIllustrationFile(path)
		if err != nil {
			return nil, err
		}
		return []Illustration{image}, nil
	}
	var files []string
	baseDepth := strings.Count(filepath.Clean(path), string(os.PathSeparator))
	walkErr := filepath.WalkDir(path, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			// Hidden subdirectories are reserved for policy-scoped remote batches.
			// They are merged only through localPool for the matching settings
			// view; letting the generic scan descend here would hand one account's
			// private-source batch to every other account sharing the gallery.
			if current != path && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			if strings.Count(filepath.Clean(current), string(os.PathSeparator))-baseDepth > illustrationMaxLocalDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if !illustrationLocalImageExtension(current) {
			return nil
		}
		if len(files) >= illustrationMaxLocalImages {
			return filepath.SkipAll
		}
		files = append(files, current)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	var images []Illustration
	var total int64
	for _, file := range files {
		image, err := loadIllustrationFile(file)
		if err != nil {
			continue
		}
		if total+int64(len(image.Data)) > illustrationMaxLocalBytes {
			break
		}
		total += int64(len(image.Data))
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, errors.New("logier.illustration: local path has no usable image")
	}
	return images, nil
}

func illustrationLocalImageExtension(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp":
		return true
	default:
		return false
	}
}

func loadIllustrationFile(path string) (Illustration, error) {
	file, err := os.Open(path)
	if err != nil {
		return Illustration{}, err
	}
	defer file.Close()
	// Read one extra byte to distinguish "exactly at budget" from "over".
	data, err := io.ReadAll(io.LimitReader(file, illustrationMaxInlineBytes+1))
	if err != nil {
		return Illustration{}, err
	}
	if len(data) == 0 || len(data) > illustrationMaxInlineBytes {
		return Illustration{}, errIllustrationTooLarge
	}
	image, err := illustrationValidate(data)
	if err != nil {
		return Illustration{}, err
	}
	image.Source = "local"
	return image, nil
}

// illustrationValidate is the single validation point for local files, cached
// downloads and fresh downloads. It uses the illustration-specific side/pixel
// budget and still performs a full decode; emojiImageValidateBytes keeps its
// stricter 4096/8Mi contract for emoji output and is intentionally not called
// here.
func illustrationValidate(data []byte) (Illustration, error) {
	if err := illustrationImageValidateBytes(data); err != nil {
		return Illustration{}, err
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Illustration{}, fmt.Errorf("%w: unreadable image header", errIllustrationInvalid)
	}
	mime, ok := illustrationMIME(format)
	if !ok {
		return Illustration{}, errIllustrationUnsupportedType
	}
	return Illustration{Data: data, MIME: mime, Width: config.Width, Height: config.Height, ID: illustrationKey(data)}, nil
}

// illustrationImageValidateBytes is the illustration counterpart of the emoji
// validator. The byte, redirect and MIME policies are unchanged; only the
// dimension budget differs (8192 side / 16M pixels). It still decodes every
// accepted image fully, and walks GIF blocks before gif.DecodeAll allocates
// frames.
func illustrationImageValidateBytes(data []byte) error {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: unreadable image header", errIllustrationInvalid)
	}
	if config.Width <= 0 || config.Height <= 0 {
		return fmt.Errorf("%w: invalid image dimensions", errIllustrationInvalid)
	}
	if config.Width > illustrationMaxSide || config.Height > illustrationMaxSide {
		return fmt.Errorf("%w: image side exceeds %d", errIllustrationDimensions, illustrationMaxSide)
	}
	if int64(config.Width)*int64(config.Height) > illustrationMaxPixels {
		return fmt.Errorf("%w: image pixels exceed %d", errIllustrationDimensions, illustrationMaxPixels)
	}
	switch format {
	case "gif":
		if err := illustrationValidateGIFStructure(data); err != nil {
			return err
		}
		frames, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return fmt.Errorf("%w: corrupt gif", errIllustrationInvalid)
		}
		if len(frames.Image) == 0 {
			return fmt.Errorf("%w: gif has no frames", errIllustrationInvalid)
		}
		return nil
	case "png", "jpeg", "webp":
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("%w: corrupt %s", errIllustrationInvalid, format)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported format %q", errIllustrationInvalid, format)
	}
}

// illustrationValidateGIFStructure mirrors the emoji block walk with the
// illustration budget. Structure damage is an invalid body; frame count, frame
// side and aggregate pixels are dimension-budget failures so logs can tell them
// apart.
func illustrationValidateGIFStructure(data []byte) error {
	const headerLength = 13 // 6-byte signature + 7-byte logical screen descriptor
	if len(data) < headerLength {
		return fmt.Errorf("%w: truncated gif header", errIllustrationInvalid)
	}
	if signature := string(data[:6]); signature != "GIF87a" && signature != "GIF89a" {
		return fmt.Errorf("%w: invalid gif signature", errIllustrationInvalid)
	}
	packed := data[10] // logical screen descriptor flags
	pos := headerLength
	if packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1))
		if pos > len(data) {
			return fmt.Errorf("%w: truncated gif color table", errIllustrationInvalid)
		}
	}
	frames := 0
	totalPixels := 0
	for {
		if pos >= len(data) {
			return fmt.Errorf("%w: gif has no trailer", errIllustrationInvalid)
		}
		switch data[pos] {
		case 0x3B: // trailer
			if frames == 0 {
				return fmt.Errorf("%w: gif has no frames", errIllustrationInvalid)
			}
			return nil
		case 0x21: // extension introducer: label + sub-block chain
			pos++
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif extension", errIllustrationInvalid)
			}
			pos++ // extension label
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif extension data", errIllustrationInvalid)
			}
			pos = next
		case 0x2C: // image descriptor: 9 bytes + optional table + LZW data
			if pos+10 > len(data) {
				return fmt.Errorf("%w: truncated gif image descriptor", errIllustrationInvalid)
			}
			width := int(binary.LittleEndian.Uint16(data[pos+5 : pos+7]))
			height := int(binary.LittleEndian.Uint16(data[pos+7 : pos+9]))
			imagePacked := data[pos+9]
			pos += 10
			if imagePacked&0x80 != 0 {
				pos += 3 * (1 << ((imagePacked & 0x07) + 1))
				if pos > len(data) {
					return fmt.Errorf("%w: truncated gif local color table", errIllustrationInvalid)
				}
			}
			if pos >= len(data) {
				return fmt.Errorf("%w: truncated gif image data", errIllustrationInvalid)
			}
			pos++ // LZW minimum code size
			next, ok := emojiImageSkipGIFSubBlocks(data, pos)
			if !ok {
				return fmt.Errorf("%w: truncated gif image data", errIllustrationInvalid)
			}
			pos = next
			frames++
			if frames > illustrationMaxFrames {
				return fmt.Errorf("%w: gif exceeds %d frames", errIllustrationDimensions, illustrationMaxFrames)
			}
			if width > illustrationMaxSide || height > illustrationMaxSide {
				return fmt.Errorf("%w: gif frame side exceeds %d", errIllustrationDimensions, illustrationMaxSide)
			}
			totalPixels += width * height
			if totalPixels > illustrationMaxPixels {
				return fmt.Errorf("%w: gif frames exceed %d pixels", errIllustrationDimensions, illustrationMaxPixels)
			}
		default:
			return fmt.Errorf("%w: unknown gif block 0x%02x", errIllustrationInvalid, data[pos])
		}
	}
}

func illustrationMIME(format string) (string, bool) {
	switch format {
	case "jpeg":
		return "image/jpeg", true
	case "png":
		return "image/png", true
	case "gif":
		return "image/gif", true
	case "webp":
		return "image/webp", true
	default:
		return "", false
	}
}

// flightGroup merges simultaneous work for one key. The worker runs on a
// detached, bounded context: a caller that goes away never cancels a download
// another caller is still waiting for, and the result is still cached. The
// parent context is the provider's lifetime, so Close can stop unclaimed work.
type flightGroup[T any] struct {
	mu     sync.Mutex
	parent context.Context
	calls  map[string]*flight[T]
}

type flight[T any] struct {
	done chan struct{}
	// guarded by flightGroup.mu before done is closed
	value T
	err   error
}

type illustrationFlights = flightGroup[Illustration]
type illustrationLocalFlights = flightGroup[[]Illustration]

func newFlightGroup[T any](parent context.Context) *flightGroup[T] {
	if parent == nil {
		parent = context.Background()
	}
	return &flightGroup[T]{parent: parent, calls: map[string]*flight[T]{}}
}

func (g *flightGroup[T]) do(ctx context.Context, key string, work func(context.Context) (T, error)) (T, error) {
	g.mu.Lock()
	if existing, ok := g.calls[key]; ok {
		g.mu.Unlock()
		return waitFlight(ctx, existing)
	}
	flight := &flight[T]{done: make(chan struct{})}
	g.calls[key] = flight
	g.mu.Unlock()

	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				var zero T
				g.mu.Lock()
				flight.value, flight.err = zero, fmt.Errorf("logier.illustration: panic: %v", recovered)
				delete(g.calls, key)
				g.mu.Unlock()
				close(flight.done)
			}
		}()
		workCtx, cancel := context.WithTimeout(g.parent, illustrationFetchTimeout+time.Second)
		defer cancel()
		value, err := work(workCtx)
		g.mu.Lock()
		flight.value, flight.err = value, err
		delete(g.calls, key)
		g.mu.Unlock()
		close(flight.done)
	}()

	return waitFlight(ctx, flight)
}

func waitFlight[T any](ctx context.Context, flight *flight[T]) (T, error) {
	select {
	case <-flight.done:
		return flight.value, flight.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// illustrationFailures keeps a short per-source failure mark. The map is small
// by construction (one entry per configured source and network policy), and it
// has both a time window and a hard active-entry cap: pruning expired marks
// alone does not bound live entries when a caller fabricates many keys.
type illustrationFailures struct {
	mu      sync.Mutex
	until   map[string]time.Time
	now     func() time.Time
	backoff time.Duration
	limit   int
}

func newIllustrationBackoff(now func() time.Time) *illustrationFailures {
	return &illustrationFailures{until: map[string]time.Time{}, now: now, backoff: illustrationBackoffWindow, limit: illustrationFailureLimit}
}

func (b *illustrationFailures) available(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.until[key]
	if !ok {
		return true
	}
	if !b.now().Before(until) {
		delete(b.until, key)
		return true
	}
	return false
}

func (b *illustrationFailures) fail(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.pruneLocked(now)
	if _, exists := b.until[key]; !exists && len(b.until) >= b.limit {
		b.evictOldestLocked()
	}
	b.until[key] = now.Add(b.backoff)
}

func (b *illustrationFailures) success(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.until, key)
}

func (b *illustrationFailures) pruneLocked(now time.Time) {
	for key, until := range b.until {
		if !now.Before(until) {
			delete(b.until, key)
		}
	}
}

// evictOldestLocked removes the entry with the earliest expiry. All failures
// inside one burst share a timestamp, so any victim is equivalent; the point is
// that the live map never exceeds the cap.
func (b *illustrationFailures) evictOldestLocked() {
	var victim string
	var oldest time.Time
	for key, until := range b.until {
		if victim == "" || until.Before(oldest) {
			victim, oldest = key, until
		}
	}
	if victim != "" {
		delete(b.until, victim)
	}
}

func (b *illustrationFailures) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.until)
}

// illustrationAttempts remembers when a source was last probed, so a source
// that keeps returning an already-pooled picture is not re-fetched on every
// card. Entries older than the refill interval are useless and pruned.
type illustrationAttempts struct {
	mu     sync.Mutex
	at     map[string]time.Time
	now    func() time.Time
	window time.Duration
	limit  int
}

func newIllustrationAttempts(now func() time.Time) *illustrationAttempts {
	return &illustrationAttempts{at: map[string]time.Time{}, now: now, window: illustrationRefillInterval, limit: illustrationAttemptLimit}
}

func (a *illustrationAttempts) recent(key string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	at, ok := a.at[key]
	if !ok {
		return false
	}
	if now.Sub(at) >= a.window {
		delete(a.at, key)
		return false
	}
	return true
}

func (a *illustrationAttempts) mark(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.pruneLocked(now)
	if _, exists := a.at[key]; !exists && len(a.at) >= a.limit {
		a.evictOldestLocked()
	}
	a.at[key] = now
}

func (a *illustrationAttempts) pruneLocked(now time.Time) {
	for probe, at := range a.at {
		if now.Sub(at) >= a.window {
			delete(a.at, probe)
		}
	}
}

func (a *illustrationAttempts) evictOldestLocked() {
	var victim string
	var oldest time.Time
	for probe, at := range a.at {
		if victim == "" || at.Before(oldest) {
			victim, oldest = probe, at
		}
	}
	if victim != "" {
		delete(a.at, victim)
	}
}

func (a *illustrationAttempts) size() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.at)
}

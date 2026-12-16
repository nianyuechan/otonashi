package logier

// avatar.go adds an opt-in QQ avatar to the shared illustration provider. The
// download uses the same public-address checks, decode validation, bounded cache
// and single-flight group as card illustrations. Only validated bytes cross into
// the card as a data URI; go-render never needs network egress for an avatar.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"strconv"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const avatarUserPlaceholder = "{user_id}"

var errAvatarUnavailable = errors.New("logier.illustration: avatar unavailable")

// AvatarRequest identifies the QQ user whose avatar is requested. AccountID and
// GroupID select the same per-account/group settings view as illustrations.
// Store is the plugin-scoped cache used by the shared qlogo fetcher; when it is
// nil the avatar still downloads and hot-caches but does not survive restart.
type AvatarRequest struct {
	AccountID int64
	GroupID   int64
	UserID    int64
	Store     sdk.KVStore
}

// GroupAvatarRequest identifies the QQ group whose picture is requested. It
// reuses the same per-account/group settings view as AvatarRequest and the same
// plugin-scoped cache, but carries no user id: a group picture never runs through
// a user-level avatar_source template.
type GroupAvatarRequest struct {
	AccountID int64
	GroupID   int64
	Store     sdk.KVStore
}

// GroupAvatarProvider is the optional extension used by plugins that show a
// group picture. It is separate from AvatarProvider so existing implementers and
// fakes keep compiling (ADR 0031).
type GroupAvatarProvider interface {
	GroupAvatar(context.Context, GroupAvatarRequest) (Illustration, error)
}

// AvatarProvider returns one validated avatar. Implementations must not return a
// remote URL for the browser to fetch; the caller embeds the returned bytes.
type AvatarProvider interface {
	Avatar(context.Context, AvatarRequest) (Illustration, error)
}

// Avatar resolves an explicitly enabled avatar. avatar_enabled is the only
// switch: the remote-illustration switch controls gallery URLs, not the qlogo
// avatar, so a local gallery can still use a real avatar.
func (p *illustrationProvider) Avatar(ctx context.Context, request AvatarRequest) (Illustration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if request.UserID <= 0 {
		return Illustration{}, errAvatarUnavailable
	}
	settings := illustrationSettingsFrom(p.view(request.AccountID, request.GroupID))
	if !settings.AvatarEnabled {
		return Illustration{}, errAvatarUnavailable
	}
	source := settings.AvatarSource
	if source == "" {
		return p.qqAvatar(ctx, request)
	}
	if strings.Count(source, avatarUserPlaceholder) != 1 {
		return Illustration{}, errIllustrationUnsupportedSource
	}
	source = strings.Replace(source, avatarUserPlaceholder, strconv.FormatInt(request.UserID, 10), 1)
	if !isIllustrationRemoteSource(source) {
		return Illustration{}, errIllustrationUnsupportedSource
	}

	sourceKey := illustrationSourceKey(source)
	allowed := illustrationAllowedSources([]string{source})
	if cached, ok := p.cache.randomSource(p.now(), p.rnd, allowed, settings.AllowPrivate); ok {
		return cached, nil
	}
	policy := illustrationFlightKey(sourceKey, settings.AllowPrivate)
	if !p.backoff.available(policy) {
		return Illustration{}, errAvatarUnavailable
	}
	p.probes.mark(policy)
	image, err := p.fetchOne(ctx, source, settings.AllowPrivate, false)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Illustration{}, ctxErr
		}
		p.backoff.fail(policy)
		p.logFailure(source, err)
		return Illustration{}, err
	}
	p.backoff.success(policy)
	p.cache.add(image, sourceKey)
	return image, nil
}

// qqAvatar uses the shared pluginkit qlogo path: 640 px first, 100 px fallback,
// singleflight, then a 128 px JPEG cached for 24 hours under the plugin scope.
// A nil Store degrades to the in-memory hot cache without losing the card.
func (p *illustrationProvider) qqAvatar(ctx context.Context, request AvatarRequest) (Illustration, error) {
	uri, err := pluginkit.FetchQQAvatarDataURIWithStore(ctx, request.Store, request.UserID)
	if err != nil || uri == "" {
		return Illustration{}, errAvatarUnavailable
	}
	image, err := illustrationFromJPEGDataURI(uri)
	if err != nil {
		return Illustration{}, errAvatarUnavailable
	}
	return image, nil
}

// GroupAvatar resolves a group picture. avatar_enabled is the only switch, and
// the shared group fetcher keeps its own KV namespace so a group whose id equals
// a user id never returns that user's picture.
func (p *illustrationProvider) GroupAvatar(ctx context.Context, request GroupAvatarRequest) (Illustration, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if request.GroupID <= 0 {
		return Illustration{}, errAvatarUnavailable
	}
	if !illustrationSettingsFrom(p.view(request.AccountID, request.GroupID)).AvatarEnabled {
		return Illustration{}, errAvatarUnavailable
	}
	uri, err := pluginkit.FetchGroupAvatarDataURIWithStore(ctx, request.Store, request.GroupID)
	if err != nil || uri == "" {
		return Illustration{}, errAvatarUnavailable
	}
	image, err := illustrationFromJPEGDataURI(uri)
	if err != nil {
		return Illustration{}, errAvatarUnavailable
	}
	return image, nil
}

func illustrationFromJPEGDataURI(uri string) (Illustration, error) {
	const prefix = "data:image/jpeg;base64,"
	if !strings.HasPrefix(uri, prefix) {
		return Illustration{}, errAvatarUnavailable
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
	if err != nil || len(data) == 0 {
		return Illustration{}, errAvatarUnavailable
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Illustration{}, errAvatarUnavailable
	}
	mime, ok := illustrationMIME(format)
	if !ok {
		return Illustration{}, errAvatarUnavailable
	}
	return Illustration{
		Data:   data,
		MIME:   mime,
		Width:  config.Width,
		Height: config.Height,
		ID:     illustrationKey(data),
		Source: "qlogo",
	}, nil
}

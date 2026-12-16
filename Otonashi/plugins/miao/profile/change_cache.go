package profile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const profileChangeCardPrefix = "miao.profile.change"

// profileChangeCardKey is deliberately in a different namespace from
// profileDetailCardKey. A simulated image must never be served to a normal
// #面板 request, even when both refer to the same game/uid/character.
func profileChangeCardKey(request Request, generation string) string {
	changeKey := ""
	if request.Change != nil {
		changeKey = request.Change.CacheKey()
	}
	version := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%d\x00%t\x00%s",
		profileCardVersion, generation, request.Game, request.UID,
		request.Name, request.Mode, request.DamageIndex, request.LiangshiCalc,
		changeKey,
	)
	return pluginkit.CardPNGKey(profileChangeCardPrefix, version, "")
}

// loadProfileChangeWithStats performs the normal raw fetch but never writes the
// derived profile:v1 cache. The public provider applies request.Change inside
// renderNativeGenshin/renderNativeStarRail after decoding the original payload.
func (p *plugin) loadProfileChangeWithStats(ctx context.Context, store sdk.KVStore, request Request, timing *profileTiming) (map[string]any, error) {
	if request.Change == nil {
		return nil, errors.New("miao profile change is missing")
	}
	rawProvider, ok := p.provider.(rawProfileProvider)
	if !ok {
		return nil, errors.New("miao profile provider does not support simulated changes")
	}
	generation := p.profileCacheGeneration(ctx, store, request.Game, request.UID)
	if timing != nil {
		timing.generation = generation
	}
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), profileLoadTimeout)
	defer cancel()

	payload, rawHit, err := p.fetchRawProfile(loadCtx, store, request, generation, timing)
	if err != nil {
		return nil, err
	}
	if timing != nil {
		timing.rawCacheHit = rawHit
		timing.source = payload.Source
	}
	started := time.Now()
	data, err := rawProvider.RenderProfileRaw(loadCtx, request, payload)
	if timing != nil {
		timing.calcMS += time.Since(started).Milliseconds()
	}
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errors.New("miao profile change provider returned no data")
	}
	return data, nil
}

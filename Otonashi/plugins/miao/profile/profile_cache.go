package profile

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const rawProfileMagic = "MPR1"

type rawProfilePayload struct {
	Source string
	Game   string
	Raw    []byte
}

type rawProfileProvider interface {
	FetchProfileRaw(context.Context, Request) (rawProfilePayload, error)
	RenderProfileRaw(context.Context, Request, rawProfilePayload) (map[string]any, error)
}

type rawProfileListProvider interface {
	FetchProfileListRaw(context.Context, Request) (rawProfilePayload, error)
	RenderProfileListRaw(context.Context, Request, rawProfilePayload) (map[string]any, error)
}

type rawProfileLoad struct {
	done    chan struct{}
	payload rawProfilePayload
	err     error
}

func profileRawCacheKey(generation, game, uid string) string {
	if generation == "" {
		generation = "0"
	}
	return "profile-raw:v1:" + generation + ":" + game + ":" + uid
}

func encodeRawProfilePayload(payload rawProfilePayload) ([]byte, error) {
	if err := validateRawProfilePayload(payload); err != nil {
		return nil, err
	}
	if len(payload.Source) > 255 || len(payload.Game) > 255 {
		return nil, errors.New("miao profile raw metadata is too long")
	}
	var buffer bytes.Buffer
	buffer.Grow(4 + 1 + len(payload.Source) + 1 + len(payload.Game) + 4 + len(payload.Raw))
	buffer.WriteString(rawProfileMagic)
	buffer.WriteByte(byte(len(payload.Source)))
	buffer.WriteString(payload.Source)
	buffer.WriteByte(byte(len(payload.Game)))
	buffer.WriteString(payload.Game)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(payload.Raw)))
	buffer.Write(length[:])
	buffer.Write(payload.Raw)
	return buffer.Bytes(), nil
}

func decodeRawProfilePayload(encoded []byte) (rawProfilePayload, error) {
	if len(encoded) < 4+1+1+4 || string(encoded[:4]) != rawProfileMagic {
		return rawProfilePayload{}, errors.New("miao profile raw cache has an invalid header")
	}
	offset := 4
	sourceLength := int(encoded[offset])
	offset++
	if sourceLength == 0 || offset+sourceLength+1 > len(encoded) {
		return rawProfilePayload{}, errors.New("miao profile raw cache has an invalid source")
	}
	source := string(encoded[offset : offset+sourceLength])
	offset += sourceLength
	gameLength := int(encoded[offset])
	offset++
	if gameLength == 0 || offset+gameLength+4 > len(encoded) {
		return rawProfilePayload{}, errors.New("miao profile raw cache has an invalid game")
	}
	game := string(encoded[offset : offset+gameLength])
	offset += gameLength
	rawLength := int(binary.BigEndian.Uint32(encoded[offset : offset+4]))
	offset += 4
	if rawLength <= 0 || rawLength > publicProfileBodyLimit || offset+rawLength != len(encoded) {
		return rawProfilePayload{}, errors.New("miao profile raw cache has an invalid payload length")
	}
	payload := rawProfilePayload{Source: source, Game: game, Raw: append([]byte(nil), encoded[offset:]...)}
	if err := validateRawProfilePayload(payload); err != nil {
		return rawProfilePayload{}, err
	}
	return payload, nil
}

func (p *plugin) readRawProfile(ctx context.Context, store sdk.KVStore, key string) (rawProfilePayload, bool) {
	if store == nil || key == "" {
		return rawProfilePayload{}, false
	}
	encoded, err := store.Get(ctx, key)
	if err != nil {
		return rawProfilePayload{}, false
	}
	payload, err := decodeRawProfilePayload(encoded)
	if err != nil {
		_ = store.Delete(ctx, key)
		return rawProfilePayload{}, false
	}
	return payload, true
}

func (p *plugin) writeRawProfile(ctx context.Context, store sdk.KVStore, key string, payload rawProfilePayload) error {
	if store == nil || key == "" {
		return nil
	}
	encoded, err := encodeRawProfilePayload(payload)
	if err != nil {
		return err
	}
	return store.Set(ctx, key, encoded, p.cacheTTL)
}

// fetchRawProfile coalesces the upstream request by generation+game+uid, not by
// character. Different characters and damage modes share one payload while the
// per-identity derived map still gets its own cache entry.
func (p *plugin) fetchRawProfile(ctx context.Context, store sdk.KVStore, request Request, generation string, timing *profileTiming) (rawProfilePayload, bool, error) {
	provider, ok := p.provider.(rawProfileProvider)
	if !ok {
		return rawProfilePayload{}, false, errors.New("miao profile provider does not expose raw data")
	}
	key := profileRawCacheKey(generation, request.Game, request.UID)
	if payload, hit := p.readRawProfile(ctx, store, key); hit {
		return payload, true, nil
	}

	p.mu.Lock()
	if active, ok := p.rawLoads[key]; ok {
		p.mu.Unlock()
		started := time.Now()
		payload, err := waitRawProfileLoad(ctx, active)
		if timing != nil {
			timing.fetchMS += time.Since(started).Milliseconds()
		}
		return payload, false, err
	}
	active := &rawProfileLoad{done: make(chan struct{})}
	p.rawLoads[key] = active
	p.mu.Unlock()

	loadCtx, cancelLoad := context.WithTimeout(context.WithoutCancel(ctx), profileLoadTimeout)
	defer cancelLoad()
	started := time.Now()
	payload, err := provider.FetchProfileRaw(loadCtx, request)
	if timing != nil {
		timing.fetchMS += time.Since(started).Milliseconds()
	}
	if err == nil {
		err = validateRawProfilePayload(payload)
	}
	if err == nil {
		if writeErr := p.writeRawProfile(loadCtx, store, key, payload); writeErr != nil {
			// Attach only the sanitized detail: a KV backend may echo the key,
			// which contains the player UID.
			p.logWarn("miao profile raw cache write failed", "game", request.Game,
				"error", profileErrorDetail(writeErr, request.UID))
		}
	}
	p.mu.Lock()
	delete(p.rawLoads, key)
	active.payload, active.err = payload, err
	close(active.done)
	p.mu.Unlock()
	return payload, false, err
}

func waitRawProfileLoad(ctx context.Context, active *rawProfileLoad) (rawProfilePayload, error) {
	if active == nil {
		return rawProfilePayload{}, errors.New("miao profile raw load is missing")
	}
	select {
	case <-active.done:
		if active.err != nil {
			return rawProfilePayload{}, active.err
		}
		return active.payload, nil
	case <-ctx.Done():
		return rawProfilePayload{}, ctx.Err()
	}
}

func (p *plugin) fetchRawProfileDirect(ctx context.Context, request Request, timing *profileTiming) (rawProfilePayload, error) {
	provider, ok := p.provider.(rawProfileListProvider)
	if !ok {
		return rawProfilePayload{}, errors.New("miao profile provider does not expose raw profile lists")
	}
	started := time.Now()
	payload, err := provider.FetchProfileListRaw(ctx, request)
	if timing != nil {
		timing.fetchMS += time.Since(started).Milliseconds()
	}
	if err != nil {
		return rawProfilePayload{}, err
	}
	if err := validateRawProfilePayload(payload); err != nil {
		return rawProfilePayload{}, err
	}
	return payload, nil
}

func profileSourceFromData(data map[string]any) string {
	inner, _ := data["data"].(map[string]any)
	source, _ := inner["dataSource"].(string)
	switch source {
	case "MiniGG-Api":
		return "mgg"
	case "Enka.Network":
		return "enka"
	case "Mihomo":
		return "homo"
	case "EnkaHSR":
		return "enkaHSR"
	default:
		return ""
	}
}

func profileDataSource(source string) string {
	switch source {
	case "mgg":
		return "MiniGG-Api"
	case "enka":
		return "Enka.Network"
	case "homo":
		return "Mihomo"
	case "enkaHSR":
		return "EnkaHSR"
	default:
		return ""
	}
}

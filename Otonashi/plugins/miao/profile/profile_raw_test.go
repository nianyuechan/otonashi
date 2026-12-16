package profile

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type profileRawTestProvider struct {
	fetchCalls      int
	renderCalls     int
	listFetchCalls  int
	listRenderCalls int
	fetchErr        error
}

func (p *profileRawTestProvider) Profile(context.Context, Request) (map[string]any, error) {
	return nil, errors.New("raw test provider must use FetchProfileRaw")
}

func (p *profileRawTestProvider) FetchProfileRaw(context.Context, Request) (rawProfilePayload, error) {
	p.fetchCalls++
	if p.fetchErr != nil {
		return rawProfilePayload{}, p.fetchErr
	}
	return rawProfilePayload{Source: "mgg", Game: "gs", Raw: []byte(`{"playerInfo":{}}`)}, nil
}

func (p *profileRawTestProvider) RenderProfileRaw(context.Context, Request, rawProfilePayload) (map[string]any, error) {
	p.renderCalls++
	return map[string]any{
		"uid": "100000001", "game": "gs",
		"data": map[string]any{"name": "雷电将军", "dataSource": "MiniGG-Api"},
	}, nil
}

func (p *profileRawTestProvider) ProfileList(context.Context, Request) (map[string]any, error) {
	return nil, errors.New("raw test provider must use FetchProfileListRaw")
}

func (p *profileRawTestProvider) FetchProfileListRaw(context.Context, Request) (rawProfilePayload, error) {
	p.listFetchCalls++
	return rawProfilePayload{Source: "mgg", Game: "gs", Raw: []byte(`{"playerInfo":{}}`)}, nil
}

func (p *profileRawTestProvider) RenderProfileListRaw(context.Context, Request, rawProfilePayload) (map[string]any, error) {
	p.listRenderCalls++
	return map[string]any{
		"uid": "100000001", "game": "gs", "chars": []any{},
		"servName": "MiniGG-Api", "hasNew": false, "msg": "",
	}, nil
}

func TestProfileRawCacheSharedByCharacterAndMode(t *testing.T) {
	provider := &profileRawTestProvider{}
	instance := New(Options{Provider: provider, CacheTTL: time.Hour}).(*plugin)
	store := &profileTestStore{}
	ctx := context.Background()
	for _, request := range []Request{
		{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"},
		{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "dmg"},
		{Name: "胡桃", UID: "100000001", Game: "gs", Mode: "artis"},
	} {
		if _, err := instance.loadProfile(ctx, store, request); err != nil {
			t.Fatal(err)
		}
	}
	if provider.fetchCalls != 1 {
		t.Fatalf("raw fetches = %d, want one payload shared by three identities", provider.fetchCalls)
	}
	if provider.renderCalls != 3 {
		t.Fatalf("raw renders = %d, want one local conversion per identity", provider.renderCalls)
	}
	generation := instance.profileCacheGeneration(ctx, store, "gs", "100000001")
	if _, err := store.Get(ctx, profileRawCacheKey(generation, "gs", "100000001")); err != nil {
		t.Fatalf("raw cache was not written: %v", err)
	}
}

func TestProfileRefreshSeedsRawForTheNextGeneration(t *testing.T) {
	provider := &profileRawTestProvider{}
	instance := New(Options{Provider: provider, CacheTTL: time.Hour}).(*plugin)
	store := &profileTestStore{}
	ctx := context.Background()
	request := Request{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"}
	if _, err := instance.loadProfile(ctx, store, request); err != nil {
		t.Fatal(err)
	}
	if _, err := instance.refreshProfileList(ctx, store, request); err != nil {
		t.Fatal(err)
	}
	generation := instance.profileCacheGeneration(ctx, store, "gs", "100000001")
	if generation == "" || generation == "0" {
		t.Fatalf("generation did not advance: %q", generation)
	}
	if _, err := store.Get(ctx, profileRawCacheKey(generation, "gs", "100000001")); err != nil {
		t.Fatalf("refresh did not seed raw under the new generation: %v", err)
	}
	beforeFetch, beforeRender := provider.fetchCalls, provider.renderCalls
	if _, err := instance.loadProfile(ctx, store, request); err != nil {
		t.Fatal(err)
	}
	if provider.fetchCalls != beforeFetch {
		t.Fatalf("post-refresh query fetched upstream again: %d -> %d", beforeFetch, provider.fetchCalls)
	}
	if provider.renderCalls <= beforeRender {
		t.Fatal("post-refresh query did not derive a fresh card from the seeded raw payload")
	}
}

func TestProfileProviderFailureDoesNotWriteCaches(t *testing.T) {
	provider := &profileRawTestProvider{fetchErr: errors.New("upstream unavailable")}
	instance := New(Options{Provider: provider, CacheTTL: time.Hour}).(*plugin)
	store := &profileTestStore{}
	request := Request{Name: "雷电将军", UID: "100000001", Game: "gs", Mode: "profile"}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := instance.loadProfile(context.Background(), store, request); err == nil {
			t.Fatal("provider failure was swallowed")
		}
	}
	if provider.fetchCalls != 2 {
		t.Fatalf("failed loads were cached: fetches = %d", provider.fetchCalls)
	}
	generation := instance.profileCacheGeneration(context.Background(), store, "gs", "100000001")
	for _, key := range []string{
		profileRawCacheKey(generation, "gs", "100000001"),
		instance.profileCacheKeyForGeneration(request, generation),
	} {
		if _, err := store.Get(context.Background(), key); !errors.Is(err, sdk.ErrKeyNotFound) {
			t.Fatalf("cache key %q exists after a failed load: %v", key, err)
		}
	}
}

package profile

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type uidListFixture struct {
	instance *plugin
	c        *sdk.Context
	expected map[string]any
	gsUID    string
	srUID    string
}

// uidListBaselineFixture replays the three recorded upstream responses through
// the real provider, then binds the same uids as the original screenshot:
// two Genshin uids, one Star Rail uid, and no ZZZ binding. The account uids
// come from the internal evidence only, never from the public test source.
func uidListBaselineFixture(t *testing.T) uidListFixture {
	t.Helper()
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	root := os.Getenv("MIAO_TRSS_ROOT")
	if evidence == "" || root == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE and MIAO_TRSS_ROOT to verify the uid-list card")
	}
	read := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join(evidence, "raw", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	rawGS, rawAlt, rawSR := read("gs-minigg.json"), read("gs-minigg-alt.json"), read("sr-mihomo.json")
	expected := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", "uid-list.json"))
	uidsOf := func(index int) []string {
		games, _ := expected["uids"].([]any)
		if index >= len(games) {
			t.Fatalf("uid-list evidence has no game at index %d", index)
		}
		entries, _ := games[index].(map[string]any)["uidList"].([]any)
		uids := make([]string, 0, len(entries))
		for _, value := range entries {
			uids = append(uids, value.(map[string]any)["uid"].(string))
		}
		return uids
	}
	gsUIDs, srUIDs := uidsOf(0), uidsOf(1)
	if len(gsUIDs) < 2 || len(srUIDs) < 1 {
		t.Fatalf("uid-list evidence uids = %v / %v", gsUIDs, srUIDs)
	}
	gsUID, gsAltUID, srUID := gsUIDs[0], gsUIDs[1], srUIDs[0]
	provider := NewPublicProvider(PublicProviderOptions{
		ResourceRoot: root,
		HTTPClient: &http.Client{Transport: publicRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			raw := rawGS
			switch {
			case strings.Contains(request.URL.Path, gsAltUID):
				raw = rawAlt
			case strings.Contains(request.URL.Path, srUID):
				raw = rawSR
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(raw)), Header: http.Header{}}, nil
		})},
	})
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour}).(*plugin)
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &profileTestStore{}
	// The original PlayerData is cumulative: historical avatars stay in the
	// store across refreshes, and the smallest one (1006 银狼) supplies the
	// Star Rail face/banner even though it is absent from the latest response.
	history := []any{map[string]any{"id": 1006, "name": "银狼", "isNew": float64(0)}}
	for _, id := range []int{1102, 1208, 1225, 1303, 1306, 1308, 1310, 1403, 1409, 8008, 8010} {
		history = append(history, map[string]any{"id": id, "name": fmt.Sprintf("历史角色%d", id), "isNew": float64(0)})
	}
	cachedRaw, err := json.Marshal(map[string]any{"chars": history, "updateTime": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	store.values = map[string][]byte{profileListStoreKey("sr", srUID): cachedRaw}
	for _, request := range []Request{{UID: gsUID, Game: "gs"}, {UID: gsAltUID, Game: "gs"}, {UID: srUID, Game: "sr"}} {
		if _, err := instance.refreshProfileList(context.Background(), store, request); err != nil {
			t.Fatalf("refreshProfileList %s: %v", request.UID, err)
		}
	}
	for game, uids := range map[string][]string{"gs": {gsUID, gsAltUID}, "sr": {srUID}} {
		for _, uid := range uids {
			if err := instance.mutateBinding(context.Background(), store, game, 10000, 20000, func(binding *profileBinding) error {
				binding.add(uid)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The screenshot keeps the first Genshin uid current, not the latest one.
	if err := instance.mutateBinding(context.Background(), store, "gs", 10000, 20000, func(binding *profileBinding) error {
		binding.Main = 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c := &sdk.Context{
		Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#uid")}},
		Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
		Store:   store,
	}
	return uidListFixture{instance: instance, c: c, expected: expected, gsUID: gsUID, srUID: srUID}
}

func TestUIDListRenderDataMatchesBaseline(t *testing.T) {
	fixture := uidListBaselineFixture(t)
	view, err := fixture.instance.buildUIDListData(context.Background(), fixture.c)
	if err != nil {
		t.Fatalf("buildUIDListData: %v", err)
	}
	expectedGames := fixture.expected["uids"].([]any)
	if len(view.Games) != 2 || view.Total != view.GSCount+view.SRCount {
		t.Fatalf("native UID view = %+v", view)
	}
	for gameIndex := 0; gameIndex < 2; gameIndex++ {
		expectedGame := expectedGames[gameIndex].(map[string]any)
		expectedEntries := expectedGame["uidList"].([]any)
		actualGame := view.Games[gameIndex]
		if actualGame.Key != expectedGame["key"] || actualGame.Name != expectedGame["name"] || len(actualGame.Entries) != len(expectedEntries) {
			t.Fatalf("game %d = %+v, want %+v", gameIndex, actualGame, expectedGame)
		}
		for entryIndex, rawEntry := range expectedEntries {
			expectedEntry := rawEntry.(map[string]any)
			actualEntry := actualGame.Entries[entryIndex]
			if actualEntry.UID != expectedEntry["uid"] || actualEntry.Name != expectedEntry["name"] || actualEntry.Level != int(expectedEntry["level"].(float64)) || actualEntry.Face != expectedEntry["face"] || actualEntry.Current != (expectedGame["uid"] == actualEntry.UID) {
				t.Errorf("entry %d/%d = %+v, want %+v", gameIndex, entryIndex, actualEntry, expectedEntry)
			}
		}
	}
}

func TestUIDListReplyUsesImageCard(t *testing.T) {
	fixture := uidListBaselineFixture(t)
	renderer := &profileTestRenderer{}
	sender := &profileTestSender{}
	fixture.c.Render, fixture.c.Sender = renderer, sender
	result, err := fixture.instance.replyUIDList(context.Background(), fixture.c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("replyUIDList result=%v error=%v", result, err)
	}
	if len(renderer.requests) != 1 {
		t.Fatalf("uid-list render requests = %d, want the image card", len(renderer.requests))
	}
	if len(sender.outgoing) != 1 || sender.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("uid-list replies = %+v, want one image", sender.outgoing)
	}
	html := renderer.requests[0].HTML
	firstGSName := fixture.expected["uids"].([]any)[0].(map[string]any)["uidList"].([]any)[0].(map[string]any)["name"].(string)
	for _, want := range []string{fixture.gsUID, firstGSName, "星穹铁道", "当前使用", "OTONASHI · 音无", "UID BINDINGS"} {
		if !strings.Contains(html, want) {
			t.Errorf("uid-list HTML misses %q", want)
		}
	}

	repeatRenderer := &profileTestRenderer{}
	repeatSender := &profileTestSender{}
	fixture.c.Render, fixture.c.Sender = repeatRenderer, repeatSender
	result, err = fixture.instance.replyUIDList(context.Background(), fixture.c)
	if err != nil || result != sdk.Stop {
		t.Fatalf("repeat replyUIDList result=%v error=%v", result, err)
	}
	if len(repeatRenderer.requests) != 0 {
		t.Fatalf("repeat uid query entered Chromium %d times", len(repeatRenderer.requests))
	}
	if len(repeatSender.outgoing) != 1 || repeatSender.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("repeat uid replies = %+v", repeatSender.outgoing)
	}
}

func TestUIDListCardFallsBackToTextWithoutRenderer(t *testing.T) {
	h := newBindingHarness(t)
	h.replyText(t, "miao.profile.bind", "#绑定100000001")
	reply := h.replyText(t, "miao.profile.uid", "#uid")
	if !strings.Contains(reply, "1: 100000001 (绑定 Uid) ☑") {
		t.Fatalf("text fallback = %q", reply)
	}
}

type uidListRender struct {
	FilePath string
	HTML     string
}

type uidListRecordingRenderer struct {
	mu      sync.Mutex
	renders []uidListRender
}

func (r *uidListRecordingRenderer) Render(_ context.Context, request sdk.RenderRequest) (sdk.RenderImage, error) {
	r.mu.Lock()
	r.renders = append(r.renders, uidListRender{FilePath: request.FilePath, HTML: request.HTML})
	r.mu.Unlock()
	return sdk.RenderImage{Data: []byte{0x89, 'P', 'N', 'G'}, Width: 1, Height: 1, Format: "png"}, nil
}

func (r *uidListRecordingRenderer) RenderWithFallback(ctx context.Context, request sdk.RenderRequest) sdk.RenderOutcome {
	image, err := r.Render(ctx, request)
	return sdk.RenderOutcome{Image: &image, Err: err}
}

func TestUIDListConcurrentRepliesDoNotMixBindings(t *testing.T) {
	root := writeProfilePluginResources(t)
	instance := New(Options{Provider: &profileTestProvider{data: map[string]any{}}, ResourceRoot: root}).(*plugin)
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &profileTestStore{}
	const replies = 6
	uids := make([]string, 0, replies)
	for index := 0; index < replies; index++ {
		uid := fmt.Sprintf("10000010%d", index)
		uids = append(uids, uid)
		raw, err := json.Marshal(profileBinding{UIDs: []string{uid}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set(context.Background(), profileBindingStoreKey("gs", 10000, int64(20000+index)), raw, 0); err != nil {
			t.Fatal(err)
		}
	}

	renderer := &uidListRecordingRenderer{}
	var wait sync.WaitGroup
	failures := make(chan error, replies)
	for index := 0; index < replies; index++ {
		index := index
		wait.Add(1)
		go func() {
			defer wait.Done()
			c := &sdk.Context{
				Event:   &sdk.Event{SelfID: 10000, UserID: int64(20000 + index), GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text("#uid")}},
				Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: int64(20000 + index), GroupID: 30000, MessageType: "group"},
				Sender:  &profileTestSender{}, Render: renderer, Store: store,
			}
			if _, err := instance.replyUIDList(context.Background(), c); err != nil {
				failures <- err
			}
		}()
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent reply: %v", err)
	}
	if len(renderer.renders) != replies {
		t.Fatalf("renders = %d, want %d", len(renderer.renders), replies)
	}
	rendered := map[string]int{}
	for index, render := range renderer.renders {
		if render.FilePath != "" {
			t.Fatalf("render %d unexpectedly used file://", index)
		}
		matched := ""
		for _, uid := range uids {
			if strings.Contains(render.HTML, uid) {
				if matched != "" {
					t.Fatalf("render %d mixes uids %q and %q", index, matched, uid)
				}
				matched = uid
			}
		}
		if matched == "" {
			t.Fatalf("render %d document holds no bound uid", index)
		}
		rendered[matched]++
	}
	for _, uid := range uids {
		if rendered[uid] != 1 {
			t.Fatalf("uid %q was rendered %d times, want exactly one", uid, rendered[uid])
		}
	}
}

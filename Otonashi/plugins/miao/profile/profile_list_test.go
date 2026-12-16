package profile

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func TestNativeStarRailProfileListLiveEvidence(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	root := os.Getenv("MIAO_TRSS_ROOT")
	if evidence == "" || root == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE and MIAO_TRSS_ROOT to verify native profile lists")
	}
	raw, err := os.ReadFile(filepath.Join(evidence, "raw", "sr-mihomo.json"))
	if err != nil {
		t.Fatal(err)
	}
	expected := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", "sr-mihomo-list.json"))
	// The recorded response keeps the real account uid; take it from the
	// evidence instead of hardcoding it in the public repository.
	listUID, _ := expected["uid"].(string)
	if listUID == "" {
		t.Fatal("captured Star Rail list has no uid")
	}
	timestamp := int64(expected["rankCfg"].(map[string]any)["timestamp"].(float64))
	now := time.UnixMilli(timestamp).In(time.Local)
	updated, err := renderNativeStarRailProfileList(raw, "homo", Request{UID: listUID}, root, now)
	if err != nil {
		t.Fatalf("renderNativeStarRailProfileList: %v", err)
	}
	updated = nativeSRTestNormalizeJSON(t, updated)
	expectedChars := expected["chars"].([]any)
	var expectedUpdated []any
	for _, char := range expectedChars {
		if char.(map[string]any)["isNew"] == float64(1) {
			expectedUpdated = append(expectedUpdated, char)
		}
	}
	if diff := nativeSRTestDiff("chars", expectedUpdated, updated["chars"]); diff != "" {
		t.Fatal(diff)
	}
	for _, key := range []string{"uid", "servName", "msg", "hasNew", "groupRank", "allowRank", "elem"} {
		if diff := nativeSRTestDiff(key, expected[key], updated[key]); diff != "" {
			t.Error(diff)
		}
	}

	cached := nativeProfileListCachedFixture(expected)
	merged := mergeNativeProfileList(cached, updated)
	merged = nativeSRTestNormalizeJSON(t, merged)
	if diff := nativeSRTestDiff("chars", expectedChars, merged["chars"]); diff != "" {
		t.Fatal(diff)
	}
	if len(merged["chars"].([]any)) != 20 {
		t.Fatalf("merged character count = %d, want 20", len(merged["chars"].([]any)))
	}
	for _, key := range []string{"save_id", "uid", "chars", "servName", "hasNew", "msg", "groupRank", "updateTime", "allowRank", "rankCfg", "elem"} {
		if diff := nativeSRTestDiff(key, expected[key], merged[key]); diff != "" {
			t.Error(diff)
		}
	}
}

func TestNativeGenshinProfileListLiveEvidence(t *testing.T) {
	evidence := os.Getenv("MIAO_LIVE_EVIDENCE")
	root := os.Getenv("MIAO_TRSS_ROOT")
	if evidence == "" || root == "" {
		t.Skip("set MIAO_LIVE_EVIDENCE and MIAO_TRSS_ROOT to verify the native Genshin profile list")
	}
	raw, err := os.ReadFile(filepath.Join(evidence, "raw", "gs-minigg.json"))
	if err != nil {
		t.Fatal(err)
	}
	expected := nativeSRTestReadJSON(t, filepath.Join(evidence, "render-data", "gs-minigg-list.json"))
	listUID, _ := expected["uid"].(string)
	if listUID == "" {
		t.Fatal("captured Genshin list has no uid")
	}
	timestamp := int64(expected["rankCfg"].(map[string]any)["timestamp"].(float64))
	now := time.UnixMilli(timestamp).In(time.Local)
	updated, err := renderNativeGenshinProfileList(raw, "mgg", Request{UID: listUID, Game: "gs"}, root, now)
	if err != nil {
		t.Fatalf("renderNativeGenshinProfileList: %v", err)
	}
	updated = nativeSRTestNormalizeJSON(t, updated)
	if diff := nativeSRTestDiff("chars", expected["chars"], updated["chars"]); diff != "" {
		t.Fatal(diff)
	}
	for _, key := range []string{"uid", "servName", "msg", "hasNew", "groupRank", "allowRank", "elem"} {
		if diff := nativeSRTestDiff(key, expected[key], updated[key]); diff != "" {
			t.Error(diff)
		}
	}
	cached := map[string]any{"chars": []any{}, "updateTime": expected["updateTime"]}
	merged := nativeSRTestNormalizeJSON(t, mergeNativeProfileList(cached, updated))
	if len(merged["chars"].([]any)) != 8 {
		t.Fatalf("merged character count = %d, want 8", len(merged["chars"].([]any)))
	}
	for _, key := range []string{"save_id", "uid", "chars", "servName", "hasNew", "msg", "groupRank", "updateTime", "allowRank", "rankCfg", "elem"} {
		if diff := nativeSRTestDiff(key, expected[key], merged[key]); diff != "" {
			t.Error(diff)
		}
	}
}

func TestNativeGenshinProfileListRejectsUnknownCharacters(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "gs", `{}`)
	raw := []byte(`{"playerInfo":{},"avatarInfoList":[{"avatarId":10000052,"propMap":{"4001":{"val":"90"}}}]}`)
	if _, err := renderNativeGenshinProfileList(raw, "mgg", Request{UID: "100000001", Game: "gs"}, root, time.Now()); err == nil {
		t.Fatal("unknown character metadata was accepted")
	}
}

func TestNativeStarRailProfileListRejectsUnknownCharacters(t *testing.T) {
	root := t.TempDir()
	writePublicCharacterCatalog(t, root, "sr", `{}`)
	raw := []byte(`{"detailInfo":{"avatarDetailList":[{"avatarId":1503,"level":80,"rank":0}]}}`)
	if _, err := renderNativeStarRailProfileList(raw, "homo", Request{UID: "100000002"}, root, time.Now()); err == nil {
		t.Fatal("unknown character metadata was accepted")
	}
}

func nativeProfileListCachedFixture(expected map[string]any) map[string]any {
	cached := map[string]any{"chars": []any{}, "updateTime": expected["updateTime"]}
	chars := cached["chars"].([]any)
	newIDs := map[int]bool{1508: true, 1506: true, 1503: true, 1502: true, 1501: true, 1015: true}
	for _, value := range expected["chars"].([]any) {
		char := value.(map[string]any)
		id := int(char["id"].(float64))
		if newIDs[id] {
			continue
		}
		copyChar := map[string]any{}
		for key, item := range char {
			copyChar[key] = item
		}
		copyChar["isNew"] = float64(0)
		chars = append(chars, copyChar)
	}
	cached["chars"] = chars
	return cached
}

type profileListTestProvider struct {
	listData  map[string]any
	listCalls []Request
}

func (p *profileListTestProvider) Profile(context.Context, Request) (map[string]any, error) {
	return nil, nil
}

func (p *profileListTestProvider) ProfileList(_ context.Context, request Request) (map[string]any, error) {
	p.listCalls = append(p.listCalls, request)
	return p.listData, nil
}

func profileListCommandChar(id int, name string, isNew int) map[string]any {
	return map[string]any{
		"id": id, "face": "/meta-sr/character/" + name + "/imgs/face.webp", "name": name,
		"abbr": name, "star": 5, "level": 80, "cons": 0, "isNew": isNew,
	}
}

func profileListCommandData(chars ...any) map[string]any {
	return map[string]any{
		"save_id": "100000002", "uid": "100000002", "chars": chars,
		"servName": "Mihomo", "hasNew": false, "msg": "", "groupRank": false,
		"updateTime": map[string]any{"profile": "12-01 06:16"}, "allowRank": false,
		"rankCfg": map[string]any{"status": 0, "limitTxt": "无限制", "time": "12-01 06:16", "number": 15},
		"elem":    "sr",
	}
}

func TestProfileListRefreshAndQueryMatchOriginalInteraction(t *testing.T) {
	root := writeProfilePluginResources(t)
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"trss-yunzai","version":"3.1.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	updated := profileListCommandData(profileListCommandChar(1407, "遐蝶", 1))
	updated["hasNew"] = true
	updated["msg"] = "获取角色面板数据成功"
	provider := &profileListTestProvider{listData: updated}
	instance := New(Options{Provider: provider, ResourceRoot: root, CacheTTL: time.Hour})
	router := &profileTestRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatal(err)
	}
	if len(router.rules) != 9 || router.rules["miao.profile.list"].Pattern != profileListRulePattern.String() || router.rules["miao.profile.refresh"].Pattern != profileRefreshRulePattern.String() {
		t.Fatalf("registered rules = %+v", router.rules)
	}
	if err := instance.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	store := &profileTestStore{values: map[string][]byte{
		"profile-bind:v1:10000:20000:sr": []byte("100000002"),
	}}
	cached := profileListCommandData(profileListCommandChar(1308, "昔涟", 0))
	cachedRaw, err := json.Marshal(cached)
	if err != nil {
		t.Fatal(err)
	}
	store.values["profile-list:v1:sr:100000002"] = cachedRaw
	newContext := func(text string, sender *profileTestSender, renderer *profileTestRenderer) *sdk.Context {
		return &sdk.Context{
			Event:   &sdk.Event{SelfID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group", Message: []sdk.Segment{sdk.Text(text)}},
			Runtime: sdk.RuntimeContext{AccountID: 10000, UserID: 20000, GroupID: 30000, MessageType: "group"},
			Sender:  sender, Render: renderer, Store: store,
		}
	}
	refreshSender := &profileTestSender{}
	refreshRenderer := &profileTestRenderer{}
	result, err := router.handlers["miao.profile.refresh"](context.Background(), newContext("*更新面板", refreshSender, refreshRenderer))
	if err != nil || result != sdk.Stop {
		t.Fatalf("refresh result=%v error=%v", result, err)
	}
	if len(provider.listCalls) != 1 || provider.listCalls[0].UID != "100000002" || provider.listCalls[0].Game != "sr" {
		t.Fatalf("ProfileList calls = %+v", provider.listCalls)
	}
	if len(refreshSender.outgoing) != 2 {
		t.Fatalf("refresh replies = %d, want guide then image", len(refreshSender.outgoing))
	}
	guide := refreshSender.outgoing[0].Message[0]
	if guide.Type != "text" || guide.Data["text"] != "开始获取uid:100000002的数据，可能会需要一定时间~" {
		t.Fatalf("refresh guide = %+v", guide)
	}
	if refreshSender.outgoing[1].Message[0].Type != "image" || len(refreshRenderer.requests) != 1 {
		t.Fatalf("refresh image/render = %+v / %d", refreshSender.outgoing, len(refreshRenderer.requests))
	}
	for _, want := range []string{"#面板列表", "Mihomo", "OTONASHI · 音无", `class="character-new"`} {
		if !strings.Contains(refreshRenderer.requests[0].HTML, want) {
			t.Errorf("refresh HTML misses %q", want)
		}
	}
	stored, err := decodeProfile(store.values["profile-list:v1:sr:100000002"])
	if err != nil {
		t.Fatal(err)
	}
	if stored["hasNew"] != false || stored["msg"] != "" || len(stored["chars"].([]any)) != 2 {
		t.Fatalf("stored cumulative list = %#v", stored)
	}
	for _, value := range stored["chars"].([]any) {
		if value.(map[string]any)["isNew"] != float64(0) {
			t.Fatalf("update marker leaked into stored list: %#v", value)
		}
	}

	querySender := &profileTestSender{}
	queryRenderer := &profileTestRenderer{}
	result, err = router.handlers["miao.profile.list"](context.Background(), newContext("#星铁面板列表", querySender, queryRenderer))
	if err != nil || result != sdk.Stop {
		t.Fatalf("query result=%v error=%v", result, err)
	}
	if len(provider.listCalls) != 1 {
		t.Fatalf("cached query triggered upstream calls: %+v", provider.listCalls)
	}
	if len(querySender.outgoing) != 1 || querySender.outgoing[0].Message[0].Type != "image" || len(queryRenderer.requests) != 1 {
		t.Fatalf("query replies/renders = %+v / %d", querySender.outgoing, len(queryRenderer.requests))
	}
	if strings.Contains(queryRenderer.requests[0].HTML, `class="character-new"`) || strings.Contains(queryRenderer.requests[0].HTML, "获取角色面板数据成功") {
		t.Fatal("cached query retained refresh-only markers")
	}

	repeatSender := &profileTestSender{}
	repeatRenderer := &profileTestRenderer{}
	result, err = router.handlers["miao.profile.list"](context.Background(), newContext("#星铁面板列表", repeatSender, repeatRenderer))
	if err != nil || result != sdk.Stop {
		t.Fatalf("repeat query result=%v error=%v", result, err)
	}
	if len(repeatRenderer.requests) != 0 {
		t.Fatalf("repeat list query entered Chromium %d times", len(repeatRenderer.requests))
	}
	if len(repeatSender.outgoing) != 1 || repeatSender.outgoing[0].Message[0].Type != "image" {
		t.Fatalf("repeat list query replies = %+v", repeatSender.outgoing)
	}
}

type profileListConflictStore struct {
	*profileTestStore
	injected bool
	casCalls int
}

func (s *profileListConflictStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	s.casCalls++
	if key == "profile-list:v1:sr:100000002" && !s.injected {
		s.injected = true
		competing, err := json.Marshal(profileListCommandData(profileListCommandChar(1503, "真珠", 0)))
		if err != nil {
			return false, err
		}
		if err := s.Set(ctx, key, competing, ttl); err != nil {
			return false, err
		}
		return false, nil
	}
	return s.profileTestStore.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
}

func TestProfileListRefreshRetriesCASWithoutLosingConcurrentCharacters(t *testing.T) {
	updated := profileListCommandData(profileListCommandChar(1407, "遐蝶", 1))
	provider := &profileListTestProvider{listData: updated}
	instance := New(Options{Provider: provider}).(*plugin)
	store := &profileListConflictStore{profileTestStore: &profileTestStore{}}
	got, err := instance.refreshProfileList(context.Background(), store, Request{UID: "100000002", Game: "sr"})
	if err != nil {
		t.Fatal(err)
	}
	if store.casCalls < 2 || len(got["chars"].([]any)) != 2 {
		t.Fatalf("CAS calls/chars = %d / %#v", store.casCalls, got["chars"])
	}
	stored, err := decodeProfile(store.values["profile-list:v1:sr:100000002"])
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int]bool{}
	for _, value := range stored["chars"].([]any) {
		ids[nativeProfileListInt(value.(map[string]any)["id"])] = true
	}
	if !ids[1407] || !ids[1503] {
		t.Fatalf("concurrent character was lost: %#v", ids)
	}
}

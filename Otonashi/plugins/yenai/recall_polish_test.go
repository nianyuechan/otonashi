package yenai

// recall_polish_test.go covers the 2026-12-15 recall notification upgrade:
// structured stash records with legacy array compatibility, the bounded group
// name cache, sender snapshots, the new group/friend notice texts, optional
// avatars with strong text fallback, and the avatar switch.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

var (
	_ sdk.Querier           = (*groupInfoQueryStub)(nil)
	_ sdk.GroupInfoQuerier  = (*groupInfoQueryStub)(nil)
	_ sdk.GroupMemberLister = (*groupInfoQueryStub)(nil)
)

// groupInfoQueryStub implements the optional GroupInfoQuerier extension in
// addition to the stable fakeQuerier, recording call counts and the lookup
// deadlines the plugin applies.
type groupInfoQueryStub struct {
	fakeQuerier
	groupName         string
	groupInfoErr      error
	groupCalls        int
	lastGroupID       int64
	hasDeadline       bool
	deadlineLeft      time.Duration
	blockUntilCtxDone bool
	memberBlock       bool
	memberHasDeadline bool
	memberDeadline    time.Duration
}

func (q *groupInfoQueryStub) GetGroupInfo(ctx context.Context, groupID int64) (sdk.GroupInfo, error) {
	q.groupCalls++
	q.lastGroupID = groupID
	if deadline, ok := ctx.Deadline(); ok {
		q.hasDeadline = true
		q.deadlineLeft = time.Until(deadline)
	}
	if q.blockUntilCtxDone {
		<-ctx.Done()
		return sdk.GroupInfo{}, ctx.Err()
	}
	if q.groupInfoErr != nil {
		return sdk.GroupInfo{}, q.groupInfoErr
	}
	return sdk.GroupInfo{GroupID: groupID, GroupName: q.groupName}, nil
}

func (q *groupInfoQueryStub) GetGroupMemberInfo(ctx context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	q.memberCalls = append(q.memberCalls, groupID)
	if deadline, ok := ctx.Deadline(); ok {
		q.memberHasDeadline = true
		q.memberDeadline = time.Until(deadline)
	}
	if q.memberBlock {
		<-ctx.Done()
		return sdk.GroupMemberInfo{}, ctx.Err()
	}
	if q.err != nil {
		return sdk.GroupMemberInfo{}, q.err
	}
	if info, ok := q.byUser[userID]; ok {
		return info, nil
	}
	return q.member, nil
}

func recallNoticeEvent(noticeType string, groupID, userID, operatorID, messageID int64) *sdk.Event {
	return &sdk.Event{
		PostType: "notice", NoticeType: noticeType, GroupID: groupID,
		UserID: userID, OperatorID: operatorID, MessageID: messageID, Time: 1765000000,
	}
}

func recallTestPlugin(now *time.Time, options AssistantOptions) *assistantPlugin {
	if options.Now == nil {
		options.Now = func() time.Time { return *now }
	}
	if options.Location == nil {
		options.Location = time.UTC
	}
	return NewAssistantWithOptions(options).(*assistantPlugin)
}

func forwardNodeName(t *testing.T, segment sdk.Segment) string {
	t.Helper()
	if segment.Type != "forward" {
		t.Fatalf("segment = %+v, want forward", segment)
	}
	content, ok := segment.Data["content"].([]map[string]any)
	if !ok || len(content) != 1 {
		t.Fatalf("forward content = %#v", segment.Data["content"])
	}
	data, ok := content[0]["data"].(map[string]any)
	if !ok {
		t.Fatalf("forward node data = %#v", content[0])
	}
	name, _ := data["name"].(string)
	return name
}

func imageSegmentBytes(t *testing.T, segment sdk.Segment) []byte {
	t.Helper()
	if segment.Type != "image" {
		t.Fatalf("segment type = %q, want image", segment.Type)
	}
	file, _ := segment.Data["file"].(string)
	const prefix = "base64://"
	if !strings.HasPrefix(file, prefix) {
		t.Fatalf("image file = %q", file)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, prefix))
	if err != nil {
		t.Fatalf("decode image payload: %v", err)
	}
	return data
}

func TestReadRecallStashDecodesLegacyAndStructuredRecords(t *testing.T) {
	store := newFakeStore()
	ctx := context.Background()
	c := newContext(nil, &fakeSender{}, store, nil)

	legacy, err := json.Marshal([]sdk.Segment{sdk.Text("legacy")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, recallKey(1, 1), legacy, time.Minute); err != nil {
		t.Fatal(err)
	}
	segments, name, ok := readRecallStash(ctx, c, 1)
	if !ok || name != "" || len(segments) != 1 || segments[0].Data["text"] != "legacy" {
		t.Fatalf("legacy decode = %+v, %q, %v", segments, name, ok)
	}

	messyName := strings.Repeat("名", 40) + "a\nb\tc\x01d"
	structured, err := json.Marshal(recallStashRecord{
		SenderName: messyName,
		Segments:   []sdk.Segment{sdk.Text("structured")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, recallKey(1, 2), structured, time.Minute); err != nil {
		t.Fatal(err)
	}
	segments, name, ok = readRecallStash(ctx, c, 2)
	if !ok || len(segments) != 1 || segments[0].Data["text"] != "structured" {
		t.Fatalf("structured decode = %+v, %q, %v", segments, name, ok)
	}
	if want := strings.Repeat("名", recallDisplayNameMaxRunes); name != want {
		t.Fatalf("sanitized sender name = %q, want %q", name, want)
	}
	if len([]rune(name)) > recallDisplayNameMaxRunes || strings.ContainsAny(name, "\n\t\x01") {
		t.Fatalf("sender name not sanitized: %q", name)
	}

	rejected := map[int64]string{
		3: `{"unrelated":1}`,
		4: `{"segments":null}`,
		5: `null`,
		6: `"just a string"`,
		7: `{not json`,
	}
	for id, body := range rejected {
		if err := store.Set(ctx, recallKey(1, id), []byte(body), time.Minute); err != nil {
			t.Fatal(err)
		}
		if segments, name, ok := readRecallStash(ctx, c, id); ok || segments != nil || name != "" {
			t.Fatalf("readRecallStash(%q) = %+v, %q, %v; want miss", body, segments, name, ok)
		}
	}
}

func TestRecallGroupNameCacheNegativeTTLAndStop(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	plugin := recallTestPlugin(&now, AssistantOptions{})
	store := newFakeStore()
	config := map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}
	querier := &groupInfoQueryStub{groupName: "  测试\n群\t "}

	sendRecall := func(messageID, groupID int64) string {
		t.Helper()
		seedRecall(t, store, 1, messageID, []sdk.Segment{sdk.Text("secret")})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("group_recall", groupID, 100, 100, messageID), sender, store, newFakeConfig(config))
		c.Query = querier
		if _, err := plugin.handleNotice(context.Background(), c); err != nil {
			t.Fatalf("recall %d: %v", messageID, err)
		}
		if len(sender.outgoing) == 0 {
			t.Fatalf("recall %d sent nothing", messageID)
		}
		return textOf(sender.outgoing[0])
	}

	first := sendRecall(100, 200)
	if !strings.Contains(first, "群聊：测试 群（200）") {
		t.Fatalf("first group recall = %q, want sanitized cached group name", first)
	}
	if querier.groupCalls != 1 || querier.lastGroupID != 200 {
		t.Fatalf("GetGroupInfo calls = %d (group %d), want 1 (200)", querier.groupCalls, querier.lastGroupID)
	}
	if !querier.hasDeadline || querier.deadlineLeft <= 0 || querier.deadlineLeft > recallGroupInfoTimeout {
		t.Fatalf("group info deadline = %v (set %v), want <= %v", querier.deadlineLeft, querier.hasDeadline, recallGroupInfoTimeout)
	}
	if !querier.memberHasDeadline || querier.memberDeadline <= 0 || querier.memberDeadline > recallGroupInfoTimeout {
		t.Fatalf("member lookup deadline = %v (set %v), want <= %v", querier.memberDeadline, querier.memberHasDeadline, recallGroupInfoTimeout)
	}

	// A second recall inside the 6h TTL uses the in-memory cache only.
	second := sendRecall(101, 200)
	if !strings.Contains(second, "群聊：测试 群（200）") || querier.groupCalls != 1 {
		t.Fatalf("cached recall = %q, calls = %d; want cached name and 1 call", second, querier.groupCalls)
	}

	// After the positive TTL expires the name is looked up again.
	now = now.Add(recallGroupNameTTL + time.Second)
	querier.groupName = "新群名"
	third := sendRecall(102, 200)
	if !strings.Contains(third, "群聊：新群名（200）") || querier.groupCalls != 2 {
		t.Fatalf("expired recall = %q, calls = %d; want fresh name and 2 calls", third, querier.groupCalls)
	}

	// A failed lookup falls back to the numeric id and negative-caches for 60s.
	querier.groupInfoErr = errors.New("group info unavailable")
	fourth := sendRecall(103, 300)
	if !strings.Contains(fourth, "群聊：300\n") || strings.Contains(fourth, "（300）") {
		t.Fatalf("failed lookup recall = %q, want bare group id", fourth)
	}
	if querier.groupCalls != 3 {
		t.Fatalf("failed lookup calls = %d, want 3", querier.groupCalls)
	}
	fifth := sendRecall(104, 300)
	if !strings.Contains(fifth, "群聊：300\n") || querier.groupCalls != 3 {
		t.Fatalf("negative-cache recall = %q, calls = %d; want no new query", fifth, querier.groupCalls)
	}
	now = now.Add(recallGroupNameNegativeTTL + time.Second)
	querier.groupInfoErr = nil
	querier.groupName = "恢复群"
	sixth := sendRecall(105, 300)
	if !strings.Contains(sixth, "群聊：恢复群（300）") || querier.groupCalls != 4 {
		t.Fatalf("recovered recall = %q, calls = %d; want fresh name and 4 calls", sixth, querier.groupCalls)
	}

	// Stop clears the memory cache, so the next recall queries again immediately.
	if err := plugin.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	seventh := sendRecall(106, 300)
	if !strings.Contains(seventh, "群聊：恢复群（300）") || querier.groupCalls != 5 {
		t.Fatalf("post-Stop recall = %q, calls = %d; want a fresh lookup", seventh, querier.groupCalls)
	}

	// A blocking lookup is bounded by recallGroupInfoTimeout and does not block
	// the notification: the notice still arrives with the bare group id.
	blocking := &groupInfoQueryStub{blockUntilCtxDone: true}
	seedRecall(t, store, 1, 107, []sdk.Segment{sdk.Text("secret")})
	sender := &fakeSender{}
	c := newContext(recallNoticeEvent("group_recall", 400, 100, 100, 107), sender, store, newFakeConfig(config))
	c.Query = blocking
	started := time.Now()
	if _, err := plugin.handleNotice(context.Background(), c); err != nil {
		t.Fatalf("timeout recall: %v", err)
	}
	elapsed := time.Since(started)
	if elapsed < 100*time.Millisecond || elapsed > 3*time.Second {
		t.Fatalf("timed-out lookup took %v, want about %v", elapsed, recallGroupInfoTimeout)
	}
	if len(sender.outgoing) == 0 || !strings.Contains(textOf(sender.outgoing[0]), "群聊：400\n") {
		t.Fatalf("timeout notice = %+v, want fallback to numeric id", sender.outgoing)
	}
	if blocking.groupCalls != 1 || !blocking.hasDeadline || blocking.deadlineLeft > recallGroupInfoTimeout {
		t.Fatalf("blocking lookup = calls %d deadline %v (set %v)", blocking.groupCalls, blocking.deadlineLeft, blocking.hasDeadline)
	}
}

func TestRecallStashSenderSnapshotAndFallback(t *testing.T) {
	store := newFakeStore()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	plugin := recallTestPlugin(&now, AssistantOptions{})
	sender := &fakeSender{}

	// Group message with a card name stashes both the snapshot and segments.
	message := &sdk.Event{
		PostType: "message", MessageType: "group", GroupID: 200, UserID: 30, SelfID: 1, MessageID: 50,
		Message: []sdk.Segment{sdk.Text("hello"), {Type: "image", Data: map[string]any{"file": "base64://AA=="}}},
		Sender:  sdk.SenderInfo{UserID: 30, Card: "群名片甲", Nickname: "昵称甲"},
	}
	stashCtx := newContext(message, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := plugin.handleRecallStash(context.Background(), stashCtx); err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(context.Background(), recallKey(1, 50))
	if err != nil {
		t.Fatal(err)
	}
	var record recallStashRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.SenderName != "群名片甲" || len(record.Segments) != 2 {
		t.Fatalf("stash record = %+v, want sender_name 群名片甲 and 2 segments", record)
	}

	// A sender snapshot that belongs to someone else is never captured.
	mismatch := &sdk.Event{
		PostType: "message", MessageType: "group", GroupID: 200, UserID: 30, SelfID: 1, MessageID: 52,
		Message: []sdk.Segment{sdk.Text("hello")},
		Sender:  sdk.SenderInfo{UserID: 999, Card: "错误身份"},
	}
	mismatchCtx := newContext(mismatch, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := plugin.handleRecallStash(context.Background(), mismatchCtx); err != nil {
		t.Fatal(err)
	}
	raw, err = store.Get(context.Background(), recallKey(1, 52))
	if err != nil {
		t.Fatal(err)
	}
	var mismatchRecord recallStashRecord
	if err := json.Unmarshal(raw, &mismatchRecord); err != nil {
		t.Fatal(err)
	}
	if mismatchRecord.SenderName != "" {
		t.Fatalf("mismatched sender snapshot was captured: %q", mismatchRecord.SenderName)
	}

	// Group recall with a failing GetGroupMemberInfo uses the stashed snapshot
	// for both the header text and the merged-forward node name.
	querier := &groupInfoQueryStub{groupInfoErr: errors.New("group info unavailable")}
	querier.err = errors.New("member lookup failed")
	recallSender := &fakeSender{}
	noticeCtx := newContext(recallNoticeEvent("group_recall", 200, 30, 30, 50), recallSender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	noticeCtx.Query = querier
	result, err := plugin.handleNotice(context.Background(), noticeCtx)
	if err != nil || result != sdk.Stop {
		t.Fatalf("group recall = %v, %v; want Stop, nil", result, err)
	}
	if len(recallSender.outgoing) != 2 || recallSender.outgoing[1].Message[0].Type != "forward" {
		t.Fatalf("group recall outgoing = %+v, want header + forward", recallSender.outgoing)
	}
	header := textOf(recallSender.outgoing[0])
	if !strings.Contains(header, "撤回人：群名片甲（30）") || !strings.Contains(header, "群聊：200") {
		t.Fatalf("group recall header = %q, want stashed sender name", header)
	}
	if name := forwardNodeName(t, recallSender.outgoing[1].Message[0]); name != "群名片甲" {
		t.Fatalf("forward node name = %q, want 群名片甲", name)
	}

	// Friend stash + recall without a sender nickname on the notice shows the
	// stashed name and never queries the protocol.
	privateMessage := &sdk.Event{
		PostType: "message", MessageType: "private", GroupID: 0, UserID: 100, SelfID: 1, MessageID: 51,
		Message: []sdk.Segment{sdk.Text("hidden")},
		Sender:  sdk.SenderInfo{UserID: 100, Nickname: "好友昵称"},
	}
	privateCtx := newContext(privateMessage, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := plugin.handleRecallStash(context.Background(), privateCtx); err != nil {
		t.Fatal(err)
	}
	friendQuerier := &groupInfoQueryStub{}
	friendSender := &fakeSender{}
	friendCtx := newContext(recallNoticeEvent("friend_recall", 0, 100, 0, 51), friendSender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
	}))
	friendCtx.Query = friendQuerier
	if result, err := plugin.handleNotice(context.Background(), friendCtx); err != nil || result != sdk.Stop {
		t.Fatalf("friend recall = %v, %v; want Stop, nil", result, err)
	}
	friendHeader := textOf(friendSender.outgoing[0])
	if !strings.Contains(friendHeader, "好友：好友昵称（100）") || strings.Contains(friendHeader, "群聊") {
		t.Fatalf("friend recall header = %q, want stashed friend name", friendHeader)
	}
	if len(friendSender.outgoing) != 2 || textOf(friendSender.outgoing[1]) != "hidden" {
		t.Fatalf("friend recall outgoing = %+v, want header + direct content", friendSender.outgoing)
	}
	if len(friendQuerier.memberCalls) != 0 || friendQuerier.groupCalls != 0 {
		t.Fatalf("friend recall queried the protocol: members=%v groups=%d", friendQuerier.memberCalls, friendQuerier.groupCalls)
	}
}

func TestRecallStashDropsSenderNameWhenPayloadWouldExceedLimit(t *testing.T) {
	store := newFakeStore()
	plugin := &assistantPlugin{}
	textLen := maxRecallBytes
	for ; textLen > 0; textLen-- {
		segments := []sdk.Segment{sdk.Text(strings.Repeat("a", textLen))}
		rawDropped, _ := json.Marshal(recallStashRecord{Segments: segments})
		rawRecord, _ := json.Marshal(recallStashRecord{SenderName: strings.Repeat("名", 32), Segments: segments})
		if len(rawDropped) <= maxRecallBytes && len(rawRecord) > maxRecallBytes {
			break
		}
	}
	if textLen <= 0 {
		t.Fatal("could not construct a payload whose sender name pushes it over the limit")
	}
	event := &sdk.Event{
		PostType: "message", MessageType: "group", GroupID: 200, UserID: 30, SelfID: 1, MessageID: 60,
		Message: []sdk.Segment{sdk.Text(strings.Repeat("a", textLen))},
		Sender:  sdk.SenderInfo{UserID: 30, Nickname: strings.Repeat("名", 32)},
	}
	sender := &fakeSender{}
	c := newContext(event, sender, store, newFakeConfig(map[string]any{
		"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
	}))
	if _, err := plugin.handleRecallStash(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	raw, err := store.Get(context.Background(), recallKey(1, 60))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > maxRecallBytes {
		t.Fatalf("stashed payload = %d bytes, want <= %d", len(raw), maxRecallBytes)
	}
	var record recallStashRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	if record.SenderName != "" {
		t.Fatalf("sender name kept despite overflow: %q", record.SenderName)
	}
	if len(record.Segments) != 1 || record.Segments[0].Type != "text" {
		t.Fatalf("segments = %+v, want the original text segment", record.Segments)
	}
}

func TestRecallAvatarInjectionAndStrongFallback(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	jpegBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}
	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a}

	t.Run("nil provider stays text only", func(t *testing.T) {
		plugin := recallTestPlugin(&now, AssistantOptions{})
		store := newFakeStore()
		seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("group_recall", 200, 100, 100, 9), sender, store, newFakeConfig(map[string]any{
			"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
		}))
		if _, err := plugin.handleNotice(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if len(sender.outgoing) != 2 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" {
			t.Fatalf("outgoing = %+v, want plain text header + forward", sender.outgoing)
		}
	})

	t.Run("switch off skips provider", func(t *testing.T) {
		calls := 0
		plugin := recallTestPlugin(&now, AssistantOptions{RecallAvatar: func(context.Context, RecallAvatarRequest) RecallAvatarImage {
			calls++
			return RecallAvatarImage{Data: jpegBytes, MIME: "image/jpeg"}
		}})
		store := newFakeStore()
		seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("group_recall", 200, 100, 100, 9), sender, store, newFakeConfig(map[string]any{
			"enabled": true, "recall_forward_group": true, "recall_avatar": false, "recall_forward_masters": []int64{900},
		}))
		if _, err := plugin.handleNotice(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if calls != 0 || len(sender.outgoing) != 2 || len(sender.outgoing[0].Message) != 1 {
			t.Fatalf("calls = %d outgoing = %+v; want zero avatar calls and text-only header", calls, sender.outgoing)
		}
	})

	t.Run("group recall resolves once and reuses for all masters", func(t *testing.T) {
		calls := 0
		var gotRequest RecallAvatarRequest
		plugin := recallTestPlugin(&now, AssistantOptions{RecallAvatar: func(_ context.Context, request RecallAvatarRequest) RecallAvatarImage {
			calls++
			gotRequest = request
			return RecallAvatarImage{Data: jpegBytes, MIME: "image/jpeg"}
		}})
		store := newFakeStore()
		seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("group_recall", 200, 100, 100, 9), sender, store, newFakeConfig(map[string]any{
			"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900, 901},
		}))
		if _, err := plugin.handleNotice(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if calls != 1 {
			t.Fatalf("RecallAvatar calls = %d, want 1 for both masters", calls)
		}
		if gotRequest.AccountID != 1 || gotRequest.GroupID != 200 || gotRequest.UserID != 100 || gotRequest.Store != store {
			t.Fatalf("RecallAvatar request = %+v", gotRequest)
		}
		if len(sender.outgoing) != 4 {
			t.Fatalf("outgoing = %d, want 4 (header + forward per master)", len(sender.outgoing))
		}
		for _, master := range []int64{900, 901} {
			var header *sdk.Outgoing
			for index := range sender.outgoing {
				if sender.outgoing[index].UserID == master && sender.outgoing[index].Message[0].Type == "image" {
					header = &sender.outgoing[index]
				}
			}
			if header == nil || len(header.Message) != 2 || header.Message[1].Type != "text" {
				t.Fatalf("master %d header = %+v, want [image, text]", master, header)
			}
			if got := imageSegmentBytes(t, header.Message[0]); string(got) != string(jpegBytes) {
				t.Fatalf("master %d avatar bytes = %v, want %v", master, got, jpegBytes)
			}
			if text := textOf(*header); !strings.Contains(text, "【椰奶】群聊撤回") {
				t.Fatalf("master %d header text = %q", master, text)
			}
		}
	})

	t.Run("friend recall passes group zero and user id", func(t *testing.T) {
		calls := 0
		var gotRequest RecallAvatarRequest
		plugin := recallTestPlugin(&now, AssistantOptions{RecallAvatar: func(_ context.Context, request RecallAvatarRequest) RecallAvatarImage {
			calls++
			gotRequest = request
			return RecallAvatarImage{Data: pngBytes, MIME: " IMAGE/PNG "}
		}})
		store := newFakeStore()
		seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("friend_recall", 0, 100, 0, 9), sender, store, newFakeConfig(map[string]any{
			"enabled": true, "recall_forward_private": true, "recall_forward_masters": []int64{900},
		}))
		if _, err := plugin.handleNotice(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || gotRequest.AccountID != 1 || gotRequest.GroupID != 0 || gotRequest.UserID != 100 {
			t.Fatalf("calls = %d request = %+v, want group 0 user 100", calls, gotRequest)
		}
		if len(sender.outgoing) != 2 || len(sender.outgoing[0].Message) != 2 {
			t.Fatalf("outgoing = %+v, want [image,text] header + direct content", sender.outgoing)
		}
		if got := imageSegmentBytes(t, sender.outgoing[0].Message[0]); string(got) != string(pngBytes) {
			t.Fatalf("avatar bytes = %v, want %v", got, pngBytes)
		}
		if textOf(sender.outgoing[1]) != "secret" {
			t.Fatalf("direct content = %q, want secret", textOf(sender.outgoing[1]))
		}
	})

	t.Run("non-text failing sender resends plain text and still delivers", func(t *testing.T) {
		plugin := recallTestPlugin(&now, AssistantOptions{RecallAvatar: func(context.Context, RecallAvatarRequest) RecallAvatarImage {
			return RecallAvatarImage{Data: jpegBytes, MIME: "image/jpeg"}
		}})
		store := newFakeStore()
		seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret"), {Type: "image"}})
		sender := &fakeSender{}
		c := newContext(recallNoticeEvent("group_recall", 200, 100, 100, 9), sender, store, newFakeConfig(map[string]any{
			"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
		}))
		c.Sender = nonTextFailingSender{sender: sender}
		result, err := plugin.handleNotice(context.Background(), c)
		if err != nil || result != sdk.Stop {
			t.Fatalf("recall = %v, %v; want Stop, nil", result, err)
		}
		if len(sender.outgoing) != 2 {
			t.Fatalf("outgoing = %+v, want plain-text header + degraded summary", sender.outgoing)
		}
		header := textOf(sender.outgoing[0])
		if len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" ||
			!strings.Contains(header, "【椰奶】群聊撤回") || !strings.Contains(header, "群聊：200") {
			t.Fatalf("degraded header = %+v (%q), want the full text header", sender.outgoing[0], header)
		}
		if summary := textOf(sender.outgoing[1]); !strings.Contains(summary, "撤回内容降级") || !strings.Contains(summary, "文本：secret[图片]") {
			t.Fatalf("degraded summary = %q", summary)
		}
	})

	t.Run("invalid avatar payloads are ignored", func(t *testing.T) {
		cases := []struct {
			name  string
			image RecallAvatarImage
		}{
			{"gif mime", RecallAvatarImage{Data: jpegBytes, MIME: "image/gif"}},
			{"empty data", RecallAvatarImage{Data: nil, MIME: "image/jpeg"}},
			{"oversize", RecallAvatarImage{Data: make([]byte, avatarMaxBytes+1), MIME: "image/jpeg"}},
			{"empty mime", RecallAvatarImage{Data: jpegBytes}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				plugin := recallTestPlugin(&now, AssistantOptions{RecallAvatar: func(context.Context, RecallAvatarRequest) RecallAvatarImage {
					return tc.image
				}})
				store := newFakeStore()
				seedRecall(t, store, 1, 9, []sdk.Segment{sdk.Text("secret")})
				sender := &fakeSender{}
				c := newContext(recallNoticeEvent("group_recall", 200, 100, 100, 9), sender, store, newFakeConfig(map[string]any{
					"enabled": true, "recall_forward_group": true, "recall_forward_masters": []int64{900},
				}))
				if _, err := plugin.handleNotice(context.Background(), c); err != nil {
					t.Fatal(err)
				}
				if len(sender.outgoing) != 2 || len(sender.outgoing[0].Message) != 1 || sender.outgoing[0].Message[0].Type != "text" {
					t.Fatalf("outgoing = %+v, want a text-only header", sender.outgoing)
				}
			})
		}
	})
}

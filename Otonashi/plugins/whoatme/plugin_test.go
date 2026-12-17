package whoatme

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// testBase is the fixed reference time used by every test; all timestamps are
// derived from it so relative-time expectations stay deterministic.
var testBase = time.Date(2026, 5, 12, 10, 0, 0, 0, time.UTC)

type testClock struct{ at time.Time }

func (c *testClock) Now() time.Time { return c.at }

func fixedClock(at time.Time) *testClock { return &testClock{at: at} }

type captureSender struct {
	msgs       []sdk.Outgoing
	forwards   []sdk.Outgoing
	forwardErr error
	sendErr    error
}

func (s *captureSender) SendMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	if s.sendErr != nil {
		return sdk.SendResult{}, s.sendErr
	}
	s.msgs = append(s.msgs, m)
	return sdk.SendResult{}, nil
}

func (*captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) SendForwardMessage(_ context.Context, m sdk.Outgoing) (sdk.SendResult, error) {
	if s.forwardErr != nil {
		return sdk.SendResult{}, s.forwardErr
	}
	s.forwards = append(s.forwards, m)
	return sdk.SendResult{}, nil
}

func (s *captureSender) texts() []string {
	out := make([]string, 0, len(s.msgs))
	for _, msg := range s.msgs {
		var builder strings.Builder
		for _, segment := range msg.Message {
			if segment.Type == "text" {
				if text, ok := segment.Data["text"].(string); ok {
					builder.WriteString(text)
				}
			}
		}
		out = append(out, builder.String())
	}
	return out
}

func (s *captureSender) lastText() string {
	texts := s.texts()
	if len(texts) == 0 {
		return ""
	}
	return texts[len(texts)-1]
}

type testConfigView map[string]json.RawMessage

func (testConfigView) Revision() uint64 { return 1 }

func (v testConfigView) Get(key string) (json.RawMessage, bool) {
	raw, ok := v[key]
	return raw, ok
}

func cooldownConfig(seconds int) testConfigView {
	raw, _ := json.Marshal(seconds)
	return testConfigView{"cooldown_seconds": raw}
}

type claimArbiter struct{ higher bool }

func (a claimArbiter) ClaimsText(string) bool           { return a.higher }
func (a claimArbiter) ClaimsLiteral(string) bool        { return a.higher }
func (a claimArbiter) ClaimsHigherPriority(string) bool { return a.higher }

type recordedRule struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

type routerRecorder struct {
	sdk.Router
	rules  []recordedRule
	accept sdk.AcceptFunc
}

func (r *routerRecorder) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rules = append(r.rules, recordedRule{rule: rule, handler: handler})
	return nil
}

func (r *routerRecorder) Accept(handler sdk.AcceptFunc) error {
	r.accept = handler
	return nil
}

func newTestPlugin(t *testing.T, clock *testClock) (*plugin, *routerRecorder) {
	t.Helper()
	p := NewWithOptions(Options{Now: clock.Now}).(*plugin)
	recorder := &routerRecorder{}
	if err := p.Register(recorder); err != nil {
		t.Fatal(err)
	}
	if recorder.accept == nil {
		t.Fatal("Register did not install the accept hook")
	}
	if len(recorder.rules) != 2 {
		t.Fatalf("registered rules = %d, want 2", len(recorder.rules))
	}
	return p, recorder
}

func queryHandler(recorder *routerRecorder) sdk.HandlerFunc {
	for _, rule := range recorder.rules {
		if rule.rule.ID == "whoatme.query" {
			return rule.handler
		}
	}
	panic("whoatme.query rule is not registered")
}

func clearHandler(recorder *routerRecorder) sdk.HandlerFunc {
	for _, rule := range recorder.rules {
		if rule.rule.ID == "whoatme.clear" {
			return rule.handler
		}
	}
	panic("whoatme.clear rule is not registered")
}

func newTestStore() sdk.KVStore { return storage.NewMemory().Scope(PluginID) }

func atSegment(qq any) sdk.Segment {
	return sdk.Segment{Type: "at", Data: map[string]any{"qq": qq}}
}

func kindSegment(kind string) sdk.Segment {
	return sdk.Segment{Type: kind, Data: map[string]any{}}
}

func groupEvent(groupID, userID, messageID int64, segments ...sdk.Segment) *sdk.Event {
	return &sdk.Event{
		SelfID: 90000, PostType: "message", MessageType: "group",
		GroupID: groupID, UserID: userID, MessageID: messageID,
		Sender:  sdk.SenderInfo{UserID: userID, Nickname: "群友", Card: "群友"},
		Message: segments,
	}
}

func mentionEvent(groupID, senderID, messageID int64, name string, segments ...sdk.Segment) *sdk.Event {
	evt := groupEvent(groupID, senderID, messageID, segments...)
	evt.Sender = sdk.SenderInfo{UserID: senderID, Nickname: name, Card: name}
	return evt
}

func groupContext(evt *sdk.Event, store sdk.KVStore, sender sdk.Sender, cfg sdk.ConfigView) *sdk.Context {
	c := &sdk.Context{
		Runtime: sdk.RuntimeContext{AccountID: 10001},
		Event:   evt,
		Store:   store,
		Sender:  sender,
		Config:  cfg,
	}
	if evt != nil {
		c.Runtime.UserID = evt.UserID
		c.Runtime.GroupID = evt.GroupID
		c.Runtime.MessageID = evt.MessageID
		c.Runtime.MessageType = evt.MessageType
	}
	return c
}

func captureEvent(t *testing.T, recorder *routerRecorder, evt *sdk.Event, store sdk.KVStore, cfg sdk.ConfigView) {
	t.Helper()
	sender := &captureSender{}
	decision, err := recorder.accept(t.Context(), groupContext(evt, store, sender, cfg))
	if err != nil {
		t.Fatalf("capture error: %v", err)
	}
	if decision != sdk.AcceptNextPlugin {
		t.Fatalf("capture decision = %v, want AcceptNextPlugin", decision)
	}
	if len(sender.msgs) != 0 || len(sender.forwards) != 0 {
		t.Fatalf("capture replied: msgs=%d forwards=%d", len(sender.msgs), len(sender.forwards))
	}
}

func invoke(t *testing.T, handler sdk.HandlerFunc, evt *sdk.Event, store sdk.KVStore, sender *captureSender, cfg sdk.ConfigView) sdk.Result {
	t.Helper()
	result, err := handler(t.Context(), groupContext(evt, store, sender, cfg))
	if err != nil {
		t.Fatalf("handler error: %v", err)
	}
	return result
}

func forwardNodesOf(t *testing.T, msg sdk.Outgoing) []map[string]any {
	t.Helper()
	if len(msg.Message) != 1 || msg.Message[0].Type != "forward" {
		t.Fatalf("forward segments = %+v", msg.Message)
	}
	nodes, ok := msg.Message[0].Data["content"].([]map[string]any)
	if !ok {
		t.Fatalf("forward content = %T", msg.Message[0].Data["content"])
	}
	return nodes
}

func forwardNodeText(t *testing.T, node map[string]any) string {
	t.Helper()
	data, ok := node["data"].(map[string]any)
	if !ok {
		t.Fatalf("forward node data = %T", node["data"])
	}
	content, ok := data["content"].([]map[string]any)
	if !ok || len(content) == 0 {
		t.Fatalf("forward node content = %#v", data["content"])
	}
	segmentData, _ := content[0]["data"].(map[string]any)
	text, _ := segmentData["text"].(string)
	return text
}

func TestDescriptorSchemaAndRegistration(t *testing.T) {
	p := New().(*plugin)
	descriptor := p.Descriptor()
	if descriptor.ID != "whoatme" || PluginID != "whoatme" {
		t.Fatalf("id = %q", descriptor.ID)
	}
	if descriptor.Priority != Priority || Priority < 40 || Priority > 49 {
		t.Fatalf("priority = %d, want extension band 40..49", descriptor.Priority)
	}
	if len(descriptor.Events) != 1 || descriptor.Events[0] != "message.group" {
		t.Fatalf("events = %v, want [message.group]", descriptor.Events)
	}
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		capabilities[capability] = true
	}
	if len(descriptor.Capabilities) != 2 || !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages and storage", descriptor.Capabilities)
	}

	schema := p.ConfigSchema()
	if err := schema.Validate(); err != nil {
		t.Fatalf("ConfigSchema invalid: %v", err)
	}
	if len(schema.Fields) != 2 {
		t.Fatalf("schema fields = %d, want 2", len(schema.Fields))
	}
	enabledField := schema.Fields[0]
	if enabledField.Key != "enabled" || enabledField.Kind != sdk.ConfigFieldBool || enabledField.Default != true ||
		enabledField.Title == "" || enabledField.Description == "" {
		t.Fatalf("enabled field = %+v", enabledField)
	}
	cooldownField := schema.Fields[1]
	if cooldownField.Key != "cooldown_seconds" || cooldownField.Kind != sdk.ConfigFieldInt || cooldownField.Default != defaultCooldownSecond ||
		cooldownField.Min == nil || *cooldownField.Min != 0 || cooldownField.Max == nil || *cooldownField.Max != maxCooldownSeconds ||
		cooldownField.Title == "" || cooldownField.Description == "" {
		t.Fatalf("cooldown field = %+v", cooldownField)
	}

	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	queryRule, clearRule := recorder.rules[0].rule, recorder.rules[1].rule
	if queryRule.ID != "whoatme.query" || clearRule.ID != "whoatme.clear" {
		t.Fatalf("rule ids = %q, %q", queryRule.ID, clearRule.ID)
	}
	for _, rule := range []sdk.Rule{queryRule, clearRule} {
		if rule.Event != "message.group" || rule.Permission != sdk.PermissionAll || rule.Pattern == "" {
			t.Fatalf("rule = %+v", rule)
		}
	}

	queryRe := regexp.MustCompile(queryRule.Pattern)
	for _, text := range []string{
		"谁艾特我", "谁艾特我 5", "谁艾特我5", "#谁艾特我", "#谁艾特我 5", "/谁艾特我 2",
		"谁@我", "谁@我 12", "#谁@我 3", "whoatme", "WHOATME 4", "#whoatme", "/whoatme 1",
	} {
		if !queryRe.MatchString(text) {
			t.Fatalf("query pattern does not match %q", text)
		}
	}
	for _, text := range []string{"谁艾特我 5 条", "谁艾特我 abc", "我想谁艾特我", "whoatme 5x", "谁艾特我-1", "清空艾特记录", ""} {
		if queryRe.MatchString(text) {
			t.Fatalf("query pattern unexpectedly matches %q", text)
		}
	}
	clearRe := regexp.MustCompile(clearRule.Pattern)
	for _, text := range []string{"清空艾特记录", "#清空艾特记录", "/清空艾特记录", "清空@记录", "#清空@记录"} {
		if !clearRe.MatchString(text) {
			t.Fatalf("clear pattern does not match %q", text)
		}
	}
	for _, text := range []string{"清空艾特记录吧", "清空", "清空 @记录", "清空艾特记录 1", "清空@ 记录"} {
		if clearRe.MatchString(text) {
			t.Fatalf("clear pattern unexpectedly matches %q", text)
		}
	}
}

func TestCaptureRecordsExplicitMentions(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()

	evt := mentionEvent(100, 20, 501, "张三",
		atSegment(float64(2001)),
		sdk.Text(" 你看这个 "),
		kindSegment("image"),
		sdk.Text(" 笑死"),
	)
	captureEvent(t, recorder, evt, store, nil)

	items := storedItems(t, store, personalKey(100, 2001))
	if len(items) != 1 {
		t.Fatalf("personal items = %d, want 1", len(items))
	}
	want := Record{
		SenderID: 20, SenderName: "张三", MessageID: 501,
		Snippet: "你看这个 [图片] 笑死", IsAtAll: false, CreatedAt: testBase.Unix(),
	}
	if items[0] != want {
		t.Fatalf("record = %+v, want %+v", items[0], want)
	}
	if got := storedItems(t, store, allKey(100)); got != nil {
		t.Fatalf("@all queue unexpectedly written: %+v", got)
	}
	if got := storedItems(t, store, personalKey(100, 20)); got != nil {
		t.Fatalf("sender's own queue unexpectedly written: %+v", got)
	}

	// One message mentioning several distinct targets records once per target;
	// a repeated mention of the same target is deduplicated.
	multi := mentionEvent(100, 30, 502, "李四",
		atSegment(float64(2001)), atSegment("2001"), atSegment("2002"),
		atSegment(int64(2003)), atSegment(json.Number("2004")), sdk.Text("大家好"),
	)
	captureEvent(t, recorder, multi, store, nil)
	if items := storedItems(t, store, personalKey(100, 2001)); len(items) != 2 || items[1].MessageID != 502 {
		t.Fatalf("deduplicated personal(100,2001) = %+v", items)
	}
	for _, target := range []int64{2002, 2003, 2004} {
		items := storedItems(t, store, personalKey(100, target))
		if len(items) != 1 || items[0].MessageID != 502 || items[0].SenderID != 30 || items[0].Snippet != "大家好" {
			t.Fatalf("personal(100,%d) = %+v", target, items)
		}
	}

	// Message without an explicit @ segment changes nothing.
	captureEvent(t, recorder, mentionEvent(100, 20, 503, "张三", sdk.Text("普通聊天 @2001")), store, nil)

	// Self-mentions are ignored.
	captureEvent(t, recorder, mentionEvent(100, 20, 504, "张三", atSegment(float64(20)), sdk.Text("艾特自己")), store, nil)
	if items := storedItems(t, store, personalKey(100, 20)); items != nil {
		t.Fatalf("self-mention stored: %+v", items)
	}

	// Messages sent by the bot itself are ignored, even when UserID is absent
	// and only Sender.UserID carries the bot id.
	botEvt := mentionEvent(100, 20, 505, "机器人", atSegment(float64(2001)), sdk.Text("bot"))
	botEvt.SelfID = 20
	captureEvent(t, recorder, botEvt, store, nil)
	botEvt2 := mentionEvent(100, 20, 506, "机器人", atSegment(float64(2001)), sdk.Text("bot2"))
	botEvt2.SelfID = 20
	botEvt2.UserID = 0
	botEvt2.Sender.UserID = 20
	captureEvent(t, recorder, botEvt2, store, nil)
	if items := storedItems(t, store, personalKey(100, 2001)); len(items) != 2 {
		t.Fatalf("bot message was recorded: %+v", items)
	}

	// Private messages carrying an at segment are out of scope.
	privateEvt := groupEvent(0, 20, 507, atSegment(float64(2001)), sdk.Text("私聊"))
	privateEvt.MessageType = "private"
	captureEvent(t, recorder, privateEvt, store, nil)
	if items := storedItems(t, store, personalKey(0, 2001)); items != nil {
		t.Fatalf("private message recorded: %+v", items)
	}

	// Sender name falls back to the nickname when the card is blank.
	nickEvt := mentionEvent(100, 40, 508, "", atSegment(float64(2005)), sdk.Text("hi"))
	nickEvt.Sender.Card = "   "
	nickEvt.Sender.Nickname = "昵称哥"
	captureEvent(t, recorder, nickEvt, store, nil)
	nickItems := storedItems(t, store, personalKey(100, 2005))
	if len(nickItems) != 1 || nickItems[0].SenderName != "昵称哥" {
		t.Fatalf("nickname fallback record = %+v", nickItems)
	}

	// @全体成员 is stored only in the separate all queue.
	captureEvent(t, recorder, mentionEvent(100, 50, 509, "王五", atSegment("all"), atSegment("ALL"), sdk.Text("通知")), store, nil)
	all := storedItems(t, store, allKey(100))
	if len(all) != 1 || !all[0].IsAtAll || all[0].SenderID != 50 || all[0].SenderName != "王五" ||
		all[0].MessageID != 509 || all[0].Snippet != "通知" || all[0].CreatedAt != testBase.Unix() {
		t.Fatalf("all queue = %+v", all)
	}
	if items := storedItems(t, store, personalKey(100, 2001)); len(items) != 2 {
		t.Fatalf("@all leaked into personal queue: %+v", items)
	}
}

func TestAtAllQueueNeverCrowdsPersonalQueue(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()

	for i := 1; i <= 20; i++ {
		clock.at = testBase.Add(time.Duration(i) * time.Second)
		captureEvent(t, recorder, mentionEvent(100, 60, int64(1000+i), "朋友",
			atSegment(float64(2001)), sdk.Text(fmt.Sprintf("消息%d", i))), store, nil)
	}
	for i := 1; i <= 7; i++ {
		clock.at = testBase.Add(time.Duration(100+i) * time.Second)
		captureEvent(t, recorder, mentionEvent(100, 61, int64(2000+i), "群主",
			atSegment("all"), sdk.Text(fmt.Sprintf("全体%d", i))), store, nil)
	}

	personal := storedItems(t, store, personalKey(100, 2001))
	if len(personal) != 20 {
		t.Fatalf("personal queue = %d, want 20", len(personal))
	}
	for _, rec := range personal {
		if rec.IsAtAll {
			t.Fatalf("personal queue contains @all record: %+v", rec)
		}
	}
	if personal[0].MessageID != 1001 || personal[19].MessageID != 1020 {
		t.Fatalf("personal queue bounds = %d..%d, want 1001..1020", personal[0].MessageID, personal[19].MessageID)
	}
	all := storedItems(t, store, allKey(100))
	if len(all) != 5 {
		t.Fatalf("all queue = %d, want 5", len(all))
	}
	if all[0].MessageID != 2003 || all[4].MessageID != 2007 {
		t.Fatalf("all queue bounds = %d..%d, want 2003..2007", all[0].MessageID, all[4].MessageID)
	}
	for _, rec := range all {
		if !rec.IsAtAll {
			t.Fatalf("all queue record lacks IsAtAll: %+v", rec)
		}
	}

	// A message mentioning both a member and @all lands in both queues with
	// their own identity; the personal limit still trims only the personal side.
	clock.at = testBase.Add(200 * time.Second)
	captureEvent(t, recorder, mentionEvent(100, 62, 3001, "主持",
		atSegment("all"), atSegment(float64(2001)), sdk.Text("集合")), store, nil)
	personal = storedItems(t, store, personalKey(100, 2001))
	if len(personal) != 20 || personal[19].MessageID != 3001 || personal[19].IsAtAll {
		t.Fatalf("personal after dual mention = len %d last %+v", len(personal), personal[len(personal)-1])
	}
	all = storedItems(t, store, allKey(100))
	if len(all) != 5 || all[4].MessageID != 3001 || !all[4].IsAtAll {
		t.Fatalf("all after dual mention = %+v", all)
	}

	clock.at = testBase.Add(300 * time.Second)
	merged, err := collectRecords(t.Context(), store, 100, 2001, clock.at)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 25 {
		t.Fatalf("merged records = %d, want 25 (20 personal + 5 all)", len(merged))
	}
	allCount := 0
	for index := 1; index < len(merged); index++ {
		if merged[index-1].CreatedAt < merged[index].CreatedAt {
			t.Fatalf("merged not sorted by time desc at %d: %+v then %+v", index, merged[index-1], merged[index])
		}
	}
	for _, rec := range merged {
		if rec.IsAtAll {
			allCount++
		}
	}
	if allCount != 5 {
		t.Fatalf("merged @all count = %d, want 5", allCount)
	}
	if merged[0].MessageID != 3001 || merged[0].IsAtAll || merged[1].MessageID != 3001 || !merged[1].IsAtAll {
		t.Fatalf("merged head = %+v / %+v, want personal then all of message 3001", merged[0], merged[1])
	}
	if merged[2].MessageID != 2007 || !merged[2].IsAtAll {
		t.Fatalf("merged third = %+v, want newest @all message 2007", merged[2])
	}
}

func TestPersonalQueueKeepsLatestTwenty(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	for i := 1; i <= 25; i++ {
		clock.at = testBase.Add(time.Duration(i) * time.Second)
		captureEvent(t, recorder, mentionEvent(100, 70, int64(i), "刷屏",
			atSegment(float64(2001)), sdk.Text(fmt.Sprintf("第%d条", i))), store, nil)
	}
	items := storedItems(t, store, personalKey(100, 2001))
	if len(items) != 20 {
		t.Fatalf("personal queue = %d, want 20", len(items))
	}
	for index, rec := range items {
		wantID := int64(index + 6)
		want := Record{
			SenderID: 70, SenderName: "刷屏", MessageID: wantID,
			Snippet:   fmt.Sprintf("第%d条", wantID),
			CreatedAt: testBase.Add(time.Duration(wantID) * time.Second).Unix(),
		}
		if rec != want {
			t.Fatalf("item[%d] = %+v, want %+v", index, rec, want)
		}
	}
}

func TestRecordsExpireAfterSevenDays(t *testing.T) {
	t.Run("capture prunes expired records", func(t *testing.T) {
		clock := fixedClock(testBase)
		_, recorder := newTestPlugin(t, clock)
		store := newTestStore()
		captureEvent(t, recorder, mentionEvent(100, 70, 1, "甲",
			atSegment(float64(2001)), sdk.Text("旧消息")), store, nil)
		clock.at = testBase.Add(recordTTL)
		captureEvent(t, recorder, mentionEvent(100, 70, 2, "乙",
			atSegment(float64(2001)), sdk.Text("新消息")), store, nil)
		items := storedItems(t, store, personalKey(100, 2001))
		if len(items) != 1 || items[0].MessageID != 2 {
			t.Fatalf("items after ttl write = %+v, want only message 2", items)
		}
	})
	t.Run("query filters expired records and persists cleanup", func(t *testing.T) {
		clock := fixedClock(testBase)
		newTestPlugin(t, clock)
		store := newTestStore()
		oldRecord := Record{SenderID: 70, SenderName: "甲", MessageID: 10, Snippet: "过期", CreatedAt: testBase.Unix()}
		freshRecord := Record{
			SenderID: 71, SenderName: "乙", MessageID: 11, Snippet: "新鲜",
			CreatedAt: testBase.Add(2 * 24 * time.Hour).Unix(),
		}
		raw, err := encodeQueue([]Record{oldRecord, freshRecord})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set(t.Context(), personalKey(100, 2001), raw, recordTTL); err != nil {
			t.Fatal(err)
		}
		allRaw, err := encodeQueue([]Record{{
			SenderID: 72, SenderName: "群主", MessageID: 12, Snippet: "旧全体",
			IsAtAll: true, CreatedAt: testBase.Unix(),
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set(t.Context(), allKey(100), allRaw, recordTTL); err != nil {
			t.Fatal(err)
		}

		clock.at = testBase.Add(8 * 24 * time.Hour)
		merged, err := collectRecords(t.Context(), store, 100, 2001, clock.at)
		if err != nil {
			t.Fatal(err)
		}
		if len(merged) != 1 || merged[0].MessageID != 11 || merged[0].Snippet != "新鲜" {
			t.Fatalf("merged = %+v, want only the fresh record", merged)
		}
		persisted := storedItems(t, store, personalKey(100, 2001))
		if len(persisted) != 1 || persisted[0].MessageID != 11 {
			t.Fatalf("read-side cleanup not persisted: %+v", persisted)
		}
		if _, err := store.Get(t.Context(), allKey(100)); !errors.Is(err, sdk.ErrKeyNotFound) {
			t.Fatalf("expired all queue: err = %v, want ErrKeyNotFound", err)
		}
	})
	t.Run("fully expired queue deletes the key", func(t *testing.T) {
		clock := fixedClock(testBase)
		newTestPlugin(t, clock)
		store := newTestStore()
		raw, err := encodeQueue([]Record{{
			SenderID: 70, SenderName: "甲", MessageID: 9, Snippet: "过期",
			CreatedAt: testBase.Add(-recordTTL).Unix(),
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Set(t.Context(), personalKey(100, 2001), raw, recordTTL); err != nil {
			t.Fatal(err)
		}
		merged, err := collectRecords(t.Context(), store, 100, 2001, clock.at)
		if err != nil || len(merged) != 0 {
			t.Fatalf("merged=%v err=%v, want empty", merged, err)
		}
		if _, err := store.Get(t.Context(), personalKey(100, 2001)); !errors.Is(err, sdk.ErrKeyNotFound) {
			t.Fatalf("expired personal queue: err = %v, want ErrKeyNotFound", err)
		}
	})
}

func TestQueryCountParsingClampingAndLimit(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"谁艾特我", 10},
		{"谁艾特我 5", 5},
		{"谁艾特我5", 5},
		{"#谁艾特我 20", 20},
		{"#谁艾特我 21", 20},
		{"谁艾特我 0", 1},
		{"谁@我 3", 3},
		{"#谁@我 999", 20},
		{"whoatme 7", 7},
		{"#WHOATME 2", 2},
		{"/whoatme 4", 4},
		{"谁艾特我 999999999999999999999999999999999999", 20},
		{"随便聊聊", 10},
		{"", 10},
	}
	for _, tc := range cases {
		if got := parseQueryCount(tc.text); got != tc.want {
			t.Fatalf("parseQueryCount(%q) = %d, want %d", tc.text, got, tc.want)
		}
	}
	if got := clampCount("0"); got != 1 {
		t.Fatalf("clampCount(0) = %d, want 1", got)
	}
	if got := clampCount(""); got != defaultCount {
		t.Fatalf("clampCount(empty) = %d, want %d", got, defaultCount)
	}

	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	for i := 1; i <= 6; i++ {
		clock.at = testBase.Add(-time.Duration(7-i) * time.Minute)
		captureEvent(t, recorder, mentionEvent(100, 70, int64(i), fmt.Sprintf("群友%d", i),
			atSegment(float64(2001)), sdk.Text(fmt.Sprintf("内容%d", i))), store, nil)
	}
	clock.at = testBase
	query := queryHandler(recorder)
	cfg := cooldownConfig(0)

	sender := &captureSender{}
	if result := invoke(t, query, groupEvent(100, 2001, 900, sdk.Text("谁艾特我")), store, sender, cfg); result != sdk.Stop {
		t.Fatalf("default query result = %v", result)
	}
	if len(sender.forwards) != 1 || len(sender.msgs) != 0 {
		t.Fatalf("default query msgs=%d forwards=%d, want one forward", len(sender.msgs), len(sender.forwards))
	}
	if nodes := forwardNodesOf(t, sender.forwards[0]); len(nodes) != 6 {
		t.Fatalf("default forward nodes = %d, want 6", len(nodes))
	}

	limited := &captureSender{}
	if result := invoke(t, query, groupEvent(100, 2001, 901, sdk.Text("谁艾特我 2")), store, limited, cfg); result != sdk.Stop {
		t.Fatalf("limited query result = %v", result)
	}
	if len(limited.msgs) != 1 || len(limited.forwards) != 0 {
		t.Fatalf("limited query msgs=%d forwards=%d, want one plain text", len(limited.msgs), len(limited.forwards))
	}
	wantLimited := "最近 7 天共有 6 条艾特你的记录（显示最近 2 条）：\n" +
		"1. [1分钟前] 群友6：内容6\n" +
		"2. [2分钟前] 群友5：内容5"
	if limited.lastText() != wantLimited {
		t.Fatalf("limited reply = %q, want %q", limited.lastText(), wantLimited)
	}

	clamped := &captureSender{}
	if result := invoke(t, query, groupEvent(100, 2001, 902, sdk.Text("谁艾特我 100")), store, clamped, cfg); result != sdk.Stop {
		t.Fatalf("clamped query result = %v", result)
	}
	if len(clamped.forwards) != 1 {
		t.Fatalf("clamped query forwards = %d, want 1", len(clamped.forwards))
	}
	if nodes := forwardNodesOf(t, clamped.forwards[0]); len(nodes) != 6 {
		t.Fatalf("clamped forward nodes = %d, want 6", len(nodes))
	}

	four := &captureSender{}
	if result := invoke(t, query, groupEvent(100, 2001, 903, sdk.Text("谁艾特我 4")), store, four, cfg); result != sdk.Stop {
		t.Fatalf("count=4 query result = %v", result)
	}
	if len(four.forwards) != 1 {
		t.Fatalf("count=4 query forwards = %d, want 1", len(four.forwards))
	}
	if nodes := forwardNodesOf(t, four.forwards[0]); len(nodes) != 4 {
		t.Fatalf("count=4 forward nodes = %d, want 4", len(nodes))
	}
}

func TestClearOnlyOwnPersonalRecords(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	captureEvent(t, recorder, mentionEvent(100, 30, 1, "甲",
		atSegment(float64(2001)), atSegment(float64(2002)), sdk.Text("大家")), store, nil)
	clock.at = testBase.Add(time.Second)
	captureEvent(t, recorder, mentionEvent(100, 40, 2, "乙",
		atSegment(float64(2001)), sdk.Text("只艾特你")), store, nil)
	clock.at = testBase.Add(2 * time.Second)
	captureEvent(t, recorder, mentionEvent(200, 30, 3, "甲",
		atSegment(float64(2001)), sdk.Text("另一个群")), store, nil)
	clock.at = testBase.Add(3 * time.Second)
	captureEvent(t, recorder, mentionEvent(100, 50, 4, "群主",
		atSegment("all"), sdk.Text("全体通知")), store, nil)
	if items := storedItems(t, store, personalKey(100, 2001)); len(items) != 2 {
		t.Fatalf("seed personal(100,2001) = %d, want 2", len(items))
	}

	clear := clearHandler(recorder)
	sender := &captureSender{}
	result := invoke(t, clear, groupEvent(100, 2001, 10, sdk.Text("清空艾特记录")), store, sender, nil)
	if result != sdk.Stop || len(sender.msgs) != 1 || sender.lastText() != clearReply {
		t.Fatalf("clear result=%v texts=%q", result, sender.texts())
	}
	if items := storedItems(t, store, personalKey(100, 2001)); items != nil {
		t.Fatalf("own personal records not cleared: %+v", items)
	}
	if items := storedItems(t, store, personalKey(100, 2002)); len(items) != 1 {
		t.Fatalf("other user's records = %d, want 1", len(items))
	}
	if items := storedItems(t, store, personalKey(200, 2001)); len(items) != 1 {
		t.Fatalf("other group's records = %d, want 1", len(items))
	}
	if items := storedItems(t, store, allKey(100)); len(items) != 1 {
		t.Fatalf("@all queue = %d, want 1", len(items))
	}

	again := &captureSender{}
	result = invoke(t, clear, groupEvent(100, 2001, 11, sdk.Text("#清空@记录")), store, again, nil)
	if result != sdk.Stop || len(again.msgs) != 1 || again.lastText() != clearReply {
		t.Fatalf("second clear result=%v texts=%q", result, again.texts())
	}

	querySender := &captureSender{}
	result = invoke(t, queryHandler(recorder), groupEvent(100, 2001, 12, sdk.Text("谁艾特我")), store, querySender, cooldownConfig(0))
	if result != sdk.Stop || len(querySender.msgs) != 1 {
		t.Fatalf("query after clear result=%v msgs=%d", result, len(querySender.msgs))
	}
	text := querySender.lastText()
	if !strings.Contains(text, "最近 7 天共有 1 条艾特你的记录：") || !strings.Contains(text, "[全体]：全体通知") {
		t.Fatalf("query after clear = %q", text)
	}
}

func TestQueryDisplayBranches(t *testing.T) {
	t.Run("empty list replies natural text", func(t *testing.T) {
		clock := fixedClock(testBase)
		_, recorder := newTestPlugin(t, clock)
		store := newTestStore()
		sender := &captureSender{}
		result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 1, sdk.Text("谁艾特我")), store, sender, nil)
		if result != sdk.Stop || len(sender.msgs) != 1 || len(sender.forwards) != 0 {
			t.Fatalf("empty query result=%v msgs=%d forwards=%d", result, len(sender.msgs), len(sender.forwards))
		}
		if !strings.Contains(sender.lastText(), "最近 7 天没人艾特你哦") {
			t.Fatalf("empty reply = %q", sender.lastText())
		}
	})
	t.Run("one to three records reply as plain text", func(t *testing.T) {
		clock := fixedClock(testBase)
		_, recorder := newTestPlugin(t, clock)
		store := newTestStore()
		clock.at = testBase.Add(-2 * time.Hour)
		captureEvent(t, recorder, mentionEvent(100, 40, 1, "李四",
			atSegment(float64(2001)), sdk.Text("在吗")), store, nil)
		clock.at = testBase.Add(-5 * time.Minute)
		captureEvent(t, recorder, mentionEvent(100, 30, 2, "张三",
			atSegment(float64(2001)), sdk.Text("你好")), store, nil)
		clock.at = testBase.Add(-30 * time.Second)
		captureEvent(t, recorder, mentionEvent(100, 50, 3, "王五",
			atSegment("all"), sdk.Text("开会了")), store, nil)
		clock.at = testBase
		sender := &captureSender{}
		result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 4, sdk.Text("谁艾特我")), store, sender, nil)
		if result != sdk.Stop || len(sender.msgs) != 1 || len(sender.forwards) != 0 {
			t.Fatalf("plain query result=%v msgs=%d forwards=%d", result, len(sender.msgs), len(sender.forwards))
		}
		want := "最近 7 天共有 3 条艾特你的记录：\n" +
			"1. [刚刚] 王五 [全体]：开会了\n" +
			"2. [5分钟前] 张三：你好\n" +
			"3. [2小时前] 李四：在吗"
		if sender.lastText() != want {
			t.Fatalf("plain reply = %q, want %q", sender.lastText(), want)
		}
	})
	seedFour := func(t *testing.T) (*testClock, *routerRecorder, sdk.KVStore) {
		t.Helper()
		clock := fixedClock(testBase)
		_, recorder := newTestPlugin(t, clock)
		store := newTestStore()
		names := []string{"甲", "乙", "丙", "丁"}
		for i := 0; i < 4; i++ {
			clock.at = testBase.Add(-time.Duration(4-i) * time.Minute)
			captureEvent(t, recorder, mentionEvent(100, int64(60+i), int64(i+1), names[i],
				atSegment(float64(2001)), sdk.Text(fmt.Sprintf("内容%d", i+1))), store, nil)
		}
		clock.at = testBase
		return clock, recorder, store
	}
	t.Run("four or more records use merged forward", func(t *testing.T) {
		_, recorder, store := seedFour(t)
		sender := &captureSender{}
		result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 20, sdk.Text("谁艾特我")), store, sender, cooldownConfig(0))
		if result != sdk.Stop || len(sender.msgs) != 0 || len(sender.forwards) != 1 {
			t.Fatalf("forward query result=%v msgs=%d forwards=%d", result, len(sender.msgs), len(sender.forwards))
		}
		forward := sender.forwards[0]
		if forward.MessageType != "group" || forward.GroupID != 100 {
			t.Fatalf("forward target = %+v", forward)
		}
		nodes := forwardNodesOf(t, forward)
		if len(nodes) != 4 {
			t.Fatalf("forward nodes = %d, want 4", len(nodes))
		}
		firstData, _ := nodes[0]["data"].(map[string]any)
		if firstData["name"] != "谁艾特我" || firstData["uin"] != "63" {
			t.Fatalf("first node data = %+v, want name 谁艾特我 uin 63", firstData)
		}
		if got := forwardNodeText(t, nodes[0]); got != "1. [1分钟前] 丁：内容4" {
			t.Fatalf("first forward node text = %q", got)
		}
		if got := forwardNodeText(t, nodes[3]); got != "4. [4分钟前] 甲：内容1" {
			t.Fatalf("last forward node text = %q", got)
		}
	})
	t.Run("forward failure falls back to plain text", func(t *testing.T) {
		_, recorder, store := seedFour(t)
		sender := &captureSender{forwardErr: errors.New("adapter does not support forward")}
		result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 21, sdk.Text("谁艾特我")), store, sender, cooldownConfig(0))
		if result != sdk.Stop || len(sender.forwards) != 0 || len(sender.msgs) != 1 {
			t.Fatalf("fallback result=%v msgs=%d forwards=%d", result, len(sender.msgs), len(sender.forwards))
		}
		text := sender.lastText()
		if !strings.HasPrefix(text, "最近 7 天共有 4 条艾特你的记录：\n") {
			t.Fatalf("fallback header = %q", text)
		}
		for _, want := range []string{"1. [1分钟前] 丁：内容4", "4. [4分钟前] 甲：内容1"} {
			if !strings.Contains(text, want) {
				t.Fatalf("fallback misses %q: %s", want, text)
			}
		}
	})
}

func TestQueryCooldown(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	clock.at = testBase.Add(-time.Minute)
	captureEvent(t, recorder, mentionEvent(100, 70, 1, "甲",
		atSegment(float64(2001)), sdk.Text("嗨")), store, nil)
	clock.at = testBase
	query := queryHandler(recorder)
	queryEvent := func(group, user int64) *sdk.Event {
		return groupEvent(group, user, 910, sdk.Text("谁艾特我"))
	}
	sender := &captureSender{}
	if result := invoke(t, query, queryEvent(100, 2001), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 1 {
		t.Fatalf("first query result=%v msgs=%d", result, len(sender.msgs))
	}
	clock.at = testBase.Add(time.Second)
	if result := invoke(t, query, queryEvent(100, 2001), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 1 {
		t.Fatalf("throttled query result=%v msgs=%d, want silent stop", result, len(sender.msgs))
	}
	clock.at = testBase.Add(2999 * time.Millisecond)
	if result := invoke(t, query, queryEvent(100, 2001), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 1 {
		t.Fatalf("throttled query at 2.999s result=%v msgs=%d", result, len(sender.msgs))
	}
	// Cooldown is per user and per group.
	if result := invoke(t, query, queryEvent(100, 2002), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 2 {
		t.Fatalf("other user query result=%v msgs=%d, want reply", result, len(sender.msgs))
	}
	if result := invoke(t, query, queryEvent(200, 2001), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 3 {
		t.Fatalf("other group query result=%v msgs=%d, want reply", result, len(sender.msgs))
	}
	clock.at = testBase.Add(3 * time.Second)
	if result := invoke(t, query, queryEvent(100, 2001), store, sender, nil); result != sdk.Stop || len(sender.msgs) != 4 {
		t.Fatalf("query after cooldown result=%v msgs=%d, want reply", result, len(sender.msgs))
	}
	// The clear command is never throttled.
	clock.at = testBase.Add(3100 * time.Millisecond)
	clearSender := &captureSender{}
	if result := invoke(t, clearHandler(recorder), groupEvent(100, 2001, 911, sdk.Text("清空艾特记录")), store, clearSender, nil); result != sdk.Stop || len(clearSender.msgs) != 1 {
		t.Fatalf("clear during cooldown result=%v msgs=%d, want reply", result, len(clearSender.msgs))
	}

	t.Run("configurable window", func(t *testing.T) {
		clock := fixedClock(testBase)
		_, recorder := newTestPlugin(t, clock)
		store := newTestStore()
		cfg := cooldownConfig(10)
		sender := &captureSender{}
		evt := groupEvent(100, 2001, 920, sdk.Text("谁艾特我"))
		invoke(t, queryHandler(recorder), evt, store, sender, cfg)
		if len(sender.msgs) != 1 {
			t.Fatalf("first reply msgs=%d", len(sender.msgs))
		}
		clock.at = testBase.Add(5 * time.Second)
		invoke(t, queryHandler(recorder), evt, store, sender, cfg)
		if len(sender.msgs) != 1 {
			t.Fatalf("10s window allowed a query at 5s: msgs=%d", len(sender.msgs))
		}
		clock.at = testBase.Add(10 * time.Second)
		invoke(t, queryHandler(recorder), evt, store, sender, cfg)
		if len(sender.msgs) != 2 {
			t.Fatalf("10s window still throttled at 10s: msgs=%d", len(sender.msgs))
		}
	})

	t.Run("zero disables and invalid values fall back", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			view sdk.ConfigView
		}{
			{"zero", cooldownConfig(0)},
			{"negative clamps to zero", testConfigView{"cooldown_seconds": json.RawMessage("-5")}},
		} {
			clock := fixedClock(testBase)
			_, recorder := newTestPlugin(t, clock)
			store := newTestStore()
			sender := &captureSender{}
			evt := groupEvent(100, 2001, 930, sdk.Text("谁艾特我"))
			invoke(t, queryHandler(recorder), evt, store, sender, tc.view)
			invoke(t, queryHandler(recorder), evt, store, sender, tc.view)
			if len(sender.msgs) != 2 {
				t.Fatalf("%s: msgs = %d, want 2", tc.name, len(sender.msgs))
			}
		}
		for _, raw := range []string{`"abc"`, `3.5`, `null`, `true`, `-0.5`} {
			clock := fixedClock(testBase)
			_, recorder := newTestPlugin(t, clock)
			store := newTestStore()
			sender := &captureSender{}
			evt := groupEvent(100, 2001, 940, sdk.Text("谁艾特我"))
			cfg := testConfigView{"cooldown_seconds": json.RawMessage(raw)}
			invoke(t, queryHandler(recorder), evt, store, sender, cfg)
			invoke(t, queryHandler(recorder), evt, store, sender, cfg)
			if len(sender.msgs) != 1 {
				t.Fatalf("cooldown_seconds=%s: msgs = %d, want 1 (3s default)", raw, len(sender.msgs))
			}
		}
	})
}

func TestThrottleConcurrentOnlyOnePasses(t *testing.T) {
	p := NewWithOptions(Options{Now: func() time.Time { return testBase }}).(*plugin)
	key := cooldownKey{Account: 1, Group: 100, User: 2001}
	const goroutines = 16
	var wg sync.WaitGroup
	var allowed atomic.Int32
	start := make(chan struct{})
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if !p.throttled(key, 3*time.Second) {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if allowed.Load() != 1 {
		t.Fatalf("allowed = %d, want 1", allowed.Load())
	}
}

func TestDisabledYieldAndSafety(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	store := newTestStore()
	disabled := testConfigView{"enabled": json.RawMessage("false")}

	captureEvent(t, recorder, mentionEvent(100, 70, 1, "甲",
		atSegment(float64(2001)), sdk.Text("hi")), store, disabled)
	if items := storedItems(t, store, personalKey(100, 2001)); items != nil {
		t.Fatalf("disabled plugin stored %+v", items)
	}
	for _, tc := range []struct {
		name    string
		handler sdk.HandlerFunc
		text    string
	}{
		{"query", queryHandler(recorder), "谁艾特我"},
		{"clear", clearHandler(recorder), "清空艾特记录"},
	} {
		sender := &captureSender{}
		result := invoke(t, tc.handler, groupEvent(100, 2001, 2, sdk.Text(tc.text)), store, sender, disabled)
		if result != sdk.Next || len(sender.msgs) != 0 {
			t.Fatalf("disabled %s result=%v msgs=%d", tc.name, result, len(sender.msgs))
		}
		claimed := &captureSender{}
		c := groupContext(groupEvent(100, 2001, 3, sdk.Text(tc.text)), store, claimed, nil)
		c.Commands = claimArbiter{higher: true}
		result, err := tc.handler(t.Context(), c)
		if err != nil || result != sdk.Next || len(claimed.msgs) != 0 {
			t.Fatalf("claimed %s result=%v err=%v msgs=%d", tc.name, result, err, len(claimed.msgs))
		}
	}

	// malformed or null enabled values are treated as enabled
	for index, raw := range []string{`"bad"`, `null`} {
		clock.at = testBase.Add(time.Duration(index+1) * 5 * time.Second)
		sender := &captureSender{}
		cfg := testConfigView{"enabled": json.RawMessage(raw)}
		result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 4, sdk.Text("谁艾特我")), store, sender, cfg)
		if result != sdk.Stop || len(sender.msgs) != 1 || !strings.Contains(sender.lastText(), "没人艾特你") {
			t.Fatalf("enabled=%s result=%v texts=%q", raw, result, sender.texts())
		}
	}

	// nil context, event or store are harmless.
	for _, handler := range []sdk.HandlerFunc{queryHandler(recorder), clearHandler(recorder)} {
		if result, err := handler(t.Context(), nil); err != nil || result != sdk.Next {
			t.Fatalf("nil context result=%v err=%v", result, err)
		}
		if result, err := handler(t.Context(), &sdk.Context{Store: store}); err != nil || result != sdk.Next {
			t.Fatalf("nil event result=%v err=%v", result, err)
		}
		sender := &captureSender{}
		c := groupContext(groupEvent(100, 2001, 5, sdk.Text("谁艾特我")), nil, sender, nil)
		if result, err := handler(t.Context(), c); err != nil || result != sdk.Next || len(sender.msgs) != 0 {
			t.Fatalf("nil store result=%v err=%v msgs=%d", result, err, len(sender.msgs))
		}
	}
	if decision, err := recorder.accept(t.Context(), nil); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("capture nil context decision=%v err=%v", decision, err)
	}
	if decision, err := recorder.accept(t.Context(), &sdk.Context{Store: store}); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("capture nil event decision=%v err=%v", decision, err)
	}
	noStoreSender := &captureSender{}
	noStore := groupContext(mentionEvent(100, 70, 6, "甲", atSegment(float64(2001)), sdk.Text("hi")), nil, noStoreSender, nil)
	if decision, err := recorder.accept(t.Context(), noStore); err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("capture nil store decision=%v err=%v", decision, err)
	}

	// Private messages passed directly to the handlers yield without replying.
	sender := &captureSender{}
	privateCtx := groupContext(groupEvent(100, 2001, 7, sdk.Text("谁艾特我")), store, sender, nil)
	privateCtx.Event.GroupID = 0
	privateCtx.Event.MessageType = "private"
	if result, err := queryHandler(recorder)(t.Context(), privateCtx); err != nil || result != sdk.Next || len(sender.msgs) != 0 {
		t.Fatalf("private query result=%v err=%v msgs=%d", result, err, len(sender.msgs))
	}
}

type failingStore struct {
	sdk.KVStore
	getErr    error
	deleteErr error
	casErr    error
}

func (s failingStore) Get(ctx context.Context, key string) ([]byte, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.KVStore.Get(ctx, key)
}

func (s failingStore) Delete(ctx context.Context, key string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.KVStore.Delete(ctx, key)
}

func (s failingStore) CompareAndSwap(ctx context.Context, key string, expected, value []byte, ttl time.Duration) (bool, error) {
	if s.casErr != nil {
		return false, s.casErr
	}
	return s.KVStore.CompareAndSwap(ctx, key, expected, value, ttl)
}

func TestStoreFailuresAreReportedGracefully(t *testing.T) {
	clock := fixedClock(testBase)
	_, recorder := newTestPlugin(t, clock)
	base := newTestStore()
	broken := failingStore{
		KVStore:   base,
		getErr:    sdk.ErrStoreClosed,
		deleteErr: sdk.ErrStoreClosed,
		casErr:    sdk.ErrStoreClosed,
	}

	sender := &captureSender{}
	result := invoke(t, queryHandler(recorder), groupEvent(100, 2001, 1, sdk.Text("谁艾特我")), broken, sender, cooldownConfig(0))
	if result != sdk.Stop || len(sender.msgs) != 1 || sender.lastText() != queryFailureReply {
		t.Fatalf("query store failure result=%v texts=%q", result, sender.texts())
	}

	clearSender := &captureSender{}
	result = invoke(t, clearHandler(recorder), groupEvent(100, 2001, 2, sdk.Text("清空艾特记录")), broken, clearSender, nil)
	if result != sdk.Stop || len(clearSender.msgs) != 1 || clearSender.lastText() != clearFailureReply {
		t.Fatalf("clear store failure result=%v texts=%q", result, clearSender.texts())
	}

	decision, err := recorder.accept(t.Context(), groupContext(
		mentionEvent(100, 70, 3, "甲", atSegment(float64(2001)), sdk.Text("hi")),
		broken, &captureSender{}, nil))
	if !errors.Is(err, sdk.ErrStoreClosed) || decision != sdk.AcceptNextPlugin {
		t.Fatalf("capture store failure decision=%v err=%v", decision, err)
	}

	replyErr := errors.New("send failed")
	badSender := &captureSender{sendErr: replyErr}
	_, err = queryHandler(recorder)(t.Context(), groupContext(
		groupEvent(100, 2001, 4, sdk.Text("谁艾特我")), base, badSender, cooldownConfig(0)))
	if !errors.Is(err, replyErr) {
		t.Fatalf("reply failure error = %v, want %v", err, replyErr)
	}
}

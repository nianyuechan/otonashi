package logier

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/color"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

type originTestStore struct {
	mu     sync.Mutex
	values map[string][]byte
	ttls   map[string]time.Duration
}

func newOriginTestStore() *originTestStore {
	return &originTestStore{values: map[string][]byte{}, ttls: map[string]time.Duration{}}
}

func (s *originTestStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value, ok := s.values[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *originTestStore) Set(_ context.Context, key string, value []byte, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	return nil
}

func (s *originTestStore) SetNX(_ context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.values[key]; ok {
		return false, nil
	}
	s.values[key] = append([]byte(nil), value...)
	s.ttls[key] = ttl
	return true, nil
}

func (s *originTestStore) CompareAndSwap(_ context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.values[key]
	if !ok {
		if expected != nil {
			return false, nil
		}
	} else if !bytes.Equal(current, expected) {
		return false, nil
	}
	s.values[key] = append([]byte(nil), next...)
	s.ttls[key] = ttl
	return true, nil
}

func (s *originTestStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	delete(s.ttls, key)
	return nil
}

func (s *originTestStore) ttl(key string) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ttls[key]
}

func (s *originTestStore) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.values))
	for key := range s.values {
		keys = append(keys, key)
	}
	return keys
}

type originTestSender struct {
	mu       sync.Mutex
	outgoing []sdk.Outgoing
	nextID   int64
}

func (s *originTestSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	s.nextID++
	return sdk.SendResult{MessageID: s.nextID}, nil
}

func (s *originTestSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *originTestSender) last() sdk.Outgoing {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		return sdk.Outgoing{}
	}
	return s.outgoing[len(s.outgoing)-1]
}

func (s *originTestSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

type originTestRenderer struct {
	data []byte
}

func (r originTestRenderer) Render(context.Context, sdk.RenderRequest) (sdk.RenderImage, error) {
	return sdk.RenderImage{Data: r.data, Width: 700, Height: 1020}, nil
}

func (r originTestRenderer) RenderWithFallback(context.Context, sdk.RenderRequest) sdk.RenderOutcome {
	image := sdk.RenderImage{Data: r.data, Width: 700, Height: 1020}
	return sdk.RenderOutcome{Image: &image}
}

func originTestContext(accountID, groupID, userID, messageID int64, store sdk.KVStore, sender sdk.Sender, renderer sdk.Renderer) *sdk.Context {
	messageType := "group"
	if groupID == 0 {
		messageType = "private"
	}
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: messageType,
			SelfID: accountID, UserID: userID, GroupID: groupID, MessageID: messageID,
		},
		Sender: sender, Render: renderer, Store: store,
		Runtime: sdk.RuntimeContext{AccountID: accountID, UserID: userID, GroupID: groupID, MessageID: messageID, MessageType: messageType},
	}
}

func originReplyContext(accountID, groupID, userID, targetID int64, store sdk.KVStore, sender sdk.Sender, renderer sdk.Renderer) *sdk.Context {
	c := originTestContext(accountID, groupID, userID, targetID+1, store, sender, renderer)
	c.Event.Message = []sdk.Segment{sdk.Reply(targetID), sdk.At(9999), sdk.Text(" #查看原图")}
	return c
}

func originReplyImage(t *testing.T, outgoing sdk.Outgoing) []byte {
	t.Helper()
	for _, segment := range outgoing.Message {
		if segment.Type != "image" {
			continue
		}
		file, _ := segment.Data["file"].(string)
		payload, ok := strings.CutPrefix(file, "base64://")
		if !ok {
			t.Fatalf("image file = %q, want base64://", file)
		}
		data, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	t.Fatalf("outgoing %+v has no image segment", outgoing.Message)
	return nil
}

func originReplyText(t *testing.T, outgoing sdk.Outgoing) string {
	t.Helper()
	var text strings.Builder
	for _, segment := range outgoing.Message {
		if segment.Type != "text" {
			continue
		}
		value, _ := segment.Data["text"].(string)
		text.WriteString(value)
	}
	return text.String()
}

func readOriginRecord(t *testing.T, store *originTestStore, key string) originMessageRecord {
	t.Helper()
	encoded, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	var record originMessageRecord
	if err := json.Unmarshal(encoded, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestOriginFortuneRoundTripReturnsOriginalForNegativeMessageID(t *testing.T) {
	raw := illustrationPNG(t, 240, 120, color.RGBA{R: 30, G: 110, B: 180, A: 255})
	cardImage := illustrationPNG(t, 20, 30, color.RGBA{R: 240, G: 210, B: 120, A: 255})
	store := newOriginTestStore()
	sender := &originTestSender{nextID: -2}
	renderer := originTestRenderer{data: cardImage}
	plugin := NewFortune(FortuneOptions{}).(*fortunePlugin)

	cardContext := originTestContext(42, 100, 20, 7001, store, sender, renderer)
	data := fortuneCardData{
		Name: "测试", Date: "2026-11-29", Level: "大吉", Stars: "★★★★★",
		Good: "写代码", Bad: "熬夜", Verse: "把今天的事做完。",
		Poster: CardPoster{Original: raw, OriginalMIME: "image/png"},
	}
	if _, err := plugin.replyCard(context.Background(), cardContext, data); err != nil {
		t.Fatal(err)
	}
	if sender.count() != 1 {
		t.Fatalf("card replies = %d, want 1", sender.count())
	}

	messageKey := originMessageKey(42, -1)
	record := readOriginRecord(t, store, messageKey)
	if record.Kind != "fortune" || record.GroupID != 100 || record.UserID != 20 {
		t.Fatalf("record scope = %+v", record)
	}
	if record.Empty || record.SHA256 != illustrationKey(raw) || record.MIME != "image/png" {
		t.Fatalf("record image = %+v, want sha256 of the original", record)
	}
	storedOriginal, err := store.Get(context.Background(), originImageKey(record.SHA256))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(storedOriginal, raw) {
		t.Fatalf("stored original = %d bytes, want %d", len(storedOriginal), len(raw))
	}
	if ttl := store.ttl(messageKey); ttl != originMessageTTL || ttl <= 0 {
		t.Fatalf("message TTL = %v, want %v", ttl, originMessageTTL)
	}
	if ttl := store.ttl(originImageKey(record.SHA256)); ttl != originImageTTL || ttl <= 0 {
		t.Fatalf("image TTL = %v, want %v", ttl, originImageTTL)
	}

	replyContext := originReplyContext(42, 100, 20, -1, store, sender, renderer)
	result, err := plugin.handleOrigin(context.Background(), replyContext)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop {
		t.Fatalf("result = %v, want Stop", result)
	}
	returned := originReplyImage(t, sender.last())
	if !bytes.Equal(returned, raw) {
		t.Fatalf("returned image = %d bytes, want the unscaled %d-byte original", len(returned), len(raw))
	}
	if bytes.Equal(returned, cardImage) {
		t.Fatal("command returned the card screenshot instead of the background original")
	}
	if !regexp.MustCompile(originPattern).MatchString(" #查看原图") {
		t.Fatal("origin pattern must accept the QQ reply+at leading-space text")
	}
}

func TestOriginSignRoundTripReturnsOriginalForNegativeMessageID(t *testing.T) {
	raw := illustrationPNG(t, 360, 180, color.RGBA{R: 190, G: 90, B: 130, A: 255})
	cardImage := illustrationPNG(t, 20, 30, color.RGBA{R: 200, G: 230, B: 190, A: 255})
	store := newOriginTestStore()
	sender := &originTestSender{nextID: -2}
	renderer := originTestRenderer{data: cardImage}
	plugin := NewSign(SignOptions{}).(*signPlugin)

	cardContext := originTestContext(43, 101, 21, 7002, store, sender, renderer)
	data := signCardData{
		Name: "测试", Greeting: "上午好", Date: "2026-11-29",
		Status: "已签到", GainText: "运势 +1", GainStat: "连续 1 天",
		Favor: 1, Days: 1, Rank: 1, Quote: "慢慢来，比较快。",
		Poster: CardPoster{Original: raw, OriginalMIME: "image/png"},
	}
	if _, err := plugin.replyCard(context.Background(), cardContext, data); err != nil {
		t.Fatal(err)
	}
	record := readOriginRecord(t, store, originMessageKey(43, -1))
	if record.Kind != "sign" || record.GroupID != 101 || record.UserID != 21 || record.SHA256 != illustrationKey(raw) {
		t.Fatalf("sign record = %+v", record)
	}

	replyContext := originReplyContext(43, 101, 21, -1, store, sender, renderer)
	result, err := plugin.handleOrigin(context.Background(), replyContext)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop {
		t.Fatalf("result = %v, want Stop", result)
	}
	if returned := originReplyImage(t, sender.last()); !bytes.Equal(returned, raw) {
		t.Fatalf("sign returned %d bytes, want %d-byte original", len(returned), len(raw))
	}
}

func TestOriginCommandEmptyAndScopeRejections(t *testing.T) {
	store := newOriginTestStore()
	sender := &originTestSender{}
	renderer := originTestRenderer{data: illustrationPNG(t, 20, 30, color.RGBA{R: 20, G: 20, B: 20, A: 255})}
	plugin := NewFortune(FortuneOptions{}).(*fortunePlugin)

	cardContext := originTestContext(42, 100, 20, 7003, store, sender, renderer)
	if _, err := plugin.replyCard(context.Background(), cardContext, fortuneCardData{Name: "无图"}); err != nil {
		t.Fatal(err)
	}
	record := readOriginRecord(t, store, originMessageKey(42, 1))
	if !record.Empty || record.SHA256 != "" {
		t.Fatalf("empty record = %+v", record)
	}

	sameGroup := originReplyContext(42, 100, 20, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), sameGroup); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originEmptyText {
		t.Fatalf("empty reply = %q, want %q", got, originEmptyText)
	}

	crossGroup := originReplyContext(42, 200, 20, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), crossGroup); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originMissingText {
		t.Fatalf("cross-group reply = %q, want missing", got)
	}

	crossAccount := originReplyContext(99, 100, 20, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), crossAccount); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originMissingText {
		t.Fatalf("cross-account reply = %q, want missing", got)
	}

	// Delete the message index to emulate the 24h SQLite sweeper expiring it.
	if err := store.Delete(context.Background(), originMessageKey(42, 1)); err != nil {
		t.Fatal(err)
	}
	expired := originReplyContext(42, 100, 20, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), expired); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originMissingText {
		t.Fatalf("expired reply = %q, want missing", got)
	}

	noReply := originTestContext(42, 100, 20, 7004, store, sender, renderer)
	noReply.Event.Message = []sdk.Segment{sdk.At(9999), sdk.Text(" #查看原图")}
	if _, err := plugin.handleOrigin(context.Background(), noReply); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originNoReplyText {
		t.Fatalf("no-reply text = %q, want %q", got, originNoReplyText)
	}
}

func TestOriginPrivateScopeDoesNotLeakAcrossUsers(t *testing.T) {
	store := newOriginTestStore()
	sender := &originTestSender{}
	renderer := originTestRenderer{data: illustrationPNG(t, 20, 30, color.RGBA{R: 40, G: 50, B: 60, A: 255})}
	plugin := NewFortune(FortuneOptions{}).(*fortunePlugin)
	raw := illustrationPNG(t, 120, 80, color.RGBA{R: 80, G: 120, B: 160, A: 255})

	cardContext := originTestContext(42, 0, 20, 7005, store, sender, renderer)
	if _, err := plugin.replyCard(context.Background(), cardContext, fortuneCardData{
		Name: "私聊", Poster: CardPoster{Original: raw, OriginalMIME: "image/png"},
	}); err != nil {
		t.Fatal(err)
	}
	otherUser := originReplyContext(42, 0, 21, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), otherUser); err != nil {
		t.Fatal(err)
	}
	if got := originReplyText(t, sender.last()); got != originMissingText {
		t.Fatalf("cross-user private reply = %q, want missing", got)
	}

	sameUser := originReplyContext(42, 0, 20, 1, store, sender, renderer)
	if _, err := plugin.handleOrigin(context.Background(), sameUser); err != nil {
		t.Fatal(err)
	}
	if got := originReplyImage(t, sender.last()); !bytes.Equal(got, raw) {
		t.Fatalf("same-user private image = %d bytes, want %d", len(got), len(raw))
	}
}

type originTestArbiter struct {
	claims bool
	higher bool
}

func (a originTestArbiter) ClaimsText(string) bool           { return a.claims }
func (a originTestArbiter) ClaimsLiteral(string) bool        { return a.claims }
func (a originTestArbiter) ClaimsHigherPriority(string) bool { return a.higher }

func TestOriginCommandYieldsOnlyToLaterOwner(t *testing.T) {
	renderer := originTestRenderer{data: illustrationPNG(t, 20, 30, color.RGBA{R: 10, G: 20, B: 30, A: 255})}
	sender := &originTestSender{}

	fortune := NewFortune(FortuneOptions{}).(*fortunePlugin)
	yieldContext := originTestContext(42, 100, 20, 7006, newOriginTestStore(), sender, renderer)
	yieldContext.Event.Message = []sdk.Segment{sdk.Reply(404), sdk.At(9999), sdk.Text(" #查看原图")}
	yieldContext.Commands = originTestArbiter{claims: true, higher: false}
	result, err := fortune.handleOrigin(context.Background(), yieldContext)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Next {
		t.Fatalf("fortune miss = %v, want Next for the later sign owner", result)
	}
	if sender.count() != 0 {
		t.Fatalf("fortune yielded but sent %d messages", sender.count())
	}

	sign := NewSign(SignOptions{}).(*signPlugin)
	tailContext := originTestContext(42, 100, 20, 7007, newOriginTestStore(), sender, renderer)
	tailContext.Event.Message = []sdk.Segment{sdk.Reply(404), sdk.At(9999), sdk.Text(" #查看原图")}
	tailContext.Commands = originTestArbiter{claims: true, higher: true}
	result, err = sign.handleOrigin(context.Background(), tailContext)
	if err != nil {
		t.Fatal(err)
	}
	if result != sdk.Stop {
		t.Fatalf("sign tail = %v, want Stop", result)
	}
	if got := originReplyText(t, sender.last()); got != originMissingText {
		t.Fatalf("sign tail text = %q, want missing", got)
	}
}

func TestOriginDoesNotStoreZeroMessageID(t *testing.T) {
	store := newOriginTestStore()
	raw := illustrationPNG(t, 80, 40, color.RGBA{R: 120, G: 60, B: 30, A: 255})
	c := originTestContext(42, 100, 20, 0, store, nil, nil)
	storeCardOrigin(context.Background(), c, "fortune", 0, CardPoster{Original: raw, OriginalMIME: "image/png"})
	if keys := store.keys(); len(keys) != 0 {
		t.Fatalf("zero message id stored %d origin keys, want none", len(keys))
	}
}

func TestOriginRecordsDeduplicateByContentHash(t *testing.T) {
	store := newOriginTestStore()
	raw := illustrationPNG(t, 80, 40, color.RGBA{R: 120, G: 60, B: 30, A: 255})
	poster := CardPoster{Original: raw, OriginalMIME: "image/png"}
	c := originTestContext(42, 100, 20, 7008, store, nil, nil)
	storeCardOrigin(context.Background(), c, "fortune", 1, poster)
	storeCardOrigin(context.Background(), c, "fortune", 2, poster)

	imageKeys := 0
	for _, key := range store.keys() {
		if !strings.HasPrefix(key, "origin:") {
			t.Fatalf("receipt key %q escaped the origin namespace", key)
		}
		if strings.HasPrefix(key, "origin:img:") {
			imageKeys++
		}
	}
	if imageKeys != 1 {
		t.Fatalf("image keys = %d, want one content-hash entry", imageKeys)
	}
	if ttl := store.ttl(originImageKey(illustrationKey(raw))); ttl != originImageTTL || ttl <= 0 {
		t.Fatalf("dedup image TTL = %v, want positive 24h", ttl)
	}
	if ttl := store.ttl(originMessageKey(42, 2)); ttl != originMessageTTL || ttl <= 0 {
		t.Fatalf("second message TTL = %v, want positive 24h", ttl)
	}
}

package memes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/pluginkit"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// ---- test doubles -----------------------------------------------------------

type fakeSender struct {
	mu        sync.Mutex
	outgoing  []sdk.Outgoing
	messageID int64
}

func (s *fakeSender) SendMessage(_ context.Context, outgoing sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outgoing = append(s.outgoing, outgoing)
	if s.messageID != 0 {
		return sdk.SendResult{MessageID: s.messageID}, nil
	}
	return sdk.SendResult{MessageID: int64(len(s.outgoing))}, nil
}

func (s *fakeSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *fakeSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.outgoing)
}

func (s *fakeSender) last(t *testing.T) sdk.Outgoing {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.outgoing) == 0 {
		t.Fatal("no message was sent")
	}
	return s.outgoing[len(s.outgoing)-1]
}

type fakeStore struct {
	mu   sync.Mutex
	data map[string][]byte
	gets int
}

func newFakeStore() *fakeStore { return &fakeStore{data: map[string][]byte{}} }

func (s *fakeStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	value, ok := s.data[key]
	if !ok {
		return nil, sdk.ErrKeyNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *fakeStore) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = append([]byte(nil), value...)
	return nil
}

func (s *fakeStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, errors.New("not implemented")
}

func (s *fakeStore) CompareAndSwap(context.Context, string, []byte, []byte, time.Duration) (bool, error) {
	return false, errors.New("not implemented")
}

func (s *fakeStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}

type fakeConfig map[string]any

func (c fakeConfig) Revision() uint64 { return 1 }

func (c fakeConfig) Get(key string) (json.RawMessage, bool) {
	value, ok := c[key]
	if !ok {
		return nil, false
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return raw, true
}

type fakeQuerier struct {
	message   sdk.MessageRecord
	member    sdk.GroupMemberInfo
	msgCalls  int
	memCalls  int
	messageID int64
}

func (q *fakeQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{UserID: 10, Nickname: "音无"}, nil
}

func (q *fakeQuerier) GetMessage(_ context.Context, messageID int64) (sdk.MessageRecord, error) {
	q.msgCalls++
	q.messageID = messageID
	if q.message.MessageID == 0 {
		return sdk.MessageRecord{}, errors.New("no message")
	}
	return q.message, nil
}

func (q *fakeQuerier) GetGroupMemberInfo(_ context.Context, groupID, userID int64) (sdk.GroupMemberInfo, error) {
	q.memCalls++
	member := q.member
	member.GroupID = groupID
	member.UserID = userID
	return member, nil
}

// ---- fixture ----------------------------------------------------------------

// memeFixture wires the plugin against one local HTTP server that plays both
// the avatar host and the meme generator.
type memeFixture struct {
	plugin *plugin
	sender *fakeSender
	store  *fakeStore
	query  *fakeQuerier
	server *httptest.Server

	mu            sync.Mutex
	avatarIDs     []int64
	formTexts     []string
	formImages    int
	lastArgs      string
	status        int
	avatarBytes   []byte
	failAvatars   map[int64]bool
	infoCalls     []string
	infoUnknown   map[string]bool
	infoParams    map[string]memeTemplateInfo
	availableKeys []string
	// keysGate, when non-nil, blocks /keys until closed or the request is
	// cancelled; keysCalls proves whether Start touched the network.
	keysGate  chan struct{}
	keysCalls int
	// hang, when non-nil, blocks every generation request until it is closed.
	hang chan struct{}
}

func newMemeFixture(t *testing.T) *memeFixture {
	t.Helper()
	payload := testPNG(t)
	f := &memeFixture{
		sender:      &fakeSender{},
		store:       newFakeStore(),
		query:       &fakeQuerier{},
		status:      http.StatusOK,
		avatarBytes: []byte{1, 2, 3},
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/avatar/") {
			var id int64
			fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/avatar/"), "%d", &id)
			f.mu.Lock()
			f.avatarIDs = append(f.avatarIDs, id)
			failed := f.failAvatars[id]
			f.mu.Unlock()
			if failed {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(f.avatarBytes)
			return
		}
		if r.URL.Path == "/memes/keys" {
			f.mu.Lock()
			f.keysCalls++
			keys := f.availableKeys
			gate := f.keysGate
			f.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-r.Context().Done():
					return
				}
			}
			if keys == nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(keys)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/memes/") && strings.HasSuffix(r.URL.Path, "/info") {
			key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/memes/"), "/info")
			f.mu.Lock()
			f.infoCalls = append(f.infoCalls, key)
			unknown := f.infoUnknown[key]
			info, hasInfo := f.infoParams[key]
			f.mu.Unlock()
			if unknown {
				w.WriteHeader(531)
				_, _ = w.Write([]byte(`{"detail":"表情不存在"}`))
				return
			}
			if !hasInfo {
				// Default: the info endpoint is unavailable, so the plugin must
				// fall back to the bundled bq.json parameters.
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"params_type": info})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/memes/") {
			f.mu.Lock()
			if err := r.ParseMultipartForm(32 << 20); err == nil && r.MultipartForm != nil {
				f.formTexts = r.MultipartForm.Value["texts"]
				f.formImages = len(r.MultipartForm.File["images"])
				if args := r.MultipartForm.Value["args"]; len(args) > 0 {
					f.lastArgs = args[0]
				}
			}
			status := f.status
			hang := f.hang
			f.mu.Unlock()
			if hang != nil {
				select {
				case <-hang:
				case <-r.Context().Done():
					return
				}
			}
			w.WriteHeader(status)
			_, _ = w.Write(payload)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(f.server.Close)
	f.plugin = New(Options{
		BaseURL:   f.server.URL + "/memes/",
		AvatarURL: func(userID int64) string { return fmt.Sprintf("%s/avatar/%d", f.server.URL, userID) },
		Now:       time.Now,
	}).(*plugin)
	return f
}

func (f *memeFixture) context(text string, extra ...sdk.Segment) *sdk.Context {
	segments := []sdk.Segment{sdk.Text(text)}
	segments = append(segments, extra...)
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group",
			SelfID: 10, GroupID: 100, UserID: 20,
			Message: segments,
			Sender:  sdk.SenderInfo{UserID: 20, Nickname: "发送者", Card: "群名片"},
		},
		Sender:  f.sender,
		Query:   f.query,
		Store:   f.store,
		Runtime: sdk.RuntimeContext{AccountID: 10, GroupID: 100, UserID: 20, MessageType: "group"},
	}
}

func textOf(out sdk.Outgoing) string {
	var builder strings.Builder
	for _, segment := range out.Message {
		if segment.Type == "text" {
			if value, ok := segment.Data["text"].(string); ok {
				builder.WriteString(value)
			}
		}
	}
	return builder.String()
}

type recordingRouter struct {
	rules  int
	accept int
	tasks  []sdk.Task
}

func (r *recordingRouter) Rule(sdk.Rule, sdk.HandlerFunc) error {
	r.rules++
	return nil
}

func (r *recordingRouter) Accept(sdk.AcceptFunc) error {
	r.accept++
	return nil
}

func (r *recordingRouter) Task(task sdk.Task, _ sdk.TaskFunc) error {
	r.tasks = append(r.tasks, task)
	return nil
}

// runAvailabilityTask executes the one-shot task synchronously. Direct plugin
// tests do not go through the plugin manager, which normally runs this task.
func (f *memeFixture) runAvailabilityTask(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := f.plugin.refreshAvailableTemplatesTask(ctx, nil); err != nil {
		t.Fatalf("availability task: %v", err)
	}
}

func (f *memeFixture) keysCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keysCalls
}

// ---- tests ------------------------------------------------------------------

func TestPluginDescriptor(t *testing.T) {
	f := newMemeFixture(t)
	descriptor := f.plugin.Descriptor()
	if descriptor.ID != PluginID {
		t.Fatalf("plugin ID = %q, want %q", descriptor.ID, PluginID)
	}
	capabilities := map[sdk.Capability]bool{}
	for _, capability := range descriptor.Capabilities {
		capabilities[capability] = true
	}
	if !capabilities[sdk.CapabilityMessages] || !capabilities[sdk.CapabilityStorage] {
		t.Fatalf("capabilities = %v, want messages+storage", descriptor.Capabilities)
	}
}

// TestAcceptOrdinaryChatIsFree pins the performance contract: a normal message
// must not touch the store, the querier or the network, only the trie.
func TestAcceptOrdinaryChatIsFree(t *testing.T) {
	f := newMemeFixture(t)
	decision, err := f.plugin.accept(context.Background(), f.context("今天天气怎么样"))
	if err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = (%v, %v), want (AcceptNextPlugin, nil)", decision, err)
	}
	if f.sender.count() != 0 {
		t.Fatal("ordinary chat produced a reply")
	}
	f.store.mu.Lock()
	gets := f.store.gets
	f.store.mu.Unlock()
	if gets != 0 {
		t.Fatalf("ordinary chat performed %d store reads, want 0", gets)
	}
	if f.query.msgCalls != 0 || f.query.memCalls != 0 {
		t.Fatal("ordinary chat performed queries")
	}
}

// TestAcceptGeneratesTextMeme drives the 5000兆 template, which needs two text
// parameters and no image, through the full accept path.
func TestAcceptGeneratesTextMeme(t *testing.T) {
	f := newMemeFixture(t)
	decision, err := f.plugin.accept(context.Background(), f.context("5000兆 我去 洛天依"))
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("accept = (%v, %v), want (AcceptReturn, nil)", decision, err)
	}
	out := f.sender.last(t)
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("reply segments = %+v, want one image", out.Message)
	}
	file, _ := out.Message[0].Data["file"].(string)
	if !strings.HasPrefix(file, "base64://") {
		t.Fatalf("image file = %q, want base64 inline payload", file)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.formTexts) != 2 || f.formTexts[0] != "我去" || f.formTexts[1] != "洛天依" {
		t.Fatalf("generator texts = %v, want [我去 洛天依]", f.formTexts)
	}
	if f.formImages != 0 {
		t.Fatalf("generator images = %d, want 0", f.formImages)
	}
}

// TestAcceptUsesSenderAvatarByDefault covers min_images=1 with no quoted image
// and no @: the target falls back to the sender, exactly like the JS original.
func TestAcceptUsesSenderAvatarByDefault(t *testing.T) {
	f := newMemeFixture(t)
	if _, err := f.plugin.accept(context.Background(), f.context("打棒球")); err != nil {
		t.Fatalf("accept: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 20 {
		t.Fatalf("avatar downloads = %v, want [20]", f.avatarIDs)
	}
	if f.formImages != 1 {
		t.Fatalf("generator images = %d, want 1", f.formImages)
	}
}

// TestAcceptAtSelectsTargetAvatar proves @人 redirects both the avatar and the
// user_infos display name to the mentioned member.
func TestAcceptAtSelectsTargetAvatar(t *testing.T) {
	f := newMemeFixture(t)
	f.query.member = sdk.GroupMemberInfo{Card: "被艾特的人"}
	if _, err := f.plugin.accept(context.Background(), f.context("打棒球", sdk.At(30))); err != nil {
		t.Fatalf("accept: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 30 {
		t.Fatalf("avatar downloads = %v, want [30]", f.avatarIDs)
	}
	args := decodeArgs(t, f.lastArgs)
	infos := args["user_infos"].([]any)
	name := infos[0].(map[string]any)["name"]
	if name != "被艾特的人" {
		t.Fatalf("user_infos name = %v, want 被艾特的人", name)
	}
}

// TestAcceptUsesQuotedMessageImageWithNegativeID pins the reply-chain image
// priority with SnowLuma's signed message IDs.
func TestAcceptUsesQuotedMessageImageWithNegativeID(t *testing.T) {
	f := newMemeFixture(t)
	quotedURL := f.server.URL + "/avatar/99"
	f.query.message = sdk.MessageRecord{
		MessageID: -555,
		Message:   []sdk.Segment{{Type: "image", Data: map[string]any{"url": quotedURL}}},
	}
	ctx := f.context("打棒球", sdk.Reply(-555))
	if _, err := f.plugin.accept(context.Background(), ctx); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if f.query.msgCalls != 1 || f.query.messageID != -555 {
		t.Fatalf("GetMessage calls = %d (id %d), want one call for -555", f.query.msgCalls, f.query.messageID)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 99 {
		t.Fatalf("image downloads = %v, want the quoted image [99]", f.avatarIDs)
	}
}

// TestAcceptRejectsNonASCIIArgument reproduces the JS guard: a keyword glued to
// Chinese prose is ordinary chat, not a meme command.
func TestAcceptRejectsNonASCIIArgument(t *testing.T) {
	f := newMemeFixture(t)
	decision, err := f.plugin.accept(context.Background(), f.context("打棒球你好"))
	if err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = (%v, %v), want AcceptNextPlugin", decision, err)
	}
	if f.sender.count() != 0 {
		t.Fatal("non-ASCII suffix produced a reply")
	}
}

// TestAcceptRespectsStoredSwitch checks the per-account/group off switch.
func TestAcceptRespectsStoredSwitch(t *testing.T) {
	f := newMemeFixture(t)
	if err := f.store.Set(context.Background(), memeSwitchKey(10, 100, 0), []byte("0"), 0); err != nil {
		t.Fatalf("seed store: %v", err)
	}
	decision, err := f.plugin.accept(context.Background(), f.context("5000兆 我去 洛天依"))
	if err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = (%v, %v), want AcceptNextPlugin while disabled", decision, err)
	}
	if f.sender.count() != 0 {
		t.Fatal("disabled plugin replied")
	}
}

// fakeArbiter answers the higher-priority collision question.
type fakeArbiter struct{ higher bool }

func (a fakeArbiter) ClaimsText(string) bool           { return false }
func (a fakeArbiter) ClaimsLiteral(string) bool        { return false }
func (a fakeArbiter) ClaimsHigherPriority(string) bool { return a.higher }

// TestAcceptYieldsToHigherPriorityCommand pins the arbitration contract: when
// an earlier plugin claims the same text (deer help vs the deer_help keyword),
// the accept hook steps aside instead of pre-empting that command.
func TestAcceptYieldsToHigherPriorityCommand(t *testing.T) {
	f := newMemeFixture(t)
	ctx := f.context("5000兆 我去 洛天依")
	ctx.Commands = fakeArbiter{higher: true}
	decision, err := f.plugin.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = (%v, %v), want AcceptNextPlugin for a claimed command", decision, err)
	}
	if f.sender.count() != 0 {
		t.Fatal("claimed command still produced a meme reply")
	}
}

// TestAcceptRespectsConfigDisabled checks the static enabled=false setting.
func TestAcceptRespectsConfigDisabled(t *testing.T) {
	f := newMemeFixture(t)
	ctx := f.context("5000兆 我去 洛天依")
	ctx.Config = fakeConfig{"enabled": false}
	decision, err := f.plugin.accept(context.Background(), ctx)
	if err != nil || decision != sdk.AcceptNextPlugin {
		t.Fatalf("accept = (%v, %v), want AcceptNextPlugin while config-disabled", decision, err)
	}
}

// TestToggleCommandPersistsSwitch drives both management commands and their
// exact legacy reply texts.
func TestToggleCommandPersistsSwitch(t *testing.T) {
	f := newMemeFixture(t)
	if _, err := f.plugin.handleToggle(context.Background(), f.context("#土块表情关闭")); err != nil {
		t.Fatalf("handleToggle off: %v", err)
	}
	if got := textOf(f.sender.last(t)); got != "表情功能已关闭" {
		t.Fatalf("off reply = %q, want 表情功能已关闭", got)
	}
	value, err := f.store.Get(context.Background(), memeSwitchKey(10, 100, 0))
	if err != nil || string(value) != "0" {
		t.Fatalf("stored switch = %q, %v; want 0", value, err)
	}
	if _, err := f.plugin.handleToggle(context.Background(), f.context("土块表情开启")); err != nil {
		t.Fatalf("handleToggle on: %v", err)
	}
	if got := textOf(f.sender.last(t)); got != "表情功能已开启" {
		t.Fatalf("on reply = %q, want 表情功能已开启", got)
	}
}

// TestListCommandSummary replaces the remote render_list call with an instant
// local answer that still carries the full corpus size.
func TestListCommandSummary(t *testing.T) {
	f := newMemeFixture(t)
	if _, err := f.plugin.handleList(context.Background(), f.context("#土块表情列表")); err != nil {
		t.Fatalf("handleList: %v", err)
	}
	text := textOf(f.sender.last(t))
	if !strings.Contains(text, "768") || !strings.Contains(text, "1090") {
		t.Fatalf("list summary = %q, want corpus counts 768/1090", text)
	}
	if !strings.Contains(text, "动漫游戏") {
		t.Fatalf("list summary = %q, want business groups", text)
	}
}

// TestListCommandFilter lists one tag's trigger keywords locally.
func TestListCommandStoresOriginForNegativeMessageID(t *testing.T) {
	f := newMemeFixture(t)
	f.sender.messageID = -101
	ctx := f.context("#土块表情列表")
	ctx.Render = &fakeRenderer{outcome: sdk.RenderOutcome{Image: &sdk.RenderImage{Data: testPNG(t), Width: 4, Height: 4, Format: "png"}}}
	if _, err := f.plugin.handleList(context.Background(), ctx); err != nil {
		t.Fatalf("handleList: %v", err)
	}
	if _, err := f.store.Get(context.Background(), pluginkit.OriginMessageKey(10, -101)); err != nil {
		t.Fatalf("signed origin receipt missing: %v", err)
	}
}

func TestListCommandFilter(t *testing.T) {
	f := newMemeFixture(t)
	if _, err := f.plugin.handleList(context.Background(), f.context("#土块表情列表 打棒球")); err != nil {
		t.Fatalf("handleList filter: %v", err)
	}
	if got := textOf(f.sender.last(t)); !strings.Contains(got, "打棒球") {
		t.Fatalf("filtered list = %q, want the 打棒球 keyword", got)
	}
}

// TestAcceptParamErrorKeepsLegacyHint preserves the original user-facing hint
// when the generator rejects the parameters.
func TestAcceptParamErrorKeepsLegacyHint(t *testing.T) {
	f := newMemeFixture(t)
	f.status = http.StatusBadRequest
	decision, err := f.plugin.accept(context.Background(), f.context("5000兆 我去 洛天依"))
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("accept = (%v, %v), want AcceptReturn", decision, err)
	}
	got := textOf(f.sender.last(t))
	if !strings.Contains(got, "至少需要0张图片") || !strings.Contains(got, "2个文字描述") {
		t.Fatalf("param error reply = %q, want the legacy requirement hint", got)
	}
}

// TestCollectImagesPadsToMinimum proves a two-image template still goes out
// with two images when the sender avatar download fails: the last successful
// image is reused instead of letting the generator reject the request.
func TestCollectImagesPadsToMinimum(t *testing.T) {
	f := newMemeFixture(t)
	f.failAvatars = map[int64]bool{20: true}
	entry := &memeEntry{Key: "do", MinImages: 2}
	images := f.plugin.collectImages(context.Background(), f.context("撅", sdk.At(30)), entry, 30)
	if len(images) != 2 {
		t.Fatalf("collected %d images, want 2 after padding", len(images))
	}
	if len(images[0]) != len(images[1]) {
		t.Fatal("padding should reuse the successful avatar bytes")
	}
}

// TestAcceptUnknownTemplateUsesDistinctReply proves a 404 from the generator is
// reported as an unavailable template, not as an image-count problem.
func TestAcceptUnknownTemplateUsesDistinctReply(t *testing.T) {
	f := newMemeFixture(t)
	f.status = http.StatusNotFound
	if _, err := f.plugin.accept(context.Background(), f.context("5000兆 我去 洛天依")); err != nil {
		t.Fatalf("accept: %v", err)
	}
	got := textOf(f.sender.last(t))
	if got != "该表情模板暂不可用" {
		t.Fatalf("unknown template reply = %q, want 该表情模板暂不可用", got)
	}
}

// TestAcceptUsesGeneratorInfoForImageCount proves the live generator contract
// wins over bq.json: the official two-person template needs one image, so the
// plugin must not send two and get rejected.
func TestAcceptUsesGeneratorInfoForImageCount(t *testing.T) {
	f := newMemeFixture(t)
	f.infoParams = map[string]memeTemplateInfo{
		"always": {MinImages: 1, MaxImages: 1, MinTexts: 0, MaxTexts: 0},
	}
	decision, err := f.plugin.accept(context.Background(), f.context("一直", sdk.At(30)))
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("accept = (%v, %v), want AcceptReturn", decision, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.formImages != 1 {
		t.Fatalf("generator images = %d, want 1 after info calibration", f.formImages)
	}
	if len(f.infoCalls) == 0 || f.infoCalls[0] != "always" {
		t.Fatalf("info calls = %v, want the always info lookup", f.infoCalls)
	}
}

// TestAcceptUnknownTemplateFromInfo proves a 531 from the info endpoint short-
// circuits generation with a clear message instead of an image-count error.
func TestAcceptUnknownTemplateFromInfo(t *testing.T) {
	f := newMemeFixture(t)
	f.infoUnknown = map[string]bool{"do": true}
	decision, err := f.plugin.accept(context.Background(), f.context("撅", sdk.At(30)))
	if err != nil || decision != sdk.AcceptReturn {
		t.Fatalf("accept = (%v, %v), want AcceptReturn", decision, err)
	}
	if got := textOf(f.sender.last(t)); got != "该表情模板暂不可用" {
		t.Fatalf("reply = %q, want 该表情模板暂不可用", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.formImages != 0 {
		t.Fatal("generation was attempted for an unknown template")
	}
}

// TestStartFiltersUnavailableTemplates proves Start keeps only the templates
// the generator can really render: unsupported keywords stop matching and the
// list card reports the reduced counts instead of 768.
func TestStartFiltersUnavailableTemplates(t *testing.T) {
	f := newMemeFixture(t)
	f.availableKeys = []string{"petpet", "always"}
	if err := f.plugin.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	f.runAvailabilityTask(t)
	if entry, _ := f.plugin.currentIndex().Match("撅"); entry != nil {
		t.Fatal("do should be filtered out of matching")
	}
	if entry, _ := f.plugin.currentIndex().Match("打棒球"); entry != nil {
		t.Fatal("play_baseball should be filtered out of matching")
	}
	if entry, _ := f.plugin.currentIndex().Match("摸摸"); entry == nil {
		t.Fatal("petpet should remain available")
	}
	card := f.plugin.listCard("")
	if card.TotalEntries != 2 {
		t.Fatalf("TotalEntries = %d, want 2 after filtering", card.TotalEntries)
	}
	wantKeywords := 0
	for _, key := range f.availableKeys {
		wantKeywords += len(f.plugin.currentIndex().entries[key].Keywords)
	}
	if card.TotalKeywords != wantKeywords {
		t.Fatalf("TotalKeywords = %d, want %d after filtering", card.TotalKeywords, wantKeywords)
	}
}

// TestStartKeepsCorpusWhenKeysUnavailable proves a failed availability lookup
// never breaks startup or silently drops the whole corpus.
func TestStartKeepsCorpusWhenKeysUnavailable(t *testing.T) {
	f := newMemeFixture(t)
	if err := f.plugin.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	f.runAvailabilityTask(t)
	if entry, _ := f.plugin.currentIndex().Match("摸摸"); entry == nil {
		t.Fatal("petpet should remain after a failed keys lookup")
	}
	if got := len(f.plugin.currentIndex().entries); got != 768 {
		t.Fatalf("entries = %d, want the full corpus after a failed lookup", got)
	}
}

// TestStartDoesNotProbeAvailability pins the lifecycle split: Start only
// supervises the optional generator and must not touch /keys. The blocking
// fixture would hang the test if Start performed the lookup synchronously.
func TestStartDoesNotProbeAvailability(t *testing.T) {
	f := newMemeFixture(t)
	gate := make(chan struct{})
	defer close(gate)
	f.mu.Lock()
	f.keysGate = gate
	f.mu.Unlock()

	started := time.Now()
	if err := f.plugin.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("Start took %v with a blocking generator, want < 500ms", elapsed)
	} else {
		t.Logf("Start with a blocking generator returned in %d ns", elapsed.Nanoseconds())
	}
	if got := f.keysCallCount(); got != 0 {
		t.Fatalf("Start performed %d /keys calls, want 0", got)
	}
}

// TestAvailabilityTaskStopsOnContextCancel proves the registered task respects
// the plugin manager's cancellation and returns before Stop can finish.
func TestAvailabilityTaskStopsOnContextCancel(t *testing.T) {
	f := newMemeFixture(t)
	gate := make(chan struct{})
	defer close(gate)
	f.mu.Lock()
	f.keysGate = gate
	f.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.plugin.refreshAvailableTemplatesTask(ctx, nil)
		// Keep the task alive until cancellation; the blocking handler would
		// otherwise return only when the test closes the gate.
	}()

	deadline := time.Now().Add(time.Second)
	for f.keysCallCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("availability task did not reach /keys")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("availability task did not stop after context cancellation")
	}
}

// TestRegisterRegistersAvailabilityTask proves the task is wired through the
// SDK router rather than launched from Start.
func TestRegisterRegistersAvailabilityTask(t *testing.T) {
	f := newMemeFixture(t)
	router := &recordingRouter{}
	if err := f.plugin.Register(router); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if router.rules != 3 || router.accept != 1 {
		t.Fatalf("router rules=%d accept=%d, want 3 and 1", router.rules, router.accept)
	}
	if len(router.tasks) != 1 {
		t.Fatalf("registered tasks = %d, want 1", len(router.tasks))
	}
	task := router.tasks[0]
	if task.ID != memeAvailabilityTaskID || task.Every != 0 {
		t.Fatalf("task = %+v, want ID %q Every 0", task, memeAvailabilityTaskID)
	}
}

// TestAcceptRemoteFailureFallsBackToText proves a generator outage never leaves
// the user without an answer and never leaks internal error text.
func TestAcceptRemoteFailureFallsBackToText(t *testing.T) {
	f := newMemeFixture(t)
	f.status = http.StatusInternalServerError
	if _, err := f.plugin.accept(context.Background(), f.context("5000兆 我去 洛天依")); err != nil {
		t.Fatalf("accept: %v", err)
	}
	got := textOf(f.sender.last(t))
	if !strings.Contains(got, "失败") {
		t.Fatalf("failure reply = %q, want a text fallback", got)
	}
}

// TestAcceptGeneratorBudgetTimesOut proves the generator sub-budget is separate
// from the dispatcher's handler budget: a hung generator yields one explicit
// timeout reply plus a warn log, instead of a silent empty chain or a partition
// held until handler_timeout.
func TestAcceptGeneratorBudgetTimesOut(t *testing.T) {
	f := newMemeFixture(t)
	hang := make(chan struct{})
	defer close(hang)
	f.mu.Lock()
	f.hang = hang
	f.mu.Unlock()
	var logs strings.Builder
	f.plugin.logger = slog.New(slog.NewTextHandler(&logs, nil))
	f.plugin.acceptBudget = 150 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started := time.Now()
	decision, err := f.plugin.accept(ctx, f.context("5000兆 我去 洛天依"))
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if decision != sdk.AcceptReturn {
		t.Fatalf("accept decision = %v, want AcceptReturn", decision)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("generator budget not honoured: %v", elapsed)
	}
	if got := textOf(f.sender.last(t)); !strings.Contains(got, "超时") {
		t.Fatalf("timeout reply = %q, want an explicit timeout text", got)
	}
	if !strings.Contains(logs.String(), "meme generation timed out") {
		t.Fatalf("timeout was not logged: %q", logs.String())
	}
}

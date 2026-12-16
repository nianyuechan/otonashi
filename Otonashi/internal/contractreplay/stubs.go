package contractreplay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// traceRecorder records only callbacks that actually ran. A rule id is
// appended by the real handler, never inferred from the command text.
type traceRecorder struct {
	mu      sync.Mutex
	entries []string
}

func (r *traceRecorder) add(entry string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, entry)
}

func (r *traceRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) == 0 {
		return nil
	}
	return append([]string(nil), r.entries...)
}

// memorySender is the controlled in-memory message.Sender. It records the
// canonical outgoing action exactly like the wire path but never touches a
// socket.
type memorySender struct {
	mu            sync.Mutex
	actions       []Action
	nextMessageID int64
}

func newMemorySender() *memorySender {
	return &memorySender{nextMessageID: 9001}
}

func (s *memorySender) SendMessage(_ context.Context, outgoing message.Outgoing) (message.Result, error) {
	params := JSONObject{
		"message_type": outgoing.MessageType,
		"user_id":      json.Number(strconv.FormatInt(outgoing.UserID, 10)),
		"group_id":     json.Number(strconv.FormatInt(outgoing.GroupID, 10)),
		"message":      SegmentsJSON(outgoing.Message),
	}
	s.mu.Lock()
	s.actions = append(s.actions, Action{Action: "send_msg", Params: params})
	id := s.nextMessageID
	s.nextMessageID++
	s.mu.Unlock()
	return message.Result{MessageID: id}, nil
}

func (s *memorySender) DeleteMessage(_ context.Context, messageID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = append(s.actions, Action{
		Action: "delete_msg",
		Params: JSONObject{"message_id": json.Number(strconv.FormatInt(messageID, 10))},
	})
	return nil
}

func (s *memorySender) snapshot() []Action {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Action(nil), s.actions...)
}

// storeRecorder records one plugin's storage operations. Seeds are applied to
// the backing store directly and never appear here.
type storeRecorder struct {
	mu      sync.Mutex
	records []StoreRecord
}

func (r *storeRecorder) add(record StoreRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, record)
}

func (r *storeRecorder) snapshot() []StoreRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]StoreRecord(nil), r.records...)
}

type recordingBackend struct {
	inner storage.Backend
	rec   *storeRecorder
}

func (b recordingBackend) Scope(pluginID string) sdk.KVStore {
	return &recordingStore{
		inner:     b.inner.Scope(pluginID),
		rec:       b.rec,
		namespace: "yzgo:" + pluginID + ":v1",
	}
}

func (b recordingBackend) Close() error { return b.inner.Close() }

type recordingStore struct {
	inner     sdk.KVStore
	rec       *storeRecorder
	namespace string
}

func (s *recordingStore) Get(ctx context.Context, key string) ([]byte, error) {
	value, err := s.inner.Get(ctx, key)
	result := "found"
	switch {
	case err == nil:
	case errors.Is(err, sdk.ErrKeyNotFound):
		result = "not_found"
	default:
		result = "error"
	}
	record := StoreRecord{Op: "get", Namespace: s.namespace, Key: key, Result: result}
	if err == nil {
		record.Value = string(value)
	}
	s.rec.add(record)
	return value, err
}

func (s *recordingStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	err := s.inner.Set(ctx, key, value, ttl)
	result := "ok"
	if err != nil {
		result = "error"
	}
	s.rec.add(StoreRecord{
		Op: "set", Namespace: s.namespace, Key: key, Value: string(value),
		TTLMS: int64(ttl / time.Millisecond), Result: result,
	})
	return err
}

func (s *recordingStore) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	stored, err := s.inner.SetNX(ctx, key, value, ttl)
	result := "not_stored"
	if err != nil {
		result = "error"
	} else if stored {
		result = "ok"
	}
	s.rec.add(StoreRecord{
		Op: "setnx", Namespace: s.namespace, Key: key, Value: string(value),
		TTLMS: int64(ttl / time.Millisecond), Result: result,
	})
	return stored, err
}

func (s *recordingStore) CompareAndSwap(ctx context.Context, key string, expectedOld, newValue []byte, ttl time.Duration) (bool, error) {
	swapped, err := s.inner.CompareAndSwap(ctx, key, expectedOld, newValue, ttl)
	result := "conflict"
	if err != nil {
		result = "error"
	} else if swapped {
		result = "ok"
	}
	s.rec.add(StoreRecord{
		Op: "cas", Namespace: s.namespace, Key: key, Value: string(newValue),
		TTLMS: int64(ttl / time.Millisecond), Result: result,
	})
	return swapped, err
}

func (s *recordingStore) Delete(ctx context.Context, key string) error {
	err := s.inner.Delete(ctx, key)
	result := "ok"
	if err != nil {
		result = "error"
	}
	s.rec.add(StoreRecord{Op: "delete", Namespace: s.namespace, Key: key, Result: result})
	return err
}

// emojiStub is the deterministic offline emoji provider. The image payload is
// a fixed 1x1 PNG so the expected base64 string is byte-for-byte reviewable.
type emojiStub struct {
	mode string
}

const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func (s emojiStub) Emoji(_ context.Context, _ string) (sdk.Segment, error) {
	switch s.mode {
	case "image":
		return sdk.Segment{Type: "image", Data: map[string]any{"file": "base64://" + onePixelPNG}}, nil
	case "invalid":
		return sdk.Text("this is not an image segment"), nil
	case "error":
		return sdk.Segment{}, errors.New("emoji provider unavailable")
	default:
		return sdk.Segment{}, fmt.Errorf("unsupported emoji stub mode %q", s.mode)
	}
}

// textStub is the deterministic text provider standing in for the GPT branch.
type textStub struct {
	mode  string
	value string
}

func (s textStub) Text(_ context.Context, _ *sdk.Event) (string, error) {
	switch s.mode {
	case "ok":
		return s.value, nil
	case "empty":
		return "", nil
	case "error":
		return "", errors.New("text provider unavailable")
	default:
		return "", fmt.Errorf("unsupported text stub mode %q", s.mode)
	}
}

func randSequence(values []float64) func() float64 {
	index := 0
	return func() float64 {
		if len(values) == 0 {
			return 0.5
		}
		if index < len(values) {
			value := values[index]
			index++
			return value
		}
		return 0.5
	}
}

// staticRule is a closed, fixed rule shape: no manifest-supplied handler, no
// arbitrary DSL. Reply and result are built into the profile code.
type staticRule struct {
	id         string
	pattern    string
	permission sdk.Permission
	reply      string
	result     sdk.Result
}

type staticPlugin struct {
	descriptor sdk.Descriptor
	rules      []staticRule
	accept     sdk.AcceptFunc
	trace      *traceRecorder
}

func (p *staticPlugin) Descriptor() sdk.Descriptor { return p.descriptor }

func (p *staticPlugin) Register(router sdk.Router) error {
	for _, spec := range p.rules {
		spec := spec
		handler := func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			p.trace.add(spec.id)
			if spec.reply == "" {
				return spec.result, nil
			}
			_, err := c.Reply(ctx, sdk.Text(spec.reply))
			return spec.result, err
		}
		if err := router.Rule(sdk.Rule{
			ID: spec.id, Event: "message", Pattern: spec.pattern, Permission: spec.permission,
		}, handler); err != nil {
			return err
		}
	}
	if p.accept != nil {
		if err := router.Accept(p.accept); err != nil {
			return err
		}
	}
	return nil
}

func (p *staticPlugin) Start(context.Context) error { return nil }
func (p *staticPlugin) Stop(context.Context) error  { return nil }

func orderPlugins(trace *traceRecorder) []sdk.Plugin {
	// C runs first by priority; A and B share priority 10 and prove registration
	// order. B's first rule returns Stop, so its second rule must not run.
	c := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.order.c", Version: "1.0.0", Priority: 5, Events: []string{"message"}},
		rules: []staticRule{{
			id: "replay.order.c.rule", pattern: "^order$", reply: "C", result: sdk.Next,
		}},
		trace: trace,
	}
	a := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.order.a", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: []staticRule{{
			id: "replay.order.a.rule", pattern: "^order$", reply: "A", result: sdk.Next,
		}},
		trace: trace,
	}
	b := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.order.b", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: []staticRule{
			{id: "replay.order.b.first", pattern: "^order$", reply: "B1", result: sdk.Stop},
			{id: "replay.order.b.second", pattern: "^order$", reply: "B2", result: sdk.Next},
		},
		trace: trace,
	}
	return []sdk.Plugin{c, a, b}
}

func acceptPlugins(trace *traceRecorder) []sdk.Plugin {
	p1 := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.accept.p1", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: []staticRule{{
			id: "replay.accept.p1.rule", pattern: "^accept$", reply: "one", result: sdk.Next,
		}},
		trace:  trace,
		accept: acceptHook("replay.accept.p1", trace),
	}
	p2 := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.accept.p2", Version: "1.0.0", Priority: 20, Events: []string{"message"}},
		rules: []staticRule{{
			id: "replay.accept.p2.rule", pattern: "^accept$", reply: "two", result: sdk.Next,
		}},
		trace: trace,
		accept: func(_ context.Context, _ *sdk.Context) (sdk.AcceptDecision, error) {
			trace.add("accept:replay.accept.p2")
			return sdk.AcceptNextPlugin, nil
		},
	}
	return []sdk.Plugin{p1, p2}
}

func acceptHook(pluginID string, trace *traceRecorder) sdk.AcceptFunc {
	return func(_ context.Context, c *sdk.Context) (sdk.AcceptDecision, error) {
		trace.add("accept:" + pluginID)
		mode := "next"
		if c != nil && c.Config != nil {
			if raw, ok := c.Config.Get("mode"); ok {
				var value string
				if err := json.Unmarshal(raw, &value); err == nil {
					mode = value
				}
			}
		}
		switch mode {
		case "break":
			return sdk.AcceptBreak, nil
		case "return":
			return sdk.AcceptReturn, nil
		default:
			return sdk.AcceptNextPlugin, nil
		}
	}
}

func permissionPlugins(trace *traceRecorder) []sdk.Plugin {
	plugin := &staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.permission", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: []staticRule{
			{id: "replay.permission.master", pattern: "^#master$", permission: sdk.PermissionMaster, reply: "master-ok", result: sdk.Stop},
			{id: "replay.permission.owner", pattern: "^#owner$", permission: sdk.PermissionOwner, reply: "owner-ok", result: sdk.Stop},
			{id: "replay.permission.admin", pattern: "^#admin$", permission: sdk.PermissionAdmin, reply: "admin-ok", result: sdk.Stop},
		},
		trace: trace,
	}
	return []sdk.Plugin{plugin}
}

// configPlugin reads the live ConfigView on every event and replies with the
// values it actually saw, so a config-layer ordering bug becomes visible.
type configPlugin struct {
	trace *traceRecorder
}

func (p *configPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "replay.config", Version: "1.0.0", Priority: 10, Events: []string{"message"}}
}

func (p *configPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "replay.config.rule", Event: "message", Pattern: "^#config$"},
		func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			p.trace.add("replay.config.rule")
			text := "alpha=" + configValue(c.Config, "alpha") + ";beta=" + configValue(c.Config, "beta")
			_, err := c.Reply(ctx, sdk.Text(text))
			return sdk.Stop, err
		})
}

func (p *configPlugin) Start(context.Context) error { return nil }
func (p *configPlugin) Stop(context.Context) error  { return nil }

func configValue(view sdk.ConfigView, key string) string {
	if view == nil {
		return "<missing>"
	}
	raw, ok := view.Get(key)
	if !ok {
		return "<missing>"
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return string(raw)
}

// storePlugin is the controlled B0 storage case. It exercises the real plugin
// store capability through Get/Set/Delete in a fixed order.
type storePlugin struct {
	trace *traceRecorder
}

func (p *storePlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{
		ID: "replay.store", Version: "1.0.0", Priority: 10, Events: []string{"message"},
		Capabilities: []sdk.Capability{sdk.CapabilityMessages, sdk.CapabilityStorage},
	}
}

func (p *storePlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "replay.store.rule", Event: "message", Pattern: "^#store$"},
		func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			p.trace.add("replay.store.rule")
			if c.Store == nil {
				return sdk.Stop, errors.New("store capability was not injected")
			}
			_, _ = c.Store.Get(ctx, "missing")
			_ = c.Store.Set(ctx, "k1", []byte("v1"), 0)
			_, _ = c.Store.Get(ctx, "k1")
			_ = c.Store.Set(ctx, "k2", []byte("v2"), 90*time.Second)
			_ = c.Store.Delete(ctx, "k1")
			_, _ = c.Store.Get(ctx, "k1")
			_, err := c.Reply(ctx, sdk.Text("store-done"))
			return sdk.Stop, err
		})
}

func (p *storePlugin) Start(context.Context) error { return nil }
func (p *storePlugin) Stop(context.Context) error  { return nil }

// errorPlugin returns a real handler error after a reply so the core's error
// path is observed instead of asserted from source reading.
type errorPlugin struct {
	trace *traceRecorder
}

func (p *errorPlugin) Descriptor() sdk.Descriptor {
	return sdk.Descriptor{ID: "replay.error", Version: "1.0.0", Priority: 10, Events: []string{"message"}}
}

func (p *errorPlugin) Register(router sdk.Router) error {
	return router.Rule(sdk.Rule{ID: "replay.error.rule", Event: "message", Pattern: "^#error$"},
		func(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
			p.trace.add("replay.error.rule")
			_, _ = c.Reply(ctx, sdk.Text("before-error"))
			return sdk.Stop, errors.New("injected handler failure")
		})
}

func (p *errorPlugin) Start(context.Context) error { return nil }
func (p *errorPlugin) Stop(context.Context) error  { return nil }

// wireErrorPlugin sends one reply on the real wire so a non-zero API retcode
// becomes an observable transport error, not a prepared value.
func wireErrorPlugin(trace *traceRecorder) []sdk.Plugin {
	return []sdk.Plugin{&staticPlugin{
		descriptor: sdk.Descriptor{ID: "replay.wireerror", Version: "1.0.0", Priority: 10, Events: []string{"message"}},
		rules: []staticRule{{
			id: "replay.wireerror.rule", pattern: "^#wireerror$", reply: "wire-error", result: sdk.Stop,
		}},
		trace: trace,
	}}
}

// contractQuerier is the deterministic read-only backend injected only when a
// case declares setup.messages. GetMessage answers from the reviewed table;
// every other query reports ErrQueryUnavailable, exactly like a deployment
// without those backends. An unknown id is an explicit error so a plugin can
// never mistake it for a real record.
type contractQuerier struct {
	messages map[int64]QueryMessageStub
}

func newContractQuerier(stubs map[string]QueryMessageStub) *contractQuerier {
	messages := make(map[int64]QueryMessageStub, len(stubs))
	for key, stub := range stubs {
		id, ok := parsePositiveID(key)
		if !ok {
			continue
		}
		messages[id] = stub
	}
	return &contractQuerier{messages: messages}
}

func (q *contractQuerier) GetLoginInfo(context.Context) (sdk.LoginInfo, error) {
	return sdk.LoginInfo{}, sdk.ErrQueryUnavailable
}

func (q *contractQuerier) GetMessage(_ context.Context, messageID int64) (sdk.MessageRecord, error) {
	stub, ok := q.messages[messageID]
	if !ok {
		return sdk.MessageRecord{}, fmt.Errorf("contract query: message %d is not stubbed: %w", messageID, sdk.ErrQueryUnavailable)
	}
	return sdk.MessageRecord{
		MessageID:   messageID,
		MessageType: stub.MessageType,
		UserID:      stub.UserID,
		GroupID:     stub.GroupID,
	}, nil
}

func (q *contractQuerier) GetGroupMemberInfo(context.Context, int64, int64) (sdk.GroupMemberInfo, error) {
	return sdk.GroupMemberInfo{}, sdk.ErrQueryUnavailable
}

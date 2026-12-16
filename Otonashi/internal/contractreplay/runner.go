package contractreplay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/dispatch"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/internal/pluginconfig"
	"github.com/nianyuechan/otonashi/Otonashi/internal/storage"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/system"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/yenai"
)

// Closed profile registry. The manifest can only choose one of these fixed
// plugin assemblies; it cannot describe arbitrary behaviour.
const (
	ProfileDecoder    = "decoder.static"
	ProfileOrder      = "core.order"
	ProfileAccept     = "core.accept"
	ProfilePermission = "core.permission"
	ProfileConfig     = "core.config"
	ProfileStore      = "core.store"
	ProfileError      = "core.error"
	ProfileWireError  = "core.wireerror"
	ProfileSystem     = "b1.system"
	ProfilePoke       = "b1.poke"
	ProfileProduct    = "b1.product"
	ProfileYenai      = "b1.yenai"
)

// Result statuses. Only PASS counts as success; NOT_RUN and ERROR never do.
const (
	StatusPass   = "PASS"
	StatusFail   = "FAIL"
	StatusNotRun = "NOT_RUN"
	StatusError  = "ERROR"
)

const (
	CaseTimeout = 45 * time.Second
	wireToken   = "contract-replay-loopback-token"
	// clientJoinTimeout bounds the wait for the OneBot client's real exit after
	// its context is cancelled. A missed exit is a cleanup failure, never a
	// silent success.
	clientJoinTimeout = 5 * time.Second
	// dispatcherPanicMessage mirrors the dispatch package's recovered-panic
	// sentinel message. The replay recorder maps it to the schema's
	// handler.panic category without changing production dispatch semantics.
	dispatcherPanicMessage = "event handler panicked"
)

var fixedNow = time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)

// Result is the per-case verdict rendered by the CLI and the Go test.
type Result struct {
	CaseID string `json:"case_id"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Diffs  []Diff `json:"diffs,omitempty"`
}

// RunManifest executes every runnable case and returns one result per case.
// Non-runnable evidence is reported as NOT_RUN and never promoted to PASS.
func RunManifest(ctx context.Context, manifest *Manifest) []Result {
	results := make([]Result, 0, len(manifest.Cases))
	for index := range manifest.Cases {
		fixture := manifest.Cases[index]
		if !fixture.Runnable() {
			results = append(results, Result{CaseID: fixture.CaseID, Status: StatusNotRun, Reason: fixture.NotRunReason()})
			continue
		}
		observation, err := RunCase(ctx, fixture)
		if err != nil {
			results = append(results, Result{CaseID: fixture.CaseID, Status: StatusError, Reason: err.Error()})
			continue
		}
		diffs := CompareObservation(fixture.Expected, observation, fixture.Transport, fixture.Trace)
		if len(diffs) != 0 {
			results = append(results, Result{CaseID: fixture.CaseID, Status: StatusFail, Diffs: diffs})
			continue
		}
		results = append(results, Result{CaseID: fixture.CaseID, Status: StatusPass})
	}
	return results
}

// RunCase decodes and executes one fixture against the real plugin manager,
// dispatcher, storage, and either the controlled in-memory sender or the real
// OneBot client on a loopback wire.
//
// The case is re-validated here as well: a Case constructed in memory cannot
// skip the closed profile registry, the decoder assertion rule, or the
// runnability gate that Parse/RunManifest enforce.
func RunCase(parent context.Context, fixture Case) (Observation, error) {
	observation := Observation{CaseID: fixture.CaseID}
	if err := fixture.validateForRun(); err != nil {
		return observation, err
	}
	if fixture.Transport == TransportDecoder {
		decoded, err := onebotv11.DecodeEvent(fixture.Event)
		if err != nil {
			observation.EventError = ClassifyDecodeError(err)
			observation.Completed = true
			return observation, nil
		}
		canonical, err := CanonicalEvent(decoded)
		if err != nil {
			return observation, err
		}
		observation.Event = canonical
		observation.Completed = true
		return observation, nil
	}

	harness, err := newCaseHarness(parent, fixture)
	if err != nil {
		return observation, err
	}
	harness.observe(&observation)
	if err := harness.close(); err != nil {
		// A cleanup that cannot prove the client exited is a failed case, not
		// a pass with a warning.
		return observation, fmt.Errorf("case %s cleanup: %w", fixture.CaseID, err)
	}
	return observation, nil
}

type caseHarness struct {
	ctx        context.Context
	cancel     context.CancelFunc
	fixture    Case
	logger     *slog.Logger
	capture    *logCapture
	trace      *traceRecorder
	backend    *storage.Memory
	store      *storeRecorder
	manager    *plugin.Manager
	dispatcher *dispatch.Dispatcher
	sender     *memorySender
	wire       *fakeWire
	client     *onebotv11.Client
	clientExit chan struct{}

	clientStarted bool
	clientMu      sync.Mutex
	clientErr     error
	closeOnce     sync.Once
	closeErr      error
}

func newCaseHarness(parent context.Context, fixture Case) (*caseHarness, error) {
	ctx, cancel := context.WithTimeout(parent, CaseTimeout)
	backend := storage.NewMemory()
	harness := &caseHarness{
		ctx: ctx, cancel: cancel, fixture: fixture, backend: backend,
		clientExit: make(chan struct{}),
	}
	for _, seed := range fixture.Setup.Seed {
		if err := backend.Scope(seed.Plugin).Set(ctx, seed.Key, []byte(seed.Value), time.Duration(seed.TTLMS)*time.Millisecond); err != nil {
			harness.close()
			return nil, fmt.Errorf("apply seed for %s: %w", seed.Plugin, err)
		}
	}
	storeRecorder := &storeRecorder{}
	harness.store = storeRecorder
	recording := recordingBackend{inner: backend, rec: storeRecorder}

	registry, err := pluginconfig.New(buildSettings(fixture.Setup.Settings))
	if err != nil {
		harness.close()
		return nil, fmt.Errorf("build plugin config: %w", err)
	}
	capture := &logCapture{}
	harness.capture = capture
	logger := slog.New(capture)
	harness.logger = logger
	dispatcher := dispatch.NewWithOptions(logger, dispatch.Options{MaxConcurrent: 1, QueueSize: 4})
	harness.dispatcher = dispatcher
	harness.trace = &traceRecorder{}

	var sender message.Sender
	switch fixture.Transport {
	case TransportMemory:
		harness.sender = newMemorySender()
		sender = harness.sender
	case TransportWire:
		harness.wire = newFakeWire(ctx, wireToken, fixture.Setup.WireErrorRetcode)
		client, clientErr := onebotv11.NewClient(onebotv11.Options{
			URL: harness.wire.URL(), AccessToken: wireToken, Handler: dispatcher, Logger: logger,
			RequestTimeout: 5 * time.Second, HeartbeatInterval: time.Hour,
			ReconnectInitial: 200 * time.Millisecond, ReconnectMax: 2 * time.Second,
		})
		if clientErr != nil {
			harness.close()
			return nil, fmt.Errorf("build onebot client: %w", clientErr)
		}
		harness.client = client
		sender = client
	default:
		harness.close()
		return nil, fmt.Errorf("unsupported transport %q", fixture.Transport)
	}

	options := plugin.Options{
		Policy: buildPolicy(fixture.Setup.Policy),
		Now:    func() time.Time { return fixedNow },
		Stores: recording,
		Config: registry,
	}
	// Only cases that declare a reviewed get_msg table get a query backend;
	// every existing case keeps Querier == nil and its exact old semantics.
	if len(fixture.Setup.Messages) > 0 {
		options.Querier = newContractQuerier(fixture.Setup.Messages)
	}
	manager := plugin.NewWithOptions(sender, logger, options)
	harness.manager = manager
	plugins, err := buildPlugins(fixture, harness.trace)
	if err != nil {
		harness.close()
		return nil, err
	}
	for _, item := range plugins {
		if err := manager.Register(item); err != nil {
			harness.close()
			return nil, fmt.Errorf("register plugin: %w", err)
		}
	}
	// The manager is registered through a thin probe so its aggregate handler
	// error can be recognised and de-duplicated against the per-plugin records
	// instead of being dropped by message class.
	dispatcher.Register(&managerHandler{manager: manager, capture: capture})
	if err := manager.Start(ctx); err != nil {
		harness.close()
		return nil, fmt.Errorf("start plugin manager: %w", err)
	}
	if harness.client != nil {
		harness.clientStarted = true
		go func() {
			err := harness.client.Run(ctx)
			harness.clientMu.Lock()
			harness.clientErr = err
			harness.clientMu.Unlock()
			close(harness.clientExit)
		}()
		if err := harness.wire.WaitConnected(3 * time.Second); err != nil {
			harness.close()
			return nil, err
		}
	}
	return harness, nil
}

// close releases the case's goroutines and transports exactly once. The
// harness owns the client context: cancelling it and joining the real exit
// signal replaces the old fixed sleep on a still-live context.
func (h *caseHarness) close() error {
	h.closeOnce.Do(func() { h.closeErr = h.shutdown() })
	return h.closeErr
}

func (h *caseHarness) shutdown() error {
	var problems []string
	if h.manager != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		if err := h.manager.Stop(stopCtx); err != nil {
			problems = append(problems, fmt.Sprintf("stop plugin manager: %v", err))
		}
		cancel()
	}
	if h.cancel != nil {
		h.cancel()
	}
	if h.clientStarted {
		select {
		case <-h.clientExit:
			h.clientMu.Lock()
			clientErr := h.clientErr
			h.clientMu.Unlock()
			if clientErr != nil {
				problems = append(problems, fmt.Sprintf("OneBot client stopped with error: %v", clientErr))
			}
		case <-time.After(clientJoinTimeout):
			problems = append(problems, fmt.Sprintf(
				"OneBot client did not exit within %s after its context was cancelled", clientJoinTimeout))
		}
	}
	if h.wire != nil {
		h.wire.Close()
	}
	if h.backend != nil {
		if err := h.backend.Close(); err != nil {
			problems = append(problems, fmt.Sprintf("close storage: %v", err))
		}
	}
	if len(problems) != 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// observe drives one event through the harness and copies every observable
// into the canonical observation. Tests that need their own handler assembly
// use this instead of re-implementing the collection.
func (h *caseHarness) observe(observation *Observation) {
	h.run(observation)
	observation.Actions = h.actions()
	observation.Responses = h.responses()
	observation.Errors = h.errorRecords()
	observation.Store = h.storeRecords()
	if h.fixture.Trace == TraceSDK {
		observation.MatchedRules = h.trace.snapshot()
	}
}

func (h *caseHarness) run(observation *Observation) {
	if h.fixture.Transport == TransportMemory {
		decoded, err := onebotv11.DecodeEvent(h.fixture.Event)
		if err != nil {
			observation.EventError = ClassifyDecodeError(err)
			return
		}
		canonical, canonicalErr := CanonicalEvent(decoded)
		if canonicalErr != nil {
			observation.EventError = "decode.invalid_json"
			return
		}
		observation.Event = canonical
		h.dispatcher.Dispatch(h.ctx, decoded)
	} else if err := h.wire.Push(h.fixture.Event); err != nil {
		return
	}

	deadline := time.Now().Add(5 * time.Second)
	for h.dispatcher.DeliveredCount() == 0 {
		if time.Now().After(deadline) {
			return
		}
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(2 * time.Millisecond):
		}
	}
	if err := h.dispatcher.WaitContext(h.ctx); err != nil {
		return
	}
	observation.Completed = h.dispatcher.DeliveredCount() == 1 && h.dispatcher.DroppedCount() == 0
}

func (h *caseHarness) actions() []Action {
	if h.sender != nil {
		return h.sender.snapshot()
	}
	if h.wire != nil {
		frames, _ := h.wire.snapshot()
		return frames
	}
	return nil
}

func (h *caseHarness) responses() []WireResponse {
	if h.wire == nil {
		return nil
	}
	_, responses := h.wire.snapshot()
	return responses
}

func (h *caseHarness) errorRecords() []ErrorRecord {
	return h.capture.snapshot()
}

func (h *caseHarness) storeRecords() []StoreRecord {
	return h.store.snapshot()
}

func buildPlugins(fixture Case, trace *traceRecorder) ([]sdk.Plugin, error) {
	switch fixture.Profile {
	case ProfileOrder:
		return orderPlugins(trace), nil
	case ProfileAccept:
		return acceptPlugins(trace), nil
	case ProfilePermission:
		return permissionPlugins(trace), nil
	case ProfileConfig:
		return []sdk.Plugin{&configPlugin{trace: trace}}, nil
	case ProfileStore:
		return []sdk.Plugin{&storePlugin{trace: trace}}, nil
	case ProfileError:
		return []sdk.Plugin{&errorPlugin{trace: trace}}, nil
	case ProfileWireError:
		return wireErrorPlugin(trace), nil
	case ProfileSystem:
		return []sdk.Plugin{system.New(system.Options{Status: fixedStatus})}, nil
	case ProfilePoke:
		return []sdk.Plugin{buildPokePlugin(fixture)}, nil
	case ProfileProduct:
		return []sdk.Plugin{system.New(system.Options{Status: fixedStatus}), buildPokePlugin(fixture)}, nil
	case ProfileYenai:
		// system stays mounted so the quoted #撤回 cases can prove that yenai
		// yields to builtin.system.recall for masters instead of claiming the
		// text itself. UTC plus a fixed clock keeps notice texts independent of
		// the machine's time zone (ADR 0026 §3). No render backend: every card
		// path degrades to its text fallback.
		return []sdk.Plugin{
			system.New(system.Options{Status: fixedStatus}),
			yenai.NewAssistantWithOptions(yenai.AssistantOptions{
				Now:      func() time.Time { return fixedNow },
				Location: time.UTC,
			}),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported profile %q", fixture.Profile)
	}
}

func fixedStatus() system.RuntimeStatus {
	return system.RuntimeStatus{RunningPlugins: 1}
}

func buildPokePlugin(fixture Case) sdk.Plugin {
	options := logier.Options{Rand: randSequence(fixture.Setup.Rand)}
	if fixture.Setup.Text != nil {
		options.Text = textStub{mode: fixture.Setup.Text.Mode, value: fixture.Setup.Text.Value}
	}
	if fixture.Setup.Emoji != nil {
		options.Emoji = emojiStub{mode: fixture.Setup.Emoji.Mode}
	}
	if fixture.Setup.EmojiAccounts != nil {
		options.EmojiForAccount = func(accountID int64) logier.EmojiProvider {
			stub, ok := fixture.Setup.EmojiAccounts[strconv.FormatInt(accountID, 10)]
			if !ok {
				if fixture.Setup.Emoji == nil {
					return nil
				}
				return emojiStub{mode: fixture.Setup.Emoji.Mode}
			}
			if stub.Mode == "none" {
				return nil
			}
			return emojiStub{mode: stub.Mode}
		}
	}
	return logier.New(options)
}

func buildPolicy(setup *PolicySetup) sdk.Policy {
	if setup == nil {
		return sdk.Policy{}
	}
	policy := sdk.Policy{
		AllowUsers: setup.AllowUsers, DenyUsers: setup.DenyUsers,
		AllowGroups: setup.AllowGroups, DenyGroups: setup.DenyGroups,
		Cooldown: time.Duration(setup.CooldownMS) * time.Millisecond,
	}
	if len(setup.Masters) != 0 {
		policy.Masters = make(map[int64][]int64, len(setup.Masters))
		for account, users := range setup.Masters {
			id, err := strconv.ParseInt(account, 10, 64)
			if err != nil || id <= 0 {
				continue
			}
			policy.Masters[id] = append([]int64(nil), users...)
		}
	}
	return policy
}

func buildSettings(raw map[string]SettingsLayers) map[string]pluginconfig.Layers {
	if len(raw) == 0 {
		return nil
	}
	settings := make(map[string]pluginconfig.Layers, len(raw))
	for id, layers := range raw {
		converted := pluginconfig.Layers{
			Defaults: map[string]any(layers.Defaults),
			User:     map[string]any(layers.User),
		}
		if len(layers.Groups) != 0 {
			converted.Groups = make(map[string]map[string]any, len(layers.Groups))
			for selector, values := range layers.Groups {
				converted.Groups[selector] = map[string]any(values)
			}
		}
		settings[id] = converted
	}
	return settings
}

// managerHandler registers the real plugin manager and remembers the aggregate
// error it returned for one event. The dispatcher logs that same error as
// "event handler failed"; the probe lets the recorder suppress exactly that
// duplicate instead of dropping the whole message class.
type managerHandler struct {
	manager *plugin.Manager
	capture *logCapture
}

func (m *managerHandler) HandleEvent(ctx context.Context, evt *event.Event) error {
	err := m.manager.HandleEvent(ctx, evt)
	m.capture.noteManagerResult(err)
	return err
}

// logCapture turns the real manager's and dispatcher's log lines into stable
// error records:
//
//   - "plugin handler failed" is the manager's per-plugin failure; it carries
//     plugin and stage and is recorded once.
//   - "event handler failed" is the dispatcher's per-handler line. When it
//     echoes the same aggregate error the manager just returned, it is the
//     duplicate of an already recorded plugin failure and is dropped. Any
//     other instance is an independent top-level handler failure, including
//     a recovered panic, and is recorded instead of being hidden.
type logCapture struct {
	mu      sync.Mutex
	records []ErrorRecord
	// causes are the underlying plugin errors already recorded; the manager
	// aggregate that wraps them is recognised through errors.Is.
	causes []error
	// pendingManager holds manager aggregate errors whose dispatcher echo
	// must not be counted twice.
	pendingManager []error
}

func (h *logCapture) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (h *logCapture) Handle(_ context.Context, record slog.Record) error {
	switch record.Message {
	case "plugin handler failed":
		return h.handlePluginFailure(record)
	case "event handler failed":
		return h.handleDispatcherFailure(record)
	default:
		return nil
	}
}

func (h *logCapture) handlePluginFailure(record slog.Record) error {
	entry := ErrorRecord{Category: "handler.error"}
	var cause error
	record.Attrs(func(attribute slog.Attr) bool {
		switch attribute.Key {
		case "plugin":
			entry.Plugin = attribute.Value.String()
		case "stage":
			entry.Stage = attribute.Value.String()
		case "error":
			if err, ok := attribute.Value.Any().(error); ok {
				cause = err
				entry.Category, entry.Retcode = ClassifyError(err)
			}
		}
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, entry)
	if cause != nil {
		h.causes = append(h.causes, cause)
	}
	return nil
}

func (h *logCapture) handleDispatcherFailure(record slog.Record) error {
	var failure error
	record.Attrs(func(attribute slog.Attr) bool {
		if attribute.Key == "error" {
			if err, ok := attribute.Value.Any().(error); ok {
				failure = err
			}
		}
		return true
	})
	if failure == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for index, aggregate := range h.pendingManager {
		if failure == aggregate || errors.Is(failure, aggregate) {
			h.pendingManager = append(h.pendingManager[:index], h.pendingManager[index+1:]...)
			return nil
		}
	}
	h.records = append(h.records, ErrorRecord{
		Category: classifyDispatcherFailure(failure),
		Stage:    "dispatcher",
	})
	return nil
}

// noteManagerResult marks an error returned by the manager so its dispatcher
// echo is suppressed. An aggregate that wraps no already recorded plugin error
// (for example a cancelled context) is still a real failure and is recorded
// here, once.
func (h *logCapture) noteManagerResult(err error) {
	if err == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	duplicate := false
	for _, cause := range h.causes {
		if errors.Is(err, cause) {
			duplicate = true
			break
		}
	}
	h.pendingManager = append(h.pendingManager, err)
	if duplicate {
		return
	}
	h.records = append(h.records, ErrorRecord{
		Category: classifyDispatcherFailure(err),
		Stage:    "manager",
	})
}

// classifyDispatcherFailure separates a recovered top-level panic from ordinary
// handler errors before falling back to the shared classifier.
func classifyDispatcherFailure(err error) string {
	if err != nil && err.Error() == dispatcherPanicMessage {
		return "handler.panic"
	}
	category, _ := ClassifyError(err)
	return category
}

func (h *logCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *logCapture) WithGroup(string) slog.Handler      { return h }

func (h *logCapture) snapshot() []ErrorRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]ErrorRecord(nil), h.records...)
}

// ClassifyError maps a wrapped handler error to the stable categories used by
// the expectation schema.
func ClassifyError(err error) (string, *int64) {
	var apiErr *onebotv11.APIError
	if errors.As(err, &apiErr) {
		recoded := apiErr.Retcode
		return "transport.api_error", &recoded
	}
	switch {
	case errors.Is(err, sdk.ErrCapabilityRequired):
		return "sdk.capability_required", nil
	case errors.Is(err, sdk.ErrNotRunning):
		return "sdk.not_running", nil
	case errors.Is(err, context.Canceled):
		return "context.canceled", nil
	case errors.Is(err, context.DeadlineExceeded):
		return "context.deadline", nil
	default:
		return "handler.error", nil
	}
}

// DecodeRaw exposes the real decoder plus canonical serialisation for callers
// that need a diagnostic event without running plugins.
func DecodeRaw(raw json.RawMessage) (json.RawMessage, string, error) {
	decoded, err := onebotv11.DecodeEvent(raw)
	if err != nil {
		return nil, ClassifyDecodeError(err), nil
	}
	canonical, canonicalErr := CanonicalEvent(decoded)
	if canonicalErr != nil {
		return nil, "", canonicalErr
	}
	return canonical, "", nil
}

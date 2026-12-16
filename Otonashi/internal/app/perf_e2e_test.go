package app

// This file is the opt-in end-to-end measurement slice. The measurement test
// is deliberately excluded from the normal gate: it skips unless
// OTONASHI_PERF_E2E_OUT is set; the pure reply verifier below still runs in the
// normal gate. It assembles the real product application through config.Load ->
// app.New/NewWith, a real OneBot v11 WebSocket client, the real dispatcher,
// a temporary SQLite store and the real go-render process. The only fake is
// the protocol end, which records when it writes an inbound event, when it has
// fully read each send_msg frame and when it writes the matching echo.
//
// The measured interval starts when the fake protocol end starts writing the
// inbound event. The primary numbers are therefore wall-clock numbers seen by
// the protocol end, not plugin-internal timers. Render queueing and render
// execution come from go-render's own histograms; send encoding/ack cost is
// measured separately through the same App onebot client and reported outside
// the end-to-end interval.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	onebotv11 "github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
	"github.com/nianyuechan/otonashi/Otonashi/internal/config"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

const (
	perfE2EOutEnv         = "OTONASHI_PERF_E2E_OUT"
	perfE2ERenderURLEnv   = "OTONASHI_PERF_RENDER_URL"
	perfE2ELabelEnv       = "OTONASHI_PERF_LABEL"
	perfE2EScenariosEnv   = "OTONASHI_PERF_SCENARIOS"
	perfE2ESamplesEnv     = "OTONASHI_PERF_SAMPLES"
	perfE2EConcurrencyEnv = "OTONASHI_PERF_CONCURRENCY"
	perfE2EBatchesEnv     = "OTONASHI_PERF_BATCHES"
	perfE2ESendSamplesEnv = "OTONASHI_PERF_SEND_SAMPLES"
	perfE2EEvidenceEnv    = "OTONASHI_PERF_EVIDENCE_DIR"
	perfE2EBrowserEnv     = "OTONASHI_PERF_BROWSER"
	perfE2EHeadEnv        = "OTONASHI_PERF_HEAD"
	perfE2EDPREn          = "OTONASHI_PERF_DPR"
	perfE2EMenuModeEnv    = "OTONASHI_PERF_MENU_MODE"
	perfE2ECoalesceEnv    = "OTONASHI_PERF_COALESCE"
	perfE2EMixedTrailEnv  = "OTONASHI_PERF_MIXED_TRAIL_MS"
	perfE2EMixedCmdsEnv   = "OTONASHI_PERF_MIXED_COMMANDS"

	perfE2EToken       = "otonashi-perf-e2e-token"
	perfE2EHelpCommand = "#鸢尾花帮助"
	perfE2EWarmGroup   = int64(8999)
	perfE2EWarmUser    = int64(4009)
	perfE2EProbeGroup  = int64(9901)
	perfE2EProbeBase   = int64(9950)
	perfE2EMaxFrame    = 64 << 20
	perfE2ERequestWait = 35 * time.Second
)

// perfE2EFixedNow pins the sign and fortune daily boundary for the measurement.
// Without it a run that starts before midnight and a repeat sample after
// midnight would be a second "first" check-in, and the repeat branch would be
// silently untested. The zone is explicit so the persisted date does not depend
// on the measurement host's locale.
var perfE2EFixedNow = time.Date(2026, 11, 19, 10, 0, 0, 0, time.FixedZone("CST", 8*60*60))

const perfE2EFixedDate = "2026-11-19"

// ---------------------------------------------------------------------------
// Fake protocol end.
// ---------------------------------------------------------------------------

type perfE2ERawAction struct {
	Action string          `json:"action"`
	Echo   string          `json:"echo"`
	Params json.RawMessage `json:"params"`
}

type perfE2EImage struct {
	Bytes  []byte
	Width  int
	Height int
	SHA    [32]byte
}

type perfE2EFrame struct {
	RecvAt       time.Time
	EchoAt       time.Time
	Action       string
	RawBytes     int
	Message      []assemblySegment
	MessageType  string
	UserID       int64
	GroupID      int64
	MessageBytes int
	Images       []perfE2EImage
	Texts        []string
	Error        error
}

type perfE2ESession struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
	mu      sync.Mutex
	frames  []*perfE2EFrame
	closed  atomic.Bool

	// validating counts frames the read loop has read but whose payload has
	// not been decoded and appended yet. The counter is raised before the echo
	// is written, so a drained dispatcher plus validating == 0 is a real
	// completion boundary for the sample: every reply the application caused
	// has been fully read and appended.
	validating atomic.Int64
}

type perfE2EProbe struct {
	t         *testing.T
	token     string
	server    *httptest.Server
	sessions  chan *perfE2ESession
	messageID atomic.Int64
	mu        sync.Mutex
	open      map[*perfE2ESession]struct{}
}

func newPerfE2EProbe(t *testing.T) *perfE2EProbe {
	t.Helper()
	probe := &perfE2EProbe{
		t: t, token: perfE2EToken,
		sessions: make(chan *perfE2ESession, 2),
		open:     make(map[*perfE2ESession]struct{}),
	}
	probe.server = httptest.NewServer(http.HandlerFunc(probe.handle))
	t.Cleanup(func() {
		probe.closeAll()
		probe.server.Close()
	})
	return probe
}

func (p *perfE2EProbe) endpoint() string {
	return strings.Replace(p.server.URL, "http://", "ws://", 1)
}

func (p *perfE2EProbe) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+p.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(perfE2EMaxFrame)
	session := &perfE2ESession{conn: conn}
	p.mu.Lock()
	p.open[session] = struct{}{}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.open, session)
		p.mu.Unlock()
		conn.CloseNow()
	}()
	select {
	case p.sessions <- session:
	default:
		return
	}
	session.readLoop(&p.messageID)
}

func (p *perfE2EProbe) nextSession(t *testing.T, timeout time.Duration) *perfE2ESession {
	t.Helper()
	select {
	case session := <-p.sessions:
		return session
	case <-time.After(timeout):
		t.Fatalf("application did not open the OneBot WebSocket within %s", timeout)
		return nil
	}
}

func (p *perfE2EProbe) closeAll() {
	p.mu.Lock()
	sessions := make([]*perfE2ESession, 0, len(p.open))
	for session := range p.open {
		sessions = append(sessions, session)
	}
	p.mu.Unlock()
	for _, session := range sessions {
		session.close()
	}
}

func (s *perfE2ESession) close() {
	if s.closed.CompareAndSwap(false, true) {
		_ = s.conn.CloseNow()
	}
}

func (s *perfE2ESession) readLoop(messageID *atomic.Int64) {
	for {
		_, data, err := s.conn.Read(context.Background())
		if err != nil {
			s.closed.Store(true)
			return
		}
		recvAt := time.Now()
		var raw perfE2ERawAction
		if err := json.Unmarshal(data, &raw); err != nil {
			s.closed.Store(true)
			return
		}
		response, err := json.Marshal(map[string]any{
			"status": "ok", "retcode": 0, "echo": raw.Echo,
			"data": map[string]any{"message_id": messageID.Add(1)},
		})
		if err != nil {
			s.closed.Store(true)
			return
		}
		// Raise the counter before the echo leaves this process: the
		// application can return from SendMessage as soon as it reads the
		// echo, so raising it afterwards would let a drained dispatcher look
		// settled while this frame is still unappended.
		s.validating.Add(1)
		s.writeMu.Lock()
		err = s.conn.Write(context.Background(), websocket.MessageText, response)
		echoAt := time.Now()
		s.writeMu.Unlock()
		if err != nil {
			s.validating.Add(-1)
			s.closed.Store(true)
			return
		}
		frame := &perfE2EFrame{RecvAt: recvAt, EchoAt: echoAt, Action: raw.Action, RawBytes: len(data)}
		go func() {
			defer s.validating.Add(-1)
			s.validateFrame(frame, raw.Payload())
		}()
	}
}

// Payload returns the raw params object. It exists so the read loop does not
// decode a multi-megabyte image before writing the echo: the measured send
// interval must not include the fake end's image validation.
func (raw perfE2ERawAction) Payload() json.RawMessage { return raw.Params }

func (s *perfE2ESession) validateFrame(frame *perfE2EFrame, raw json.RawMessage) {
	var params assemblySendParams
	if err := json.Unmarshal(raw, &params); err != nil {
		frame.Error = fmt.Errorf("decode send params: %w", err)
		s.appendFrame(frame)
		return
	}
	frame.MessageType = params.MessageType
	frame.UserID = params.UserID
	frame.GroupID = params.GroupID
	frame.Message = params.Message
	for _, segment := range params.Message {
		switch segment.Type {
		case "at":
			qq := fmt.Sprintf("%v", segment.Data["qq"])
			frame.MessageBytes += len(qq)
		case "text":
			text, _ := segment.Data["text"].(string)
			frame.MessageBytes += len(text)
			frame.Texts = append(frame.Texts, text)
		case "image":
			file, _ := segment.Data["file"].(string)
			frame.MessageBytes += len(file)
			if !strings.HasPrefix(file, "base64://") {
				continue
			}
			// Probe frames only need target and byte accounting; decoding them
			// would compete with the next probe's measured send.
			if params.GroupID >= perfE2EProbeGroup {
				continue
			}
			payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(file, "base64://"))
			if err != nil {
				frame.Error = fmt.Errorf("decode image base64: %w", err)
				continue
			}
			config, err := png.DecodeConfig(bytes.NewReader(payload))
			if err != nil {
				frame.Error = fmt.Errorf("decode png config: %w", err)
				continue
			}
			sig := sha256.Sum256(payload)
			frame.Images = append(frame.Images, perfE2EImage{
				Bytes: payload, Width: config.Width, Height: config.Height, SHA: sig,
			})
		}
	}
	s.appendFrame(frame)
}

func (s *perfE2ESession) appendFrame(frame *perfE2EFrame) {
	s.mu.Lock()
	s.frames = append(s.frames, frame)
	s.mu.Unlock()
}

func (s *perfE2ESession) snapshot() []*perfE2EFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*perfE2EFrame, len(s.frames))
	copy(out, s.frames)
	return out
}

func (s *perfE2ESession) clearFrames() {
	s.mu.Lock()
	s.frames = nil
	s.mu.Unlock()
}

func (s *perfE2ESession) sendEvent(t *testing.T, event map[string]any) (time.Time, time.Time) {
	t.Helper()
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("marshal inbound event: %v", err)
	}
	s.writeMu.Lock()
	start := time.Now()
	err = s.conn.Write(context.Background(), websocket.MessageText, data)
	done := time.Now()
	s.writeMu.Unlock()
	if err != nil {
		t.Fatalf("write inbound event: %v", err)
	}
	return start, done
}

func (s *perfE2ESession) waitForGroup(t *testing.T, since time.Time, groupID int64, want int, timeout time.Duration) []*perfE2EFrame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got, err := s.collectGroupFrames(groupID, since)
		if err != nil {
			t.Fatalf("send_msg validation failed for group %d: %v", groupID, err)
		}
		if len(got) >= want {
			// This is only a liveness gate. The authoritative sample is read
			// again after the dispatcher drains (see collectGroupFrames below),
			// so a reply that arrives later is still counted and still fails
			// validation instead of disappearing behind a stale snapshot.
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("group %d received %d/%d complete replies within %s", groupID, len(got), want, timeout)
		}
		time.Sleep(time.Millisecond)
	}
}

// settle waits until every frame this session has read is also decoded and
// appended. The dispatcher drain proves that every send call returned, but the
// fake end validates payloads asynchronously; without this wait the post-drain
// collection could read a shorter sample than the application actually sent.
func (s *perfE2ESession) settle(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		pending := s.validating.Load()
		if pending == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake end still validating %d frames after %s", pending, timeout)
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// collectGroupFrames returns every reply this session has fully read for the
// group since the given instant. Callers use it after the dispatcher has
// drained, which is the completion boundary of a measured sample: the fake end
// reads the frame before it writes the echo, so a drained dispatcher means every
// send call has returned and every reply frame is already in this slice.
func (s *perfE2ESession) collectGroupFrames(groupID int64, since time.Time) ([]*perfE2EFrame, error) {
	var frames []*perfE2EFrame
	for _, frame := range s.snapshot() {
		if frame.GroupID != groupID || frame.RecvAt.Before(since) {
			continue
		}
		if frame.Error != nil {
			return nil, frame.Error
		}
		frames = append(frames, frame)
	}
	// Frames are appended when their asynchronous payload validation finishes,
	// not necessarily in arrival order. Sorting by the read-loop timestamp gives
	// the sample the real send order, so page order can be asserted from it.
	sort.Slice(frames, func(i, j int) bool { return frames[i].RecvAt.Before(frames[j].RecvAt) })
	return frames, nil
}

// ---------------------------------------------------------------------------
// Send-side observation.
//
// The three send milestones are separate by design: the fake end finishes
// writing its echo, the application reads that echo (ack received) and the send
// call returns to the plugin. Only the last one is "the application could start
// its next step", so pagination must not fold the first page's ack into the
// last page's frame time.
// ---------------------------------------------------------------------------

type perfE2ESendRecorder struct {
	mu           sync.Mutex
	observations []onebotv11.SendObservation
}

func (r *perfE2ESendRecorder) record(observation onebotv11.SendObservation) {
	r.mu.Lock()
	r.observations = append(r.observations, observation)
	r.mu.Unlock()
}

func (r *perfE2ESendRecorder) forGroupSince(groupID int64, since time.Time) []onebotv11.SendObservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []onebotv11.SendObservation
	for _, observation := range r.observations {
		if observation.GroupID != groupID || observation.Action != "send_msg" {
			continue
		}
		if observation.StartedAt.Before(since) {
			continue
		}
		result = append(result, observation)
	}
	return result
}

// allSince returns every send_msg observation in call order, regardless of
// target. It is used by the mixed pair run to record the global send order.
func (r *perfE2ESendRecorder) allSince(since time.Time) []onebotv11.SendObservation {
	r.mu.Lock()
	defer r.mu.Unlock()
	var result []onebotv11.SendObservation
	for _, observation := range r.observations {
		if observation.Action != "send_msg" || observation.StartedAt.Before(since) {
			continue
		}
		result = append(result, observation)
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].StartedAt.Before(result[j].StartedAt) })
	return result
}

type perfE2ESendTimes struct {
	Count       int
	FirstAck    time.Time
	LastAck     time.Time
	FirstReturn time.Time
	LastReturn  time.Time
}

// summarizePerfE2ESends folds the observations of one sample. A send error is
// fatal: the sample is not a valid measurement if the application could not
// complete its own send.
func summarizePerfE2ESends(t *testing.T, observations []onebotv11.SendObservation) perfE2ESendTimes {
	t.Helper()
	times := perfE2ESendTimes{Count: len(observations)}
	for _, observation := range observations {
		if observation.Err != nil {
			t.Fatalf("send_msg for group %d returned %v", observation.GroupID, observation.Err)
		}
		if !observation.ResponseAt.IsZero() {
			if times.FirstAck.IsZero() || observation.ResponseAt.Before(times.FirstAck) {
				times.FirstAck = observation.ResponseAt
			}
			if times.LastAck.IsZero() || observation.ResponseAt.After(times.LastAck) {
				times.LastAck = observation.ResponseAt
			}
		}
		if times.FirstReturn.IsZero() || observation.ReturnedAt.Before(times.FirstReturn) {
			times.FirstReturn = observation.ReturnedAt
		}
		if times.LastReturn.IsZero() || observation.ReturnedAt.After(times.LastReturn) {
			times.LastReturn = observation.ReturnedAt
		}
	}
	return times
}

type perfE2EFrameTimes struct {
	FirstRecv time.Time
	LastRecv  time.Time
	FirstEcho time.Time
	LastEcho  time.Time
}

func summarizePerfE2EFrames(frames []*perfE2EFrame) perfE2EFrameTimes {
	var times perfE2EFrameTimes
	for _, frame := range frames {
		if times.FirstRecv.IsZero() || frame.RecvAt.Before(times.FirstRecv) {
			times.FirstRecv = frame.RecvAt
		}
		if times.LastRecv.IsZero() || frame.RecvAt.After(times.LastRecv) {
			times.LastRecv = frame.RecvAt
		}
		if times.FirstEcho.IsZero() || frame.EchoAt.Before(times.FirstEcho) {
			times.FirstEcho = frame.EchoAt
		}
		if times.LastEcho.IsZero() || frame.EchoAt.After(times.LastEcho) {
			times.LastEcho = frame.EchoAt
		}
	}
	return times
}

func perfE2EMillisSince(at, since time.Time) float64 {
	if at.IsZero() {
		return 0
	}
	return float64(at.Sub(since).Nanoseconds()) / 1e6
}

// ---------------------------------------------------------------------------
// Application handle.
// ---------------------------------------------------------------------------

type perfE2EAppConfig struct {
	renderURL   string
	dispatchMax int
	renderMax   int
	menuGroups  []int64
	paginated   bool
	// halfWarm installs the varying-page-2 catalogue instead of the fixed
	// two-page one. The plugin cache keeps page 1 warm across samples while
	// every sample renders a distinct page 2, which is the half-warm state.
	halfWarm bool
	// mixed assembles two-page help plus the real sign and fortune plugins so
	// one batch can measure all three commands arriving together.
	mixed bool
	// only registers a single business plugin instead of the mixed set: "sign"
	// or "fortune" measure one command alone, as the single-page help
	// scenarios do.
	only string
	// command overrides the measured command text; empty means the help
	// command. Warm-up and the sample loop both use it, so a sign-only app is
	// warmed with a sign request instead of a help request that would be
	// silently ignored.
	command string
	// deterministic pins logier.sign and logier.jrys to perfE2EFixedNow and a
	// fixed random source. The daily boundary, gain, quote and fortune index
	// therefore stay constant, so a repeat sample cannot turn into a fresh
	// first check-in at midnight, and two runs of the same scenario render the
	// exact same HTML. The latter is what makes a before/after screenshot
	// comparison a same-HTML experiment instead of a comparison of two
	// different cards.
	deterministic bool
}

type perfE2EAppHandle struct {
	app      *App
	cancel   context.CancelFunc
	runErr   chan error
	session  *perfE2ESession
	sends    *perfE2ESendRecorder
	startup  time.Duration
	halfWarm *perfE2EHalfWarmVisibility
	command  string
}

func startPerfE2EApp(t *testing.T, probe *perfE2EProbe, cfg perfE2EAppConfig) *perfE2EAppHandle {
	t.Helper()
	configPath := writePerfE2EConfig(t, probe, cfg)
	loaded, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	// Keep a built-in assembly's generator probe offline; the disabled-assembly
	// scenarios ignore the extra settings anyway.
	withOfflineMemesEnabled(t, &loaded)
	options := Options{}
	helpOptions := func(catalog []logier.HelpGroup, active logier.HelpAvailability) logier.HelpOptions {
		return logier.HelpOptions{Catalog: catalog, Active: active}
	}
	var halfWarm *perfE2EHalfWarmVisibility
	// The fixed clock and random source are only for the two daily plugins;
	// help does not embed a date or a random quote and keeps its normal wiring.
	clock := time.Now
	if cfg.deterministic {
		clock = func() time.Time { return perfE2EFixedNow }
	}
	signOptions := logier.SignOptions{Now: clock}
	fortuneOptions := logier.FortuneOptions{Now: clock}
	if cfg.deterministic {
		// n/2 is a fixed in-range value, so the gain, quote and fortune index
		// are stable across samples and across the baseline/candidate runs.
		fixed := func(n int) int {
			if n <= 1 {
				return 0
			}
			return n / 2
		}
		signOptions.RandIntn = fixed
		fortuneOptions.Rand = fixed
	}
	switch {
	case cfg.halfWarm:
		halfWarm = newPerfE2EHalfWarmVisibility()
		options.DisableBuiltinPlugins = true
		options.ExtraPlugins = []sdk.Plugin{
			logier.NewHelp(helpOptions(perfE2EHalfWarmCatalog(), halfWarm)),
		}
	case cfg.mixed:
		options.DisableBuiltinPlugins = true
		options.ExtraPlugins = []sdk.Plugin{
			logier.NewHelp(helpOptions(perfE2EPaginatedCatalog(), perfE2EAllActive{})),
			logier.NewSign(signOptions),
			logier.NewFortune(fortuneOptions),
		}
	case cfg.only == "sign":
		options.DisableBuiltinPlugins = true
		options.ExtraPlugins = []sdk.Plugin{logier.NewSign(signOptions)}
	case cfg.only == "fortune":
		options.DisableBuiltinPlugins = true
		options.ExtraPlugins = []sdk.Plugin{logier.NewFortune(fortuneOptions)}
	case cfg.paginated:
		options.DisableBuiltinPlugins = true
		options.ExtraPlugins = []sdk.Plugin{
			logier.NewHelp(helpOptions(perfE2EPaginatedCatalog(), perfE2EAllActive{})),
		}
	}
	start := time.Now()
	application, err := NewWith(loaded, options)
	if err != nil {
		t.Fatalf("app.NewWith: %v", err)
	}
	sends := &perfE2ESendRecorder{}
	application.onebot.SetSendObserver(sends.record)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- application.Run(ctx) }()
	handle := &perfE2EAppHandle{app: application, cancel: cancel, runErr: runErr, sends: sends, halfWarm: halfWarm, command: cfg.command}
	select {
	case handle.session = <-probe.sessions:
	case <-time.After(12 * time.Second):
		cancel()
		_ = application.Close()
		t.Fatalf("application did not connect to the fake OneBot endpoint")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !application.onebot.Stats().Connected {
		if time.Now().After(deadline) {
			cancel()
			_ = application.Close()
			t.Fatalf("OneBot client did not report Connected")
		}
		time.Sleep(time.Millisecond)
	}
	handle.startup = time.Since(start)
	return handle
}

func (h *perfE2EAppHandle) stop(t *testing.T) {
	t.Helper()
	h.app.onebot.SetSendObserver(nil)
	h.cancel()
	select {
	case err := <-h.runErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("app.Run returned %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Errorf("app.Run did not return within 20s")
	}
	if err := h.app.Close(); err != nil {
		t.Errorf("app.Close: %v", err)
	}
}

func writePerfE2EConfig(t *testing.T, probe *perfE2EProbe, cfg perfE2EAppConfig) string {
	t.Helper()
	quoted := func(value string) string { return fmt.Sprintf("%q", filepath.ToSlash(value)) }
	var document strings.Builder
	document.WriteString("onebot:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(probe.endpoint()))
	fmt.Fprintf(&document, "  access_token: %q\n", perfE2EToken)
	document.WriteString("  request_timeout: 30s\n")
	document.WriteString("  heartbeat_interval: 20s\n")
	document.WriteString("  read_limit: 67108864\n")
	document.WriteString("render:\n")
	fmt.Fprintf(&document, "  url: %s\n", quoted(cfg.renderURL))
	document.WriteString("  timeout: 30s\n")
	document.WriteString("  max_retries: 0\n")
	document.WriteString("  retry_backoff: 10ms\n")
	fmt.Fprintf(&document, "  max_concurrent: %d\n", cfg.renderMax)
	document.WriteString("  fallback_text: \"图片暂时不可用\"\n")
	document.WriteString("log:\n  level: error\n")
	document.WriteString("debug:\n  enabled: false\n  reply: \"[Otonashi] perf e2e\"\n")
	fmt.Fprintf(&document, "dispatch:\n  max_concurrent: %d\n  queue_size: 256\n", cfg.dispatchMax)
	document.WriteString("storage:\n  backend: sqlite\n")
	fmt.Fprintf(&document, "  path: %s\n", quoted(filepath.Join(sqliteTempDir(t), "state.sqlite")))
	if len(cfg.menuGroups) > 0 {
		document.WriteString("plugins:\n  settings:\n")
		plugins := []string{logier.SignPluginID, logier.TarotPluginID, logier.MarryPluginID, logier.FortunePluginID}
		for index, groupID := range cfg.menuGroups {
			if index >= len(plugins) {
				break
			}
			fmt.Fprintf(&document, "    %s:\n", plugins[index])
			document.WriteString("      defaults:\n        enabled: true\n      groups:\n")
			fmt.Fprintf(&document, "        %q:\n          enabled: false\n", strconv.FormatInt(groupID, 10))
		}
	}
	path := filepath.Join(t.TempDir(), "perf-e2e.yaml")
	if err := os.WriteFile(path, []byte(document.String()), 0o600); err != nil {
		t.Fatalf("write perf config: %v", err)
	}
	return path
}

type perfE2EAllActive struct{}

func (perfE2EAllActive) Active(string, int64, int64) bool { return true }

// perfE2EHalfWarmVisibility gates one page-2 group by item prefix. Page 1 never
// uses these ids, so page 1 stays byte-identical while the number of visible
// page-2 items changes the second page's HTML and cache key.
type perfE2EHalfWarmVisibility struct {
	visible atomic.Int32
}

func newPerfE2EHalfWarmVisibility() *perfE2EHalfWarmVisibility {
	visibility := &perfE2EHalfWarmVisibility{}
	visibility.visible.Store(8)
	return visibility
}

func (v *perfE2EHalfWarmVisibility) set(visible int32) { v.visible.Store(visible) }

func (v *perfE2EHalfWarmVisibility) Active(pluginID string, _, _ int64) bool {
	index, ok := strings.CutPrefix(pluginID, perfE2EHalfWarmItemPrefix)
	if !ok {
		return true
	}
	value, err := strconv.Atoi(index)
	if err != nil {
		return false
	}
	return int32(value) < v.visible.Load()
}

const perfE2EHalfWarmItemPrefix = "perf.halfwarm."

// perfE2EHalfWarmCatalog reproduces the four fixed groups that fill page 1 of
// the two-page catalogue and gives page 2 one group whose visible item count
// the harness varies. Greedy pagination always flushes before this fifth
// group: page 1 is already at the height bound, so changing it cannot leak
// into page 1's HTML.
func perfE2EHalfWarmCatalog() []logier.HelpGroup {
	groups := perfE2EPaginatedCatalog()[:4]
	items := make([]logier.HelpItem, 0, 8)
	for itemIndex := 0; itemIndex < 8; itemIndex++ {
		items = append(items, logier.HelpItem{
			Title:    fmt.Sprintf("半暖第二页命令%d（两行标题占位）", itemIndex+1),
			Desc:     "半暖缓存夹具的第二页说明文字，长度足以占满两行并保持页面分界稳定。",
			PluginID: fmt.Sprintf("%s%d", perfE2EHalfWarmItemPrefix, itemIndex),
			Icon:     itemIndex + 1,
		})
	}
	groups = append(groups, logier.HelpGroup{Name: "半暖第二页", Items: items})
	return groups
}

func perfE2EPaginatedCatalog() []logier.HelpGroup {
	groups := make([]logier.HelpGroup, 0, 6)
	for groupIndex := 0; groupIndex < 6; groupIndex++ {
		items := make([]logier.HelpItem, 0, 4)
		for itemIndex := 0; itemIndex < 4; itemIndex++ {
			items = append(items, logier.HelpItem{
				Title:    fmt.Sprintf("分组%d的命令%d（较长标题用于两行钳制）", groupIndex+1, itemIndex+1),
				Desc:     "这是一段用于验证分页边界的说明文字，长度足以占满两行并撑高卡片。",
				PluginID: logier.SignPluginID,
				Icon:     groupIndex*4 + itemIndex + 1,
			})
		}
		groups = append(groups, logier.HelpGroup{
			Name:  fmt.Sprintf("分组%d", groupIndex+1),
			Items: items,
		})
	}
	return groups
}

func waitPerfE2EDrain(t *testing.T, application *App) time.Time {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := application.dispatcher.WaitContext(ctx); err != nil {
		t.Fatalf("Dispatcher.WaitContext: %v", err)
	}
	return time.Now()
}

// ---------------------------------------------------------------------------
// go-render metrics.
// ---------------------------------------------------------------------------

type perfE2EMetrics struct {
	DurationCount float64
	DurationSum   float64
	QueueCount    float64
	QueueSum      float64
	QueueLe5ms    float64
	Requests      float64
	BrowserStarts float64
}

func (m perfE2EMetrics) sub(previous perfE2EMetrics) perfE2EMetrics {
	return perfE2EMetrics{
		DurationCount: m.DurationCount - previous.DurationCount,
		DurationSum:   m.DurationSum - previous.DurationSum,
		QueueCount:    m.QueueCount - previous.QueueCount,
		QueueSum:      m.QueueSum - previous.QueueSum,
		QueueLe5ms:    m.QueueLe5ms - previous.QueueLe5ms,
		Requests:      m.Requests - previous.Requests,
		BrowserStarts: m.BrowserStarts - previous.BrowserStarts,
	}
}

func scrapePerfE2EMetrics(t *testing.T, renderURL string) perfE2EMetrics {
	t.Helper()
	client := http.Client{Timeout: 8 * time.Second}
	response, err := client.Get(strings.TrimRight(renderURL, "/") + "/metrics")
	if err != nil {
		t.Fatalf("scrape renderer metrics: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read renderer metrics: %v", err)
	}
	var result perfE2EMetrics
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if index := strings.IndexByte(name, '{'); index >= 0 {
			name = name[:index]
		}
		value, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			continue
		}
		switch name {
		case "render_duration_seconds_count":
			result.DurationCount += value
		case "render_duration_seconds_sum":
			result.DurationSum += value
		case "render_queue_wait_seconds_count":
			result.QueueCount += value
		case "render_queue_wait_seconds_sum":
			result.QueueSum += value
		case "render_queue_wait_seconds_bucket":
			// le="0.005" is the noise-floor bucket: a request whose wait is
			// below it did not actually queue for a page. Subtracting it from
			// the total count isolates the waiting subset without assuming how
			// many requests were in flight.
			if strings.Contains(fields[0], `le="0.005"`) {
				result.QueueLe5ms += value
			}
		case "render_requests_total":
			result.Requests += value
		case "render_browser_starts_total":
			result.BrowserStarts += value
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan renderer metrics: %v", err)
	}
	return result
}

// ---------------------------------------------------------------------------
// Reply validation. It is a pure function so the negative test can mutate a
// valid recording and prove that missing replies, a wrong target, a wrong At
// and a wrong content type all fail the same checks used by the measurement.
// ---------------------------------------------------------------------------

type perfE2EExpectation struct {
	GroupID   int64
	UserID    int64
	Replies   int
	Kind      string // "image" or "text"
	AtReplies int
	Contains  []string
	Forbid    []string
}

func validatePerfE2EReply(frames []*perfE2EFrame, expectation perfE2EExpectation) error {
	if len(frames) != expectation.Replies {
		return fmt.Errorf("received %d replies, want %d", len(frames), expectation.Replies)
	}
	seenImages := make(map[[32]byte]int)
	atCount := 0
	for index, frame := range frames {
		if frame.Error != nil {
			return fmt.Errorf("reply %d validation error: %w", index, frame.Error)
		}
		if frame.Action != "send_msg" {
			return fmt.Errorf("reply %d action = %q, want send_msg", index, frame.Action)
		}
		if frame.MessageType != "group" {
			return fmt.Errorf("reply %d message_type = %q, want group", index, frame.MessageType)
		}
		if frame.GroupID != expectation.GroupID {
			return fmt.Errorf("reply %d target group = %d, want %d", index, frame.GroupID, expectation.GroupID)
		}
		if frame.UserID != 0 {
			return fmt.Errorf("reply %d unexpected user_id = %d", index, frame.UserID)
		}
		contentIndex := 0
		if len(frame.Message) > 0 && frame.Message[0].Type == "at" {
			atCount++
			qq := fmt.Sprintf("%v", frame.Message[0].Data["qq"])
			target, err := strconv.ParseInt(qq, 10, 64)
			if err != nil || target != expectation.UserID {
				return fmt.Errorf("reply %d At target = %q, want %d", index, qq, expectation.UserID)
			}
			contentIndex = 1
		}
		if len(frame.Message) != contentIndex+1 {
			return fmt.Errorf("reply %d has %d content segments, want 1", index, len(frame.Message)-contentIndex)
		}
		content := frame.Message[contentIndex]
		switch expectation.Kind {
		case "image":
			if content.Type != "image" {
				return fmt.Errorf("reply %d content type = %q, want image", index, content.Type)
			}
			if len(frame.Images) != 1 {
				return fmt.Errorf("reply %d decoded %d images, want 1", index, len(frame.Images))
			}
			image := frame.Images[0]
			if image.Width <= 0 || image.Height <= 0 || len(image.Bytes) == 0 {
				return fmt.Errorf("reply %d image is empty or has invalid dimensions", index)
			}
			seenImages[image.SHA]++
		case "text":
			if content.Type != "text" {
				return fmt.Errorf("reply %d content type = %q, want text", index, content.Type)
			}
			text := ""
			if len(frame.Texts) > 0 {
				text = frame.Texts[0]
			}
			for _, want := range expectation.Contains {
				if !strings.Contains(text, want) {
					return fmt.Errorf("reply %d text does not contain %q", index, want)
				}
			}
			for _, forbidden := range expectation.Forbid {
				if strings.Contains(text, forbidden) {
					return fmt.Errorf("reply %d text contains forbidden %q", index, forbidden)
				}
			}
		default:
			return fmt.Errorf("unknown expectation kind %q", expectation.Kind)
		}
	}
	if atCount != expectation.AtReplies {
		return fmt.Errorf("received %d At replies, want %d", atCount, expectation.AtReplies)
	}
	if expectation.Kind == "image" && expectation.Replies > 1 {
		for signature, count := range seenImages {
			if count > 1 {
				return fmt.Errorf("duplicate image SHA %x across %d pages", signature, count)
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Statistics and report shapes.
// ---------------------------------------------------------------------------

type perfE2EStats struct {
	N        int     `json:"n"`
	MedianMS float64 `json:"median_ms"`
	P95MS    float64 `json:"p95_ms"`
	MinMS    float64 `json:"min_ms"`
	MaxMS    float64 `json:"max_ms"`
	MeanMS   float64 `json:"mean_ms"`
}

func computePerfE2EStats(values []float64) perfE2EStats {
	if len(values) == 0 {
		return perfE2EStats{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	median := sorted[len(sorted)/2]
	if len(sorted)%2 == 0 {
		median = (sorted[len(sorted)/2-1] + sorted[len(sorted)/2]) / 2
	}
	index := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return perfE2EStats{
		N: len(sorted), MedianMS: median, P95MS: sorted[index],
		MinMS: sorted[0], MaxMS: sorted[len(sorted)-1], MeanMS: sum / float64(len(sorted)),
	}
}

func mapPerfE2EStats(values map[string][]float64) map[string]perfE2EStats {
	result := make(map[string]perfE2EStats, len(values))
	for name, samples := range values {
		result[name] = computePerfE2EStats(samples)
	}
	return result
}

type perfE2ESample struct {
	Scenario     string  `json:"scenario"`
	Label        string  `json:"label"`
	Sample       int     `json:"sample"`
	GroupID      int64   `json:"group_id"`
	UserID       int64   `json:"user_id"`
	EventWriteMS float64 `json:"event_write_ms"`
	// first_reply_ms / all_replies_ms keep the historical meaning: the fake
	// protocol end fully read the first / last send_msg frame of this sample.
	FirstReplyMS float64 `json:"first_reply_ms"`
	AtReplyMS    float64 `json:"at_reply_ms"`
	AllRepliesMS float64 `json:"all_replies_ms"`
	// first_echo_ms / last_echo_ms are the fake end finishing its echo write.
	FirstEchoMS float64 `json:"first_echo_ms"`
	LastEchoMS  float64 `json:"last_echo_ms"`
	// first_ack_ms / last_ack_ms are the application reading that echo.
	FirstAckMS float64 `json:"first_ack_ms"`
	LastAckMS  float64 `json:"last_ack_ms"`
	// first_send_return_ms / last_send_return_ms are the send call returning to
	// the plugin. Pagination sends pages in order, so the first page's ack can
	// complete well before the last page's frame arrives; that earlier ack is
	// not the sample's completion.
	FirstSendReturnMS float64 `json:"first_send_return_ms"`
	LastSendReturnMS  float64 `json:"last_send_return_ms"`
	// drain_ms is Dispatcher.WaitContext returning: every accepted event has
	// finished its handler.
	DrainMS            float64 `json:"drain_ms"`
	SendCount          int     `json:"send_count"`
	ReplyCount         int     `json:"reply_count"`
	AtCount            int     `json:"at_count"`
	ImageCount         int     `json:"image_count"`
	TextCount          int     `json:"text_count"`
	PageCount          int     `json:"page_count"`
	RenderClientCalls  int     `json:"render_client_calls"`
	RenderFailures     int     `json:"render_failures"`
	RenderFallbacks    int     `json:"render_fallbacks"`
	RenderServiceCalls int     `json:"render_service_calls"`
	RenderServiceMS    float64 `json:"render_service_ms"`
	RenderQueueMS      float64 `json:"render_queue_ms"`
	RenderExecMS       float64 `json:"render_exec_ms"`
	PNGBytes           int     `json:"png_bytes"`
	FrameBytes         int     `json:"frame_bytes"`
	MessageBytes       int     `json:"message_bytes"`
	ImageWidth         int     `json:"image_width,omitempty"`
	ImageHeight        int     `json:"image_height,omitempty"`
	PageHeights        []int   `json:"page_heights,omitempty"`
	AppStartupMS       float64 `json:"app_startup_ms"`
	Delivered          int     `json:"delivered"`
	Dropped            int     `json:"dropped"`
}

type perfE2EImageEvidence struct {
	Page   int    `json:"page"`
	Path   string `json:"path,omitempty"`
	Bytes  int    `json:"bytes"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	SHA256 string `json:"sha256"`
}

type perfE2EBytesSummary struct {
	PNG     int `json:"png"`
	Frame   int `json:"frame"`
	Message int `json:"message"`
}

type perfE2ESendProbePage struct {
	Page     int     `json:"page"`
	PNGBytes int     `json:"png_bytes"`
	Samples  int     `json:"samples"`
	MedianMS float64 `json:"median_ms"`
	P95MS    float64 `json:"p95_ms"`
	MinMS    float64 `json:"min_ms"`
	MaxMS    float64 `json:"max_ms"`
}

type perfE2ESendProbe struct {
	Pages        int     `json:"pages"`
	Samples      int     `json:"samples"`
	MedianMS     float64 `json:"median_ms"`
	P95MS        float64 `json:"p95_ms"`
	MinMS        float64 `json:"min_ms"`
	MaxMS        float64 `json:"max_ms"`
	FrameBytes   int     `json:"frame_bytes"`
	MessageBytes int     `json:"message_bytes"`
	PNGBytes     int     `json:"png_bytes"`
	// RawSamples keeps the individual per-sample send times so a later
	// aggregation can compute a pooled p95 across rounds instead of combining
	// per-round summaries.
	RawSamples []float64              `json:"raw_samples,omitempty"`
	PerPage    []perfE2ESendProbePage `json:"per_page,omitempty"`
}

type perfE2EScenarioReport struct {
	Name            string                  `json:"name"`
	Kind            string                  `json:"kind"`
	ExpectedReplies int                     `json:"expected_replies"`
	ExpectedRenders int                     `json:"expected_renders"`
	Samples         []perfE2ESample         `json:"samples"`
	Stats           map[string]perfE2EStats `json:"stats"`
	Bytes           perfE2EBytesSummary     `json:"bytes"`
	Images          []perfE2EImageEvidence  `json:"images,omitempty"`
	SendProbe       *perfE2ESendProbe       `json:"send_probe,omitempty"`
	WarmupMS        float64                 `json:"warmup_ms,omitempty"`
	// State records the persisted sign record of a repeat sample. It is the
	// machine-readable proof that the second command really took the repeat
	// branch: the card image cannot be OCR-ed, but a repeat that rendered a card
	// while leaving days/favor/last_gain untouched can only come from that
	// branch.
	State *perfE2ESignStateEvidence `json:"state,omitempty"`
}

// perfE2ESignStateEvidence is the warm record plus the per-sample check that
// every repeat command left it unchanged.
type perfE2ESignStateEvidence struct {
	Key            string `json:"key"`
	WarmDate       string `json:"warm_last_date"`
	WarmDays       int    `json:"warm_days"`
	WarmFavor      int    `json:"warm_favor"`
	WarmLastGain   int    `json:"warm_last_gain"`
	RepeatSamples  int    `json:"repeat_samples"`
	DaysUnchanged  int    `json:"days_unchanged_samples"`
	FavorUnchanged int    `json:"favor_unchanged_samples"`
	GainUnchanged  int    `json:"gain_unchanged_samples"`
}

type perfE2EConcurrencyRequest struct {
	Batch        int      `json:"batch"`
	Index        int      `json:"index"`
	Command      string   `json:"command,omitempty"`
	GroupID      int64    `json:"group_id"`
	UserID       int64    `json:"user_id"`
	ReplyCount   int      `json:"reply_count"`
	SendCount    int      `json:"send_count"`
	PageCount    int      `json:"page_count"`
	EventWriteMS float64  `json:"event_write_ms"`
	FirstReplyMS float64  `json:"first_reply_ms"`
	AllRepliesMS float64  `json:"all_replies_ms"`
	FirstAckMS   float64  `json:"first_ack_ms"`
	SendReturnMS float64  `json:"send_return_ms"`
	PNGBytes     int      `json:"png_bytes"`
	FrameBytes   int      `json:"frame_bytes"`
	MessageBytes int      `json:"message_bytes"`
	ImageSHAs    []string `json:"image_sha256s,omitempty"`
	ImageSHA     string   `json:"image_sha256,omitempty"`
	ImageBytes   []int    `json:"image_bytes,omitempty"`
	ImageHeights []int    `json:"image_heights,omitempty"`
	AtCount      int      `json:"at_count,omitempty"`
	Width        int      `json:"width"`
	Height       int      `json:"height"`
}

type perfE2EConcurrencyBatch struct {
	Batch               int     `json:"batch"`
	Requests            int     `json:"requests"`
	MenuMode            string  `json:"menu_mode"`
	PagesPerRequest     int     `json:"pages_per_request"`
	UniquePages         int     `json:"unique_pages"`
	ExpectedRendersMin  int     `json:"expected_renders_min"`
	ExpectedRendersMax  int     `json:"expected_renders_max"`
	RenderCallsPerReq   float64 `json:"render_calls_per_request"`
	WallMS              float64 `json:"wall_ms"`
	DrainMS             float64 `json:"drain_ms"`
	ThroughputRPS       float64 `json:"throughput_rps"`
	RenderClientCalls   int     `json:"render_client_calls"`
	RenderFailures      int     `json:"render_failures"`
	RenderFallbacks     int     `json:"render_fallbacks"`
	RenderServiceCalls  int     `json:"render_service_calls"`
	RenderServiceMS     float64 `json:"render_service_ms"`
	RenderQueueMS       float64 `json:"render_queue_ms"`
	RenderExecMS        float64 `json:"render_exec_ms"`
	RenderQueueMeanMS   float64 `json:"render_queue_mean_ms"`
	RenderQueueLe5ms    float64 `json:"render_queue_le_5ms_count"`
	RenderQueueWaitCnt  float64 `json:"render_queue_waiting_count"`
	RenderQueueWaitMean float64 `json:"render_queue_waiting_mean_ms"`
	RenderServiceMeanMS float64 `json:"render_service_mean_ms"`
	PNGBytes            int     `json:"png_bytes"`
	FrameBytes          int     `json:"frame_bytes"`
	MessageBytes        int     `json:"message_bytes"`
	Delivered           int     `json:"delivered"`
	Dropped             int     `json:"dropped"`
	SendConcurrentMS    float64 `json:"send_concurrent_ms,omitempty"`
	SendPerCallMedianMS float64 `json:"send_per_call_median_ms,omitempty"`
	// StartedAt/FinishedAt bound the batch in wall time so renderer stage logs
	// can be sliced to this batch and attributed per command.
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
}

type perfE2EMixedCommandStats struct {
	Command    string                  `json:"command"`
	ReplyCount int                     `json:"reply_count"`
	Stats      map[string]perfE2EStats `json:"stats"`
}

type perfE2EMixedReport struct {
	Commands []perfE2EMixedCommandStats  `json:"commands"`
	Batches  []perfE2EConcurrencyBatch   `json:"batches"`
	Requests []perfE2EConcurrencyRequest `json:"requests"`
	Stats    map[string]perfE2EStats     `json:"stats"`
	// SendOrder is the global fake-end send_msg order of the last batch:
	// "<group>#<n>" per call. It is only populated by the help pair + sign
	// arrival, where several requests interleave.
	SendOrder []string `json:"send_order,omitempty"`
	// Images keeps the first batch's PNG evidence for arrivals that do not
	// otherwise save scenario images.
	Images []perfE2EImageEvidence `json:"images,omitempty"`
}

type perfE2EConcurrencyReport struct {
	Concurrency int                         `json:"concurrency"`
	MenuMode    string                      `json:"menu_mode"`
	Coalesce    bool                        `json:"coalesce"`
	Batches     []perfE2EConcurrencyBatch   `json:"batches"`
	Requests    []perfE2EConcurrencyRequest `json:"requests"`
	Stats       map[string]perfE2EStats     `json:"stats"`
}

type perfE2EReport struct {
	GeneratedAt string                    `json:"generated_at"`
	Head        string                    `json:"head"`
	Label       string                    `json:"label"`
	RenderURL   string                    `json:"render_url"`
	Browser     string                    `json:"browser"`
	DPR         int                       `json:"dpr"`
	Samples     int                       `json:"samples"`
	Concurrency int                       `json:"concurrency"`
	MenuMode    string                    `json:"menu_mode,omitempty"`
	Coalesce    bool                      `json:"coalesce"`
	Batches     int                       `json:"batches"`
	WarmupMS    float64                   `json:"warmup_ms"`
	Scenarios   []perfE2EScenarioReport   `json:"scenarios"`
	Concurrent  *perfE2EConcurrencyReport `json:"concurrent,omitempty"`
	Mixed       *perfE2EMixedReport       `json:"mixed,omitempty"`
	Notes       []string                  `json:"notes,omitempty"`
}

// ---------------------------------------------------------------------------
// Send probes (outside the end-to-end interval).
// ---------------------------------------------------------------------------

func runPerfE2ESendProbe(t *testing.T, application *App, session *perfE2ESession, pages [][]byte, samples int) *perfE2ESendProbe {
	t.Helper()
	if samples <= 0 || len(pages) == 0 {
		return nil
	}
	probe := &perfE2ESendProbe{Pages: len(pages), Samples: samples}
	var combined []float64
	for _, page := range pages {
		values := make([]float64, 0, samples)
		for index := 0; index < samples; index++ {
			start := time.Now()
			segment := sdk.ImagePNG(page)
			_, err := application.onebot.SendMessage(context.Background(), message.Outgoing{
				MessageType: "group", GroupID: perfE2EProbeGroup,
				Message: []message.Segment{{Type: segment.Type, Data: segment.Data}},
			})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("send probe: %v", err)
			}
			values = append(values, float64(elapsed.Microseconds())/1000)
		}
		stat := computePerfE2EStats(values)
		probe.PerPage = append(probe.PerPage, perfE2ESendProbePage{
			Page: len(probe.PerPage) + 1, PNGBytes: len(page), Samples: stat.N,
			MedianMS: stat.MedianMS, P95MS: stat.P95MS, MinMS: stat.MinMS, MaxMS: stat.MaxMS,
		})
	}
	for index := 0; index < samples; index++ {
		start := time.Now()
		for _, page := range pages {
			segment := sdk.ImagePNG(page)
			_, err := application.onebot.SendMessage(context.Background(), message.Outgoing{
				MessageType: "group", GroupID: perfE2EProbeGroup,
				Message: []message.Segment{{Type: segment.Type, Data: segment.Data}},
			})
			if err != nil {
				t.Fatalf("combined send probe: %v", err)
			}
		}
		combined = append(combined, float64(time.Since(start).Microseconds())/1000)
	}
	stat := computePerfE2EStats(combined)
	probe.MedianMS, probe.P95MS, probe.MinMS, probe.MaxMS = stat.MedianMS, stat.P95MS, stat.MinMS, stat.MaxMS
	probe.RawSamples = append([]float64(nil), combined...)
	probe.PNGBytes = 0
	for _, page := range pages {
		probe.PNGBytes += len(page)
	}
	frames := session.waitForGroup(t, time.Now().Add(-24*time.Hour), perfE2EProbeGroup, samples*len(pages)+samples*len(pages), 15*time.Second)
	if len(frames) > 0 {
		probe.FrameBytes = frames[0].RawBytes
		probe.MessageBytes = frames[0].MessageBytes
	}
	session.clearFrames()
	return probe
}

func runPerfE2EConcurrentSendProbe(t *testing.T, application *App, session *perfE2ESession, image []byte, count int) (float64, []float64) {
	t.Helper()
	if count <= 0 || len(image) == 0 {
		return 0, nil
	}
	startGate := make(chan struct{})
	results := make([]float64, count)
	var wg sync.WaitGroup
	begin := time.Now()
	for index := 0; index < count; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-startGate
			start := time.Now()
			segment := sdk.ImagePNG(image)
			_, err := application.onebot.SendMessage(context.Background(), message.Outgoing{
				MessageType: "group", GroupID: perfE2EProbeBase + int64(index),
				Message: []message.Segment{{Type: segment.Type, Data: segment.Data}},
			})
			if err != nil {
				t.Errorf("concurrent send probe %d: %v", index, err)
				return
			}
			results[index] = float64(time.Since(start).Nanoseconds()) / 1e6
		}(index)
	}
	close(startGate)
	wg.Wait()
	elapsed := float64(time.Since(begin).Nanoseconds()) / 1e6
	for index := 0; index < count; index++ {
		session.waitForGroup(t, time.Now().Add(-24*time.Hour), perfE2EProbeBase+int64(index), 1, 10*time.Second)
	}
	session.clearFrames()
	return elapsed, results
}

// ---------------------------------------------------------------------------
// Sequential scenarios.
// ---------------------------------------------------------------------------

type perfE2ESignState struct {
	Days     int
	Favor    int
	LastGain int
	LastDate string
}

// readPerfE2ESignState reads the same scoped record the plugin writes. The
// plugin namespace and key are stable contract values, so the measurement can
// assert the state transition without exporting a test-only accessor.
func readPerfE2ESignState(t *testing.T, app *perfE2EAppHandle, accountID, userID int64) perfE2ESignState {
	t.Helper()
	key := fmt.Sprintf("sign:user:%d:%d", accountID, userID)
	raw, err := app.app.store.Scope(logier.SignPluginID).Get(context.Background(), key)
	if err != nil {
		t.Fatalf("read sign state %s: %v", key, err)
	}
	var record struct {
		Favor    int    `json:"favor"`
		Days     int    `json:"days"`
		LastDate string `json:"last_date"`
		LastGain int    `json:"last_gain"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatalf("decode sign state %s: %v", key, err)
	}
	return perfE2ESignState{Days: record.Days, Favor: record.Favor, LastGain: record.LastGain, LastDate: record.LastDate}
}

func runPerfE2EScenario(t *testing.T, probe *perfE2EProbe, run perfE2ERunConfig, scenario string) perfE2EScenarioReport {
	t.Helper()
	report := perfE2EScenarioReport{Name: scenario}
	var appConfig perfE2EAppConfig
	var expectation perfE2EExpectation
	var expectedRenders int
	cold := true
	variablePages := false
	repeat := false
	// timeVarying exempts a scenario from the byte-equality gates: either its
	// card embeds the wall clock, or its warm-up reply legitimately differs
	// from the measured replies. PNGs are still saved and sized, but they
	// cannot take part in the pixel-equality gate.
	timeVarying := false
	switch scenario {
	case "help_first":
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "single_image", 1, 1
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2}
		expectation = perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 1, Kind: "image", AtReplies: 1}
		expectedRenders = 1
	case "help_hit":
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "cache_hit", 1, 0
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2}
		expectation = perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 1, Kind: "image", AtReplies: 1}
		expectedRenders = 0
		cold = false
	case "help_paginated":
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "paginated_cold", 2, 2
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, paginated: true}
		expectation = perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 2, Kind: "image", AtReplies: 1}
		expectedRenders = 2
	case "help_paginated_hit":
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "paginated_hit", 2, 0
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, paginated: true}
		expectation = perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 2, Kind: "image", AtReplies: 1}
		expectedRenders = 0
		cold = false
	case "help_paginated_half":
		// Page 1 is cached by the warm-up, every sample renders one distinct
		// page 2. Exactly one render per sample is the half-warm contract.
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "paginated_half", 2, 1
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, halfWarm: true}
		expectation = perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 2, Kind: "image", AtReplies: 1}
		expectedRenders = 1
		cold = false
		variablePages = true
	case "sign_first":
		// Single-command control for the mixed runs: no help page competes for
		// the pool, so this is the unblocked cost of one sign reply.
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "sign_cold", 1, 1
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, only: "sign", command: "#签到", deterministic: true}
		expectation = perfE2EExpectation{GroupID: 9002, UserID: 4002, Replies: 1, Kind: "image", AtReplies: 1}
		expectedRenders = 1
		// Deterministic clock and randomness: every sample renders the same
		// HTML, so the cross-sample PNG determinism gate stays on and this card
		// can be compared byte-for-byte against another renderer build.
	case "sign_repeat":
		// The first check-in is prepared outside every measured interval; each
		// sample then sends one more command for the same account/user, which
		// must take the repeat branch, render exactly one card and leave the
		// persisted record untouched.
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "sign_repeat", 1, 1
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, only: "sign", command: "#签到", deterministic: true}
		expectation = perfE2EExpectation{GroupID: 9002, UserID: 4002, Replies: 1, Kind: "image", AtReplies: 1}
		expectedRenders = 1
		cold = false
		repeat = true
		// The warm-up is the first check-in card; the samples are repeat cards.
		// Those two differ on purpose, so the warm-image equality gate stays
		// off even though the repeat samples themselves are deterministic.
		timeVarying = true
	case "fortune_first":
		report.Kind, report.ExpectedReplies, report.ExpectedRenders = "fortune_cold", 1, 1
		appConfig = perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 2, only: "fortune", command: "#今日运势", deterministic: true}
		expectation = perfE2EExpectation{GroupID: 9003, UserID: 4003, Replies: 1, Kind: "image", AtReplies: 1}
		expectedRenders = 1
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}
	command := appConfig.command
	if command == "" {
		command = perfE2EHelpCommand
	}

	if cold {
		report.WarmupMS = warmPerfE2E(t, probe, appConfig, expectation)
	}
	var persistent *perfE2EAppHandle
	var warmImages [][]byte
	var warmState *perfE2ESignState
	if !cold {
		persistent = startPerfE2EApp(t, probe, appConfig)
		defer persistent.stop(t)
		if persistent.halfWarm != nil {
			persistent.halfWarm.set(8)
		}
		warmStart := time.Now()
		report.WarmupMS = fillPerfE2ECache(t, persistent, expectation)
		if !variablePages {
			warmImages = lastPerfE2EImages(persistent.session, warmStart, expectation.GroupID)
		}
		persistent.session.clearFrames()
		if repeat {
			// The warm-up already performed today's first check-in for exactly
			// the group/user the samples use. Assert that state before any sample
			// so a broken warm-up cannot masquerade as a repeat measurement.
			state := readPerfE2ESignState(t, persistent, 10, expectation.UserID)
			if state.LastDate != perfE2EFixedDate || state.Days != 1 || state.LastGain < 1 || state.LastGain > 10 || state.Favor != state.LastGain {
				t.Fatalf("sign_repeat warm-up state = %+v, want first check-in on %s with days 1 and favor == gain", state, perfE2EFixedDate)
			}
			warmState = &state
			report.State = &perfE2ESignStateEvidence{
				Key:          fmt.Sprintf("sign:user:%d:%d", 10, expectation.UserID),
				WarmDate:     state.LastDate,
				WarmDays:     state.Days,
				WarmFavor:    state.Favor,
				WarmLastGain: state.LastGain,
			}
		}
	}

	values := make(map[string][]float64)
	var firstImages [][]byte
	var firstSample bool
	for sampleIndex := 0; sampleIndex < run.samples; sampleIndex++ {
		app := persistent
		closeApp := false
		if cold {
			app = startPerfE2EApp(t, probe, appConfig)
			closeApp = true
		}
		if app.halfWarm != nil {
			// Seven distinct page-2 shapes: the four-entry cache can retain page
			// 1 plus at most three page-2 variants, so a variant repeats only
			// after it has been evicted and every sample really renders once.
			app.halfWarm.set(int32(1 + sampleIndex%7))
		}
		func() {
			if closeApp {
				defer app.stop(t)
			}
			beforeMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			beforeRender := app.app.renderer.Stats()
			beforeDelivered := app.app.dispatcher.DeliveredCount()
			beforeDropped := app.app.dispatcher.DroppedCount()
			sendStart, sendDone := app.session.sendEvent(t, assemblyGroupEvent(10, expectation.GroupID, expectation.UserID, command))
			app.session.waitForGroup(t, sendStart, expectation.GroupID, expectation.Replies, perfE2ERequestWait)
			drainAt := waitPerfE2EDrain(t, app.app)
			app.session.settle(t, perfE2ERequestWait)
			// Authoritative completion boundary: the fake end reads a frame
			// before it writes the echo, and the dispatcher can only drain after
			// every send call returned. Reading the session again here therefore
			// sees every reply of this sample, including one that arrived after
			// the liveness wait returned.
			frames, err := app.session.collectGroupFrames(expectation.GroupID, sendStart)
			if err != nil {
				t.Fatalf("scenario %s sample %d: collect replies: %v", scenario, sampleIndex, err)
			}
			afterMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			afterRender := app.app.renderer.Stats()
			afterDelivered := app.app.dispatcher.DeliveredCount()
			afterDropped := app.app.dispatcher.DroppedCount()
			if err := validatePerfE2EReply(frames, expectation); err != nil {
				t.Fatalf("scenario %s sample %d: %v", scenario, sampleIndex, err)
			}
			sendTimes := summarizePerfE2ESends(t, app.sends.forGroupSince(expectation.GroupID, sendStart))
			if sendTimes.Count != expectation.Replies {
				t.Fatalf("scenario %s sample %d: observed %d send_msg calls, want %d", scenario, sampleIndex, sendTimes.Count, expectation.Replies)
			}
			delta := afterMetrics.sub(beforeMetrics)
			if int(math.Round(delta.DurationCount)) != expectedRenders {
				t.Fatalf("scenario %s sample %d: renderer served %.0f renders, want %d", scenario, sampleIndex, delta.DurationCount, expectedRenders)
			}
			if int(math.Round(delta.QueueCount)) != expectedRenders {
				t.Fatalf("scenario %s sample %d: queue wait count %.0f, want %d", scenario, sampleIndex, delta.QueueCount, expectedRenders)
			}
			if int(math.Round(delta.Requests)) != expectedRenders {
				t.Fatalf("scenario %s sample %d: render_requests_total %.0f, want %d", scenario, sampleIndex, delta.Requests, expectedRenders)
			}
			if int(afterRender.RequestsTotal-beforeRender.RequestsTotal) != expectedRenders {
				t.Fatalf("scenario %s sample %d: render client calls %d, want %d", scenario, sampleIndex, afterRender.RequestsTotal-beforeRender.RequestsTotal, expectedRenders)
			}
			if afterRender.FailuresTotal != beforeRender.FailuresTotal || afterRender.FallbacksTotal != beforeRender.FallbacksTotal {
				t.Fatalf("scenario %s sample %d: render failure/fallback counters changed", scenario, sampleIndex)
			}
			if afterDelivered-beforeDelivered != 1 || afterDropped != beforeDropped {
				t.Fatalf("scenario %s sample %d: dispatcher delivered delta %d dropped delta %d", scenario, sampleIndex, afterDelivered-beforeDelivered, afterDropped-beforeDropped)
			}
			switch {
			case scenario == "sign_first":
				// A fresh app/database per sample: the single command must be
				// today's first check-in. This is checked after the measured
				// interval, so the store read cannot inflate the sample.
				state := readPerfE2ESignState(t, app, 10, expectation.UserID)
				if state.LastDate != perfE2EFixedDate || state.Days != 1 || state.LastGain < 1 || state.LastGain > 10 || state.Favor != state.LastGain {
					t.Fatalf("scenario %s sample %d: state = %+v, want first check-in on %s", scenario, sampleIndex, state, perfE2EFixedDate)
				}
				t.Logf("sign_first sample %d: state days=%d favor=%d gain=%d date=%s", sampleIndex, state.Days, state.Favor, state.LastGain, state.LastDate)
			case repeat:
				state := readPerfE2ESignState(t, app, 10, expectation.UserID)
				if warmState == nil {
					t.Fatalf("scenario %s sample %d: warm state missing", scenario, sampleIndex)
				}
				if state.LastDate != warmState.LastDate || state.Days != warmState.Days || state.Favor != warmState.Favor || state.LastGain != warmState.LastGain {
					t.Fatalf("scenario %s sample %d: repeat changed state %+v, want %+v", scenario, sampleIndex, state, *warmState)
				}
				report.State.RepeatSamples++
				report.State.DaysUnchanged++
				report.State.FavorUnchanged++
				report.State.GainUnchanged++
				t.Logf("sign_repeat sample %d: state unchanged days=%d favor=%d gain=%d date=%s", sampleIndex, state.Days, state.Favor, state.LastGain, state.LastDate)
			}
			atCount := 0
			var atReply time.Time
			for _, frame := range frames {
				if len(frame.Message) > 0 && frame.Message[0].Type == "at" {
					atCount++
					if atReply.IsZero() || frame.RecvAt.Before(atReply) {
						atReply = frame.RecvAt
					}
				}
			}
			frameTimes := summarizePerfE2EFrames(frames)
			sample := perfE2ESample{
				Scenario: scenario, Label: run.label, Sample: sampleIndex,
				GroupID: expectation.GroupID, UserID: expectation.UserID,
				EventWriteMS:      float64(sendDone.Sub(sendStart).Nanoseconds()) / 1e6,
				FirstReplyMS:      perfE2EMillisSince(frameTimes.FirstRecv, sendStart),
				AtReplyMS:         perfE2EMillisSince(atReply, sendStart),
				AllRepliesMS:      perfE2EMillisSince(frameTimes.LastRecv, sendStart),
				FirstEchoMS:       perfE2EMillisSince(frameTimes.FirstEcho, sendStart),
				LastEchoMS:        perfE2EMillisSince(frameTimes.LastEcho, sendStart),
				FirstAckMS:        perfE2EMillisSince(sendTimes.FirstAck, sendStart),
				LastAckMS:         perfE2EMillisSince(sendTimes.LastAck, sendStart),
				FirstSendReturnMS: perfE2EMillisSince(sendTimes.FirstReturn, sendStart),
				LastSendReturnMS:  perfE2EMillisSince(sendTimes.LastReturn, sendStart),
				DrainMS:           float64(drainAt.Sub(sendStart).Nanoseconds()) / 1e6,
				SendCount:         sendTimes.Count,
				ReplyCount:        len(frames), AtCount: atCount,
				ImageCount: countPerfE2EImages(frames), PageCount: countPerfE2EImages(frames),
				RenderClientCalls: expectedRenders, RenderServiceCalls: expectedRenders,
				RenderFailures:  int(afterRender.FailuresTotal - beforeRender.FailuresTotal),
				RenderFallbacks: int(afterRender.FallbacksTotal - beforeRender.FallbacksTotal),
				RenderServiceMS: delta.DurationSum * 1000,
				RenderQueueMS:   delta.QueueSum * 1000,
				RenderExecMS:    (delta.DurationSum - delta.QueueSum) * 1000,
				AppStartupMS:    float64(app.startup.Nanoseconds()) / 1e6,
				Delivered:       int(afterDelivered - beforeDelivered), Dropped: int(afterDropped - beforeDropped),
			}
			for _, frame := range frames {
				sample.FrameBytes += frame.RawBytes
				sample.MessageBytes += frame.MessageBytes
				for _, image := range frame.Images {
					sample.PNGBytes += len(image.Bytes)
					sample.PageHeights = append(sample.PageHeights, image.Height)
					if sample.ImageWidth == 0 {
						sample.ImageWidth = image.Width
						sample.ImageHeight = image.Height
					}
				}
			}
			if !cold && !variablePages && !timeVarying && len(warmImages) > 0 {
				if len(frames) != len(warmImages) {
					t.Fatalf("scenario %s sample %d: %d cached pages, want %d", scenario, sampleIndex, len(frames), len(warmImages))
				}
				warmSHAs := make(map[[32]byte]int, len(warmImages))
				for _, image := range warmImages {
					warmSHAs[sha256.Sum256(image)]++
				}
				for _, frame := range frames {
					if len(frame.Images) != 1 {
						t.Fatalf("scenario %s sample %d: cached page has %d images, want 1", scenario, sampleIndex, len(frame.Images))
					}
					signature := frame.Images[0].SHA
					if warmSHAs[signature] == 0 {
						t.Fatalf("scenario %s sample %d: cached image changed", scenario, sampleIndex)
					}
					warmSHAs[signature]--
				}
			}
			if !variablePages && len(firstImages) == 0 && len(frames) > 0 {
				for _, frame := range frames {
					for _, image := range frame.Images {
						firstImages = append(firstImages, image.Bytes)
					}
				}
				firstSample = true
				report.Bytes = perfE2EBytesSummary{PNG: sample.PNGBytes, Frame: sample.FrameBytes, Message: sample.MessageBytes}
				report.Images = savePerfE2EImages(t, run.evidenceDir, run.label, scenario, firstImages)
			} else if !variablePages && !timeVarying && len(firstImages) > 0 {
				if len(frames) != len(firstImages) {
					t.Fatalf("scenario %s sample %d: %d pages, want %d", scenario, sampleIndex, len(frames), len(firstImages))
				}
				firstSHAs := make(map[[32]byte]int, len(firstImages))
				for _, image := range firstImages {
					firstSHAs[sha256.Sum256(image)]++
				}
				for _, frame := range frames {
					if len(frame.Images) != 1 {
						t.Fatalf("scenario %s sample %d: page has %d images, want 1", scenario, sampleIndex, len(frame.Images))
					}
					signature := frame.Images[0].SHA
					if firstSHAs[signature] == 0 {
						t.Fatalf("scenario %s sample %d: image is not deterministic", scenario, sampleIndex)
					}
					firstSHAs[signature]--
				}
			}
			if firstSample && report.SendProbe == nil && len(firstImages) > 0 {
				report.SendProbe = runPerfE2ESendProbe(t, app.app, app.session, firstImages, run.sendSamples)
			}
			report.Samples = append(report.Samples, sample)
			values["first_reply_ms"] = append(values["first_reply_ms"], sample.FirstReplyMS)
			values["at_reply_ms"] = append(values["at_reply_ms"], sample.AtReplyMS)
			values["all_replies_ms"] = append(values["all_replies_ms"], sample.AllRepliesMS)
			values["first_echo_ms"] = append(values["first_echo_ms"], sample.FirstEchoMS)
			values["last_echo_ms"] = append(values["last_echo_ms"], sample.LastEchoMS)
			values["first_ack_ms"] = append(values["first_ack_ms"], sample.FirstAckMS)
			values["last_ack_ms"] = append(values["last_ack_ms"], sample.LastAckMS)
			values["first_send_return_ms"] = append(values["first_send_return_ms"], sample.FirstSendReturnMS)
			values["last_send_return_ms"] = append(values["last_send_return_ms"], sample.LastSendReturnMS)
			values["drain_ms"] = append(values["drain_ms"], sample.DrainMS)
			values["render_service_ms"] = append(values["render_service_ms"], sample.RenderServiceMS)
			values["render_queue_ms"] = append(values["render_queue_ms"], sample.RenderQueueMS)
			values["render_exec_ms"] = append(values["render_exec_ms"], sample.RenderExecMS)
			values["app_startup_ms"] = append(values["app_startup_ms"], sample.AppStartupMS)
			t.Logf("%s sample %d: first_frame=%.1fms all_frames=%.1fms last_send_return=%.1fms drain=%.1fms png=%d frame=%d queue=%.1fms exec=%.1fms",
				scenario, sampleIndex, sample.FirstReplyMS, sample.AllRepliesMS, sample.LastSendReturnMS, sample.DrainMS,
				sample.PNGBytes, sample.FrameBytes, sample.RenderQueueMS, sample.RenderExecMS)
		}()
	}
	report.Stats = mapPerfE2EStats(values)
	return report
}

func warmPerfE2E(t *testing.T, probe *perfE2EProbe, cfg perfE2EAppConfig, expectation perfE2EExpectation) float64 {
	t.Helper()
	app := startPerfE2EApp(t, probe, cfg)
	defer app.stop(t)
	command := cfg.command
	if command == "" {
		command = perfE2EHelpCommand
	}
	start, _ := app.session.sendEvent(t, assemblyGroupEvent(10, perfE2EWarmGroup, perfE2EWarmUser, command))
	app.session.waitForGroup(t, start, perfE2EWarmGroup, expectation.Replies, perfE2ERequestWait)
	drainAt := waitPerfE2EDrain(t, app.app)
	app.session.settle(t, perfE2ERequestWait)
	frames, err := app.session.collectGroupFrames(perfE2EWarmGroup, start)
	if err != nil {
		t.Fatalf("warm-up reply collection: %v", err)
	}
	if err := validatePerfE2EReply(frames, perfE2EExpectation{
		GroupID: perfE2EWarmGroup, UserID: perfE2EWarmUser, Replies: expectation.Replies,
		Kind: expectation.Kind, AtReplies: expectation.AtReplies,
	}); err != nil {
		t.Fatalf("warm-up reply: %v", err)
	}
	return float64(drainAt.Sub(start).Nanoseconds()) / 1e6
}

func fillPerfE2ECache(t *testing.T, app *perfE2EAppHandle, expectation perfE2EExpectation) float64 {
	t.Helper()
	command := app.command
	if command == "" {
		command = perfE2EHelpCommand
	}
	start, _ := app.session.sendEvent(t, assemblyGroupEvent(10, expectation.GroupID, expectation.UserID, command))
	app.session.waitForGroup(t, start, expectation.GroupID, expectation.Replies, perfE2ERequestWait)
	drainAt := waitPerfE2EDrain(t, app.app)
	app.session.settle(t, perfE2ERequestWait)
	frames, err := app.session.collectGroupFrames(expectation.GroupID, start)
	if err != nil {
		t.Fatalf("cache warm-up reply collection: %v", err)
	}
	if err := validatePerfE2EReply(frames, expectation); err != nil {
		t.Fatalf("cache warm-up reply: %v", err)
	}
	return float64(drainAt.Sub(start).Nanoseconds()) / 1e6
}

func lastPerfE2EImages(session *perfE2ESession, since time.Time, groupID int64) [][]byte {
	frames, err := session.collectGroupFrames(groupID, since)
	if err != nil {
		return nil
	}
	var images [][]byte
	for _, frame := range frames {
		for _, image := range frame.Images {
			images = append(images, image.Bytes)
		}
	}
	return images
}

func countPerfE2EImages(frames []*perfE2EFrame) int {
	count := 0
	for _, frame := range frames {
		count += len(frame.Images)
	}
	return count
}

func savePerfE2EImages(t *testing.T, evidenceDir, label, scenario string, images [][]byte) []perfE2EImageEvidence {
	t.Helper()
	result := make([]perfE2EImageEvidence, 0, len(images))
	for index, image := range images {
		config, err := png.DecodeConfig(bytes.NewReader(image))
		if err != nil {
			t.Fatalf("decode representative png: %v", err)
		}
		if _, err := png.Decode(bytes.NewReader(image)); err != nil {
			t.Fatalf("fully decode representative png: %v", err)
		}
		signature := sha256.Sum256(image)
		evidence := perfE2EImageEvidence{
			Page: index + 1, Bytes: len(image), Width: config.Width, Height: config.Height,
			SHA256: fmt.Sprintf("%x", signature),
		}
		if evidenceDir != "" {
			directory := filepath.Join(evidenceDir, label, scenario)
			if err := os.MkdirAll(directory, 0o755); err != nil {
				t.Fatalf("create evidence directory: %v", err)
			}
			path := filepath.Join(directory, fmt.Sprintf("page-%d.png", index+1))
			if err := os.WriteFile(path, image, 0o644); err != nil {
				t.Fatalf("write evidence png: %v", err)
			}
			evidence.Path = path
		}
		result = append(result, evidence)
	}
	return result
}

// ---------------------------------------------------------------------------
// Concurrency batches.
// ---------------------------------------------------------------------------

func runPerfE2EConcurrency(t *testing.T, probe *perfE2EProbe, run perfE2ERunConfig, concurrency int) *perfE2EConcurrencyReport {
	t.Helper()
	report := &perfE2EConcurrencyReport{Concurrency: concurrency, MenuMode: run.menuMode, Coalesce: run.coalesce}
	groups := make([]int64, concurrency)
	for index := range groups {
		groups[index] = int64(9100 + index + 1)
	}
	pagesPerRequest := 1
	uniquePages := concurrency
	appConfig := perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: concurrency + 4, renderMax: concurrency + 4, menuGroups: groups}
	switch run.menuMode {
	case "distinct":
		// Control: every group has one different plugin disabled, so every
		// request renders a different page. Coalescing must not merge these.
	case "same":
		// Same account, different groups and users, identical visible menu. The
		// only page key in the batch is shared by every request.
		uniquePages = 1
		appConfig.menuGroups = nil
	case "paginated":
		// Same menu and two bounded pages. Each request replies twice; the
		// batch still has only two independent pages.
		pagesPerRequest = 2
		uniquePages = 2
		appConfig.menuGroups = nil
		appConfig.paginated = true
	}
	// Distinct menus never share a page. Same-menu cold requests each render
	// once before coalescing and once total after. The paginated e2e batch is
	// looser: with two pages prepared before the first send, a later request
	// can legitimately hit the first request's just-written cache, so the
	// measured count is between the two independent pages and the per-request
	// upper bound. The actual count is reported; only the range is asserted.
	expectedMin, expectedMax := concurrency*pagesPerRequest, concurrency*pagesPerRequest
	switch run.menuMode {
	case "distinct":
		expectedMin, expectedMax = concurrency, concurrency
	case "same":
		expectedMax = concurrency
		if run.coalesce {
			expectedMin = 1
		} else {
			expectedMin = concurrency
		}
	case "paginated":
		expectedMin = uniquePages
		if run.coalesce {
			expectedMax = uniquePages
		}
	}
	values := make(map[string][]float64)
	var firstImage []byte
	for batchIndex := 0; batchIndex < run.batches; batchIndex++ {
		app := startPerfE2EApp(t, probe, appConfig)
		func() {
			defer app.stop(t)
			beforeMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			beforeRender := app.app.renderer.Stats()
			beforeDelivered := app.app.dispatcher.DeliveredCount()
			beforeDropped := app.app.dispatcher.DroppedCount()
			type sentEvent struct {
				index int
				start time.Time
				done  time.Time
				group int64
				user  int64
			}
			events := make([]sentEvent, concurrency)
			batchStart := time.Now()
			for index := 0; index < concurrency; index++ {
				groupID := groups[index]
				userID := int64(4100 + index + 1)
				start, done := app.session.sendEvent(t, assemblyGroupEvent(10, groupID, userID, perfE2EHelpCommand))
				if index == 0 || start.Before(batchStart) {
					batchStart = start
				}
				events[index] = sentEvent{index: index, start: start, done: done, group: groupID, user: userID}
			}
			for _, event := range events {
				app.session.waitForGroup(t, event.start, event.group, pagesPerRequest, perfE2ERequestWait)
			}
			drainAt := waitPerfE2EDrain(t, app.app)
			app.session.settle(t, perfE2ERequestWait)
			// Same completion boundary as the sequential scenarios: read each
			// group again after the drain and validate the full sample.
			framesByGroup := make([][]*perfE2EFrame, concurrency)
			sendTimesByGroup := make([]perfE2ESendTimes, concurrency)
			for index, event := range events {
				frames, err := app.session.collectGroupFrames(event.group, event.start)
				if err != nil {
					t.Fatalf("concurrency batch %d request %d: collect replies: %v", batchIndex, index, err)
				}
				framesByGroup[index] = frames
				if err := validatePerfE2EReply(frames, perfE2EExpectation{
					GroupID: event.group, UserID: event.user, Replies: pagesPerRequest, Kind: "image", AtReplies: 1,
				}); err != nil {
					t.Fatalf("concurrency batch %d request %d: %v", batchIndex, index, err)
				}
				sends := app.sends.forGroupSince(event.group, event.start)
				if len(sends) != pagesPerRequest {
					t.Fatalf("concurrency batch %d request %d: observed %d send_msg calls, want %d", batchIndex, index, len(sends), pagesPerRequest)
				}
				sendTimesByGroup[index] = summarizePerfE2ESends(t, sends)
			}
			afterMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			afterRender := app.app.renderer.Stats()
			afterDelivered := app.app.dispatcher.DeliveredCount()
			afterDropped := app.app.dispatcher.DroppedCount()
			delta := afterMetrics.sub(beforeMetrics)
			actualRenders := int(math.Round(delta.DurationCount))
			if actualRenders < expectedMin || actualRenders > expectedMax {
				t.Fatalf("concurrency batch %d: renderer served %d renders, want %d..%d (mode %s, coalesce %t)", batchIndex, actualRenders, expectedMin, expectedMax, run.menuMode, run.coalesce)
			}
			if int(math.Round(delta.QueueCount)) != actualRenders {
				t.Fatalf("concurrency batch %d: queue count %.0f, want %d", batchIndex, delta.QueueCount, actualRenders)
			}
			if int(math.Round(delta.Requests)) != actualRenders {
				t.Fatalf("concurrency batch %d: render requests %.0f, want %d", batchIndex, delta.Requests, actualRenders)
			}
			if int(afterRender.RequestsTotal-beforeRender.RequestsTotal) != actualRenders {
				t.Fatalf("concurrency batch %d: render client calls %d, want %d", batchIndex, afterRender.RequestsTotal-beforeRender.RequestsTotal, actualRenders)
			}
			if afterRender.FailuresTotal != beforeRender.FailuresTotal || afterRender.FallbacksTotal != beforeRender.FallbacksTotal {
				t.Fatalf("concurrency batch %d: render failures/fallbacks changed", batchIndex)
			}
			if int(afterDelivered-beforeDelivered) != concurrency || afterDropped != beforeDropped {
				t.Fatalf("concurrency batch %d: delivered delta %d dropped delta %d", batchIndex, afterDelivered-beforeDelivered, afterDropped-beforeDropped)
			}
			last := batchStart
			uniqueImageSHAs := make(map[string]struct{}, uniquePages)
			pngBytes, frameBytes, messageBytes := 0, 0, 0
			for index, frames := range framesByGroup {
				frameTimes := summarizePerfE2EFrames(frames)
				request := perfE2EConcurrencyRequest{
					Batch: batchIndex, Index: index, GroupID: events[index].group, UserID: events[index].user,
					ReplyCount:   len(frames),
					SendCount:    sendTimesByGroup[index].Count,
					PageCount:    countPerfE2EImages(frames),
					EventWriteMS: float64(events[index].done.Sub(events[index].start).Nanoseconds()) / 1e6,
					FirstReplyMS: perfE2EMillisSince(frameTimes.FirstRecv, events[index].start),
					AllRepliesMS: perfE2EMillisSince(frameTimes.LastRecv, events[index].start),
					FirstAckMS:   perfE2EMillisSince(sendTimesByGroup[index].FirstAck, events[index].start),
					SendReturnMS: perfE2EMillisSince(sendTimesByGroup[index].LastReturn, events[index].start),
				}
				for _, frame := range frames {
					for _, image := range frame.Images {
						request.PNGBytes += len(image.Bytes)
						request.Width, request.Height = image.Width, image.Height
						sha := fmt.Sprintf("%x", image.SHA)
						request.ImageSHA = sha
						request.ImageSHAs = append(request.ImageSHAs, sha)
						request.ImageBytes = append(request.ImageBytes, len(image.Bytes))
						request.ImageHeights = append(request.ImageHeights, image.Height)
						uniqueImageSHAs[sha] = struct{}{}
						if firstImage == nil {
							firstImage = image.Bytes
						}
					}
					request.FrameBytes += frame.RawBytes
					request.MessageBytes += frame.MessageBytes
				}
				report.Requests = append(report.Requests, request)
				values["first_reply_ms"] = append(values["first_reply_ms"], request.FirstReplyMS)
				values["all_replies_ms"] = append(values["all_replies_ms"], request.AllRepliesMS)
				pngBytes += request.PNGBytes
				frameBytes += request.FrameBytes
				messageBytes += request.MessageBytes
				if frameTimes.LastRecv.After(last) {
					last = frameTimes.LastRecv
				}
			}
			if len(uniqueImageSHAs) != uniquePages {
				t.Fatalf("concurrency batch %d: %d unique page images, want %d (mode %s)", batchIndex, len(uniqueImageSHAs), uniquePages, run.menuMode)
			}
			wall := float64(last.Sub(batchStart).Nanoseconds()) / 1e6
			throughput := float64(concurrency) / (wall / 1000)
			batch := perfE2EConcurrencyBatch{
				Batch: batchIndex, Requests: concurrency,
				MenuMode: run.menuMode, PagesPerRequest: pagesPerRequest,
				UniquePages: len(uniqueImageSHAs), ExpectedRendersMin: expectedMin, ExpectedRendersMax: expectedMax,
				RenderCallsPerReq: float64(actualRenders) / float64(concurrency),
				WallMS:            wall,
				DrainMS:           float64(drainAt.Sub(batchStart).Nanoseconds()) / 1e6,
				ThroughputRPS:     throughput,
				RenderClientCalls: actualRenders, RenderServiceCalls: actualRenders,
				RenderServiceMS: delta.DurationSum * 1000,
				RenderQueueMS:   delta.QueueSum * 1000,
				RenderExecMS:    (delta.DurationSum - delta.QueueSum) * 1000,
				Delivered:       int(afterDelivered - beforeDelivered), Dropped: int(afterDropped - beforeDropped),
				PNGBytes: pngBytes, FrameBytes: frameBytes, MessageBytes: messageBytes,
				StartedAt: batchStart.Format(time.RFC3339Nano), FinishedAt: last.Format(time.RFC3339Nano),
			}
			if concurrency > 0 {
				batch.RenderQueueMeanMS = batch.RenderQueueMS / float64(concurrency)
				batch.RenderServiceMeanMS = batch.RenderServiceMS / float64(concurrency)
				batch.RenderQueueLe5ms = delta.QueueLe5ms
				waiting := delta.QueueCount - delta.QueueLe5ms
				if waiting < 0 {
					waiting = 0
				}
				batch.RenderQueueWaitCnt = waiting
				if waiting > 0 {
					batch.RenderQueueWaitMean = batch.RenderQueueMS / waiting
				}
			}
			if firstImage != nil {
				total, perCall := runPerfE2EConcurrentSendProbe(t, app.app, app.session, firstImage, concurrency)
				batch.SendConcurrentMS = total
				batch.SendPerCallMedianMS = computePerfE2EStats(perCall).MedianMS
			}
			report.Batches = append(report.Batches, batch)
			values["wall_ms"] = append(values["wall_ms"], wall)
			values["queue_mean_ms"] = append(values["queue_mean_ms"], batch.RenderQueueMeanMS)
			values["queue_waiting_mean_ms"] = append(values["queue_waiting_mean_ms"], batch.RenderQueueWaitMean)
			values["service_mean_ms"] = append(values["service_mean_ms"], batch.RenderServiceMeanMS)
			values["exec_mean_ms"] = append(values["exec_mean_ms"], (batch.RenderExecMS)/float64(concurrency))
			t.Logf("concurrency=%d mode=%s batch=%d wall=%.1fms drain(total)=%.1fms queueAll=%.1fms queueWaiting=%.1fms(n=%.0f) renders=%d range=%d..%d calls/request=%.2f rps=%.2f",
				concurrency, run.menuMode, batchIndex, batch.WallMS, batch.DrainMS, batch.RenderQueueMeanMS, batch.RenderQueueWaitMean, batch.RenderQueueWaitCnt, actualRenders, expectedMin, expectedMax, batch.RenderCallsPerReq, throughput)
		}()
	}
	report.Stats = mapPerfE2EStats(values)
	return report
}

// ---------------------------------------------------------------------------
// Mixed arrivals: two-page help, sign and fortune in one batch.
//
// The three events are written back to back so sign and fortune reach the
// dispatcher while help is still preparing its pages. Each command's latency is
// measured from its own event write; the batch record carries the renderer
// queue aggregate, and the batch wall-time window lets the stage log attribute
// queue and render time per job.
// ---------------------------------------------------------------------------

type perfE2EMixedCommand struct {
	Name    string
	Text    string
	GroupID int64
	UserID  int64
	Replies int
}

var perfE2EMixedCommands = []perfE2EMixedCommand{
	{Name: "help", Text: perfE2EHelpCommand, GroupID: 9301, UserID: 4301, Replies: 2},
	{Name: "sign", Text: "#签到", GroupID: 9302, UserID: 4302, Replies: 1},
	{Name: "fortune", Text: "#今日运势", GroupID: 9303, UserID: 4303, Replies: 1},
}

// perfE2EMixedCommandCatalog maps a name to its fixture so a run can measure a
// pair (help+sign or help+fortune) without the two trailing commands competing
// with each other. The pair keeps each command's own group and user, so the
// per-command timings stay comparable across runs.
var perfE2EMixedCommandCatalog = map[string]perfE2EMixedCommand{
	"help":    perfE2EMixedCommands[0],
	"sign":    perfE2EMixedCommands[1],
	"fortune": perfE2EMixedCommands[2],
}

func perfE2EMixedSelection(raw string) ([]perfE2EMixedCommand, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return perfE2EMixedCommands, nil
	}
	selected := make([]perfE2EMixedCommand, 0, len(perfE2EMixedCommands))
	seen := make(map[string]struct{}, len(perfE2EMixedCommands))
	for _, name := range strings.Split(raw, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		command, ok := perfE2EMixedCommandCatalog[name]
		if !ok {
			return nil, fmt.Errorf("mixed command %q is not help, sign or fortune", name)
		}
		if _, duplicate := seen[name]; duplicate {
			return nil, fmt.Errorf("mixed command %q listed twice", name)
		}
		seen[name] = struct{}{}
		selected = append(selected, command)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("mixed command list is empty")
	}
	return selected, nil
}

func runPerfE2EMixed(t *testing.T, probe *perfE2EProbe, run perfE2ERunConfig) *perfE2EMixedReport {
	t.Helper()
	report := &perfE2EMixedReport{}
	commands := run.mixedCommands
	if len(commands) == 0 {
		commands = perfE2EMixedCommands
	}
	// Four independent pages per batch: help page 1, help page 2, sign and
	// fortune. A pair run drops one of the two trailing commands, so the batch
	// holds three renders. The app-side limit only has to be looser than the
	// renderer pool.
	appConfig := perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: len(commands) + 1, renderMax: 6, mixed: true, deterministic: true}
	expectedRenders := 0
	for _, command := range commands {
		expectedRenders += command.Replies
	}
	values := make(map[string][]float64)
	commandValues := make(map[string]map[string][]float64, len(commands))
	for _, command := range commands {
		commandValues[command.Name] = make(map[string][]float64)
	}
	for batchIndex := 0; batchIndex < run.batches; batchIndex++ {
		app := startPerfE2EApp(t, probe, appConfig)
		func() {
			defer app.stop(t)
			beforeMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			beforeRender := app.app.renderer.Stats()
			beforeDelivered := app.app.dispatcher.DeliveredCount()
			beforeDropped := app.app.dispatcher.DroppedCount()
			type sentEvent struct {
				start time.Time
				done  time.Time
			}
			events := make([]sentEvent, len(commands))
			batchStart := time.Time{}
			for index, command := range commands {
				// A non-zero trail delay lets help enqueue its pages before the
				// trailing commands arrive, which exercises the contention case
				// where both render slots are already held by help.
				if index > 0 && run.trailDelayMS > 0 {
					time.Sleep(time.Duration(run.trailDelayMS) * time.Millisecond)
				}
				start, done := app.session.sendEvent(t, assemblyGroupEvent(10, command.GroupID, command.UserID, command.Text))
				if batchStart.IsZero() || start.Before(batchStart) {
					batchStart = start
				}
				events[index] = sentEvent{start: start, done: done}
			}
			for index, command := range commands {
				app.session.waitForGroup(t, events[index].start, command.GroupID, command.Replies, perfE2ERequestWait)
			}
			drainAt := waitPerfE2EDrain(t, app.app)
			app.session.settle(t, perfE2ERequestWait)
			framesByCommand := make([][]*perfE2EFrame, len(commands))
			sendTimesByCommand := make([]perfE2ESendTimes, len(commands))
			for index, command := range commands {
				frames, err := app.session.collectGroupFrames(command.GroupID, events[index].start)
				if err != nil {
					t.Fatalf("mixed batch %d command %s: collect replies: %v", batchIndex, command.Name, err)
				}
				framesByCommand[index] = frames
				if err := validatePerfE2EReply(frames, perfE2EExpectation{
					GroupID: command.GroupID, UserID: command.UserID,
					Replies: command.Replies, Kind: "image", AtReplies: 1,
				}); err != nil {
					t.Fatalf("mixed batch %d command %s: %v", batchIndex, command.Name, err)
				}
				sends := app.sends.forGroupSince(command.GroupID, events[index].start)
				if len(sends) != command.Replies {
					t.Fatalf("mixed batch %d command %s: observed %d send_msg calls, want %d", batchIndex, command.Name, len(sends), command.Replies)
				}
				sendTimesByCommand[index] = summarizePerfE2ESends(t, sends)
				if command.Name == "help" {
					// Page 1 is the taller card. Frames are now sorted by read
					// time, so a wrong page order would invert the heights.
					if len(frames) != 2 || len(frames[0].Images) != 1 || len(frames[1].Images) != 1 {
						t.Fatalf("mixed batch %d help pages = %d, want two single-image pages", batchIndex, len(frames))
					}
					if frames[0].Images[0].Height <= frames[1].Images[0].Height {
						t.Fatalf("mixed batch %d help page order reversed: heights %d then %d", batchIndex,
							frames[0].Images[0].Height, frames[1].Images[0].Height)
					}
				}
			}
			afterMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			afterRender := app.app.renderer.Stats()
			afterDelivered := app.app.dispatcher.DeliveredCount()
			afterDropped := app.app.dispatcher.DroppedCount()
			delta := afterMetrics.sub(beforeMetrics)
			actualRenders := int(math.Round(delta.DurationCount))
			if actualRenders != expectedRenders {
				t.Fatalf("mixed batch %d: renderer served %d renders, want %d", batchIndex, actualRenders, expectedRenders)
			}
			if int(math.Round(delta.QueueCount)) != expectedRenders {
				t.Fatalf("mixed batch %d: queue count %.0f, want %d", batchIndex, delta.QueueCount, expectedRenders)
			}
			if int(math.Round(delta.Requests)) != expectedRenders {
				t.Fatalf("mixed batch %d: render requests %.0f, want %d", batchIndex, delta.Requests, expectedRenders)
			}
			if int(afterRender.RequestsTotal-beforeRender.RequestsTotal) != expectedRenders {
				t.Fatalf("mixed batch %d: render client calls %d, want %d", batchIndex, afterRender.RequestsTotal-beforeRender.RequestsTotal, expectedRenders)
			}
			if afterRender.FailuresTotal != beforeRender.FailuresTotal || afterRender.FallbacksTotal != beforeRender.FallbacksTotal {
				t.Fatalf("mixed batch %d: render failures/fallbacks changed", batchIndex)
			}
			if int(afterDelivered-beforeDelivered) != len(commands) || afterDropped != beforeDropped {
				t.Fatalf("mixed batch %d: delivered delta %d dropped delta %d", batchIndex, afterDelivered-beforeDelivered, afterDropped-beforeDropped)
			}
			last := batchStart
			uniqueImageSHAs := make(map[string]struct{}, expectedRenders)
			pngBytes, frameBytes, messageBytes := 0, 0, 0
			requests := make([]perfE2EConcurrencyRequest, 0, len(commands))
			for index, command := range commands {
				frames := framesByCommand[index]
				frameTimes := summarizePerfE2EFrames(frames)
				request := perfE2EConcurrencyRequest{
					Batch: batchIndex, Index: index, Command: command.Name,
					GroupID: command.GroupID, UserID: command.UserID,
					ReplyCount: len(frames), SendCount: sendTimesByCommand[index].Count,
					PageCount:    countPerfE2EImages(frames),
					EventWriteMS: float64(events[index].done.Sub(events[index].start).Nanoseconds()) / 1e6,
					FirstReplyMS: perfE2EMillisSince(frameTimes.FirstRecv, events[index].start),
					AllRepliesMS: perfE2EMillisSince(frameTimes.LastRecv, events[index].start),
					FirstAckMS:   perfE2EMillisSince(sendTimesByCommand[index].FirstAck, events[index].start),
					SendReturnMS: perfE2EMillisSince(sendTimesByCommand[index].LastReturn, events[index].start),
				}
				for _, frame := range frames {
					for _, image := range frame.Images {
						request.PNGBytes += len(image.Bytes)
						request.Width, request.Height = image.Width, image.Height
						sha := fmt.Sprintf("%x", image.SHA)
						request.ImageSHAs = append(request.ImageSHAs, sha)
						request.ImageBytes = append(request.ImageBytes, len(image.Bytes))
						request.ImageHeights = append(request.ImageHeights, image.Height)
						uniqueImageSHAs[sha] = struct{}{}
					}
					request.FrameBytes += frame.RawBytes
					request.MessageBytes += frame.MessageBytes
				}
				requests = append(requests, request)
				report.Requests = append(report.Requests, request)
				values["first_reply_ms"] = append(values["first_reply_ms"], request.FirstReplyMS)
				values["all_replies_ms"] = append(values["all_replies_ms"], request.AllRepliesMS)
				values["send_return_ms"] = append(values["send_return_ms"], request.SendReturnMS)
				perCommand := commandValues[command.Name]
				perCommand["first_reply_ms"] = append(perCommand["first_reply_ms"], request.FirstReplyMS)
				perCommand["all_replies_ms"] = append(perCommand["all_replies_ms"], request.AllRepliesMS)
				perCommand["send_return_ms"] = append(perCommand["send_return_ms"], request.SendReturnMS)
				pngBytes += request.PNGBytes
				frameBytes += request.FrameBytes
				messageBytes += request.MessageBytes
				if frameTimes.LastRecv.After(last) {
					last = frameTimes.LastRecv
				}
			}
			if len(uniqueImageSHAs) != expectedRenders {
				t.Fatalf("mixed batch %d: %d unique page images, want %d", batchIndex, len(uniqueImageSHAs), expectedRenders)
			}
			wall := float64(last.Sub(batchStart).Nanoseconds()) / 1e6
			throughput := float64(len(commands)) / (wall / 1000)
			batch := perfE2EConcurrencyBatch{
				Batch: batchIndex, Requests: len(commands), MenuMode: "mixed",
				PagesPerRequest: 0, UniquePages: len(uniqueImageSHAs),
				ExpectedRendersMin: expectedRenders, ExpectedRendersMax: expectedRenders,
				RenderCallsPerReq: float64(actualRenders) / float64(len(commands)),
				WallMS:            wall,
				DrainMS:           float64(drainAt.Sub(batchStart).Nanoseconds()) / 1e6,
				ThroughputRPS:     throughput,
				RenderClientCalls: actualRenders, RenderServiceCalls: actualRenders,
				RenderServiceMS: delta.DurationSum * 1000,
				RenderQueueMS:   delta.QueueSum * 1000,
				RenderExecMS:    (delta.DurationSum - delta.QueueSum) * 1000,
				Delivered:       int(afterDelivered - beforeDelivered), Dropped: int(afterDropped - beforeDropped),
				PNGBytes: pngBytes, FrameBytes: frameBytes, MessageBytes: messageBytes,
				StartedAt: batchStart.Format(time.RFC3339Nano), FinishedAt: last.Format(time.RFC3339Nano),
			}
			requestsCount := float64(len(commands))
			batch.RenderQueueMeanMS = batch.RenderQueueMS / requestsCount
			batch.RenderServiceMeanMS = batch.RenderServiceMS / requestsCount
			batch.RenderQueueLe5ms = delta.QueueLe5ms
			waiting := delta.QueueCount - delta.QueueLe5ms
			if waiting < 0 {
				waiting = 0
			}
			batch.RenderQueueWaitCnt = waiting
			if waiting > 0 {
				batch.RenderQueueWaitMean = batch.RenderQueueMS / waiting
			}
			report.Batches = append(report.Batches, batch)
			values["wall_ms"] = append(values["wall_ms"], wall)
			values["queue_mean_ms"] = append(values["queue_mean_ms"], batch.RenderQueueMeanMS)
			values["queue_waiting_mean_ms"] = append(values["queue_waiting_mean_ms"], batch.RenderQueueWaitMean)
			values["service_mean_ms"] = append(values["service_mean_ms"], batch.RenderServiceMeanMS)
			batchLog := ""
			for _, request := range requests {
				batchLog += fmt.Sprintf(" %s=%.1f/%.1fms", request.Command, request.FirstReplyMS, request.AllRepliesMS)
			}
			t.Logf("mixed batch=%d wall=%.1fms drain=%.1fms queueAll=%.1fms(n=%.0f) renders=%d%s",
				batchIndex, batch.WallMS, batch.DrainMS, batch.RenderQueueMeanMS, batch.RenderQueueWaitCnt, actualRenders, batchLog)
		}()
	}
	report.Stats = mapPerfE2EStats(values)
	for _, command := range commands {
		report.Commands = append(report.Commands, perfE2EMixedCommandStats{
			Command: command.Name, ReplyCount: command.Replies,
			Stats: mapPerfE2EStats(commandValues[command.Name]),
		})
	}
	return report
}

// ---------------------------------------------------------------------------
// Two overlapping two-page help requests plus one sign arrival.
//
// Both help events use the same menu and the same bot account, so the existing
// same-page single-flight is what keeps their cold renders at two pages; the
// sign event competes for the same renderer pool. The batch reports each
// request's own first/all reply latency, the global fake-end send order and the
// renderer queue aggregate for the whole arrival.
// ---------------------------------------------------------------------------

var perfE2EHelpPairSignCommands = []perfE2EMixedCommand{
	{Name: "help1", Text: perfE2EHelpCommand, GroupID: 9401, UserID: 4401, Replies: 2},
	{Name: "help2", Text: perfE2EHelpCommand, GroupID: 9402, UserID: 4402, Replies: 2},
	{Name: "sign", Text: "#签到", GroupID: 9403, UserID: 4403, Replies: 1},
}

func countPerfE2EAtReplies(frames []*perfE2EFrame) int {
	count := 0
	for _, frame := range frames {
		if len(frame.Message) > 0 && frame.Message[0].Type == "at" {
			count++
		}
	}
	return count
}

func runPerfE2EHelpPairSign(t *testing.T, probe *perfE2EProbe, run perfE2ERunConfig) *perfE2EMixedReport {
	t.Helper()
	report := &perfE2EMixedReport{}
	commands := perfE2EHelpPairSignCommands
	appConfig := perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: len(commands) + 2, renderMax: 6, mixed: true, deterministic: true}
	const (
		minRenders  = 3 // two distinct help pages shared by both requests + one sign page
		maxRenders  = 5 // a request that missed a flight may render one or both pages again
		uniquePages = 3
	)
	values := make(map[string][]float64)
	commandValues := make(map[string]map[string][]float64, len(commands))
	for _, command := range commands {
		commandValues[command.Name] = make(map[string][]float64)
	}
	for batchIndex := 0; batchIndex < run.batches; batchIndex++ {
		app := startPerfE2EApp(t, probe, appConfig)
		func() {
			defer app.stop(t)
			beforeMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			beforeRender := app.app.renderer.Stats()
			beforeDelivered := app.app.dispatcher.DeliveredCount()
			beforeDropped := app.app.dispatcher.DroppedCount()
			type sentEvent struct {
				start time.Time
				done  time.Time
			}
			events := make([]sentEvent, len(commands))
			batchStart := time.Time{}
			for index, command := range commands {
				start, done := app.session.sendEvent(t, assemblyGroupEvent(10, command.GroupID, command.UserID, command.Text))
				if batchStart.IsZero() || start.Before(batchStart) {
					batchStart = start
				}
				events[index] = sentEvent{start: start, done: done}
			}
			for index, command := range commands {
				app.session.waitForGroup(t, events[index].start, command.GroupID, command.Replies, perfE2ERequestWait)
			}
			drainAt := waitPerfE2EDrain(t, app.app)
			app.session.settle(t, perfE2ERequestWait)
			framesByCommand := make([][]*perfE2EFrame, len(commands))
			sendTimesByCommand := make([]perfE2ESendTimes, len(commands))
			for index, command := range commands {
				frames, err := app.session.collectGroupFrames(command.GroupID, events[index].start)
				if err != nil {
					t.Fatalf("pairsign batch %d command %s: collect replies: %v", batchIndex, command.Name, err)
				}
				framesByCommand[index] = frames
				if err := validatePerfE2EReply(frames, perfE2EExpectation{
					GroupID: command.GroupID, UserID: command.UserID,
					Replies: command.Replies, Kind: "image", AtReplies: 1,
				}); err != nil {
					t.Fatalf("pairsign batch %d command %s: %v", batchIndex, command.Name, err)
				}
				sends := app.sends.forGroupSince(command.GroupID, events[index].start)
				if len(sends) != command.Replies {
					t.Fatalf("pairsign batch %d command %s: observed %d send_msg calls, want %d", batchIndex, command.Name, len(sends), command.Replies)
				}
				sendTimesByCommand[index] = summarizePerfE2ESends(t, sends)
				if command.Replies == 2 {
					// Page 1 is the taller card. Frames are sorted by read time,
					// so a wrong page order would invert the heights.
					if len(frames) != 2 || len(frames[0].Images) != 1 || len(frames[1].Images) != 1 {
						t.Fatalf("pairsign batch %d command %s: pages = %d, want two single-image pages", batchIndex, command.Name, len(frames))
					}
					if frames[0].Images[0].Height <= frames[1].Images[0].Height {
						t.Fatalf("pairsign batch %d command %s: page order reversed: heights %d then %d", batchIndex, command.Name,
							frames[0].Images[0].Height, frames[1].Images[0].Height)
					}
				}
			}
			afterMetrics := scrapePerfE2EMetrics(t, run.renderURL)
			afterRender := app.app.renderer.Stats()
			afterDelivered := app.app.dispatcher.DeliveredCount()
			afterDropped := app.app.dispatcher.DroppedCount()
			delta := afterMetrics.sub(beforeMetrics)
			actualRenders := int(math.Round(delta.DurationCount))
			if actualRenders < minRenders || actualRenders > maxRenders {
				t.Fatalf("pairsign batch %d: renderer served %d renders, want %d..%d", batchIndex, actualRenders, minRenders, maxRenders)
			}
			if int(math.Round(delta.QueueCount)) != actualRenders {
				t.Fatalf("pairsign batch %d: queue count %.0f, want %d", batchIndex, delta.QueueCount, actualRenders)
			}
			if int(math.Round(delta.Requests)) != actualRenders {
				t.Fatalf("pairsign batch %d: render requests %.0f, want %d", batchIndex, delta.Requests, actualRenders)
			}
			if int(afterRender.RequestsTotal-beforeRender.RequestsTotal) != actualRenders {
				t.Fatalf("pairsign batch %d: render client calls %d, want %d", batchIndex, afterRender.RequestsTotal-beforeRender.RequestsTotal, actualRenders)
			}
			if afterRender.FailuresTotal != beforeRender.FailuresTotal || afterRender.FallbacksTotal != beforeRender.FallbacksTotal {
				t.Fatalf("pairsign batch %d: render failures/fallbacks changed", batchIndex)
			}
			if int(afterDelivered-beforeDelivered) != len(commands) || afterDropped != beforeDropped {
				t.Fatalf("pairsign batch %d: delivered delta %d dropped delta %d", batchIndex, afterDelivered-beforeDelivered, afterDropped-beforeDropped)
			}
			last := batchStart
			uniqueImageSHAs := make(map[string]struct{}, uniquePages)
			pngBytes, frameBytes, messageBytes := 0, 0, 0
			requests := make([]perfE2EConcurrencyRequest, 0, len(commands))
			for index, command := range commands {
				frames := framesByCommand[index]
				frameTimes := summarizePerfE2EFrames(frames)
				request := perfE2EConcurrencyRequest{
					Batch: batchIndex, Index: index, Command: command.Name,
					GroupID: command.GroupID, UserID: command.UserID,
					ReplyCount: len(frames), SendCount: sendTimesByCommand[index].Count,
					PageCount:    countPerfE2EImages(frames),
					AtCount:      countPerfE2EAtReplies(frames),
					EventWriteMS: float64(events[index].done.Sub(events[index].start).Nanoseconds()) / 1e6,
					FirstReplyMS: perfE2EMillisSince(frameTimes.FirstRecv, events[index].start),
					AllRepliesMS: perfE2EMillisSince(frameTimes.LastRecv, events[index].start),
					FirstAckMS:   perfE2EMillisSince(sendTimesByCommand[index].FirstAck, events[index].start),
					SendReturnMS: perfE2EMillisSince(sendTimesByCommand[index].LastReturn, events[index].start),
				}
				for _, frame := range frames {
					for _, image := range frame.Images {
						request.PNGBytes += len(image.Bytes)
						request.Width, request.Height = image.Width, image.Height
						sha := fmt.Sprintf("%x", image.SHA)
						request.ImageSHAs = append(request.ImageSHAs, sha)
						request.ImageBytes = append(request.ImageBytes, len(image.Bytes))
						request.ImageHeights = append(request.ImageHeights, image.Height)
						uniqueImageSHAs[sha] = struct{}{}
					}
					request.FrameBytes += frame.RawBytes
					request.MessageBytes += frame.MessageBytes
				}
				requests = append(requests, request)
				report.Requests = append(report.Requests, request)
				values["first_reply_ms"] = append(values["first_reply_ms"], request.FirstReplyMS)
				values["all_replies_ms"] = append(values["all_replies_ms"], request.AllRepliesMS)
				values["send_return_ms"] = append(values["send_return_ms"], request.SendReturnMS)
				perCommand := commandValues[command.Name]
				perCommand["first_reply_ms"] = append(perCommand["first_reply_ms"], request.FirstReplyMS)
				perCommand["all_replies_ms"] = append(perCommand["all_replies_ms"], request.AllRepliesMS)
				perCommand["send_return_ms"] = append(perCommand["send_return_ms"], request.SendReturnMS)
				pngBytes += request.PNGBytes
				frameBytes += request.FrameBytes
				messageBytes += request.MessageBytes
				if frameTimes.LastRecv.After(last) {
					last = frameTimes.LastRecv
				}
			}
			if len(uniqueImageSHAs) != uniquePages {
				t.Fatalf("pairsign batch %d: %d unique page images, want %d", batchIndex, len(uniqueImageSHAs), uniquePages)
			}
			if batchIndex == 0 {
				var firstImages [][]byte
				for _, frames := range framesByCommand {
					for _, frame := range frames {
						for _, image := range frame.Images {
							firstImages = append(firstImages, image.Bytes)
						}
					}
				}
				report.Images = savePerfE2EImages(t, run.evidenceDir, run.label, "pairsign", firstImages)
			}
			// Record the global send order of this batch; per-group counters make
			// "<group>#<n>" unambiguous even though two requests share a menu.
			report.SendOrder = report.SendOrder[:0]
			perGroupOrder := make(map[int64]int, len(commands))
			for _, observation := range app.sends.allSince(batchStart) {
				perGroupOrder[observation.GroupID]++
				report.SendOrder = append(report.SendOrder, fmt.Sprintf("%d#%d", observation.GroupID, perGroupOrder[observation.GroupID]))
			}
			wall := float64(last.Sub(batchStart).Nanoseconds()) / 1e6
			throughput := float64(len(commands)) / (wall / 1000)
			batch := perfE2EConcurrencyBatch{
				Batch: batchIndex, Requests: len(commands), MenuMode: "pairsign",
				PagesPerRequest: 0, UniquePages: len(uniqueImageSHAs),
				ExpectedRendersMin: minRenders, ExpectedRendersMax: maxRenders,
				RenderCallsPerReq: float64(actualRenders) / float64(len(commands)),
				WallMS:            wall,
				DrainMS:           float64(drainAt.Sub(batchStart).Nanoseconds()) / 1e6,
				ThroughputRPS:     throughput,
				RenderClientCalls: actualRenders, RenderServiceCalls: actualRenders,
				RenderServiceMS: delta.DurationSum * 1000,
				RenderQueueMS:   delta.QueueSum * 1000,
				RenderExecMS:    (delta.DurationSum - delta.QueueSum) * 1000,
				Delivered:       int(afterDelivered - beforeDelivered), Dropped: int(afterDropped - beforeDropped),
				PNGBytes: pngBytes, FrameBytes: frameBytes, MessageBytes: messageBytes,
				StartedAt: batchStart.Format(time.RFC3339Nano), FinishedAt: last.Format(time.RFC3339Nano),
			}
			requestsCount := float64(len(commands))
			batch.RenderQueueMeanMS = batch.RenderQueueMS / requestsCount
			batch.RenderServiceMeanMS = batch.RenderServiceMS / requestsCount
			batch.RenderQueueLe5ms = delta.QueueLe5ms
			waiting := delta.QueueCount - delta.QueueLe5ms
			if waiting < 0 {
				waiting = 0
			}
			batch.RenderQueueWaitCnt = waiting
			if waiting > 0 {
				batch.RenderQueueWaitMean = batch.RenderQueueMS / waiting
			}
			report.Batches = append(report.Batches, batch)
			values["wall_ms"] = append(values["wall_ms"], wall)
			values["queue_mean_ms"] = append(values["queue_mean_ms"], batch.RenderQueueMeanMS)
			values["queue_waiting_mean_ms"] = append(values["queue_waiting_mean_ms"], batch.RenderQueueWaitMean)
			values["service_mean_ms"] = append(values["service_mean_ms"], batch.RenderServiceMeanMS)
			batchLog := ""
			for _, request := range requests {
				batchLog += fmt.Sprintf(" %s=%.1f/%.1fms(at=%d)", request.Command, request.FirstReplyMS, request.AllRepliesMS, request.AtCount)
			}
			t.Logf("pairsign batch=%d wall=%.1fms drain=%.1fms queueAll=%.1fms(n=%.0f) renders=%d range=%d..%d%s order=%s",
				batchIndex, batch.WallMS, batch.DrainMS, batch.RenderQueueMeanMS, batch.RenderQueueWaitCnt,
				actualRenders, minRenders, maxRenders, batchLog, strings.Join(report.SendOrder, ","))
		}()
	}
	report.Stats = mapPerfE2EStats(values)
	for _, command := range commands {
		report.Commands = append(report.Commands, perfE2EMixedCommandStats{
			Command: command.Name, ReplyCount: command.Replies,
			Stats: mapPerfE2EStats(commandValues[command.Name]),
		})
	}
	return report
}

// ---------------------------------------------------------------------------
// Entry point and negative control.
// ---------------------------------------------------------------------------

type perfE2ERunConfig struct {
	renderURL    string
	label        string
	samples      int
	batches      int
	sendSamples  int
	evidenceDir  string
	head         string
	browser      string
	dpr          int
	concurrency  int
	menuMode     string
	coalesce     bool
	trailDelayMS int
	// mixedCommands is the command subset a mixed run writes per batch. The
	// default set is help, sign and fortune; a pair run drops one trailing
	// command so sign and fortune never compete with each other.
	mixedCommands []perfE2EMixedCommand
}

func perfE2EEnvInt(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func perfE2EEnvBool(name string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch raw {
	case "":
		return fallback
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func TestOtonashiPerfE2E(t *testing.T) {
	outPath := strings.TrimSpace(os.Getenv(perfE2EOutEnv))
	if outPath == "" {
		t.Skip("set OTONASHI_PERF_E2E_OUT to run the opt-in end-to-end measurement")
	}
	renderURL := strings.TrimSpace(os.Getenv(perfE2ERenderURLEnv))
	if renderURL == "" {
		t.Fatal("OTONASHI_PERF_RENDER_URL is required when the measurement is enabled")
	}
	mixedCommands, err := perfE2EMixedSelection(os.Getenv(perfE2EMixedCmdsEnv))
	if err != nil {
		t.Fatalf("%s: %v", perfE2EMixedCmdsEnv, err)
	}
	run := perfE2ERunConfig{
		renderURL:     renderURL,
		label:         strings.TrimSpace(os.Getenv(perfE2ELabelEnv)),
		samples:       perfE2EEnvInt(perfE2ESamplesEnv, 10),
		batches:       perfE2EEnvInt(perfE2EBatchesEnv, 5),
		sendSamples:   perfE2EEnvInt(perfE2ESendSamplesEnv, 10),
		evidenceDir:   strings.TrimSpace(os.Getenv(perfE2EEvidenceEnv)),
		head:          strings.TrimSpace(os.Getenv(perfE2EHeadEnv)),
		browser:       strings.TrimSpace(os.Getenv(perfE2EBrowserEnv)),
		dpr:           perfE2EEnvInt(perfE2EDPREn, 2),
		concurrency:   perfE2EEnvInt(perfE2EConcurrencyEnv, 1),
		menuMode:      strings.ToLower(strings.TrimSpace(os.Getenv(perfE2EMenuModeEnv))),
		coalesce:      perfE2EEnvBool(perfE2ECoalesceEnv, false),
		trailDelayMS:  perfE2EEnvInt(perfE2EMixedTrailEnv, 0),
		mixedCommands: mixedCommands,
	}
	if run.label == "" {
		run.label = "unknown"
	}
	if run.menuMode == "" {
		run.menuMode = "distinct"
	}
	switch run.menuMode {
	case "distinct", "same", "paginated", "mixed", "pairsign":
	default:
		t.Fatalf("menu mode %q is not distinct, same, paginated, mixed or pairsign", run.menuMode)
	}
	if run.menuMode == "mixed" && run.concurrency != len(run.mixedCommands) {
		t.Fatalf("menu mode mixed needs concurrency %d, got %d", len(run.mixedCommands), run.concurrency)
	}
	if run.samples < 1 {
		t.Fatalf("samples = %d, want at least 1", run.samples)
	}
	probe := newPerfE2EProbe(t)
	report := perfE2EReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Head:        run.head, Label: run.label, RenderURL: run.renderURL, Browser: run.browser,
		DPR: run.dpr, Samples: run.samples, Concurrency: run.concurrency, Batches: run.batches,
		MenuMode: run.menuMode, Coalesce: run.coalesce,
	}
	if run.concurrency > 1 {
		report.Notes = append(report.Notes,
			fmt.Sprintf("concurrency batches use menu_mode=%s coalesce=%t; expected unique pages are asserted per mode", run.menuMode, run.coalesce))
	}
	if run.menuMode == "mixed" {
		names := make([]string, 0, len(run.mixedCommands))
		for _, command := range run.mixedCommands {
			names = append(names, command.Name)
		}
		report.Notes = append(report.Notes,
			fmt.Sprintf("mixed mode sends %s back to back; per-command latency is measured from its own event write", strings.Join(names, ", ")))
		if run.trailDelayMS > 0 {
			report.Notes = append(report.Notes,
				fmt.Sprintf("mixed mode delays the trailing commands by %dms after help to exercise render-pool contention", run.trailDelayMS))
		}
	}
	// Browser and page-pool warm-up is outside every measured interval.
	warmStart := time.Now()
	warmCfg := perfE2EAppConfig{renderURL: run.renderURL, dispatchMax: 1, renderMax: 4}
	report.WarmupMS = warmPerfE2E(t, probe, warmCfg, perfE2EExpectation{
		GroupID: perfE2EWarmGroup, UserID: perfE2EWarmUser, Replies: 1, Kind: "image", AtReplies: 1,
	})
	t.Logf("browser warm-up: %.1fms (wall %.1fms)", report.WarmupMS, float64(time.Since(warmStart).Microseconds())/1000)

	if run.menuMode == "pairsign" {
		report.Mixed = runPerfE2EHelpPairSign(t, probe, run)
	} else if run.menuMode == "mixed" {
		report.Mixed = runPerfE2EMixed(t, probe, run)
	} else if run.concurrency > 1 {
		report.Concurrent = runPerfE2EConcurrency(t, probe, run, run.concurrency)
	} else {
		scenarios := strings.TrimSpace(os.Getenv(perfE2EScenariosEnv))
		if scenarios == "" {
			scenarios = "help_first,help_hit,help_paginated,help_paginated_hit"
		}
		for _, scenario := range strings.Split(scenarios, ",") {
			name := strings.TrimSpace(scenario)
			if name == "" {
				continue
			}
			report.Scenarios = append(report.Scenarios, runPerfE2EScenario(t, probe, run, name))
		}
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatalf("create report directory: %v", err)
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("wrote %s", outPath)
}

func TestOtonashiPerfE2EVerifierRejectsMutations(t *testing.T) {
	image := assemblyRenderPNG(t)
	valid := []*perfE2EFrame{newPerfE2EImageFrame(image)}
	expectation := perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 1, Kind: "image", AtReplies: 1}
	if err := validatePerfE2EReply(valid, expectation); err != nil {
		t.Fatalf("valid recording rejected: %v", err)
	}
	if err := validatePerfE2EReply(nil, expectation); err == nil {
		t.Fatal("missing reply accepted")
	}
	wrongTarget := clonePerfE2EFrames(valid)
	wrongTarget[0].GroupID = 9002
	if err := validatePerfE2EReply(wrongTarget, expectation); err == nil {
		t.Fatal("wrong target accepted")
	}
	wrongAt := clonePerfE2EFrames(valid)
	wrongAt[0].Message[0].Data["qq"] = "4002"
	if err := validatePerfE2EReply(wrongAt, expectation); err == nil {
		t.Fatal("wrong At target accepted")
	}
	extra := append(clonePerfE2EFrames(valid), clonePerfE2EFrames(valid)...)
	if err := validatePerfE2EReply(extra, expectation); err == nil {
		t.Fatal("extra reply accepted")
	}
	wrongType := clonePerfE2EFrames(valid)
	wrongType[0].Message[1].Type = "text"
	wrongType[0].Images = nil
	if err := validatePerfE2EReply(wrongType, expectation); err == nil {
		t.Fatal("text reply accepted as image")
	}
}

func newPerfE2EImageFrame(image []byte) *perfE2EFrame {
	now := time.Now()
	return &perfE2EFrame{
		RecvAt: now, EchoAt: now, Action: "send_msg",
		MessageType: "group", GroupID: 9001,
		Message: []assemblySegment{
			{Type: "at", Data: map[string]any{"qq": "4001"}},
			{Type: "image", Data: map[string]any{"file": "base64://" + base64.StdEncoding.EncodeToString(image)}},
		},
		Images:       []perfE2EImage{{Bytes: image, Width: 4, Height: 3, SHA: sha256.Sum256(image)}},
		MessageBytes: len(image),
	}
}

// TestOtonashiPerfE2EDetectsReplyAfterFirstCollection is the deterministic
// regression for the reply-collection window: the liveness wait returns as soon
// as the expected count is visible, so a later extra reply used to be invisible
// to a validator that only looked at that early snapshot. The sample is valid at
// the early snapshot and must be rejected after the second collection.
func TestOtonashiPerfE2EDetectsReplyAfterFirstCollection(t *testing.T) {
	image := assemblyRenderPNG(t)
	expectation := perfE2EExpectation{GroupID: 9001, UserID: 4001, Replies: 1, Kind: "image", AtReplies: 1}
	since := time.Now().Add(-time.Minute)

	session := &perfE2ESession{}
	session.appendFrame(newPerfE2EImageFrame(image))

	early := session.waitForGroup(t, since, 9001, 1, time.Second)
	if len(early) != 1 {
		t.Fatalf("early collection returned %d frames, want 1", len(early))
	}
	if err := validatePerfE2EReply(early, expectation); err != nil {
		t.Fatalf("early snapshot should look valid, got %v", err)
	}

	// The extra reply appears only after the first reply was already collected.
	late := newPerfE2EImageFrame(image)
	late.RecvAt = time.Now()
	late.EchoAt = late.RecvAt
	session.appendFrame(late)

	frames, err := session.collectGroupFrames(9001, since)
	if err != nil {
		t.Fatalf("collect complete sample: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("complete sample has %d frames, want 2", len(frames))
	}
	if err := validatePerfE2EReply(frames, expectation); err == nil {
		t.Fatal("late extra reply was accepted by the post-drain validation")
	}
}

func clonePerfE2EFrames(source []*perfE2EFrame) []*perfE2EFrame {
	result := make([]*perfE2EFrame, len(source))
	for index, frame := range source {
		copyFrame := *frame
		copyFrame.Message = append([]assemblySegment(nil), frame.Message...)
		for segmentIndex := range copyFrame.Message {
			data := make(map[string]any, len(frame.Message[segmentIndex].Data))
			for key, value := range frame.Message[segmentIndex].Data {
				data[key] = value
			}
			copyFrame.Message[segmentIndex].Data = data
		}
		copyFrame.Images = append([]perfE2EImage(nil), frame.Images...)
		result[index] = &copyFrame
	}
	return result
}

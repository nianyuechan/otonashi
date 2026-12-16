package onebotv11

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

// A caller that enters call() with an already cancelled context must neither
// write a frame nor poison the shared websocket: coder/websocket closes the
// whole socket when a write context is cancelled, so the write deadline must
// follow the connection, not the caller.
func TestPreCancelledCallerDoesNotBreakSharedConnection(t *testing.T) {
	fake := newFakeOneBotServer(t, "cancel-caller-token")
	client := newTestClient(t, fake.url(), "cancel-caller-token", noopDispatcher{})
	runClient(t, client)
	waitClientReady(t, fake, client, 1)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.SendMessage(cancelled, message.Outgoing{
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("cancelled")},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SendMessage() error = %v, want context.Canceled", err)
	}
	select {
	case action := <-fake.actions:
		t.Fatalf("pre-cancelled call wrote a frame: %+v", action)
	case <-time.After(60 * time.Millisecond):
	}
	waitPendingCount(t, client, 0)

	result, err := client.SendMessage(context.Background(), message.Outgoing{
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("after cancelled")},
	})
	if err != nil {
		t.Fatalf("SendMessage() after cancelled caller error = %v", err)
	}
	if result.MessageID <= 70000 {
		t.Fatalf("missing response after cancelled caller: %+v", result)
	}
	receiveAction(t, fake)
	if got := fake.connections.Load(); got != 1 {
		t.Fatalf("connections = %d, want 1 (shared connection must survive)", got)
	}
}

// A caller whose own short timeout expires while waiting for the echo must
// get its deadline error without losing the shared connection.
func TestShortCallerTimeoutDoesNotBreakSharedConnection(t *testing.T) {
	fake := newFakeOneBotServer(t, "short-timeout-token")
	fake.suppressResponse.Store(true)
	client := newTestClient(t, fake.url(), "short-timeout-token", noopDispatcher{})
	runClient(t, client)
	waitClientReady(t, fake, client, 1)

	shortCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := client.SendMessage(shortCtx, message.Outgoing{
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("short timeout")},
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SendMessage() error = %v, want context.DeadlineExceeded", err)
	}
	receiveAction(t, fake)
	waitPendingCount(t, client, 0)

	fake.suppressResponse.Store(false)
	result, err := client.SendMessage(context.Background(), message.Outgoing{
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("after short timeout")},
	})
	if err != nil {
		t.Fatalf("SendMessage() after short timeout error = %v", err)
	}
	if result.MessageID <= 70000 {
		t.Fatalf("missing response after short timeout: %+v", result)
	}
	receiveAction(t, fake)
	if got := fake.connections.Load(); got != 1 {
		t.Fatalf("connections = %d, want 1 (shared connection must survive)", got)
	}
}

// detach() for a socket that has already been replaced must only close that
// stale socket; it must not clear the active connection or fail the pending
// echoes that belong to it.
func TestDetachWithStaleConnKeepsActivePending(t *testing.T) {
	hold := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		<-hold
	}))
	defer server.Close()
	defer close(hold)

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connA, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial connA: %v", err)
	}
	defer connA.CloseNow()
	connB, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial connB: %v", err)
	}
	defer connB.CloseNow()

	client := &Client{
		opts:    Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		pending: make(map[string]chan responseResult),
	}
	client.conn = connB
	wantCh := make(chan responseResult, 1)
	client.pending["echo-stale"] = wantCh

	client.detach(connA)

	client.mu.Lock()
	active := client.conn
	pendingLen := len(client.pending)
	client.mu.Unlock()
	if active != connB {
		t.Fatal("detach(stale) cleared the active connection")
	}
	if pendingLen != 1 {
		t.Fatalf("detach(stale) reset pending map: len = %d, want 1", pendingLen)
	}
	select {
	case got := <-wantCh:
		t.Fatalf("detach(stale) failed the active pending echo: %+v", got)
	default:
	}

	// The active detach still drains pending callers with ErrConnectionClosed.
	client.detach(connB)
	select {
	case got := <-wantCh:
		if !errors.Is(got.err, ErrConnectionClosed) {
			t.Fatalf("active detach result = %+v, want ErrConnectionClosed", got)
		}
	case <-time.After(time.Second):
		t.Fatal("active detach did not fail the pending echo")
	}
	client.mu.Lock()
	remaining := client.conn
	client.mu.Unlock()
	if remaining != nil {
		t.Fatal("active detach did not clear the connection")
	}
}

func TestValidBearerIsCaseInsensitiveForScheme(t *testing.T) {
	const token = "reverse-secret"
	cases := []struct {
		header string
		want   bool
	}{
		{"Bearer reverse-secret", true},
		{"bearer reverse-secret", true},
		{"BEARER reverse-secret", true},
		{"BeArEr reverse-secret", true},
		{"Bearer  reverse-secret  ", true},
		{"Bearer reverse-SECRET", false},
		{"Bearer wrong", false},
		{"BearerX reverse-secret", false},
		{"Basic reverse-secret", false},
		{"Bearer ", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := validBearer(tc.header, token); got != tc.want {
			t.Errorf("validBearer(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestReverseServerAcceptsLowercaseBearerScheme(t *testing.T) {
	accepted := make(chan int64, 1)
	server, err := NewReverseServer(ReverseOptions{
		Listen: "127.0.0.1:0", Path: "/onebot/v11/ws", AccessToken: "case-secret",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Accept: func(ctx context.Context, conn *websocket.Conn, selfID int64) error {
			accepted <- selfID
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					return nil
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	addr := waitReverseAddr(t, server)

	header := http.Header{
		"Authorization": []string{"bearer case-secret"},
		"X-Self-ID":     []string{"30001"},
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/onebot/v11/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		cancel()
		t.Fatalf("lowercase bearer dial error = %v", err)
	}
	select {
	case selfID := <-accepted:
		if selfID != 30001 {
			t.Fatalf("accepted self_id = %d", selfID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lowercase bearer handshake was not accepted")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reverse server Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reverse server did not stop")
	}
	_ = conn.Close(websocket.StatusNormalClosure, "test done")
}

// Concurrent handshakes must never push the registry past
// MaxReverseConnections: the cap has to hold across the upgrade window, not
// only at the pre-Accept check.
func TestReverseServerEnforcesConnectionCapConcurrently(t *testing.T) {
	release := make(chan struct{})
	var accepted atomic.Int64
	server, err := NewReverseServer(ReverseOptions{
		Listen: "127.0.0.1:0", Path: "/onebot/v11/ws", AccessToken: "cap-secret",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Accept: func(ctx context.Context, conn *websocket.Conn, selfID int64) error {
			accepted.Add(1)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	addr := waitReverseAddr(t, server)

	const attempts = MaxReverseConnections + 8
	var wg sync.WaitGroup
	conns := make(chan *websocket.Conn, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			header := http.Header{
				"Authorization": []string{"Bearer cap-secret"},
				"X-Self-ID":     []string{strconv.Itoa(40000 + i)},
			}
			dialCtx, dialCancel := context.WithTimeout(ctx, 3*time.Second)
			defer dialCancel()
			conn, _, err := websocket.Dial(dialCtx, "ws://"+addr+"/onebot/v11/ws", &websocket.DialOptions{HTTPHeader: header})
			if err == nil {
				conns <- conn
			}
		}(i)
	}
	wg.Wait()
	close(conns)

	deadline := time.Now().Add(2 * time.Second)
	var live int
	for {
		server.mu.Lock()
		live = len(server.conns)
		server.mu.Unlock()
		if live >= MaxReverseConnections || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if live == 0 {
		t.Fatal("no reverse connection was accepted")
	}
	if live > MaxReverseConnections {
		t.Fatalf("reverse connections = %d, want <= %d", live, MaxReverseConnections)
	}
	if got := accepted.Load(); got > int64(MaxReverseConnections) {
		t.Fatalf("accept callbacks = %d, want <= %d", got, MaxReverseConnections)
	}

	close(release)
	for conn := range conns {
		conn.CloseNow()
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reverse server Run() error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reverse server did not stop")
	}
}

type capturedLog struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type logCapture struct {
	mu      sync.Mutex
	records []capturedLog
}

func (l *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (l *logCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	l.mu.Lock()
	l.records = append(l.records, capturedLog{level: r.Level, msg: r.Message, attrs: attrs})
	l.mu.Unlock()
	return nil
}

func (l *logCapture) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logCapture) WithGroup(string) slog.Handler      { return l }

func (l *logCapture) find(msg string) (capturedLog, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, record := range l.records {
		if record.msg == msg {
			return record, true
		}
	}
	return capturedLog{}, false
}

func TestConnectionStatePanicLogsStack(t *testing.T) {
	logs := &logCapture{}
	client := &Client{opts: Options{
		Logger:            slog.New(logs),
		OnConnectionState: func(bool) { panic("observer boom") },
	}}
	client.notifyConnectionState(true)

	record, ok := logs.find("OneBot connection-state observer panicked")
	if !ok {
		t.Fatal("observer panic was not logged")
	}
	stack, _ := record.attrs["stack"].(string)
	if !strings.Contains(stack, "goroutine ") {
		t.Fatalf("stack attr = %q, want a goroutine trace", stack)
	}
	if got := record.attrs["panic"]; got != "observer boom" {
		t.Fatalf("panic attr = %v, want observer boom", got)
	}
}

type panickingDispatcher struct{}

func (panickingDispatcher) Dispatch(context.Context, *event.Event) { panic("dispatcher boom") }

func TestFrameHandlingPanicLogsStack(t *testing.T) {
	logs := &logCapture{}
	client := &Client{
		opts:    Options{Logger: slog.New(logs), Handler: panickingDispatcher{}},
		pending: make(map[string]chan responseResult),
	}
	frame := []byte(`{"post_type":"message","message_type":"private","self_id":10002,"user_id":20002,"message_id":1,"message":[{"type":"text","data":{"text":"hi"}}]}`)
	client.handleFrame(context.Background(), frame)

	record, ok := logs.find("OneBot frame handling panicked")
	if !ok {
		t.Fatal("frame handling panic was not logged")
	}
	stack, _ := record.attrs["stack"].(string)
	if !strings.Contains(stack, "goroutine ") {
		t.Fatalf("stack attr = %q, want a goroutine trace", stack)
	}
	if got := record.attrs["panic"]; got != "dispatcher boom" {
		t.Fatalf("panic attr = %v, want dispatcher boom", got)
	}
}

func TestJitteredDelayStaysWithinBounds(t *testing.T) {
	const delay, max = 80 * time.Millisecond, 80 * time.Millisecond
	lower := delay - delay/4
	for i := 0; i < 200; i++ {
		got := jitteredDelay(delay, max)
		if got < lower || got > max {
			t.Fatalf("jitteredDelay(%v, %v) = %v, want within [%v, %v]", delay, max, got, lower, max)
		}
	}
	if got := jitteredDelay(0, max); got != 0 {
		t.Fatalf("jitteredDelay(0, %v) = %v, want 0", max, got)
	}
	if got := jitteredDelay(2*time.Second, 80*time.Millisecond); got != 80*time.Millisecond {
		t.Fatalf("jitteredDelay above max = %v, want cap 80ms", got)
	}
	if got := jitteredDelay(time.Nanosecond, time.Second); got != time.Nanosecond {
		t.Fatalf("tiny delay = %v, want unchanged", got)
	}
}

// A plain socket write failure (closed peer) must keep the wrapped write error
// instead of being misreported as a context cancellation: writeCtx.Err() has
// to be sampled before writeCancel() runs.
func TestWriteFailureOnClosedSocketKeepsWriteError(t *testing.T) {
	fake := newFakeOneBotServer(t, "write-error-token")
	client := newTestClient(t, fake.url(), "write-error-token", noopDispatcher{})

	dialCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, fake.url(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer write-error-token"}},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.CloseNow()

	client.mu.Lock()
	client.conn = conn
	client.mu.Unlock()

	_, err = client.SendMessage(context.Background(), message.Outgoing{
		MessageType: "private",
		UserID:      1001,
		Message:     []message.Segment{message.Text("closed")},
	})
	if err == nil {
		t.Fatal("SendMessage() on a closed socket succeeded")
	}
	if !strings.Contains(err.Error(), "write ") {
		t.Fatalf("error = %v, want wrapped write error", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, plain write failure must not be reported as context.Canceled", err)
	}
}

package loadgen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func testWebsocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		accepted <- conn
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	select {
	case srv := <-accepted:
		return client, srv
	case <-time.After(3 * time.Second):
		client.CloseNow()
		t.Fatal("websocket server accepted no connection")
		return nil, nil
	}
}

type delayedWriteBody struct {
	io.ReadWriteCloser
	delay time.Duration
}

func (b *delayedWriteBody) Write(p []byte) (int, error) {
	n, err := b.ReadWriteCloser.Write(p)
	if err == nil && b.delay > 0 {
		time.Sleep(b.delay)
	}
	return n, err
}

type delayedWriteTransport struct {
	base  http.RoundTripper
	delay time.Duration
}

func (t *delayedWriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if rwc, ok := response.Body.(io.ReadWriteCloser); ok {
		response.Body = &delayedWriteBody{ReadWriteCloser: rwc, delay: t.delay}
	}
	return response, nil
}

func newFastReplyServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, data, readErr := conn.Read(context.Background())
			if readErr != nil {
				return
			}
			var event struct {
				RawMessage string `json:"raw_message"`
			}
			if json.Unmarshal(data, &event) != nil || !strings.HasPrefix(event.RawMessage, "bench ") {
				continue
			}
			seq, parseErr := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(event.RawMessage, "bench ")), 10, 64)
			if parseErr != nil || seq <= 0 {
				continue
			}
			action, _ := json.Marshal(map[string]any{
				"action": "send_msg",
				"params": map[string]any{
					"message": []any{map[string]any{
						"type": "text",
						"data": map[string]any{"text": "[bench] " + strconv.FormatInt(seq, 10)},
					}},
				},
				"echo": "reply-" + strconv.FormatInt(seq, 10),
			})
			if writeErr := conn.Write(context.Background(), websocket.MessageText, action); writeErr != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func dialDelayedWrite(t *testing.T, wsURL string, delay time.Duration) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	client, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &delayedWriteTransport{base: transport, delay: delay}},
	})
	if err != nil {
		t.Fatalf("dial delayed websocket: %v", err)
	}
	return client
}

func waitForAllReplies(t *testing.T, session *session, wantEvents int) []EventRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		events := session.eventRecords()
		allReplied := len(events) == wantEvents
		if allReplied {
			for _, event := range events {
				if event.Seq > 0 && event.ReplyNS == 0 {
					allReplied = false
					break
				}
			}
		}
		if allReplied {
			return events
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d events/replies: %+v", wantEvents, events)
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestClosedLoopFastReplyMatchedBeforeWriteReturns(t *testing.T) {
	wsURL := newFastReplyServer(t)
	cfg := Config{Mode: ModeClient, MessageType: "private", SelfID: 10001, UserID: 20002}
	conn := dialDelayedWrite(t, wsURL, 25*time.Millisecond)
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := newSession(cfg, conn, quietLogger())
	session.startRead(ctx, conn)

	const count = 8
	for index := 0; index < count; index++ {
		seq := int64(index + 1)
		spec := messageSpec{Seq: seq, Text: fmt.Sprintf("bench %d", seq)}
		if err := session.push(ctx, spec, index); err != nil {
			t.Fatalf("push %d: %v", index, err)
		}
	}
	events := waitForAllReplies(t, session, count)
	actionCount, actionErrors, _ := session.counters()
	summary := BuildSummary(events, nil, float64(actionCount), float64(actionErrors), 0, len(events), 0, nil)
	if summary.MissingReplies != 0 || summary.PairedReplies != count {
		t.Fatalf("summary paired=%d missing=%d, want %d/0", summary.PairedReplies, summary.MissingReplies, count)
	}
	if summary.ActionErrors != 0 {
		t.Fatalf("action errors = %d, want 0", summary.ActionErrors)
	}
	for _, event := range events {
		if event.LatencyMS < 0 {
			t.Fatalf("negative latency: %+v", event)
		}
	}
}

func TestBurstPreRegistersBeforeWrite(t *testing.T) {
	wsURL := newFastReplyServer(t)
	cfg := Config{
		Mode: ModeClient, MessageType: "private", SelfID: 10001, UserID: 20002,
		Workload: WorkloadReply, Kind: KindBurst, Count: 16,
	}
	conn := dialDelayedWrite(t, wsURL, 10*time.Millisecond)
	defer conn.CloseNow()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := newSession(cfg, conn, quietLogger())
	session.startRead(ctx, conn)

	stats, err := runBurst(ctx, cfg, session, quietLogger())
	if err != nil {
		t.Fatalf("runBurst: %v", err)
	}
	if stats.PlannedCount != cfg.Count {
		t.Fatalf("planned = %d, want %d", stats.PlannedCount, cfg.Count)
	}
	events := waitForAllReplies(t, session, cfg.Count)
	actionCount, actionErrors, _ := session.counters()
	summary := BuildSummary(events, nil, float64(actionCount), float64(actionErrors), stats.WindowMS, len(events), 0, nil)
	if summary.MissingReplies != 0 {
		t.Fatalf("summary missing_replies = %d, want 0 (events=%+v)", summary.MissingReplies, events)
	}
	if summary.ActionErrors != 0 {
		t.Fatalf("action errors = %d, want 0", summary.ActionErrors)
	}
	for _, event := range events {
		if event.LatencyMS < 0 {
			t.Fatalf("negative latency: %+v", event)
		}
	}
}

func TestPushWithRecoveryRollsBackFailedSlotAndRetriesOnce(t *testing.T) {
	closedClient, closedServer := testWebsocketPair(t)
	closedClient.CloseNow()
	closedServer.CloseNow()
	live, livePeer := testWebsocketPair(t)
	defer live.CloseNow()
	defer livePeer.CloseNow()

	cfg := Config{Mode: ModeServer, MessageType: "private", SelfID: 10001, UserID: 20002}
	session := newSession(cfg, closedClient, quietLogger())
	session.listener = &listener{accepted: make(chan *websocket.Conn, 1)}
	session.listener.accepted <- live

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := messageSpec{Seq: 7, Text: "bench 7"}
	used := 0
	if err := pushWithRecovery(ctx, session, spec, 0, quietLogger(), &used); err != nil {
		t.Fatalf("pushWithRecovery: %v", err)
	}
	events := session.eventRecords()
	if len(events) != 1 {
		t.Fatalf("event records = %d (%+v), want 1 after failed-slot rollback and retry", len(events), events)
	}
	if events[0].Seq != spec.Seq || events[0].Index != 0 {
		t.Fatalf("retried event = %+v, want seq %d at index 0", events[0], spec.Seq)
	}
	if used != 1 {
		t.Fatalf("reconnect attempts = %d, want 1", used)
	}
	session.mu.Lock()
	sentIndex := len(session.sentIndex)
	sentAt := len(session.sentAt)
	session.mu.Unlock()
	if sentIndex != 1 || sentAt != 1 {
		t.Fatalf("pairing maps after retry: sentIndex=%d sentAt=%d, want 1/1", sentIndex, sentAt)
	}
}

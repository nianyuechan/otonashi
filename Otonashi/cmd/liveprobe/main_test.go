package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	testToken     = "liveprobe-test-token"
	testSelfID    = int64(200001)
	testPrivateID = int64(100001)
	testGroupID   = int64(900001)
	loginEcho     = "liveprobe-get_login_info"
	statusEcho    = "liveprobe-get_status"
)

// liveEnv returns the allowlist environment used by non-allowlist tests;
// overrides lets a test blank a key (simulating an unset variable) or inject an
// invalid value. Every call gets its own map so tests stay independent.
func liveEnv(overrides map[string]string) func(string) string {
	values := map[string]string{
		"SNOWLUMA_TOKEN": testToken,
		envSelfID:        strconv.FormatInt(testSelfID, 10),
		envPrivate:       strconv.FormatInt(testPrivateID, 10),
		envGroup:         strconv.FormatInt(testGroupID, 10),
	}
	for key, value := range overrides {
		values[key] = value
	}
	return func(key string) string { return values[key] }
}

func liveArgs() []string {
	return []string{
		"-enable-live-send",
		"-private", strconv.FormatInt(testPrivateID, 10),
		"-group", strconv.FormatInt(testGroupID, 10),
	}
}

// ---------------------------------------------------------------------------
// prepare: explicit enable, positive environment allowlist, exact flag match,
// and token.
// ---------------------------------------------------------------------------

func TestPrepareRequiresExplicitEnable(t *testing.T) {
	if _, err := prepare([]string{"-private", "100001", "-group", "900001"}, liveEnv(nil)); err == nil {
		t.Fatal("prepare accepted a run without -enable-live-send")
	}
}

func TestPrepareRequiresPositiveAllowlist(t *testing.T) {
	for name, overrides := range map[string]map[string]string{
		"missing self":      {envSelfID: ""},
		"missing private":   {envPrivate: ""},
		"missing group":     {envGroup: ""},
		"zero self":         {envSelfID: "0"},
		"negative private":  {envPrivate: "-1"},
		"non-numeric group": {envGroup: "group"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := prepare(liveArgs(), liveEnv(overrides)); err == nil {
				t.Fatalf("prepare accepted allowlist %v", overrides)
			}
		})
	}
}

func TestPrepareRejectsFlagsThatDifferFromAllowlist(t *testing.T) {
	for name, args := range map[string][]string{
		"other private": {"-enable-live-send", "-private", "123456", "-group", "900001"},
		"other group":   {"-enable-live-send", "-private", "100001", "-group", "123456"},
		"zero private":  {"-enable-live-send", "-group", "900001"},
		"zero group":    {"-enable-live-send", "-private", "100001"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := prepare(args, liveEnv(nil)); err == nil {
				t.Fatalf("prepare accepted %v", args)
			}
		})
	}
}

func TestPrepareRequiresToken(t *testing.T) {
	if _, err := prepare(liveArgs(), liveEnv(map[string]string{"SNOWLUMA_TOKEN": "  "})); err == nil ||
		!strings.Contains(err.Error(), "SNOWLUMA_TOKEN") {
		t.Fatalf("prepare error = %v, want a missing token error", err)
	}
}

func TestPrepareAcceptsConfiguredAllowlist(t *testing.T) {
	options, err := prepare(liveArgs(), liveEnv(nil))
	if err != nil {
		t.Fatalf("prepare rejected the configured allowlist: %v", err)
	}
	if options.selfID != testSelfID || options.private != testPrivateID || options.group != testGroupID {
		t.Fatalf("prepare returned self/private/group %d/%d/%d, want %d/%d/%d",
			options.selfID, options.private, options.group, testSelfID, testPrivateID, testGroupID)
	}
}

// ---------------------------------------------------------------------------
// Local fake SnowLuma: the real run/call path is exercised end to end.
// ---------------------------------------------------------------------------

type fakeRequest struct {
	Action string         `json:"action"`
	Echo   string         `json:"echo"`
	Params map[string]any `json:"params"`
}

// fakeLuma serves one websocket endpoint and records every action. The handler
// receives the request echo and the 1-based send ordinal, and returns the
// frames to write: an empty frame list intentionally leaves the request
// unanswered so a timeout path can be observed.
type fakeLuma struct {
	server  *httptest.Server
	handler func(action, echo string, sendIndex int) [][]byte

	mu        sync.Mutex
	actions   []string
	sendCount int
}

func newFakeLuma(t *testing.T, handler func(action, echo string, sendIndex int) [][]byte) *fakeLuma {
	t.Helper()
	luma := &fakeLuma{handler: handler}
	luma.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var writeMu sync.Mutex
		for {
			_, payload, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			var request fakeRequest
			if err := json.Unmarshal(payload, &request); err != nil {
				return
			}
			luma.mu.Lock()
			luma.actions = append(luma.actions, request.Action)
			sendIndex := 0
			switch request.Action {
			case "send_private_msg", "send_group_msg":
				luma.sendCount++
				sendIndex = luma.sendCount
			}
			luma.mu.Unlock()
			frames := luma.handler(request.Action, request.Echo, sendIndex)
			writeMu.Lock()
			for _, frame := range frames {
				if err := conn.Write(context.Background(), websocket.MessageText, frame); err != nil {
					writeMu.Unlock()
					return
				}
			}
			writeMu.Unlock()
		}
	}))
	t.Cleanup(luma.server.Close)
	return luma
}

func (f *fakeLuma) endpoint() string {
	return "ws" + strings.TrimPrefix(f.server.URL, "http")
}

func (f *fakeLuma) sends() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCount
}

func (f *fakeLuma) calledActions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.actions...)
}

type testSendEvidence struct {
	Action      string `json:"action"`
	MessageType string `json:"message_type"`
	Target      int64  `json:"target"`
	Echo        string `json:"echo"`
	Retcode     *int64 `json:"retcode"`
	MessageID   *int64 `json:"message_id"`
	Receipt     string `json:"receipt"`
	At          string `json:"at"`
}

type testReport struct {
	BotID  int64              `json:"bot_id"`
	Online bool               `json:"online"`
	Sends  []testSendEvidence `json:"sends"`
}

type probeOutcome struct {
	code     int
	report   testReport
	evidence string
	stderr   string
	stdout   string
}

func (f *fakeLuma) run(t *testing.T) probeOutcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code := run(ctx, liveArgs(), liveEnv(nil), &stdout, &stderr, f.endpoint())
	outcome := probeOutcome{code: code, stderr: stderr.String(), stdout: stdout.String()}
	outcome.evidence = strings.TrimSpace(stdout.String() + "\n" + stderr.String())
	if strings.TrimSpace(stdout.String()) != "" {
		if err := json.Unmarshal(stdout.Bytes(), &outcome.report); err != nil {
			t.Fatalf("stdout is not the evidence JSON: %v\n%s", err, stdout.String())
		}
	}
	return outcome
}

// ---------------------------------------------------------------------------
// Frame builders.
// ---------------------------------------------------------------------------

func mustJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func replyFrame(echo string, retcode any, data any) []byte {
	return mustJSON(map[string]any{"status": "ok", "retcode": retcode, "data": data, "echo": echo})
}

func frameWithoutRetcode(echo string, data any) []byte {
	return mustJSON(map[string]any{"status": "ok", "data": data, "echo": echo})
}

func frameWithoutData(echo string, retcode any) []byte {
	return mustJSON(map[string]any{"status": "ok", "retcode": retcode, "echo": echo})
}

func okLoginFrame(echo string) []byte {
	return replyFrame(echo, 0, map[string]any{"user_id": testSelfID, "nickname": "local-fake"})
}

func okStatusFrame(echo string) []byte {
	return replyFrame(echo, 0, map[string]any{"online": true, "good": true})
}

func handlerWith(login, status []byte, sends func(echo string, sendIndex int) []byte) func(string, string, int) [][]byte {
	return func(action, echo string, sendIndex int) [][]byte {
		switch action {
		case "get_login_info":
			return [][]byte{login}
		case "get_status":
			return [][]byte{status}
		case "send_private_msg", "send_group_msg":
			return [][]byte{sends(echo, sendIndex)}
		default:
			return [][]byte{replyFrame(echo, 1404, nil)}
		}
	}
}

// ---------------------------------------------------------------------------
// Success and missing-receipt cases.
// ---------------------------------------------------------------------------

func TestRunSuccessWithNegativeMessageIDs(t *testing.T) {
	luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
		ids := map[int]int64{1: -9051270, 2: -42}
		return replyFrame(echo, 0, map[string]any{"message_id": ids[sendIndex]})
	}))
	outcome := luma.run(t)
	if outcome.code != 0 {
		t.Fatalf("exit = %d, want 0; evidence:\n%s", outcome.code, outcome.evidence)
	}
	if luma.sends() != 2 {
		t.Fatalf("send calls = %d, want 2", luma.sends())
	}
	if len(outcome.report.Sends) != 2 {
		t.Fatalf("send evidence = %d entries, want 2", len(outcome.report.Sends))
	}
	for index, want := range []struct {
		action string
		id     int64
	}{
		{"send_private_msg", -9051270},
		{"send_group_msg", -42},
	} {
		got := outcome.report.Sends[index]
		if got.Action != want.action || got.Receipt != "confirmed" || got.MessageID == nil || *got.MessageID != want.id {
			t.Fatalf("send #%d evidence = %+v, want action %s receipt confirmed message_id %d",
				index+1, got, want.action, want.id)
		}
		if got.Retcode == nil || *got.Retcode != 0 {
			t.Fatalf("send #%d retcode = %v, want 0", index+1, got.Retcode)
		}
	}
	if !outcome.report.Online || outcome.report.BotID != testSelfID {
		t.Fatalf("report identity = bot %d online %v, want %d/true",
			outcome.report.BotID, outcome.report.Online, testSelfID)
	}
}

func TestRunMissingMessageIDIsIncompleteAndNotRetried(t *testing.T) {
	cases := []struct {
		name string
		data any
	}{
		{"missing", map[string]any{}},
		{"null", map[string]any{"message_id": nil}},
		{"string", map[string]any{"message_id": "12345"}},
		{"fractional", map[string]any{"message_id": 12345.5}},
		{"fractional-zero", map[string]any{"message_id": json.RawMessage("12345.0")}},
		{"exponent", map[string]any{"message_id": json.RawMessage("1e3")}},
		{"overflow-high", map[string]any{"message_id": json.RawMessage("9223372036854775808")}},
		{"overflow-low", map[string]any{"message_id": json.RawMessage("-9223372036854775809")}},
		{"data null", nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
				if sendIndex == 1 {
					return replyFrame(echo, 0, testCase.data)
				}
				return replyFrame(echo, 0, map[string]any{"message_id": 4242})
			}))
			outcome := luma.run(t)
			if outcome.code == 0 {
				t.Fatalf("exit = 0, want non-zero for an incomplete receipt; evidence:\n%s", outcome.evidence)
			}
			if luma.sends() != 2 {
				t.Fatalf("send calls = %d, want exactly 2 (no automatic retry)", luma.sends())
			}
			if len(outcome.report.Sends) != 2 {
				t.Fatalf("send evidence = %d entries, want 2", len(outcome.report.Sends))
			}
			first, second := outcome.report.Sends[0], outcome.report.Sends[1]
			if first.Receipt != "incomplete" {
				t.Fatalf("first receipt = %q, want incomplete", first.Receipt)
			}
			if first.Retcode == nil || *first.Retcode != 0 {
				t.Fatalf("first retcode = %v, want 0", first.Retcode)
			}
			if first.MessageID != nil {
				t.Fatalf("first message_id = %d, want absent instead of a fabricated zero", *first.MessageID)
			}
			if second.Receipt != "confirmed" || second.MessageID == nil || *second.MessageID != 4242 {
				t.Fatalf("second evidence = %+v, want confirmed message_id 4242", second)
			}
			if !strings.Contains(outcome.stderr, "message_id") || !strings.Contains(outcome.stderr, "不重试") {
				t.Fatalf("stderr does not report the incomplete receipt and no-retry rule:\n%s", outcome.stderr)
			}
		})
	}
}

func TestRunMessageIDIntegerBoundaries(t *testing.T) {
	luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
		if sendIndex == 1 {
			return replyFrame(echo, 0, map[string]any{"message_id": json.RawMessage("9223372036854775807")})
		}
		return replyFrame(echo, 0, map[string]any{"message_id": json.RawMessage("-9223372036854775808")})
	}))
	outcome := luma.run(t)
	if outcome.code != 0 {
		t.Fatalf("exit = %d, want 0 for exact int64 boundaries; evidence:\n%s", outcome.code, outcome.evidence)
	}
	if luma.sends() != 2 {
		t.Fatalf("send calls = %d, want 2", luma.sends())
	}
	first, second := outcome.report.Sends[0], outcome.report.Sends[1]
	if first.MessageID == nil || *first.MessageID != 9223372036854775807 {
		t.Fatalf("max message_id = %v, want 9223372036854775807", first.MessageID)
	}
	if second.MessageID == nil || *second.MessageID != -9223372036854775808 {
		t.Fatalf("min message_id = %v, want -9223372036854775808", second.MessageID)
	}
}

// ---------------------------------------------------------------------------
// Preflight: failed identity/status evidence must leave send calls at zero.
// ---------------------------------------------------------------------------

func TestRunPreflightFailuresStopBeforeSending(t *testing.T) {
	cases := []struct {
		name       string
		login      []byte
		status     []byte
		wantStderr string
	}{
		{"login retcode 7", replyFrame(loginEcho, 7, map[string]any{"user_id": testSelfID}), okStatusFrame(statusEcho), "get_login_info retcode=7"},
		{"login retcode missing", frameWithoutRetcode(loginEcho, map[string]any{"user_id": testSelfID}), okStatusFrame(statusEcho), "get_login_info 响应缺少 retcode"},
		{"login retcode overflow", replyFrame(loginEcho, json.RawMessage("9223372036854775808"), map[string]any{"user_id": testSelfID}), okStatusFrame(statusEcho), "get_login_info 响应 retcode 无效"},
		{"login data missing", frameWithoutData(loginEcho, 0), okStatusFrame(statusEcho), "身份数据无效"},
		{"login data null", replyFrame(loginEcho, 0, nil), okStatusFrame(statusEcho), "身份数据无效"},
		{"login data array", replyFrame(loginEcho, 0, []any{testSelfID}), okStatusFrame(statusEcho), "身份数据无效"},
		{"login user_id missing", replyFrame(loginEcho, 0, map[string]any{}), okStatusFrame(statusEcho), "user_id"},
		{"login user_id null", replyFrame(loginEcho, 0, map[string]any{"user_id": nil}), okStatusFrame(statusEcho), "user_id"},
		{"login user_id string", replyFrame(loginEcho, 0, map[string]any{"user_id": "200001"}), okStatusFrame(statusEcho), "user_id"},
		{"login user_id fractional", replyFrame(loginEcho, 0, map[string]any{"user_id": float64(testSelfID) + 0.5}), okStatusFrame(statusEcho), "user_id"},
		{"login user_id overflow", replyFrame(loginEcho, 0, map[string]any{"user_id": json.RawMessage("9223372036854775808")}), okStatusFrame(statusEcho), "user_id"},
		{"identity mismatch", replyFrame(loginEcho, 0, map[string]any{"user_id": int64(testSelfID + 1)}), okStatusFrame(statusEcho), "身份不符"},
		{"status retcode 7", okLoginFrame(loginEcho), replyFrame(statusEcho, 7, map[string]any{"online": true}), "get_status retcode=7"},
		{"status retcode missing", okLoginFrame(loginEcho), frameWithoutRetcode(statusEcho, map[string]any{"online": true}), "get_status 响应缺少 retcode"},
		{"status retcode overflow", okLoginFrame(loginEcho), replyFrame(statusEcho, json.RawMessage("9223372036854775808"), map[string]any{"online": true}), "get_status 响应 retcode 无效"},
		{"status data missing", okLoginFrame(loginEcho), frameWithoutData(statusEcho, 0), "在线状态无效"},
		{"status data null", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, nil), "在线状态无效"},
		{"status online missing", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, map[string]any{"good": true}), "online"},
		{"status online null", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, map[string]any{"online": nil}), "online"},
		{"status online string", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, map[string]any{"online": "true"}), "online"},
		{"status online number", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, map[string]any{"online": 1}), "online"},
		{"status offline", okLoginFrame(loginEcho), replyFrame(statusEcho, 0, map[string]any{"online": false}), "online=false"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			luma := newFakeLuma(t, handlerWith(testCase.login, testCase.status, func(echo string, sendIndex int) []byte {
				return replyFrame("", 0, map[string]any{"message_id": 12345})
			}))
			outcome := luma.run(t)
			if outcome.code == 0 {
				t.Fatalf("exit = 0, want non-zero for a failed preflight; evidence:\n%s", outcome.evidence)
			}
			if luma.sends() != 0 {
				t.Fatalf("send calls = %d, want 0 before a valid identity and online status", luma.sends())
			}
			if !strings.Contains(outcome.stderr, testCase.wantStderr) {
				t.Fatalf("stderr misses %q:\n%s", testCase.wantStderr, outcome.stderr)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Send receipts, envelope/data boundary and unrelated frames.
// ---------------------------------------------------------------------------

func TestRunFailedSendReceipt(t *testing.T) {
	luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
		if sendIndex == 1 {
			return replyFrame(echo, 7, map[string]any{"message_id": 12345})
		}
		return replyFrame(echo, 0, map[string]any{"message_id": 456})
	}))
	outcome := luma.run(t)
	if outcome.code == 0 {
		t.Fatalf("exit = 0, want non-zero for retcode 7; evidence:\n%s", outcome.evidence)
	}
	if luma.sends() != 2 {
		t.Fatalf("send calls = %d, want 2", luma.sends())
	}
	first, second := outcome.report.Sends[0], outcome.report.Sends[1]
	if first.Receipt != "failed" || first.Retcode == nil || *first.Retcode != 7 {
		t.Fatalf("first evidence = %+v, want receipt failed retcode 7", first)
	}
	if second.Receipt != "confirmed" || second.MessageID == nil || *second.MessageID != 456 {
		t.Fatalf("second evidence = %+v, want confirmed message_id 456", second)
	}
	if !strings.Contains(outcome.stderr, "retcode=7") {
		t.Fatalf("stderr does not report retcode 7:\n%s", outcome.stderr)
	}
}

func TestRunDataCannotOverrideEnvelopeFields(t *testing.T) {
	t.Run("successful send with data retcode 7 stays successful", func(t *testing.T) {
		luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
			return replyFrame(echo, 0, map[string]any{"retcode": 7, "message_id": 12345 + sendIndex})
		}))
		outcome := luma.run(t)
		if outcome.code != 0 {
			t.Fatalf("exit = %d, want 0: data retcode must not replace the envelope; evidence:\n%s", outcome.code, outcome.evidence)
		}
		first := outcome.report.Sends[0]
		if first.Retcode == nil || *first.Retcode != 0 || first.Receipt != "confirmed" {
			t.Fatalf("first evidence = %+v, want envelope retcode 0 and confirmed", first)
		}
	})

	t.Run("failed send with data retcode 0 stays failed", func(t *testing.T) {
		luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
			if sendIndex == 1 {
				return replyFrame(echo, 7, map[string]any{"retcode": 0, "message_id": 12345})
			}
			return replyFrame(echo, 0, map[string]any{"retcode": 7, "message_id": 456})
		}))
		outcome := luma.run(t)
		if outcome.code == 0 {
			t.Fatalf("exit = 0, want non-zero: data retcode must not mask envelope retcode 7; evidence:\n%s", outcome.evidence)
		}
		first := outcome.report.Sends[0]
		if first.Receipt != "failed" || first.Retcode == nil || *first.Retcode != 7 {
			t.Fatalf("first evidence = %+v, want failed and envelope retcode 7", first)
		}
	})

	t.Run("preflight success with data retcode 7 still sends", func(t *testing.T) {
		login := replyFrame(loginEcho, 0, map[string]any{"retcode": 7, "user_id": testSelfID})
		status := replyFrame(statusEcho, 0, map[string]any{"retcode": 7, "online": true})
		luma := newFakeLuma(t, handlerWith(login, status, func(echo string, sendIndex int) []byte {
			return replyFrame(echo, 0, map[string]any{"message_id": 9000 + sendIndex})
		}))
		outcome := luma.run(t)
		if outcome.code != 0 {
			t.Fatalf("exit = %d, want 0: data retcode must not fail a successful preflight; evidence:\n%s", outcome.code, outcome.evidence)
		}
		if luma.sends() != 2 {
			t.Fatalf("send calls = %d, want 2", luma.sends())
		}
	})
}

func TestRunIgnoresUnrelatedEchoAndEventFrames(t *testing.T) {
	unrelated := func() [][]byte {
		return [][]byte{
			mustJSON(map[string]any{"post_type": "message", "self_id": testSelfID, "retcode": 7, "message_id": 999}),
			replyFrame("some-other-request", 7, map[string]any{"message_id": 999, "online": false}),
		}
	}
	luma := newFakeLuma(t, func(action, echo string, sendIndex int) [][]byte {
		frames := unrelated()
		switch action {
		case "get_login_info":
			return append(frames, okLoginFrame(echo))
		case "get_status":
			return append(frames, okStatusFrame(echo))
		case "send_private_msg":
			return append(frames, replyFrame(echo, 0, map[string]any{"message_id": 111}))
		case "send_group_msg":
			return append(frames, replyFrame(echo, 0, map[string]any{"message_id": 222}))
		default:
			return append(frames, replyFrame(echo, 1404, nil))
		}
	})
	outcome := luma.run(t)
	if outcome.code != 0 {
		t.Fatalf("exit = %d, want 0; unrelated frames must be skipped; evidence:\n%s", outcome.code, outcome.evidence)
	}
	if luma.sends() != 2 {
		t.Fatalf("send calls = %d, want 2", luma.sends())
	}
	first, second := outcome.report.Sends[0], outcome.report.Sends[1]
	if first.MessageID == nil || *first.MessageID != 111 {
		t.Fatalf("private message_id = %v, want 111 (not the unrelated 999)", first.MessageID)
	}
	if second.MessageID == nil || *second.MessageID != 222 {
		t.Fatalf("group message_id = %v, want 222 (not the unrelated 999)", second.MessageID)
	}
}

func TestRunSendResponseProblems(t *testing.T) {
	cases := []struct {
		name    string
		first   func(echo string) []byte
		receipt string
	}{
		{"missing retcode", func(echo string) []byte {
			return frameWithoutRetcode(echo, map[string]any{"message_id": 99})
		}, "error"},
		{"missing data", func(echo string) []byte {
			return frameWithoutData(echo, 0)
		}, "incomplete"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			luma := newFakeLuma(t, handlerWith(okLoginFrame(loginEcho), okStatusFrame(statusEcho), func(echo string, sendIndex int) []byte {
				if sendIndex == 1 {
					return testCase.first(echo)
				}
				return replyFrame(echo, 0, map[string]any{"message_id": 456})
			}))
			outcome := luma.run(t)
			if outcome.code == 0 {
				t.Fatalf("exit = 0, want non-zero; evidence:\n%s", outcome.evidence)
			}
			if luma.sends() != 2 {
				t.Fatalf("send calls = %d, want 2", luma.sends())
			}
			if outcome.report.Sends[0].Receipt != testCase.receipt {
				t.Fatalf("first receipt = %q, want %q", outcome.report.Sends[0].Receipt, testCase.receipt)
			}
			if outcome.report.Sends[1].Receipt != "confirmed" {
				t.Fatalf("second receipt = %q, want confirmed", outcome.report.Sends[1].Receipt)
			}
		})
	}
}

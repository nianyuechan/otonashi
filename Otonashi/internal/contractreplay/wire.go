package contractreplay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// fakeWire is a loopback OneBot v11 Universal server. It records every action
// frame it actually received and answers each one with the request's echo, so
// the comparator can verify echo correlation instead of merely trusting a
// prepared value.
type fakeWire struct {
	ctx         context.Context
	server      *httptest.Server
	token       string
	incoming    chan []byte
	connected   chan struct{}
	failRetcode int64

	mu            sync.Mutex
	conn          *websocket.Conn
	frames        []Action
	responses     []WireResponse
	nextMessageID int64
	writeMu       sync.Mutex
}

func newFakeWire(ctx context.Context, token string, failRetcode int64) *fakeWire {
	wire := &fakeWire{
		ctx: ctx, token: token,
		incoming:      make(chan []byte, 8),
		connected:     make(chan struct{}, 1),
		nextMessageID: 9001,
		failRetcode:   failRetcode,
	}
	wire.server = httptest.NewServer(http.HandlerFunc(wire.handle))
	return wire
}

func (f *fakeWire) URL() string {
	return "ws" + strings.TrimPrefix(f.server.URL, "http")
}

func (f *fakeWire) Close() {
	f.server.Close()
}

func (f *fakeWire) Push(data []byte) error {
	select {
	case f.incoming <- data:
		return nil
	case <-f.ctx.Done():
		return f.ctx.Err()
	}
}

func (f *fakeWire) WaitConnected(timeout time.Duration) error {
	select {
	case <-f.connected:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("fake OneBot never accepted a connection")
	case <-f.ctx.Done():
		return f.ctx.Err()
	}
}

func (f *fakeWire) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	f.mu.Lock()
	f.conn = conn
	f.mu.Unlock()
	select {
	case f.connected <- struct{}{}:
	default:
	}
	go f.readLoop(conn)
	for {
		select {
		case <-f.ctx.Done():
			return
		case data := <-f.incoming:
			f.writeMu.Lock()
			err := conn.Write(f.ctx, websocket.MessageText, data)
			f.writeMu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

func (f *fakeWire) readLoop(conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			return
		}
		var frame struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
			Echo   string          `json:"echo"`
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if err := decoder.Decode(&frame); err != nil {
			return
		}
		params, err := decodeJSONObject(frame.Params)
		if err != nil {
			return
		}
		params = canonicalActionParams(frame.Action, params)
		retcode := int64(0)
		status := "ok"
		if f.failRetcode != 0 && frame.Action == "send_msg" {
			retcode = f.failRetcode
			status = "failed"
		}
		f.mu.Lock()
		f.frames = append(f.frames, Action{Action: frame.Action, Params: params, Echo: frame.Echo})
		var responseData JSONObject
		if frame.Action == "send_msg" && retcode == 0 {
			responseData = JSONObject{"message_id": json.Number(strconv.FormatInt(f.nextMessageID, 10))}
			f.nextMessageID++
		} else {
			responseData = JSONObject{}
		}
		f.responses = append(f.responses, WireResponse{Echo: frame.Echo, Retcode: retcode, Data: responseData})
		f.mu.Unlock()
		response, err := json.Marshal(map[string]any{
			"status": status, "retcode": retcode, "echo": frame.Echo, "data": responseData,
		})
		if err != nil {
			return
		}
		f.writeMu.Lock()
		err = conn.Write(context.Background(), websocket.MessageText, response)
		f.writeMu.Unlock()
		if err != nil {
			return
		}
	}
}

func (f *fakeWire) snapshot() ([]Action, []WireResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Action(nil), f.frames...), append([]WireResponse(nil), f.responses...)
}

func decodeJSONObject(raw []byte) (JSONObject, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("missing JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := requireEOF(decoder); err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return JSONObject(object), nil
}

// canonicalActionParams normalises only the transport's omitempty
// representation: the adapter intentionally omits a zero user_id/group_id, so
// the canonical action always carries both keys. No other field is added,
// removed, or reordered.
func canonicalActionParams(action string, params JSONObject) JSONObject {
	if action != "send_msg" {
		return params
	}
	if _, ok := params["user_id"]; !ok {
		params["user_id"] = json.Number("0")
	}
	if _, ok := params["group_id"]; !ok {
		params["group_id"] = json.Number("0")
	}
	return params
}

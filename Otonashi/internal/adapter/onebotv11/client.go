package onebotv11

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/nianyuechan/otonashi/Otonashi/internal/event"
	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

const (
	DefaultReadLimit int64 = 16 << 20
	MaxReadLimit     int64 = 64 << 20
)

var (
	ErrNotConnected     = errors.New("onebot: not connected")
	ErrConnectionClosed = errors.New("onebot: connection closed")
)

type Dispatcher interface {
	Dispatch(context.Context, *event.Event)
}

type Options struct {
	URL               string
	AccessToken       string
	Handler           Dispatcher
	Logger            *slog.Logger
	RequestTimeout    time.Duration
	HeartbeatInterval time.Duration
	ReconnectInitial  time.Duration
	ReconnectMax      time.Duration
	ReadLimit         int64
	// ExpectedSelfID, when positive, pins this connection to one bot account.
	// A get_login_info response or inbound event carrying another self_id is
	// rejected instead of being routed under the wrong account. Zero leaves the
	// identity to the first get_login_info response or event self_id.
	ExpectedSelfID int64
	// OnConnectionState is an optional lifecycle notification. It runs outside
	// the client lock and must not block; the account router uses it to mark a
	// route offline as soon as the websocket leaves.
	OnConnectionState func(connected bool)
}

type Client struct {
	opts Options

	mu       sync.Mutex
	conn     *websocket.Conn
	pending  map[string]chan responseResult
	echo     atomic.Uint64
	eventCtx context.Context
	// selfID is the identity most recently learned from get_login_info or an
	// inbound event on the current connection. It is cleared on detach so a
	// send cannot be routed to an account the connection no longer represents.
	selfID atomic.Int64

	// 只读运行态计数。由状态端点按请求快照读取，不参与协议逻辑。
	connected       atomic.Bool
	connectTotal    atomic.Uint64
	disconnectTotal atomic.Uint64
	malformedEvents atomic.Uint64

	// sendObserver is measurement-only instrumentation. It is nil in every
	// production assembly and never changes protocol behaviour.
	sendObserver atomic.Pointer[sendObserverBox]
}

// Stats 是 OneBot 连接的只读运行态快照。
type Stats struct {
	// Connected 表示当前是否持有一条已建立的 WS 连接。
	Connected bool
	// ConnectTotal 是累计成功建立连接的次数（含重连）。
	ConnectTotal uint64
	// DisconnectTotal 是累计连接结束次数（含正常关闭与异常断开）。
	DisconnectTotal uint64
	// MalformedEventsTotal 是因解码失败被忽略的入站事件帧数。
	MalformedEventsTotal uint64
}

// SelfID returns the current connection's bot identity, or zero when it has
// not been learned yet or the connection is down. A caller routing an action
// must still check Stats().Connected: identity alone is not an online signal.
func (c *Client) SelfID() int64 {
	return c.selfID.Load()
}

// observeSelfID records a learned identity and rejects a conflicting one. A
// zero value is ignored because some implementations omit self_id on a frame;
// it is not evidence that the connection represents account zero.
func (c *Client) observeSelfID(selfID int64) bool {
	if selfID <= 0 {
		return true
	}
	if expected := c.opts.ExpectedSelfID; expected > 0 {
		if selfID != expected {
			return false
		}
		c.selfID.Store(selfID)
		return true
	}
	// Legacy single-connection mode has no configured identity. Existing
	// integrations multiplex several bot accounts over one websocket and expect
	// them all to be delivered, so the latest observed identity is retained
	// without rejecting a different one.
	c.selfID.Store(selfID)
	return true
}

// Stats 返回当前连接态计数器。读取不加锁，单个字段之间不保证是同一时点。
func (c *Client) Stats() Stats {
	return Stats{
		Connected:            c.connected.Load(),
		ConnectTotal:         c.connectTotal.Load(),
		DisconnectTotal:      c.disconnectTotal.Load(),
		MalformedEventsTotal: c.malformedEvents.Load(),
	}
}

// SetSendObserver installs an optional measurement observer for send_msg calls.
// It exists for the opt-in end-to-end measurement assembly: the observer runs
// inline after a send call returns, so it must not block. Passing nil removes
// the observer. The hook never observes message payloads, only timings, the
// target ids and the error.
func (c *Client) SetSendObserver(observer func(SendObservation)) {
	if observer == nil {
		c.sendObserver.Store(nil)
		return
	}
	c.sendObserver.Store(&sendObserverBox{fn: observer})
}

func (c *Client) notifySend(observation SendObservation) {
	box := c.sendObserver.Load()
	if box == nil {
		return
	}
	box.fn(observation)
}

type wireResponse struct {
	Status  string          `json:"status"`
	Retcode *int64          `json:"retcode"`
	Data    json.RawMessage `json:"data"`
	Echo    string          `json:"echo"`
	Message string          `json:"message"`
	Wording string          `json:"wording"`
}

type responseResult struct {
	response   wireResponse
	receivedAt time.Time
	err        error
}

// SendObservation is one completed outbound action. It is produced only when a
// measurement observer is installed through SetSendObserver; the default send
// path pays one atomic load and allocates nothing.
//
// The three timestamps deliberately keep three different meanings:
//   - StartedAt: the caller entered the send call;
//   - ResponseAt: this client read the matching echo frame (the ack reached the
//     application). It stays zero when no echo arrived;
//   - ReturnedAt: the send call returned to its caller, after the ack was
//     decoded and the result was built.
//
// The interval [ResponseAt, ReturnedAt] is application-side work after the ack
// arrives; [StartedAt, ResponseAt] covers encoding, the WS write and the
// protocol end's read plus echo write.
type SendObservation struct {
	Action     string
	GroupID    int64
	UserID     int64
	StartedAt  time.Time
	ResponseAt time.Time
	ReturnedAt time.Time
	Err        error
}

type sendObserverBox struct {
	fn func(SendObservation)
}

type APIError struct {
	Status  string
	Retcode int64
	Message string
	Wording string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("onebot API failed: retcode=%d status=%s message=%s wording=%s", e.Retcode, e.Status, e.Message, e.Wording)
}

func NewClient(opts Options) (*Client, error) {
	if opts.URL == "" {
		return nil, fmt.Errorf("onebot URL is required")
	}
	return newClient(opts)
}

// NewAcceptedClient builds a client for an already accepted reverse websocket.
// It shares the same validation, handler path, and action lifecycle as a
// forward client, but has no dial URL because the protocol end owns the TCP
// connection.
func NewAcceptedClient(opts Options) (*Client, error) {
	if opts.URL != "" {
		return nil, fmt.Errorf("accepted onebot client must not set a URL")
	}
	if opts.ExpectedSelfID <= 0 {
		return nil, fmt.Errorf("accepted onebot client requires a positive self_id")
	}
	return newClient(opts)
}

func newClient(opts Options) (*Client, error) {
	if opts.AccessToken == "" {
		return nil, fmt.Errorf("onebot access token is required")
	}
	if opts.Handler == nil {
		return nil, fmt.Errorf("onebot event handler is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.RequestTimeout == 0 {
		opts.RequestTimeout = 10 * time.Second
	}
	if opts.HeartbeatInterval == 0 {
		opts.HeartbeatInterval = 20 * time.Second
	}
	if opts.ReconnectInitial == 0 {
		opts.ReconnectInitial = 500 * time.Millisecond
	}
	if opts.ReconnectMax == 0 {
		opts.ReconnectMax = 30 * time.Second
	}
	if opts.ReadLimit == 0 {
		opts.ReadLimit = DefaultReadLimit
	}
	if opts.RequestTimeout < 0 || opts.HeartbeatInterval < 0 || opts.ReconnectInitial < 0 || opts.ReconnectMax < opts.ReconnectInitial {
		return nil, fmt.Errorf("invalid onebot timeouts")
	}
	if opts.ExpectedSelfID < 0 {
		return nil, fmt.Errorf("invalid expected onebot self_id")
	}
	if opts.ReadLimit < 0 || opts.ReadLimit > MaxReadLimit {
		return nil, fmt.Errorf("invalid onebot read limit")
	}
	return &Client{opts: opts, pending: make(map[string]chan responseResult)}, nil
}

// Run 维持唯一的 Universal 正向 WS 连接，直到 ctx 结束。
func (c *Client) Run(ctx context.Context) error {
	eventCtx, eventCancel := context.WithCancel(ctx)
	defer eventCancel()
	c.mu.Lock()
	c.eventCtx = eventCtx
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.eventCtx == eventCtx {
			c.eventCtx = nil
		}
		c.mu.Unlock()
	}()
	delay := c.opts.ReconnectInitial
	for {
		if ctx.Err() != nil {
			return nil
		}

		header := make(http.Header)
		header.Set("Authorization", "Bearer "+c.opts.AccessToken)
		dialCtx, cancel := context.WithTimeout(ctx, c.opts.RequestTimeout)
		conn, _, err := websocket.Dial(dialCtx, c.opts.URL, &websocket.DialOptions{HTTPHeader: header})
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			wait := jitteredDelay(delay, c.opts.ReconnectMax)
			c.opts.Logger.Warn("OneBot dial failed", "error", err, "retry_in", wait)
			if sleep(ctx, wait) != nil {
				return nil
			}
			delay = nextBackoff(delay, c.opts.ReconnectMax)
			continue
		}

		c.opts.Logger.Info("OneBot connected", "url", redactURL(c.opts.URL))
		c.attach(conn)
		connectedAt := time.Now()
		err = c.serve(ctx, conn)
		c.detach(conn)
		if time.Since(connectedAt) >= c.opts.ReconnectMax {
			delay = c.opts.ReconnectInitial
		}
		if ctx.Err() != nil {
			conn.Close(websocket.StatusNormalClosure, "shutdown")
			return nil
		}

		wait := jitteredDelay(delay, c.opts.ReconnectMax)
		c.opts.Logger.Warn("OneBot connection lost", "error", err, "retry_in", wait)
		if sleep(ctx, wait) != nil {
			return nil
		}
		delay = nextBackoff(delay, c.opts.ReconnectMax)
	}
}

// RunConn serves one already accepted reverse websocket until it closes or ctx
// is cancelled. It mirrors Run's event context and lifecycle notifications but
// does not dial or reconnect: the reverse server owns accept and shutdown.
func (c *Client) RunConn(ctx context.Context, conn *websocket.Conn) error {
	if conn == nil {
		return fmt.Errorf("onebot reverse connection is nil")
	}
	eventCtx, eventCancel := context.WithCancel(ctx)
	defer eventCancel()
	c.mu.Lock()
	c.eventCtx = eventCtx
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.eventCtx == eventCtx {
			c.eventCtx = nil
		}
		c.mu.Unlock()
	}()

	c.opts.Logger.Info("OneBot reverse connected", "self_id", c.opts.ExpectedSelfID)
	c.attach(conn)
	err := c.serve(ctx, conn)
	c.detach(conn)
	if ctx.Err() != nil {
		conn.Close(websocket.StatusNormalClosure, "shutdown")
		return nil
	}
	if status := websocket.CloseStatus(err); status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway {
		return nil
	}
	c.opts.Logger.Warn("OneBot reverse connection lost", "self_id", c.opts.ExpectedSelfID, "error", err)
	return err
}

func (c *Client) attach(conn *websocket.Conn) {
	c.mu.Lock()
	if c.conn != nil {
		c.conn.CloseNow()
	}
	c.conn = conn
	c.selfID.Store(0)
	c.connected.Store(true)
	c.connectTotal.Add(1)
	c.mu.Unlock()
	c.notifyConnectionState(true)
}

func (c *Client) detach(conn *websocket.Conn) {
	c.mu.Lock()
	if c.conn != conn {
		// This socket has already been replaced by a newer connection. Close it,
		// but leave c.conn and c.pending alone: the pending echoes belong to the
		// active connection and must not be failed by a stale detach.
		c.mu.Unlock()
		conn.CloseNow()
		return
	}
	c.conn = nil
	pending := c.pending
	c.pending = make(map[string]chan responseResult)
	c.mu.Unlock()

	c.selfID.Store(0)
	c.connected.Store(false)
	c.disconnectTotal.Add(1)
	c.notifyConnectionState(false)

	conn.CloseNow()
	for _, ch := range pending {
		ch <- responseResult{err: ErrConnectionClosed}
	}
}

func (c *Client) notifyConnectionState(connected bool) {
	if c.opts.OnConnectionState == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			c.opts.Logger.Error("OneBot connection-state observer panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	c.opts.OnConnectionState(connected)
}

func (c *Client) serve(ctx context.Context, conn *websocket.Conn) error {
	conn.SetReadLimit(c.opts.ReadLimit)
	sessionCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				c.opts.Logger.Error("OneBot ping loop panicked", "panic", r, "stack", string(debug.Stack()))
				conn.CloseNow()
			}
		}()
		c.pingLoop(sessionCtx, conn)
	}()

	err := c.readLoop(sessionCtx, conn)
	cancel()
	wg.Wait()
	return err
}

func (c *Client) pingLoop(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(c.opts.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, c.opts.RequestTimeout)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}
}

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		c.handleFrame(ctx, data)
	}
}

func (c *Client) handleFrame(ctx context.Context, data []byte) {
	defer func() {
		if r := recover(); r != nil {
			c.opts.Logger.Error("OneBot frame handling panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	var response wireResponse
	if err := json.Unmarshal(data, &response); err == nil && response.Echo != "" && response.Retcode != nil {
		c.completeResponse(response)
		return
	}

	evt, err := DecodeEvent(data)
	if err != nil {
		c.malformedEvents.Add(1)
		c.opts.Logger.Warn("ignore malformed OneBot event", "error", err)
		return
	}
	if !c.observeSelfID(evt.SelfID) {
		c.opts.Logger.Warn("ignore OneBot event with mismatched self_id",
			"expected", c.opts.ExpectedSelfID, "got", evt.SelfID)
		return
	}
	c.opts.Handler.Dispatch(c.eventContext(ctx), evt)
}

func (c *Client) eventContext(fallback context.Context) context.Context {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.eventCtx != nil {
		return c.eventCtx
	}
	return fallback
}

func (c *Client) completeResponse(response wireResponse) {
	c.mu.Lock()
	ch, ok := c.pending[response.Echo]
	if ok {
		delete(c.pending, response.Echo)
	}
	c.mu.Unlock()
	if ok {
		ch <- responseResult{response: response, receivedAt: time.Now()}
	}
}

type sendMessageParams struct {
	MessageType string            `json:"message_type"`
	UserID      int64             `json:"user_id,omitempty"`
	GroupID     int64             `json:"group_id,omitempty"`
	Message     []message.Segment `json:"message"`
}

type actionRequest struct {
	Action string `json:"action"`
	Params any    `json:"params"`
	Echo   string `json:"echo"`
}

type deleteMessageParams struct {
	MessageID int64 `json:"message_id"`
}

type sendForwardParams struct {
	MessageType string            `json:"message_type"`
	UserID      int64             `json:"user_id,omitempty"`
	GroupID     int64             `json:"group_id,omitempty"`
	Messages    []message.Segment `json:"messages"`
}

type sendPokeParams struct {
	UserID  int64 `json:"user_id"`
	GroupID int64 `json:"group_id,omitempty"`
}

func (c *Client) SendMessage(ctx context.Context, outgoing message.Outgoing) (result message.Result, err error) {
	observation := SendObservation{
		Action: "send_msg", GroupID: outgoing.GroupID, UserID: outgoing.UserID, StartedAt: time.Now(),
	}
	defer func() {
		observation.ReturnedAt = time.Now()
		observation.Err = err
		c.notifySend(observation)
	}()

	switch outgoing.MessageType {
	case "private":
		if outgoing.UserID == 0 {
			return message.Result{}, fmt.Errorf("private message requires user_id")
		}
	case "group":
		if outgoing.GroupID == 0 {
			return message.Result{}, fmt.Errorf("group message requires group_id")
		}
	default:
		return message.Result{}, fmt.Errorf("unsupported message_type %q", outgoing.MessageType)
	}

	data, responseAt, err := c.call(ctx, "send_msg", sendMessageParams{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Message:     outgoing.Message,
	})
	observation.ResponseAt = responseAt
	if err != nil {
		return message.Result{}, err
	}
	var decoded struct {
		MessageID int64 `json:"message_id"`
	}
	if len(data) != 0 {
		if err := json.Unmarshal(data, &decoded); err != nil {
			return message.Result{}, fmt.Errorf("decode send_msg response: %w", err)
		}
	}
	return message.Result{MessageID: decoded.MessageID}, nil
}

// SendForwardMessage sends a merged forward message (OneBot v11
// send_forward_msg). The caller supplies either one "forward" segment whose
// content is node segments, or a bare node list; both are normalized into the
// action's messages array.
func (c *Client) SendForwardMessage(ctx context.Context, outgoing message.Outgoing) (result message.Result, err error) {
	observation := SendObservation{
		Action: "send_forward_msg", GroupID: outgoing.GroupID, UserID: outgoing.UserID, StartedAt: time.Now(),
	}
	defer func() {
		observation.ReturnedAt = time.Now()
		observation.Err = err
		c.notifySend(observation)
	}()

	switch outgoing.MessageType {
	case "private":
		if outgoing.UserID == 0 {
			return message.Result{}, fmt.Errorf("private forward requires user_id")
		}
	case "group":
		if outgoing.GroupID == 0 {
			return message.Result{}, fmt.Errorf("group forward requires group_id")
		}
	default:
		return message.Result{}, fmt.Errorf("unsupported message_type %q", outgoing.MessageType)
	}
	nodes, err := forwardNodes(outgoing.Message)
	if err != nil {
		return message.Result{}, err
	}
	data, responseAt, err := c.call(ctx, "send_forward_msg", sendForwardParams{
		MessageType: outgoing.MessageType,
		UserID:      outgoing.UserID,
		GroupID:     outgoing.GroupID,
		Messages:    nodes,
	})
	observation.ResponseAt = responseAt
	if err != nil {
		return message.Result{}, err
	}
	var decoded struct {
		MessageID int64 `json:"message_id"`
	}
	if len(data) != 0 {
		if err := json.Unmarshal(data, &decoded); err != nil {
			return message.Result{}, fmt.Errorf("decode send_forward_msg response: %w", err)
		}
	}
	return message.Result{MessageID: decoded.MessageID}, nil
}

func forwardNodes(segments []message.Segment) ([]message.Segment, error) {
	if len(segments) == 0 {
		return nil, fmt.Errorf("send_forward_msg requires at least one node")
	}
	if len(segments) == 1 && segments[0].Type == "forward" {
		raw, ok := segments[0].Data["content"]
		if !ok {
			return nil, fmt.Errorf("forward segment requires content nodes")
		}
		encoded, err := json.Marshal(raw)
		if err != nil {
			return nil, fmt.Errorf("encode forward nodes: %w", err)
		}
		var nodes []message.Segment
		if err := json.Unmarshal(encoded, &nodes); err != nil {
			return nil, fmt.Errorf("decode forward nodes: %w", err)
		}
		segments = nodes
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("send_forward_msg requires at least one node")
	}
	for _, segment := range segments {
		if segment.Type != "node" {
			return nil, fmt.Errorf("send_forward_msg node has type %q", segment.Type)
		}
	}
	return segments, nil
}

// SendPoke sends a proactive poke (OneBot v11 send_poke). GroupID is optional;
// zero targets a private conversation.
func (c *Client) SendPoke(ctx context.Context, poke message.Poke) error {
	if poke.UserID <= 0 {
		return fmt.Errorf("send_poke requires a positive user_id")
	}
	if poke.GroupID < 0 {
		return fmt.Errorf("send_poke group_id must be non-negative")
	}
	_, _, err := c.call(ctx, "send_poke", sendPokeParams{UserID: poke.UserID, GroupID: poke.GroupID})
	return err
}

// DeleteMessage 撤回一条已发送的消息（OneBot v11 delete_msg）。message_id 为
// 协议端在 send_msg 响应里返回的标识；非正值在本地直接拒绝，不发请求。
func (c *Client) DeleteMessage(ctx context.Context, messageID int64) error {
	if messageID <= 0 {
		return fmt.Errorf("delete_msg requires a positive message_id")
	}
	_, _, err := c.call(ctx, "delete_msg", deleteMessageParams{MessageID: messageID})
	return err
}

// call 发出一个 OneBot 动作并等待 echo 配对的响应。所有动作共用同一条 WS
// 连接、同一套超时清理与 *APIError 分类，避免每个动作复制一遍请求生命周期。
// 第二个返回值是读到配对 echo 的时刻（未收到时为零值），供测量装配把「应用
// 收到回执」与「发送调用返回」分开计量。
func (c *Client) call(ctx context.Context, action string, params any) (json.RawMessage, time.Time, error) {
	// A caller that is already cancelled must neither queue a pending echo nor
	// write a frame: coder/websocket closes the whole shared socket whenever a
	// write context is cancelled.
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	echo := fmt.Sprintf("m1-%d", c.echo.Add(1))
	request := actionRequest{Action: action, Params: params, Echo: echo}
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("encode %s: %w", action, err)
	}

	ch := make(chan responseResult, 1)
	c.mu.Lock()
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return nil, time.Time{}, ErrNotConnected
	}
	baseCtx := c.eventCtx
	c.pending[echo] = ch
	c.mu.Unlock()
	if baseCtx == nil {
		baseCtx = context.Background()
	}

	requestCtx, cancel := context.WithTimeout(ctx, c.opts.RequestTimeout)
	defer cancel()
	// The write deadline follows the connection lifetime (the client's event
	// context), never the caller's context: a write whose context is cancelled
	// makes coder/websocket close the shared socket, so one caller's short
	// timeout or cancellation must not reach conn.Write. The caller's context
	// is still honored while waiting for the echo below.
	writeCtx, writeCancel := context.WithTimeout(baseCtx, c.opts.RequestTimeout)
	err = conn.Write(writeCtx, websocket.MessageText, payload)
	// Sample the write context before canceling it: writeCancel() sets Err to
	// context.Canceled, so reading it afterwards would misreport every plain
	// socket write failure as a cancellation.
	writeErr := writeCtx.Err()
	writeCancel()
	if err != nil {
		c.removePending(echo, ch)
		conn.CloseNow()
		if writeErr != nil {
			// The write deadline expired or the connection context ended, and
			// coder/websocket has already torn the socket down. Report the
			// context error instead of the derived "use of closed network
			// connection".
			return nil, time.Time{}, writeErr
		}
		return nil, time.Time{}, fmt.Errorf("write %s: %w", action, err)
	}

	select {
	case <-requestCtx.Done():
		c.removePending(echo, ch)
		return nil, time.Time{}, requestCtx.Err()
	case result := <-ch:
		if result.err != nil {
			return nil, result.receivedAt, result.err
		}
		response := result.response
		if response.Retcode == nil {
			return nil, result.receivedAt, fmt.Errorf("decode %s response: missing retcode", action)
		}
		if *response.Retcode != 0 {
			return nil, result.receivedAt, &APIError{
				Status:  response.Status,
				Retcode: *response.Retcode,
				Message: response.Message,
				Wording: response.Wording,
			}
		}
		return response.Data, result.receivedAt, nil
	}
}

func (c *Client) removePending(echo string, expected chan responseResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.pending[echo]; ok && ch == expected {
		delete(c.pending, echo)
	}
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	if current >= max || current > max/2 {
		return max
	}
	return current * 2
}

// jitteredDelay spreads reconnect attempts so that clients which lost the same
// upstream do not retry in lockstep. nextBackoff keeps its exact doubling
// contract; the jitter lives here and only at sleep time. The result lies
// within [delay - delay/4, delay] and never exceeds max.
func jitteredDelay(delay, max time.Duration) time.Duration {
	if delay <= 0 {
		return delay
	}
	if span := delay / 4; span > 0 {
		delay -= time.Duration(rand.Int64N(int64(span) + 1))
	}
	if max > 0 && delay > max {
		return max
	}
	return delay
}

// redactURL keeps only scheme, host and path so credentials in userinfo or
// query parameters never reach logs.
func redactURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

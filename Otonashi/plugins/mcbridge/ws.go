package mcbridge

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	wsMaxFrameBytes            = 64 << 10
	defaultWSReconnectInterval = 5 * time.Second
	wsDialTimeout              = 10 * time.Second
	wsWriteTimeout             = 5 * time.Second
	wsSendTimeout              = 10 * time.Second
)

var errWSNotConnected = errors.New("mcbridge: websocket not connected")

type wsConn struct {
	name    string
	conn    *websocket.Conn
	writeMu sync.Mutex
}

// bridgeHub owns the active Minecraft WebSocket connections for one plugin
// instance. Connections are indexed by the server name carried in
// x-self-name and are safe for concurrent lookup and JSON writes.
type bridgeHub struct {
	mu                sync.RWMutex
	conns             map[string]*wsConn
	closed            bool
	wg                sync.WaitGroup
	listenAddr        string
	reconnectInterval time.Duration
	dialTimeout       time.Duration
}

func newBridgeHub(reconnectInterval time.Duration) *bridgeHub {
	if reconnectInterval <= 0 {
		reconnectInterval = defaultWSReconnectInterval
	}
	return &bridgeHub{
		conns:             make(map[string]*wsConn),
		reconnectInterval: reconnectInterval,
		dialTimeout:       wsDialTimeout,
	}
}

func (h *bridgeHub) reconnectDelay() time.Duration {
	if h != nil && h.reconnectInterval > 0 {
		return h.reconnectInterval
	}
	return defaultWSReconnectInterval
}

func (h *bridgeHub) dialTimeoutValue() time.Duration {
	if h != nil && h.dialTimeout > 0 {
		return h.dialTimeout
	}
	return wsDialTimeout
}

// Connected reports whether a WebSocket for serverName is currently active.
func (h *bridgeHub) Connected(serverName string) bool {
	if h == nil {
		return false
	}
	name := strings.TrimSpace(serverName)
	if name == "" {
		return false
	}
	h.mu.RLock()
	conn := h.conns[name]
	h.mu.RUnlock()
	return conn != nil
}

// ServerAddr returns the bound address of the reverse WebSocket server while
// Run is active. It is primarily useful to tests that bind 127.0.0.1:0.
func (h *bridgeHub) ServerAddr() string {
	if h == nil {
		return ""
	}
	h.mu.RLock()
	addr := h.listenAddr
	h.mu.RUnlock()
	return addr
}

// SendJSON marshals payload and writes it as one text frame to the named
// server connection.
func (h *bridgeHub) SendJSON(ctx context.Context, serverName string, payload any) error {
	if h == nil {
		return errWSNotConnected
	}
	name := strings.TrimSpace(serverName)
	h.mu.RLock()
	conn := h.conns[name]
	h.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("%w: %s", errWSNotConnected, name)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("mcbridge: marshal websocket payload: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	defer cancel()
	conn.writeMu.Lock()
	err = conn.conn.Write(writeCtx, websocket.MessageText, data)
	conn.writeMu.Unlock()
	if err != nil {
		_ = conn.conn.CloseNow()
		return fmt.Errorf("mcbridge: websocket write failed: %w", err)
	}
	return nil
}

func (h *bridgeHub) installConn(bc *wsConn) (*wsConn, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	if h.conns == nil {
		h.conns = make(map[string]*wsConn)
	}
	old := h.conns[bc.name]
	h.conns[bc.name] = bc
	return old, true
}

func (h *bridgeHub) removeConn(bc *wsConn) {
	if h == nil || bc == nil {
		return
	}
	h.mu.Lock()
	if h.conns != nil && h.conns[bc.name] == bc {
		delete(h.conns, bc.name)
	}
	h.mu.Unlock()
}

// Run starts the configured reverse WebSocket server and forward WebSocket
// clients, forwarding MC events to bound QQ groups until ctx is cancelled.
// With neither side configured it returns immediately without opening a
// listener or dialing the network.
func (h *bridgeHub) Run(ctx context.Context, cfg Config, sender sdk.Sender) error {
	if h == nil {
		return errors.New("mcbridge: nil bridge hub")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	forward := make([]ServerConfig, 0, len(cfg.Servers))
	for _, server := range cfg.Servers {
		if server.WSEnabled && strings.TrimSpace(server.WSURL) != "" {
			forward = append(forward, server)
		}
	}
	if !cfg.WSServerEnabled && len(forward) == 0 {
		return nil
	}
	if ctx.Err() != nil {
		return nil
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	h.mu.Lock()
	if h.conns == nil {
		h.conns = make(map[string]*wsConn)
	}
	h.closed = false
	h.listenAddr = ""
	h.mu.Unlock()

	var srv *http.Server
	var serveErrCh chan error
	if cfg.WSServerEnabled {
		addr := strings.TrimSpace(cfg.WSServerAddr)
		if addr == "" {
			addr = defaultWSServerAddr
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("mcbridge: listen websocket server: %w", err)
		}
		h.mu.Lock()
		h.listenAddr = listener.Addr().String()
		h.mu.Unlock()

		path := normalizeWSPath(cfg.WSServerPath)
		srv = &http.Server{
			Handler:           h.reverseHandler(runCtx, path, cfg.WSServerToken, cfg, sender),
			ReadHeaderTimeout: 10 * time.Second,
			MaxHeaderBytes:    wsMaxFrameBytes,
		}
		serveErrCh = make(chan error, 1)
		go func() {
			err := srv.Serve(listener)
			if errors.Is(err, http.ErrServerClosed) {
				err = nil
			}
			serveErrCh <- err
		}()
	}

	var forwardWG sync.WaitGroup
	for _, server := range forward {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			break
		}
		h.wg.Add(1)
		forwardWG.Add(1)
		h.mu.Unlock()
		serverCopy := server
		go func() {
			defer h.wg.Done()
			defer forwardWG.Done()
			h.runForwardClient(runCtx, serverCopy, cfg, sender)
		}()
	}
	var forwardDone chan struct{}
	if srv == nil && len(forward) > 0 {
		forwardDone = make(chan struct{})
		go func() {
			forwardWG.Wait()
			close(forwardDone)
		}()
	}

	var resultErr error
	if srv != nil {
		select {
		case <-ctx.Done():
		case err := <-serveErrCh:
			if err != nil {
				resultErr = fmt.Errorf("mcbridge: websocket server stopped: %w", err)
			}
			cancel()
		}
	} else if forwardDone != nil {
		select {
		case <-ctx.Done():
		case <-forwardDone:
		}
	} else {
		<-ctx.Done()
	}
	cancel()

	h.mu.Lock()
	h.closed = true
	active := make([]*wsConn, 0, len(h.conns))
	for _, bc := range h.conns {
		if bc != nil {
			active = append(active, bc)
		}
	}
	h.conns = make(map[string]*wsConn)
	h.mu.Unlock()
	for _, bc := range active {
		_ = bc.conn.CloseNow()
	}

	if srv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := srv.Shutdown(shutdownCtx)
		shutdownCancel()
		if err != nil {
			_ = srv.Close()
		}
		if serveErrCh != nil {
			select {
			case serveErr := <-serveErrCh:
				if resultErr == nil && serveErr != nil && ctx.Err() == nil {
					resultErr = fmt.Errorf("mcbridge: websocket server stopped: %w", serveErr)
				}
			case <-time.After(time.Second):
			}
		}
	}
	h.wg.Wait()
	if forwardDone != nil {
		<-forwardDone
	}
	if ctx.Err() != nil {
		return nil
	}
	return resultErr
}

func (h *bridgeHub) reverseHandler(runCtx context.Context, path, token string, cfg Config, sender sdk.Sender) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		h.wg.Add(1)
		h.mu.Unlock()
		defer h.wg.Done()

		if token != "" {
			gotToken, ok := parseBearerHeader(r.Header.Get("Authorization"))
			if !ok || subtle.ConstantTimeCompare([]byte(gotToken), []byte(token)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		rawName := r.Header.Get("x-self-name")
		if rawName == "" {
			http.Error(w, "x-self-name header is required", http.StatusBadRequest)
			return
		}
		decodedName, err := url.QueryUnescape(rawName)
		if err != nil || strings.TrimSpace(decodedName) == "" {
			http.Error(w, "invalid x-self-name header", http.StatusBadRequest)
			return
		}
		name := strings.TrimSpace(decodedName)

		h.mu.Lock()
		_, duplicate := h.conns[name]
		closed := h.closed
		h.mu.Unlock()
		if closed {
			http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			return
		}
		if duplicate {
			http.Error(w, "server already connected", http.StatusConflict)
			return
		}

		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		conn.SetReadLimit(wsMaxFrameBytes)
		bc := &wsConn{name: name, conn: conn}

		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			_ = conn.CloseNow()
			return
		}
		if _, exists := h.conns[name]; exists {
			h.mu.Unlock()
			_ = conn.CloseNow()
			return
		}
		h.conns[name] = bc
		h.mu.Unlock()
		defer func() {
			h.removeConn(bc)
			_ = conn.CloseNow()
		}()

		h.readConnection(runCtx, bc, cfg, sender)
	})
}

func (h *bridgeHub) runForwardClient(ctx context.Context, server ServerConfig, cfg Config, sender sdk.Sender) {
	name := serverDisplayName(server)
	maxAttempts := server.WSMaxAttempts
	if maxAttempts < 0 {
		maxAttempts = 0
	}
	attempts := 0
	for {
		if ctx.Err() != nil {
			return
		}
		if maxAttempts > 0 && attempts >= maxAttempts {
			return
		}
		attempts++
		conn, err := h.dialForward(ctx, server)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if maxAttempts > 0 && attempts >= maxAttempts {
				return
			}
			if !h.waitReconnect(ctx) {
				return
			}
			continue
		}
		bc := &wsConn{name: name, conn: conn}
		old, ok := h.installConn(bc)
		if !ok {
			_ = conn.CloseNow()
			return
		}
		if old != nil && old != bc {
			_ = old.conn.CloseNow()
		}
		h.readConnection(ctx, bc, cfg, sender)
		h.removeConn(bc)
		_ = conn.CloseNow()
		if ctx.Err() != nil {
			return
		}
		if maxAttempts > 0 && attempts >= maxAttempts {
			return
		}
		if !h.waitReconnect(ctx) {
			return
		}
	}
}

func (h *bridgeHub) waitReconnect(ctx context.Context) bool {
	timer := time.NewTimer(h.reconnectDelay())
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (h *bridgeHub) dialForward(ctx context.Context, server ServerConfig) (*websocket.Conn, error) {
	header := http.Header{}
	header.Set("x-self-name", url.QueryEscape(serverDisplayName(server)))
	if server.WSToken != "" {
		header.Set("Authorization", "Bearer "+url.QueryEscape(server.WSToken))
	}
	dialCtx, cancel := context.WithTimeout(ctx, h.dialTimeoutValue())
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, server.WSURL, &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		message := "mcbridge: websocket dial failed"
		if server.WSToken != "" {
			maskWords := []string{server.WSToken}
			if escaped := url.QueryEscape(server.WSToken); escaped != server.WSToken {
				maskWords = append(maskWords, escaped)
			}
			message = maskResponse(message+": "+err.Error(), maskWords)
		} else {
			message = message + ": " + err.Error()
		}
		return nil, errors.New(message)
	}
	return conn, nil
}

func (h *bridgeHub) readConnection(ctx context.Context, bc *wsConn, cfg Config, sender sdk.Sender) {
	if ctx == nil {
		ctx = context.Background()
	}
	bc.conn.SetReadLimit(wsMaxFrameBytes)
	for {
		messageType, data, err := bc.conn.Read(ctx)
		if err != nil {
			return
		}
		if messageType != websocket.MessageText && messageType != websocket.MessageBinary {
			continue
		}
		if len(data) == 0 || len(data) > wsMaxFrameBytes {
			continue
		}
		event, ok := parseMCEvent(data)
		if !ok {
			continue
		}
		h.forwardMCEvent(ctx, cfg, bc.name, event, sender)
	}
}

func parseBearerHeader(header string) (string, bool) {
	header = strings.TrimSpace(header)
	const prefix = "Bearer "
	if len(header) < len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	raw := strings.TrimSpace(header[len(prefix):])
	token, err := url.QueryUnescape(raw)
	if err != nil {
		return "", false
	}
	return token, true
}

type mcInboundEvent struct {
	Kind       string
	ServerName string
	Player     string
	Message    string
}

func parseMCEvent(data []byte) (mcInboundEvent, bool) {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil || root == nil {
		return mcInboundEvent{}, false
	}
	eventName := stringValue(root, "event_name")
	postType := stringValue(root, "post_type")
	subType := stringValue(root, "sub_type")
	kind := resolveMCEventKind(eventName, postType, subType)
	if kind == "" {
		return mcInboundEvent{}, false
	}
	event := mcInboundEvent{
		Kind:       kind,
		ServerName: strings.TrimSpace(stringValue(root, "server_name")),
		Player:     extractPlayerNickname(root),
		Message:    extractEventMessage(root),
	}
	return event, true
}

func resolveMCEventKind(eventName, postType, subType string) string {
	for _, candidate := range []string{eventName, subType, postType} {
		if kind := canonicalEventKind(candidate); kind != "" {
			return kind
		}
	}
	if strings.EqualFold(strings.TrimSpace(postType), "message") && strings.TrimSpace(subType) == "" {
		return "chat"
	}
	return ""
}

func canonicalEventKind(token string) string {
	lower := strings.ToLower(strings.TrimSpace(token))
	switch lower {
	case "chat", "playerchat", "player_chat", "playerchatevent", "asyncplayerchatevent", "player_async_chat_event":
		return "chat"
	case "join", "playerjoin", "player_join", "playerjoinevent":
		return "join"
	case "quit", "leave", "playerquit", "playerleave", "player_quit", "player_leave", "playerquitevent", "playerleaveevent":
		return "quit"
	case "death", "playerdeath", "playerdeathevent", "player_death":
		return "death"
	}
	switch {
	case strings.Contains(lower, "chatevent") || strings.Contains(lower, "playerchat"):
		return "chat"
	case strings.Contains(lower, "joinevent") || strings.Contains(lower, "playerjoin"):
		return "join"
	case strings.Contains(lower, "quitevent") || strings.Contains(lower, "leaveevent"):
		return "quit"
	case strings.Contains(lower, "deathevent") || strings.Contains(lower, "playerdeath"):
		return "death"
	}
	return ""
}

func stringValue(root map[string]any, key string) string {
	value, ok := root[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

func extractPlayerNickname(root map[string]any) string {
	if player, ok := root["player"]; ok {
		switch typed := player.(type) {
		case map[string]any:
			for _, key := range []string{"nickname", "name", "display_name", "username"} {
				if value := strings.TrimSpace(stringValue(typed, key)); value != "" {
					return value
				}
			}
		case string:
			if value := strings.TrimSpace(typed); value != "" {
				return value
			}
		}
	}
	for _, key := range []string{"nickname", "player_name", "player_nickname"} {
		if value := strings.TrimSpace(stringValue(root, key)); value != "" {
			return value
		}
	}
	return ""
}

func extractEventMessage(root map[string]any) string {
	for _, key := range []string{"message", "content", "death_message"} {
		raw, ok := root[key]
		if !ok {
			continue
		}
		if text := extractTextValue(raw); strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func extractTextValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		var builder strings.Builder
		for _, item := range typed {
			builder.WriteString(extractTextValue(item))
		}
		return builder.String()
	case map[string]any:
		if data, ok := typed["data"].(map[string]any); ok {
			if text, ok := data["text"].(string); ok {
				return text
			}
		}
		var builder strings.Builder
		if text, ok := typed["text"].(string); ok {
			builder.WriteString(text)
		}
		if extra, ok := typed["extra"]; ok {
			builder.WriteString(extractTextValue(extra))
		}
		if builder.Len() > 0 {
			return builder.String()
		}
		if message, ok := typed["message"]; ok {
			return extractTextValue(message)
		}
	}
	return ""
}

func formatMCEvent(event mcInboundEvent, connectionServer string) string {
	server := strings.TrimSpace(event.ServerName)
	if server == "" {
		server = strings.TrimSpace(connectionServer)
	}
	if server == "" {
		server = "Minecraft"
	}
	player := strings.TrimSpace(event.Player)
	if player == "" {
		player = "未知玩家"
	}
	switch event.Kind {
	case "chat":
		message := strings.TrimSpace(event.Message)
		if message == "" {
			return fmt.Sprintf("[%s] <%s>", server, player)
		}
		return fmt.Sprintf("[%s] <%s> %s", server, player, message)
	case "join":
		return fmt.Sprintf("[%s] %s 加入了游戏", server, player)
	case "quit":
		return fmt.Sprintf("[%s] %s 离开了游戏", server, player)
	case "death":
		message := strings.TrimSpace(event.Message)
		if message == "" {
			message = fmt.Sprintf("%s 死亡了", player)
		}
		return fmt.Sprintf("[%s] %s", server, message)
	}
	return ""
}

func eventAllowed(events []string, kind string) bool {
	if kind == "" {
		return false
	}
	if len(events) == 0 {
		for _, event := range defaultSyncEvents {
			if event == kind {
				return true
			}
		}
		return false
	}
	for _, event := range events {
		if canonicalEventKind(event) == kind || strings.EqualFold(strings.TrimSpace(event), kind) {
			return true
		}
	}
	return false
}

func (h *bridgeHub) forwardMCEvent(ctx context.Context, cfg Config, connectionServer string, event mcInboundEvent, sender sdk.Sender) {
	if sender == nil {
		return
	}
	server, ok := findServerForEvent(cfg, connectionServer, event.ServerName)
	if !ok || !server.ChatSyncEnabled {
		return
	}
	if !eventAllowed(server.SyncEvents, event.Kind) {
		return
	}
	text := formatMCEvent(event, connectionServer)
	if text == "" {
		return
	}
	for _, groupID := range server.GroupIDs {
		if groupID <= 0 {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		sendCtx, cancel := context.WithTimeout(ctx, wsSendTimeout)
		_, err := sender.SendMessage(sendCtx, sdk.Outgoing{
			MessageType: "group",
			GroupID:     groupID,
			Message:     []sdk.Segment{sdk.Text(text)},
		})
		cancel()
		_ = err
	}
}

func findServerForEvent(cfg Config, connectionServer, eventServer string) (ServerConfig, bool) {
	if server, ok := findServerByName(cfg.Servers, connectionServer); ok {
		return server, true
	}
	if server, ok := findServerByName(cfg.Servers, eventServer); ok {
		return server, true
	}
	return ServerConfig{}, false
}

func findServerByName(servers []ServerConfig, name string) (ServerConfig, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return ServerConfig{}, false
	}
	for _, server := range servers {
		if strings.TrimSpace(server.Name) == name {
			return server, true
		}
	}
	for _, server := range servers {
		if strings.TrimSpace(server.Host) == name {
			return server, true
		}
	}
	return ServerConfig{}, false
}

func serverDisplayName(server ServerConfig) string {
	name := strings.TrimSpace(server.Name)
	if name != "" {
		return name
	}
	host := strings.TrimSpace(server.Host)
	if host != "" {
		return host
	}
	return "Minecraft"
}

func buildSpeakerPrefix(senderName, groupName string, sendGroupName bool, sayPrefix string) string {
	var builder strings.Builder
	groupName = strings.TrimSpace(groupName)
	senderName = strings.TrimSpace(senderName)
	if sendGroupName && groupName != "" {
		builder.WriteString("[")
		builder.WriteString(groupName)
		builder.WriteString("] ")
	}
	if senderName == "" && builder.Len() == 0 {
		return ""
	}
	builder.WriteString(senderName)
	builder.WriteString(sayPrefix)
	return builder.String()
}

func textComponent(text string) map[string]any {
	return map[string]any{
		"type": "text",
		"data": map[string]any{
			"text":  text,
			"color": "white",
		},
	}
}

func imageSegmentURL(segment sdk.Segment) string {
	if segment.Data == nil {
		return ""
	}
	for _, key := range []string{"url", "file"} {
		value, ok := segment.Data[key].(string)
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" || strings.HasPrefix(value, "base64://") {
			continue
		}
		return value
	}
	return ""
}

func imageTextComponent(segment sdk.Segment, chatImage bool) map[string]any {
	imageURL := imageSegmentURL(segment)
	if chatImage && imageURL != "" {
		return map[string]any{
			"type": "text",
			"data": map[string]any{
				"text":  "[CICode,url=" + imageURL + "]",
				"color": "aqua",
			},
		}
	}
	data := map[string]any{
		"text":  "[图片]",
		"color": "aqua",
	}
	if imageURL != "" {
		data["hover"] = "点击查看图片"
		data["click"] = imageURL
	}
	return map[string]any{"type": "text", "data": data}
}

func buildBroadcastPayload(senderName, groupName string, sendGroupName bool, sayPrefix string, chatImage bool, segments []sdk.Segment) map[string]any {
	message := make([]any, 0, len(segments)+1)
	if prefix := buildSpeakerPrefix(senderName, groupName, sendGroupName, sayPrefix); prefix != "" {
		message = append(message, textComponent(prefix))
	}
	for _, segment := range segments {
		switch strings.ToLower(strings.TrimSpace(segment.Type)) {
		case "text":
			if text, ok := segment.Data["text"].(string); ok && text != "" {
				message = append(message, textComponent(text))
			}
		case "image":
			message = append(message, imageTextComponent(segment, chatImage))
		}
	}
	return map[string]any{
		"api": "broadcast",
		"data": map[string]any{
			"message": message,
		},
		"echo": "1",
	}
}

func broadcastTextFromPayload(payload map[string]any) string {
	data, _ := payload["data"].(map[string]any)
	message, _ := data["message"].([]any)
	var builder strings.Builder
	for _, item := range message {
		component, _ := item.(map[string]any)
		componentData, _ := component["data"].(map[string]any)
		if text, ok := componentData["text"].(string); ok {
			builder.WriteString(text)
		}
	}
	return builder.String()
}

type textComponentJSON struct {
	Text string `json:"text"`
}

func marshalTextComponent(text string) string {
	encoded, _ := json.Marshal(textComponentJSON{Text: text})
	return string(encoded)
}

func buildTellrawCommand(text string) string {
	return "tellraw @a " + marshalTextComponent(text)
}

func buildTitlePayload(title, subtitle string) map[string]any {
	return map[string]any{
		"api": "send_title",
		"data": map[string]any{
			"title":    title,
			"subtitle": subtitle,
		},
		"echo": "1",
	}
}

func buildActionbarPayload(text string) map[string]any {
	return map[string]any{
		"api": "send_actionbar",
		"data": map[string]any{
			"message": text,
		},
		"echo": "1",
	}
}

func buildTitleFallbackCommands(title, subtitle string) []string {
	commands := []string{"title @a title " + marshalTextComponent(title)}
	if strings.TrimSpace(subtitle) != "" {
		commands = append(commands, "title @a subtitle "+marshalTextComponent(subtitle))
	}
	return commands
}

func buildActionbarFallbackCommand(text string) string {
	return "title @a actionbar " + marshalTextComponent(text)
}

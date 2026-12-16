package loadgen

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// session 负责一条 WebSocket 连接上的协议交互：接收被测机器人的动作请求并
// 应答，推送消息事件，并把回复动作与推送事件配对成延迟样本。
type session struct {
	cfg   Config
	conn  *websocket.Conn
	log   *slog.Logger
	gen   *generator
	msgID int64
	// listener 仅 server 模式非空：被测机器人断线后可再次接入并续跑负载，
	// 用于穿越机器级 IO 停滞等短暂断连（2026-11-15 加固）。
	listener *listener
	readErrs chan error

	mu          sync.Mutex
	events      []EventRecord
	sentIndex   map[int64]int // seq -> events 下标
	sentAt      map[int64]int64
	actionCount int
	actionErrs  int
	textReplies int
	textSamples []string
	writeMu     sync.Mutex
	// reconnects 只由开环写协程读写：同一时刻只有一个发送者在跑。
	reconnects int
}

func newSession(cfg Config, conn *websocket.Conn, log *slog.Logger) *session {
	return &session{
		cfg: cfg, conn: conn, log: log, gen: newGenerator(cfg.Workload),
		sentIndex: make(map[int64]int), sentAt: make(map[int64]int64),
	}
}

// readLoop 读取指定连接直到出错或 ctx 结束；重连后由调用方对新连接再次启动。
func (s *session) readLoop(ctx context.Context, conn *websocket.Conn) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		readCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		_, data, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			return err
		}
		s.handleIncoming(data)
	}
}

// startRead 为连接启动读循环；重连后对新连接再次调用，错误汇入同一通道。
func (s *session) startRead(ctx context.Context, conn *websocket.Conn) {
	if s.readErrs == nil {
		s.readErrs = make(chan error, 8)
	}
	go func() { s.readErrs <- s.readLoop(ctx, conn) }()
}

// readErrors 返回读循环错误通道。
func (s *session) readErrors() <-chan error { return s.readErrs }

// currentConn 返回当前连接；没有连接时返回 nil。
func (s *session) currentConn() *websocket.Conn {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn
}

// reconnectable 表示断线后能否在同一负载会话内等待被测机器人重新接入。
func (s *session) reconnectable() bool { return s.listener != nil }

// reconnect 关闭旧连接并等待被测机器人重新接入；成功后由调用方对新连接重启
// 读循环。被测机器人自身的重连退避在 0.5-2s 量级，这里给 60s 接入期限。
func (s *session) reconnect(ctx context.Context, log *slog.Logger) (*websocket.Conn, error) {
	s.writeMu.Lock()
	old := s.conn
	s.conn = nil
	s.writeMu.Unlock()
	if old != nil {
		_ = old.Close(websocket.StatusInternalError, "loadgen reconnecting")
	}
	acceptCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	conn, err := s.listener.accept(acceptCtx)
	if err != nil {
		return nil, fmt.Errorf("等待被测机器人重连失败: %w", err)
	}
	s.writeMu.Lock()
	s.conn = conn
	s.writeMu.Unlock()
	log.Warn("被测机器人重连成功，继续负载", "mode", s.cfg.Mode)
	return conn, nil
}

type incomingAction struct {
	Action string          `json:"action"`
	Params json.RawMessage `json:"params"`
	Echo   string          `json:"echo"`
}

// flexInt 兼容 OneBot 实现把 ID 序列化为字符串或数字两种形式。
type flexInt int64

func (f *flexInt) UnmarshalJSON(data []byte) error {
	text := strings.Trim(string(data), `"`)
	if text == "" || text == "null" {
		*f = 0
		return nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = flexInt(value)
	return nil
}

type actionParams struct {
	MessageType string            `json:"message_type"`
	UserID      flexInt           `json:"user_id"`
	GroupID     flexInt           `json:"group_id"`
	Message     []protocolSegment `json:"message"`
}

type protocolSegment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

func (s *session) handleIncoming(data []byte) {
	var request incomingAction
	if err := json.Unmarshal(data, &request); err != nil || request.Echo == "" || request.Action == "" {
		// 被测机器人不会主动推送事件给负载器；忽略无法解析的数据帧。
		s.log.Debug("忽略数据帧", "bytes", len(data))
		return
	}

	payload := s.respond(request)
	if payload == nil {
		return
	}
	if err := s.write(payload); err != nil {
		s.mu.Lock()
		s.actionErrs++
		s.mu.Unlock()
		s.log.Warn("发送动作应答失败", "error", err)
	}
}

// respond 生成动作应答负载并更新配对计数；payload 为 nil 表示无需应答。
func (s *session) respond(request incomingAction) []byte {
	s.mu.Lock()
	s.actionCount++
	s.mu.Unlock()

	response := map[string]any{
		"status":  "ok",
		"retcode": 0,
		"echo":    request.Echo,
	}
	switch request.Action {
	case "send_msg", "send_private_msg", "send_group_msg":
		s.mu.Lock()
		s.msgID++
		messageID := s.msgID
		s.mu.Unlock()
		response["data"] = map[string]any{"message_id": messageID}

		var params actionParams
		if err := json.Unmarshal(request.Params, &params); err != nil {
			s.mu.Lock()
			s.actionErrs++
			s.mu.Unlock()
			s.log.Warn("回复动作参数无法解析", "error", err)
			break
		}
		text := ""
		for _, segment := range params.Message {
			if segment.Type == "text" {
				if value, ok := segment.Data["text"].(string); ok {
					text += value
				}
			}
		}
		// 非序号文本回复（#ping/#help 固定文本、渲染降级文本）单独计数并保留
		// 前几个样本：render 负载用它证明"渲染失败有降级文本"。
		if text != "" && extractSequence(text) == 0 {
			s.mu.Lock()
			s.textReplies++
			if len(s.textSamples) < 10 {
				duplicate := false
				for _, sample := range s.textSamples {
					if sample == text {
						duplicate = true
						break
					}
				}
				if !duplicate {
					s.textSamples = append(s.textSamples, text)
				}
			}
			s.mu.Unlock()
		}
		s.recordReply(text, time.Now())
	case "get_login_info":
		response["data"] = map[string]any{"user_id": s.cfg.SelfID, "nickname": "bench-impl"}
	case "get_guild_service_profile":
		response["data"] = map[string]any{}
	case "get_online_clients":
		response["data"] = map[string]any{}
		response["clients"] = []any{}
	case "get_version_info":
		response["data"] = map[string]any{
			"app_name": "bench-impl", "app_version": "1.0.0", "protocol_version": "v11",
		}
	case "get_cookies":
		response["data"] = map[string]any{}
		response["cookies"] = ""
	case "get_csrf_token":
		response["data"] = map[string]any{}
		response["token"] = 0
	case "get_friend_list":
		response["data"] = []any{}
	case "get_group_list":
		response["data"] = []any{map[string]any{
			"group_id": s.cfg.GroupID, "group_name": "bench-group",
			"member_count": 2, "max_member_count": 200,
		}}
	case "get_group_member_list":
		response["data"] = []any{
			map[string]any{"user_id": s.cfg.SelfID, "nickname": "bench-impl", "card": "bench-impl", "role": "owner"},
			map[string]any{"user_id": s.cfg.UserID, "nickname": "bench-user", "card": "bench-user", "role": "member"},
		}
	default:
		response["data"] = map[string]any{}
	}

	payload, err := json.Marshal(response)
	if err != nil {
		s.mu.Lock()
		s.actionErrs++
		s.mu.Unlock()
		s.log.Error("编码动作应答失败", "error", err)
		return nil
	}
	return payload
}

// recordReply 用回复文本配对延迟；带序号的回复可精确配对，固定文本回复忽略。
func (s *session) recordReply(text string, at time.Time) {
	seq := extractSequence(text)
	if seq == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, ok := s.sentIndex[seq]
	if !ok {
		s.actionErrs++
		s.log.Warn("收到未推送序号的回复", "seq", seq)
		return
	}
	if s.events[index].ReplyNS != 0 {
		s.actionErrs++
		s.log.Warn("同一序号收到重复回复", "seq", seq)
		return
	}
	start, ok := s.sentAt[seq]
	var latency time.Duration
	if ok {
		latency = clockDuration(start, clockNow())
	} else {
		// 兼容直接构造 EventRecord 的调用方和旧结果回放；push 路径总是写入
		// 高精度计时起点。
		latency = time.Duration(at.UnixNano() - s.events[index].SentNS)
	}
	if latency < 0 {
		latency = 0
	}
	delete(s.sentAt, seq)
	s.events[index].ReplyNS = at.UnixNano()
	s.events[index].LatencyMS = float64(latency) / 1e6
}

func (s *session) write(payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return s.conn.Write(writeCtx, websocket.MessageText, payload)
}

// push 发送一条私聊消息事件并记录测量起点。基准 v1 只用私聊：旧版群消息
// 带 groupCD/singleCD/1 秒文本去重，而 Go 版尚未实现这些功能，混入会变成
// 功能差异对比而不是性能对比。
//
// 配对索引在 write 之前登记：被测端可能在同一微秒内写回同序号回复，若等
// write 返回才登记，快速回包会被当成未配对文本丢失延迟样本。write 失败时
// 回滚未收到回复的槽位，避免 pushWithRecovery 重试同一 spec 产生重复记录。
func (s *session) push(ctx context.Context, spec messageSpec, index int) error {
	at := time.Now()
	startQPC := clockNow()
	payload, messageType, err := s.buildEvent(spec, index, at)
	if err != nil {
		return err
	}
	recIdx := s.preRecordPush(at, index, spec, messageType, startQPC)
	if err := s.write(payload); err != nil {
		s.rollbackPush(recIdx, spec)
		return err
	}
	return nil
}

// buildEvent 构造一条消息事件的 JSON 载荷；消息号与时间戳在此一次性分配。
func (s *session) buildEvent(spec messageSpec, index int, at time.Time) ([]byte, string, error) {
	messageType := s.cfg.MessageType
	userID := s.cfg.UserID
	groupID := int64(0)
	if messageType == "group" {
		groupID = s.cfg.GroupID + int64(index%s.cfg.GroupCount)
		userID = s.cfg.UserID + int64(index%s.cfg.UserCount)
	}
	s.mu.Lock()
	s.msgID++
	messageID := s.msgID
	s.mu.Unlock()
	event := map[string]any{
		"time":         at.Unix(),
		"self_id":      s.cfg.SelfID,
		"post_type":    "message",
		"message_type": messageType,
		"message_id":   messageID,
		"message": []map[string]any{{
			"type": "text",
			"data": map[string]any{"text": spec.Text},
		}},
		"raw_message": spec.Text,
		"sender": map[string]any{
			"user_id": userID, "nickname": "bench-user",
			"sex": "unknown", "age": 18,
		},
	}
	if messageType == "group" {
		// 真实 OneBot 实现在群消息里通常也带顶层 user_id；带上它让
		// Runtime.UserID 与 sender.user_id 一致（此前不带，结合核心解码
		// 缺陷导致群内用户维度失效）。
		event["user_id"] = userID
		event["group_id"] = groupID
		event["sub_type"] = "normal"
		event["sender"].(map[string]any)["role"] = "member"
	} else {
		event["user_id"] = userID
		event["sub_type"] = "friend"
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return nil, "", fmt.Errorf("编码事件失败: %w", err)
	}
	return payload, messageType, nil
}

// preRecordPush 在写入前登记闭环节奏的测量记录与配对索引：起点是推送前
// 一刻，回复可在 write 返回前完成配对。返回记录下标供失败回滚。
func (s *session) preRecordPush(at time.Time, index int, spec messageSpec, messageType string, startQPC int64) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := EventRecord{
		Index: index, Seq: spec.Seq, Text: spec.Text, SentNS: at.UnixNano(),
		MessageType: messageType,
	}
	s.events = append(s.events, record)
	recordIndex := len(s.events) - 1
	if spec.Seq > 0 {
		s.sentIndex[spec.Seq] = recordIndex
		s.sentAt[spec.Seq] = startQPC
	}
	return recordIndex
}

// rollbackPush removes a pre-registered slot whose write failed, unless a real
// reply already paired with it in the meantime. The closed-loop/burst sender is
// the only appender, so a rollback is normally the tail and shrinks cleanly;
// a non-tail slot without a reply is marked dropped rather than leaving a hole.
func (s *session) rollbackPush(recordIndex int, spec messageSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if recordIndex < 0 || recordIndex >= len(s.events) {
		return
	}
	if s.events[recordIndex].ReplyNS != 0 {
		return
	}
	if spec.Seq > 0 {
		if index, ok := s.sentIndex[spec.Seq]; ok && index == recordIndex {
			delete(s.sentIndex, spec.Seq)
			delete(s.sentAt, spec.Seq)
		}
	}
	if recordIndex == len(s.events)-1 {
		s.events = s.events[:recordIndex]
		return
	}
	s.events[recordIndex].Dropped = true
	s.events[recordIndex].DropReason = dropReasonWriteError
}

// prepareOpenLoopJob 构造一条开环事件并立即登记计划记录：延迟起点固定为计划
// 时刻 plannedQPC，写入完成时只补 sent_ns。排队等待与写阻塞因此计入延迟样本，
// 而不是被节奏漂移掩盖（协调遗漏修正）。
func (s *session) prepareOpenLoopJob(index int, spec messageSpec, planned time.Time, plannedQPC int64) (writeJob, error) {
	payload, messageType, err := s.buildEvent(spec, index, planned)
	if err != nil {
		return writeJob{}, err
	}
	job := writeJob{
		index: index, seq: spec.Seq, text: spec.Text, messageType: messageType,
		planned: planned, plannedQPC: plannedQPC, payload: payload,
	}
	s.mu.Lock()
	s.events = append(s.events, EventRecord{
		Index: index, Seq: spec.Seq, Text: spec.Text, MessageType: messageType,
		PlannedNS: planned.UnixNano(),
	})
	job.record = len(s.events) - 1
	if spec.Seq > 0 {
		s.sentIndex[spec.Seq] = job.record
		s.sentAt[spec.Seq] = plannedQPC
	}
	s.mu.Unlock()
	return job, nil
}

// sendOpenLoopJob 发送一条已构造的载荷；断线时按既有上限等待重连后重试同一条。
func (s *session) sendOpenLoopJob(ctx context.Context, job writeJob) error {
	err := s.write(job.payload)
	for err != nil && s.reconnectable() && s.reconnects < maxLoadReconnects && ctx.Err() == nil {
		s.reconnects++
		s.log.Warn("开环推送失败，等待重连后重试", "index", job.index, "error", err, "attempt", s.reconnects)
		conn, rerr := s.reconnect(ctx, s.log)
		if rerr != nil {
			err = fmt.Errorf("推送第 %d 条失败且重连失败: %w", job.index, rerr)
			break
		}
		s.startRead(ctx, conn)
		err = s.write(job.payload)
	}
	s.mu.Lock()
	if job.record >= 0 && job.record < len(s.events) {
		if err == nil {
			s.events[job.record].SentNS = time.Now().UnixNano()
			// 实际写入完成相对计划时刻的偏移：含调度延迟、排队等待与写阻塞。
			s.events[job.record].ScheduleSlipMS = float64(time.Since(job.planned)) / 1e6
		} else {
			s.events[job.record].Dropped = true
			s.events[job.record].DropReason = dropReasonWriteError
		}
	}
	s.mu.Unlock()
	return err
}

// dropOpenLoopJob 把队列已满的槽位标记为反压丢弃：记录仍留在 events 里，
// 因此缺失统计不会漏掉它。
func (s *session) dropOpenLoopJob(job writeJob) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.record >= 0 && job.record < len(s.events) {
		s.events[job.record].Dropped = true
		s.events[job.record].DropReason = dropReasonBackpressure
	}
}

// events 返回测量记录的拷贝。
func (s *session) eventRecords() []EventRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]EventRecord(nil), s.events...)
}

func (s *session) counters() (int, int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actionCount, s.actionErrs, s.msgID
}

// textReplyStats 返回非序号文本回复计数与前几个去重样本。
func (s *session) textReplyStats() (int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.textReplies, append([]string(nil), s.textSamples...)
}

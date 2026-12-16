// Command liveprobe is the one explicitly enabled live-send entry point for
// the SnowLuma integration check.
//
// It is deliberately separate from cmd/handshake, which is restricted to
// read-only actions and a self-send test. This command only sends one short,
// clearly labelled text to the two destinations pinned by the
// OTONASHI_LIVEPROBE_PRIVATE / OTONASHI_LIVEPROBE_GROUP environment variables,
// and checks the logged-in bot against OTONASHI_LIVEPROBE_SELF_ID. Every value
// must be a positive int64; a missing value, a non-positive value, or a
// -private/-group flag that does not match the environment is rejected before
// a connection is dialled. Each destination is sent at most once per
// invocation, and the token comes only from SNOWLUMA_TOKEN so it never appears
// in argv or in the JSON evidence printed to stdout.
//
// Every decision this command reports as success depends on evidence from the
// matching response only: the identity query and the status query must both
// succeed with valid data, online must be explicitly true, and each send must
// return retcode 0 together with an exactly parsed message id. A response
// without a message id is reported as an incomplete receipt and fails the
// invocation; it is not rewritten to zero and it is not retried. The response
// envelope and its data object stay separate, so data cannot replace the
// top-level retcode, and integers are parsed from their exact JSON text instead
// of passing through float64 or hand-written decimal conversion.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	snowLumaEndpoint = "ws://127.0.0.1:3001/"
	liveLabel        = "【Otonashi 联调】"
	privateText      = liveLabel + "受控联调私聊测试，请忽略。"
	groupText        = liveLabel + "受控联调群测试，请忽略。"
)

const (
	envSelfID  = "OTONASHI_LIVEPROBE_SELF_ID"
	envPrivate = "OTONASHI_LIVEPROBE_PRIVATE"
	envGroup   = "OTONASHI_LIVEPROBE_GROUP"
)

type settings struct {
	token   string
	selfID  int64
	private int64
	group   int64
}

// prepare validates every input before the process is allowed to dial. The
// explicit enable flag keeps accidental runs impossible, and the allowed
// destinations come from the environment allowlist rather than from argv
// alone: -private/-group must repeat the same ids exactly.
func prepare(args []string, getenv func(string) string) (settings, error) {
	flags := flag.NewFlagSet("liveprobe", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	enable := flags.Bool("enable-live-send", false, "必须显式传入才会发送任何消息")
	private := flags.Int64("private", 0, "授权私聊 QQ；必须与环境变量允许列表一致")
	group := flags.Int64("group", 0, "授权测试群；必须与环境变量允许列表一致")
	if err := flags.Parse(args); err != nil {
		return settings{}, err
	}
	if flags.NArg() != 0 {
		return settings{}, errors.New("不接受位置参数")
	}
	if !*enable {
		return settings{}, errors.New("-enable-live-send 必须显式传入")
	}
	selfID, err := positiveEnvID(getenv, envSelfID)
	if err != nil {
		return settings{}, err
	}
	privateTarget, err := positiveEnvID(getenv, envPrivate)
	if err != nil {
		return settings{}, err
	}
	groupTarget, err := positiveEnvID(getenv, envGroup)
	if err != nil {
		return settings{}, err
	}
	if *private != privateTarget {
		return settings{}, fmt.Errorf("-private 必须与 %s 一致（%d）", envPrivate, privateTarget)
	}
	if *group != groupTarget {
		return settings{}, fmt.Errorf("-group 必须与 %s 一致（%d）", envGroup, groupTarget)
	}
	token := getenv("SNOWLUMA_TOKEN")
	if strings.TrimSpace(token) == "" {
		return settings{}, errors.New("未设置 SNOWLUMA_TOKEN")
	}
	return settings{token: token, selfID: selfID, private: *private, group: *group}, nil
}

// positiveEnvID reads one required allowlist entry. Empty, non-numeric,
// zero and negative values all fail closed before any connection is dialled.
func positiveEnvID(getenv func(string) string, name string) (int64, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return 0, fmt.Errorf("未设置 %s", name)
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s 必须是正整数", name)
	}
	return value, nil
}

// sendEvidence records one attempted send. Receipt is one of:
//   - "confirmed": retcode 0 and a message id parsed exactly from data;
//   - "failed": the response arrived but retcode was non-zero;
//   - "incomplete": retcode 0 but the receipt had no usable message id, so the
//     command must not claim the message was sent;
//   - "error": no usable response arrived for this action.
//
// retcode and message_id are pointers so an absent value is omitted instead of
// being printed as a fabricated zero.
type sendEvidence struct {
	Action      string `json:"action"`
	MessageType string `json:"message_type"`
	Target      int64  `json:"target"`
	Echo        string `json:"echo"`
	Retcode     *int64 `json:"retcode,omitempty"`
	MessageID   *int64 `json:"message_id,omitempty"`
	Receipt     string `json:"receipt"`
	At          string `json:"at"`
}

type report struct {
	BotID  int64          `json:"bot_id"`
	Online bool           `json:"online"`
	Sends  []sendEvidence `json:"sends"`
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr, snowLumaEndpoint))
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, endpoint string) int {
	options, err := prepare(args, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "liveprobe 拒绝执行：%v\n", err)
		return 2
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	header := make(http.Header)
	header.Set("Authorization", "Bearer "+options.token)
	conn, _, err := websocket.Dial(dialCtx, endpoint, &websocket.DialOptions{HTTPHeader: header})
	cancel()
	if err != nil {
		fmt.Fprintf(stderr, "WS 握手失败：%v\n", err)
		return 2
	}
	defer conn.CloseNow()

	login, err := call(ctx, conn, "get_login_info", map[string]any{}, "liveprobe-get_login_info")
	if err != nil {
		fmt.Fprintf(stderr, "get_login_info 失败：%v\n", err)
		return 2
	}
	if login.Retcode != 0 {
		fmt.Fprintf(stderr, "get_login_info retcode=%d；未发送任何消息。\n", login.Retcode)
		return 2
	}
	selfID, err := dataInt64(login.Data, "user_id")
	if err != nil {
		fmt.Fprintf(stderr, "get_login_info 返回的身份数据无效：%v；未发送任何消息。\n", err)
		return 2
	}
	if selfID != options.selfID {
		fmt.Fprintf(stderr, "身份不符：get_login_info 返回 %d，期望 %d；未发送任何消息。\n", selfID, options.selfID)
		return 2
	}

	status, err := call(ctx, conn, "get_status", map[string]any{}, "liveprobe-get_status")
	if err != nil {
		fmt.Fprintf(stderr, "get_status 失败：%v；未发送任何消息。\n", err)
		return 2
	}
	if status.Retcode != 0 {
		fmt.Fprintf(stderr, "get_status retcode=%d；未发送任何消息。\n", status.Retcode)
		return 2
	}
	online, err := dataBool(status.Data, "online")
	if err != nil {
		fmt.Fprintf(stderr, "get_status 返回的在线状态无效：%v；未发送任何消息。\n", err)
		return 2
	}
	if !online {
		fmt.Fprintf(stderr, "get_status 明确返回 online=false；未发送任何消息。\n")
		return 2
	}

	evidence := report{BotID: selfID, Online: online, Sends: make([]sendEvidence, 0, 2)}
	exit := 0
	for _, target := range []struct {
		messageType string
		id          int64
		text        string
		echo        string
	}{
		{messageType: "private", id: options.private, text: privateText, echo: "liveprobe-private"},
		{messageType: "group", id: options.group, text: groupText, echo: "liveprobe-group"},
	} {
		action := "send_" + target.messageType + "_msg"
		params := map[string]any{"message": []map[string]any{{"type": "text", "data": map[string]any{"text": target.text}}}}
		if target.messageType == "group" {
			params["message_type"] = "group"
			params["group_id"] = target.id
		} else {
			params["message_type"] = "private"
			params["user_id"] = target.id
		}
		response, callErr := call(ctx, conn, action, params, target.echo)
		item := sendEvidence{
			Action: action, MessageType: target.messageType, Target: target.id, Echo: target.echo,
			At: time.Now().Format(time.RFC3339),
		}
		switch {
		case callErr != nil:
			item.Receipt = "error"
			fmt.Fprintf(stderr, "%s 发送调用失败：%v\n", target.echo, callErr)
			exit = 1
		default:
			retcode := response.Retcode
			item.Retcode = &retcode
			if retcode != 0 {
				item.Receipt = "failed"
				fmt.Fprintf(stderr, "%s retcode=%d\n", target.echo, retcode)
				exit = 1
				break
			}
			messageID, idErr := dataInt64(response.Data, "message_id")
			if idErr != nil {
				// retcode 0 alone is not a send receipt: report the incomplete
				// evidence, never substitute zero, and never retry the send.
				item.Receipt = "incomplete"
				fmt.Fprintf(stderr, "%s retcode=0 但发送回执缺少有效 message_id（%v）；无法确认发送结果，按凭证不完整处理，不重试。\n", target.echo, idErr)
				exit = 1
				break
			}
			item.MessageID = &messageID
			item.Receipt = "confirmed"
		}
		evidence.Sends = append(evidence.Sends, item)
	}

	encoded, err := json.Marshal(evidence)
	if err != nil {
		fmt.Fprintf(stderr, "编码证据失败：%v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, string(encoded))
	return exit
}

// reply keeps the response envelope and its data object separate. Data can
// never overwrite the top-level retcode or status, which is the boundary the
// previous flattened map lost.
type reply struct {
	Status  string
	Retcode int64
	Data    json.RawMessage
}

// call sends one action and returns the matching response envelope. It skips
// every frame whose echo is absent, not a string, or belongs to another
// request, so an unrelated response can never supply this request's retcode or
// message id. Envelope fields are parsed from their exact JSON bytes: retcode
// must be an integer, and data is left unparsed for the field-level helpers.
func call(ctx context.Context, conn *websocket.Conn, action string, params map[string]any, echo string) (*reply, error) {
	request, err := json.Marshal(map[string]any{"action": action, "params": params, "echo": echo})
	if err != nil {
		return nil, err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := conn.Write(writeCtx, websocket.MessageText, request); err != nil {
		return nil, err
	}
	readCtx, cancelRead := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRead()
	for {
		_, payload, err := conn.Read(readCtx)
		if err != nil {
			return nil, err
		}
		var frame map[string]json.RawMessage
		if err := json.Unmarshal(payload, &frame); err != nil {
			return nil, err
		}
		var frameEcho string
		if raw, ok := frame["echo"]; ok {
			if err := json.Unmarshal(raw, &frameEcho); err != nil {
				// A non-string echo cannot identify the response we sent.
				continue
			}
		}
		if frameEcho != echo {
			continue
		}
		rawRetcode, ok := frame["retcode"]
		if !ok {
			return nil, fmt.Errorf("%s 响应缺少 retcode", action)
		}
		retcode, err := parseJSONInt64(rawRetcode)
		if err != nil {
			return nil, fmt.Errorf("%s 响应 retcode 无效：%w", action, err)
		}
		result := &reply{Retcode: retcode, Data: frame["data"]}
		if raw, ok := frame["status"]; ok {
			var status string
			if json.Unmarshal(raw, &status) == nil {
				result.Status = status
			}
		}
		return result, nil
	}
}

// dataInt64 reads one field from the already separated data object. Missing,
// null, non-object data, string, fractional and overflowing values are all
// errors; negative values are accepted because a legitimate message id may be
// negative.
func dataInt64(data json.RawMessage, key string) (int64, error) {
	raw, err := dataField(data, key)
	if err != nil {
		return 0, err
	}
	value, err := parseJSONInt64(raw)
	if err != nil {
		return 0, fmt.Errorf("%s 无效：%w", key, err)
	}
	return value, nil
}

func dataBool(data json.RawMessage, key string) (bool, error) {
	raw, err := dataField(data, key)
	if err != nil {
		return false, err
	}
	value, err := parseJSONBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s 无效：%w", key, err)
	}
	return value, nil
}

func dataField(data json.RawMessage, key string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("响应缺少 data")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("响应 data 为 null")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, errors.New("响应 data 不是 JSON 对象")
	}
	raw, ok := fields[key]
	if !ok {
		return nil, fmt.Errorf("data 缺少 %s", key)
	}
	return raw, nil
}

func parseJSONInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, errors.New("值为空")
	}
	// strconv.ParseInt accepts the exact JSON integer text and nothing else:
	// quoted strings, null, booleans, decimals, exponents and values beyond
	// int64 all fail instead of being rounded or truncated.
	value, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("不是精确的 int64 整数（收到 %s）", describeJSON(trimmed))
	}
	return value, nil
}

func parseJSONBool(raw json.RawMessage) (bool, error) {
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("不是 JSON 布尔值（收到 %s）", describeJSON(raw))
	}
}

// describeJSON keeps malformed-field errors short; response data never carries
// the token, but a huge echoed value should not flood stderr either.
func describeJSON(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 32 {
		return string(trimmed[:32]) + "…"
	}
	return string(trimmed)
}

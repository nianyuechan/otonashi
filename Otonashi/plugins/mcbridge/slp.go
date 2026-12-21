package mcbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	slpProtocolVersion    = 765
	slpNextStateStatus    = 1
	slpMaxStatusJSON      = 256 << 10
	slpMaxSamplePlayers   = 12
	slpMaxFaviconBytes    = 128 << 10
	slpMaxStatusFrameSize = slpMaxStatusJSON + 32
	slpMaxPongFrameSize   = 32
	slpFaviconPrefix      = "data:image/png;base64,"
)

// StatusResult is the normalized status returned by a Minecraft Java server.
type StatusResult struct {
	Address        string
	Version        string
	Protocol       int
	Online         int
	Max            int
	SamplePlayers  []string
	MOTD           string
	FaviconDataURI string
	LatencyMS      int64
}

type parsedServerAddress struct {
	Host         string
	Port         int
	ExplicitPort bool
}

type dialContextFunc func(ctx context.Context, network, address string) (net.Conn, error)

// pingSLP performs a Minecraft Java Server List Ping and returns the normalized
// status, latency, and validated favicon.
func pingSLP(ctx context.Context, address string, allowPrivate bool) (StatusResult, error) {
	return pingSLPWithDialer(ctx, address, allowPrivate, (&net.Dialer{}).DialContext)
}

func pingSLPWithDialer(ctx context.Context, address string, allowPrivate bool, dial dialContextFunc) (StatusResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	parsed, err := parseServerAddress(address)
	if err != nil {
		return StatusResult{}, err
	}

	connectHost := parsed.Host
	connectPort := parsed.Port
	handshakePort := parsed.Port
	if !parsed.ExplicitPort && net.ParseIP(parsed.Host) == nil {
		if srvHost, srvPort, ok := lookupMinecraftSRV(ctx, parsed.Host); ok {
			connectHost = srvHost
			connectPort = srvPort
			handshakePort = srvPort
		}
	}

	ips, err := resolveAndCheckHost(ctx, connectHost, allowPrivate)
	if err != nil {
		return StatusResult{}, err
	}
	var conn net.Conn
	var lastErr error
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return StatusResult{}, err
		}
		target := net.JoinHostPort(ip.String(), strconv.Itoa(connectPort))
		candidate, dialErr := dial(ctx, "tcp", target)
		if dialErr != nil {
			lastErr = dialErr
			continue
		}
		conn = candidate
		break
	}
	if conn == nil {
		if lastErr == nil {
			lastErr = errors.New("无可用目标地址")
		}
		return StatusResult{}, fmt.Errorf("slp: 连接服务器失败: %w", normalizeNetworkError(ctx, lastErr))
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	if err := writeSLPHandshake(conn, parsed.Host, handshakePort); err != nil {
		return StatusResult{}, fmt.Errorf("slp: 发送握手包失败: %w", normalizeNetworkError(ctx, err))
	}
	if err := writeSLPPacket(conn, []byte{0x00}); err != nil {
		return StatusResult{}, fmt.Errorf("slp: 发送状态请求失败: %w", normalizeNetworkError(ctx, err))
	}
	frame, err := readSLPPacket(conn, slpMaxStatusFrameSize)
	if err != nil {
		return StatusResult{}, fmt.Errorf("slp: 读取状态响应失败: %w", normalizeNetworkError(ctx, err))
	}
	result, err := decodeStatusResponse(frame)
	if err != nil {
		return StatusResult{}, err
	}
	result.Address = net.JoinHostPort(parsed.Host, strconv.Itoa(handshakePort))

	start := time.Now()
	var pingPayload [9]byte
	pingPayload[0] = 0x01
	binary.BigEndian.PutUint64(pingPayload[1:], uint64(start.UnixMilli()))
	if err := writeSLPPacket(conn, pingPayload[:]); err != nil {
		return StatusResult{}, fmt.Errorf("slp: 发送 Ping 失败: %w", normalizeNetworkError(ctx, err))
	}
	pong, err := readSLPPacket(conn, slpMaxPongFrameSize)
	if err != nil {
		return StatusResult{}, fmt.Errorf("slp: 读取 Pong 失败: %w", normalizeNetworkError(ctx, err))
	}
	if len(pong) < 9 || pong[0] != 0x01 {
		return StatusResult{}, errors.New("slp: 服务器返回了无效的 Pong 包")
	}
	latency := time.Since(start).Milliseconds()
	if latency < 0 {
		latency = 0
	}
	result.LatencyMS = latency
	return result, nil
}

func parseServerAddress(raw string) (parsedServerAddress, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedServerAddress{}, errors.New("slp: 服务器地址不能为空")
	}
	if strings.ContainsAny(raw, " \t\r\n\x00") {
		return parsedServerAddress{}, errors.New("slp: 服务器地址包含非法空白字符")
	}
	var host string
	port := defaultSLPPort
	explicitPort := false

	if strings.HasPrefix(raw, "[") {
		if strings.HasSuffix(raw, "]") {
			host = raw[1 : len(raw)-1]
		} else {
			h, p, err := net.SplitHostPort(raw)
			if err != nil {
				return parsedServerAddress{}, fmt.Errorf("slp: 无效的 IPv6 地址: %w", err)
			}
			host = h
			parsedPort, err := parsePort(p)
			if err != nil {
				return parsedServerAddress{}, err
			}
			port = parsedPort
			explicitPort = true
		}
	} else if h, p, err := net.SplitHostPort(raw); err == nil {
		host = h
		parsedPort, err := parsePort(p)
		if err != nil {
			return parsedServerAddress{}, err
		}
		port = parsedPort
		explicitPort = true
	} else if ip := net.ParseIP(raw); ip != nil {
		host = raw
	} else if strings.Contains(raw, ":") {
		return parsedServerAddress{}, fmt.Errorf("slp: 无效的服务器地址 %q", raw)
	} else {
		host = raw
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return parsedServerAddress{}, errors.New("slp: 服务器主机不能为空")
	}
	if len(host) > 255 {
		return parsedServerAddress{}, errors.New("slp: 服务器主机名过长")
	}
	return parsedServerAddress{Host: host, Port: port, ExplicitPort: explicitPort}, nil
}

func parsePort(raw string) (int, error) {
	if raw == "" {
		return 0, errors.New("slp: 端口不能为空")
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("slp: 无效端口 %q", raw)
	}
	return port, nil
}

func lookupMinecraftSRV(ctx context.Context, host string) (string, int, bool) {
	if host == "" {
		return "", 0, false
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, records, err := net.DefaultResolver.LookupSRV(lookupCtx, "minecraft", "tcp", host)
	if err != nil {
		return "", 0, false
	}
	for _, record := range records {
		if record == nil {
			continue
		}
		target := strings.TrimSuffix(strings.TrimSpace(record.Target), ".")
		if target == "" || record.Port == 0 {
			continue
		}
		return target, int(record.Port), true
	}
	return "", 0, false
}

func resolveAndCheckHost(ctx context.Context, host string, allowPrivate bool) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		ip = unmapIP(ip)
		if !allowPrivate && blockedIP(ip) {
			return nil, privateHostError(host, ip)
		}
		return []net.IP{ip}, nil
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("slp: 解析主机 %q 失败: %w", host, normalizeNetworkError(ctx, err))
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("slp: 主机 %q 没有可用地址", host)
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		if address.IP == nil {
			return nil, fmt.Errorf("slp: 主机 %q 返回了无效 IP", host)
		}
		ip := unmapIP(address.IP)
		if !allowPrivate && blockedIP(ip) {
			return nil, privateHostError(host, ip)
		}
		ips = append(ips, ip)
	}
	return ips, nil
}

func privateHostError(host string, ip net.IP) error {
	return fmt.Errorf("slp: 目标 %s (%s) 属于回环、私网、链路本地、未指定或组播地址，默认禁止访问；如需访问请开启 allow_private_hosts", host, ip.String())
}

func unmapIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	ip = unmapIP(ip)
	return ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast()
}

func normalizeNetworkError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return context.DeadlineExceeded
	}
	return err
}

func appendVarInt(dst []byte, value int32) []byte {
	unsigned := uint32(value)
	for {
		current := byte(unsigned & 0x7f)
		unsigned >>= 7
		if unsigned != 0 {
			current |= 0x80
		}
		dst = append(dst, current)
		if unsigned == 0 {
			return dst
		}
	}
}

func appendMCString(dst []byte, value string) []byte {
	dst = appendVarInt(dst, int32(len(value)))
	return append(dst, value...)
}

func encodeSLPPacket(payload []byte) []byte {
	packet := make([]byte, 0, len(payload)+5)
	packet = appendVarInt(packet, int32(len(payload)))
	packet = append(packet, payload...)
	return packet
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func writeSLPPacket(w io.Writer, payload []byte) error {
	return writeFull(w, encodeSLPPacket(payload))
}

func writeSLPHandshake(w io.Writer, host string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("slp: 无效端口 %d", port)
	}
	payload := make([]byte, 0, len(host)+16)
	payload = appendVarInt(payload, 0x00)
	payload = appendVarInt(payload, slpProtocolVersion)
	payload = appendMCString(payload, host)
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(port))
	payload = append(payload, portBytes[:]...)
	payload = appendVarInt(payload, slpNextStateStatus)
	return writeSLPPacket(w, payload)
}

func readVarInt(r io.Reader) (int32, error) {
	var result uint32
	var one [1]byte
	for index := 0; index < 5; index++ {
		if _, err := io.ReadFull(r, one[:]); err != nil {
			return 0, err
		}
		current := one[0]
		result |= uint32(current&0x7f) << (7 * index)
		if current&0x80 == 0 {
			return int32(result), nil
		}
	}
	return 0, errors.New("slp: VarInt 超过 5 字节")
}

func readSLPPacket(r io.Reader, maxPayload int) ([]byte, error) {
	length, err := readVarInt(r)
	if err != nil {
		return nil, err
	}
	if length < 0 {
		return nil, fmt.Errorf("slp: 无效的包长度 %d", length)
	}
	if int(length) > maxPayload {
		return nil, fmt.Errorf("slp: 包长度 %d 超过上限 %d 字节", length, maxPayload)
	}
	if length == 0 {
		return []byte{}, nil
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func decodeStatusResponse(frame []byte) (StatusResult, error) {
	reader := bytes.NewReader(frame)
	packetID, err := readVarInt(reader)
	if err != nil {
		return StatusResult{}, fmt.Errorf("slp: 状态响应包 ID 读取失败: %w", err)
	}
	if packetID != 0x00 {
		return StatusResult{}, fmt.Errorf("slp: 意外的状态响应包 ID %d", packetID)
	}
	jsonLength, err := readVarInt(reader)
	if err != nil {
		return StatusResult{}, fmt.Errorf("slp: 状态 JSON 长度读取失败: %w", err)
	}
	if jsonLength < 0 {
		return StatusResult{}, fmt.Errorf("slp: 无效的状态 JSON 长度 %d", jsonLength)
	}
	if int(jsonLength) > slpMaxStatusJSON {
		return StatusResult{}, fmt.Errorf("slp: 状态 JSON 大小 %d 超过上限 %d 字节", jsonLength, slpMaxStatusJSON)
	}
	if int(jsonLength) > reader.Len() {
		return StatusResult{}, errors.New("slp: 状态 JSON 数据不完整")
	}
	rawJSON := make([]byte, int(jsonLength))
	if _, err := io.ReadFull(reader, rawJSON); err != nil {
		return StatusResult{}, fmt.Errorf("slp: 读取状态 JSON 失败: %w", err)
	}
	var status struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int    `json:"protocol"`
		} `json:"version"`
		Players struct {
			Max    int `json:"max"`
			Online int `json:"online"`
			Sample []struct {
				Name string `json:"name"`
			} `json:"sample"`
		} `json:"players"`
		Description json.RawMessage `json:"description"`
		Favicon     string          `json:"favicon"`
	}
	if err := json.Unmarshal(rawJSON, &status); err != nil {
		return StatusResult{}, fmt.Errorf("slp: 解析状态 JSON 失败: %w", err)
	}
	result := StatusResult{
		Version:        status.Version.Name,
		Protocol:       status.Version.Protocol,
		Online:         status.Players.Online,
		Max:            status.Players.Max,
		MOTD:           extractMOTD(status.Description),
		FaviconDataURI: sanitizeFavicon(status.Favicon),
	}
	for _, player := range status.Players.Sample {
		if len(result.SamplePlayers) >= slpMaxSamplePlayers {
			break
		}
		name := strings.TrimSpace(stripMinecraftFormatting(player.Name))
		if name == "" {
			continue
		}
		result.SamplePlayers = append(result.SamplePlayers, name)
	}
	return result, nil
}

func extractMOTD(raw json.RawMessage) string {
	text := extractChatComponent(raw)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return stripMinecraftFormatting(text)
}

func extractChatComponent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return ""
		}
		return text
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return ""
		}
		var builder strings.Builder
		for _, item := range items {
			builder.WriteString(extractChatComponent(item))
		}
		return builder.String()
	case '{':
		var object map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &object); err != nil {
			return ""
		}
		var builder strings.Builder
		if rawText, ok := object["text"]; ok {
			var text string
			if err := json.Unmarshal(rawText, &text); err == nil {
				builder.WriteString(text)
			}
		}
		if rawExtra, ok := object["extra"]; ok {
			builder.WriteString(extractChatComponent(rawExtra))
		}
		return builder.String()
	default:
		return ""
	}
}

func stripMinecraftFormatting(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))
	skipNext := false
	for _, r := range text {
		if skipNext {
			skipNext = false
			continue
		}
		if r == '§' {
			skipNext = true
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func sanitizeFavicon(raw string) string {
	value := strings.TrimSpace(raw)
	if !strings.HasPrefix(value, slpFaviconPrefix) {
		return ""
	}
	payload := value[len(slpFaviconPrefix):]
	if payload == "" || len(payload) > base64.StdEncoding.EncodedLen(slpMaxFaviconBytes)+4 {
		return ""
	}
	for _, r := range payload {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '=' {
			continue
		}
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(decoded) == 0 || len(decoded) > slpMaxFaviconBytes {
		return ""
	}
	return value
}

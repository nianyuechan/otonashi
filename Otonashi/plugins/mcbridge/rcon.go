package mcbridge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
)

const (
	rconTypeResponseValue = 0
	rconTypeAuthResponse  = 2
	rconTypeExecCommand   = 2
	rconTypeAuth          = 3

	rconMaxResponseBytes = 64 << 10
	rconMaxFrameLength   = rconMaxResponseBytes + 10
)

var errRCONAuthFailed = errors.New("rcon: 认证失败（密码错误或服务器拒绝连接）")

// execRCON sends one command to a Source RCON endpoint and returns its payload.
// Passwords are never included in returned errors or log output.
func execRCON(ctx context.Context, addr, password, command string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(addr) == "" {
		return "", errors.New("rcon: 服务器地址不能为空")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("rcon: 连接服务器失败: %w", normalizeNetworkError(ctx, err))
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()

	const authRequestID int32 = 1
	const commandRequestID int32 = 2

	if err := writeRCONFrame(conn, authRequestID, rconTypeAuth, password); err != nil {
		return "", fmt.Errorf("rcon: 发送认证请求失败: %w", normalizeNetworkError(ctx, err))
	}
	if err := readRCONAuthResponse(ctx, conn, authRequestID); err != nil {
		return "", err
	}
	if err := writeRCONFrame(conn, commandRequestID, rconTypeExecCommand, command); err != nil {
		return "", fmt.Errorf("rcon: 发送命令失败: %w", normalizeNetworkError(ctx, err))
	}
	for attempts := 0; attempts < 8; attempts++ {
		responseID, responseType, payload, err := readRCONFrame(conn)
		if err != nil {
			return "", fmt.Errorf("rcon: 读取命令响应失败: %w", normalizeNetworkError(ctx, err))
		}
		if responseID == -1 {
			return "", errRCONAuthFailed
		}
		if responseID != commandRequestID {
			continue
		}
		if responseType != rconTypeResponseValue {
			continue
		}
		if len(payload) > rconMaxResponseBytes {
			return "", fmt.Errorf("rcon: 响应体 %d 字节超过上限 %d 字节", len(payload), rconMaxResponseBytes)
		}
		return strings.TrimRight(payload, "\x00"), nil
	}
	return "", errors.New("rcon: 未收到有效的命令响应")
}

func readRCONAuthResponse(ctx context.Context, conn net.Conn, authRequestID int32) error {
	for attempts := 0; attempts < 4; attempts++ {
		responseID, responseType, _, err := readRCONFrame(conn)
		if err != nil {
			return fmt.Errorf("rcon: 读取认证响应失败: %w", normalizeNetworkError(ctx, err))
		}
		if responseID == -1 {
			return errRCONAuthFailed
		}
		if responseID != authRequestID {
			return fmt.Errorf("rcon: 认证响应 ID 不匹配（got %d, want %d）", responseID, authRequestID)
		}
		if responseType == rconTypeAuthResponse {
			return nil
		}
		if responseType == rconTypeResponseValue {
			continue
		}
		return fmt.Errorf("rcon: 意外的认证响应类型 %d", responseType)
	}
	return errors.New("rcon: 未收到有效的认证响应")
}

func writeRCONFrame(w io.Writer, requestID, frameType int32, payload string) error {
	if len(payload) > rconMaxResponseBytes {
		return fmt.Errorf("rcon: 请求体 %d 字节超过上限 %d 字节", len(payload), rconMaxResponseBytes)
	}
	length := int32(4 + 4 + len(payload) + 2)
	frame := make([]byte, 4+int(length))
	binary.LittleEndian.PutUint32(frame[0:4], uint32(length))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(requestID))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(frameType))
	copy(frame[12:], payload)
	return writeFull(w, frame)
}

func readRCONFrame(r io.Reader) (int32, int32, string, error) {
	var lengthBytes [4]byte
	if _, err := io.ReadFull(r, lengthBytes[:]); err != nil {
		return 0, 0, "", err
	}
	length := int32(binary.LittleEndian.Uint32(lengthBytes[:]))
	if length < 10 {
		return 0, 0, "", fmt.Errorf("rcon: 无效帧长度 %d", length)
	}
	if length > rconMaxFrameLength {
		return 0, 0, "", fmt.Errorf("rcon: 帧长度 %d 超过上限 %d 字节", length, rconMaxFrameLength)
	}
	body := make([]byte, int(length))
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, 0, "", err
	}
	requestID := int32(binary.LittleEndian.Uint32(body[0:4]))
	frameType := int32(binary.LittleEndian.Uint32(body[4:8]))
	payload := string(body[8 : len(body)-2])
	return requestID, frameType, payload, nil
}

// maskResponse replaces every configured sensitive word with ***.
func maskResponse(text string, words []string) string {
	filtered := make([]string, 0, len(words))
	seen := make(map[string]struct{}, len(words))
	for _, word := range words {
		if word == "" {
			continue
		}
		if _, ok := seen[word]; ok {
			continue
		}
		seen[word] = struct{}{}
		filtered = append(filtered, word)
	}
	if len(filtered) == 0 {
		return text
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return len(filtered[i]) > len(filtered[j])
	})
	pairs := make([]string, 0, len(filtered)*2)
	for _, word := range filtered {
		pairs = append(pairs, word, "***")
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

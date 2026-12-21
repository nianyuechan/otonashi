package mcbridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

type mockRCONOptions struct {
	password string
	response string
	block    bool
}

type mockRCONServer struct {
	addr     string
	commands chan string
}

func startMockRCONServer(t *testing.T, options mockRCONOptions) *mockRCONServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock RCON: %v", err)
	}
	server := &mockRCONServer{
		addr:     listener.Addr().String(),
		commands: make(chan string, 4),
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveMockRCONConnection(conn, options, server.commands)
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return server
}

func serveMockRCONConnection(conn net.Conn, options mockRCONOptions, commands chan<- string) {
	defer conn.Close()
	if options.block {
		_, _ = io.Copy(io.Discard, conn)
		return
	}
	authID, authType, password, err := readMockRCONFrame(conn)
	if err != nil || authType != rconTypeAuth {
		return
	}
	if password != options.password {
		_ = writeMockRCONFrame(conn, -1, rconTypeAuthResponse, "")
		return
	}
	if err := writeMockRCONFrame(conn, authID, rconTypeAuthResponse, ""); err != nil {
		return
	}
	commandID, commandType, command, err := readMockRCONFrame(conn)
	if err != nil || commandType != rconTypeExecCommand {
		return
	}
	select {
	case commands <- command:
	default:
	}
	_ = writeMockRCONFrame(conn, commandID, rconTypeResponseValue, options.response)
}

func readMockRCONFrame(r io.Reader) (int32, int32, string, error) {
	var lengthBytes [4]byte
	if _, err := io.ReadFull(r, lengthBytes[:]); err != nil {
		return 0, 0, "", err
	}
	length := binary.LittleEndian.Uint32(lengthBytes[:])
	if length < 10 || length > uint32(rconMaxFrameLength) {
		return 0, 0, "", errors.New("invalid frame length")
	}
	body := make([]byte, int(length))
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, 0, "", err
	}
	if body[len(body)-2] != 0 || body[len(body)-1] != 0 {
		return 0, 0, "", errors.New("missing frame terminator")
	}
	requestID := int32(binary.LittleEndian.Uint32(body[0:4]))
	frameType := int32(binary.LittleEndian.Uint32(body[4:8]))
	return requestID, frameType, string(body[8 : len(body)-2]), nil
}

func writeMockRCONFrame(w io.Writer, requestID, frameType int32, payload string) error {
	length := 4 + 4 + len(payload) + 2
	frame := make([]byte, 4+length)
	binary.LittleEndian.PutUint32(frame[0:4], uint32(length))
	binary.LittleEndian.PutUint32(frame[4:8], uint32(requestID))
	binary.LittleEndian.PutUint32(frame[8:12], uint32(frameType))
	copy(frame[12:], payload)
	return writeFull(w, frame)
}

func TestExecRCONAuthAndCommand(t *testing.T) {
	const password = "super-secret-password"
	server := startMockRCONServer(t, mockRCONOptions{password: password, response: "hello from server\n"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := execRCON(ctx, server.addr, password, "say hello")
	if err != nil {
		t.Fatalf("execRCON returned error: %v", err)
	}
	if output != "hello from server\n" {
		t.Fatalf("output = %q, want %q", output, "hello from server\n")
	}
	select {
	case command := <-server.commands:
		if command != "say hello" {
			t.Fatalf("server received command %q, want %q", command, "say hello")
		}
	case <-time.After(time.Second):
		t.Fatal("server did not receive command")
	}
}

func TestExecRCONAuthFailureDoesNotLeakPassword(t *testing.T) {
	const correctPassword = "correct-horse-battery"
	const attemptedPassword = "wrong-password-value"
	server := startMockRCONServer(t, mockRCONOptions{password: correctPassword, response: "should not execute"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := execRCON(ctx, server.addr, attemptedPassword, "stop")
	if err == nil {
		t.Fatal("execRCON succeeded with wrong password")
	}
	if strings.Contains(err.Error(), attemptedPassword) || strings.Contains(err.Error(), correctPassword) {
		t.Fatalf("error leaks password: %v", err)
	}
	if !strings.Contains(err.Error(), "认证失败") {
		t.Fatalf("error = %v, want authentication failure message", err)
	}
	select {
	case command := <-server.commands:
		t.Fatalf("server executed command %q after failed auth", command)
	default:
	}
}

func TestMaskResponse(t *testing.T) {
	words := []string{"", "abcdef", "abc", "abcdef", "secret"}
	input := "token=abcdef password=secret short=abc end"
	want := "token=*** password=*** short=*** end"
	if got := maskResponse(input, words); got != want {
		t.Fatalf("maskResponse() = %q, want %q", got, want)
	}
	if got := maskResponse("unchanged", []string{"", ""}); got != "unchanged" {
		t.Fatalf("maskResponse() with empty words = %q, want unchanged", got)
	}
}

func TestExecRCONTimeout(t *testing.T) {
	server := startMockRCONServer(t, mockRCONOptions{block: true})
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := execRCON(ctx, server.addr, "password", "list")
	if err == nil {
		t.Fatal("execRCON succeeded against a stalled server")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestReadRCONFrameRejectsOversizedFrame(t *testing.T) {
	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], uint32(rconMaxFrameLength+1))
	if _, _, _, err := readRCONFrame(bytes.NewReader(header[:])); err == nil {
		t.Fatal("readRCONFrame accepted an oversized frame")
	}
	var shortHeader [4]byte
	binary.LittleEndian.PutUint32(shortHeader[:], 9)
	if _, _, _, err := readRCONFrame(bytes.NewReader(shortHeader[:])); err == nil {
		t.Fatal("readRCONFrame accepted a frame shorter than 10 bytes")
	}
}

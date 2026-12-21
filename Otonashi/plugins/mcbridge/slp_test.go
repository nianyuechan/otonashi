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
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type mockSLPOptions struct {
	statusJSON string
	block      bool
	// customRawFrame overrides the normal status response when non-nil.
	customRawFrame func(net.Conn) error
}

type mockSLPServer struct {
	addr     string
	accepted atomic.Int32
	listener net.Listener
}

func startMockSLPServer(t *testing.T, options mockSLPOptions) *mockSLPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock SLP: %v", err)
	}
	server := &mockSLPServer{addr: listener.Addr().String(), listener: listener}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			server.accepted.Add(1)
			go serveMockSLPConnection(conn, options)
		}
	}()
	t.Cleanup(func() { _ = listener.Close() })
	return server
}

func serveMockSLPConnection(conn net.Conn, options mockSLPOptions) {
	defer conn.Close()
	if options.block {
		buffer := make([]byte, 512)
		for {
			if _, err := conn.Read(buffer); err != nil {
				return
			}
		}
	}
	if options.customRawFrame != nil {
		_ = options.customRawFrame(conn)
		return
	}

	handshakeFrame, err := readSLPPacket(conn, 4096)
	if err != nil || len(handshakeFrame) == 0 || handshakeFrame[0] != 0x00 {
		return
	}
	reader := bytes.NewReader(handshakeFrame)
	if _, err := readVarInt(reader); err != nil {
		return
	}
	if _, err := readVarInt(reader); err != nil {
		return
	}
	hostLength, err := readVarInt(reader)
	if err != nil || hostLength < 0 || int(hostLength) > reader.Len() {
		return
	}
	hostBytes := make([]byte, int(hostLength))
	if _, err := io.ReadFull(reader, hostBytes); err != nil {
		return
	}
	var portBytes [2]byte
	if _, err := io.ReadFull(reader, portBytes[:]); err != nil {
		return
	}
	nextState, err := readVarInt(reader)
	if err != nil || nextState != 1 || binary.BigEndian.Uint16(portBytes[:]) == 0 {
		return
	}

	statusRequest, err := readSLPPacket(conn, 16)
	if err != nil || len(statusRequest) != 1 || statusRequest[0] != 0x00 {
		return
	}
	response := []byte{0x00}
	response = appendMCString(response, options.statusJSON)
	if err := writeSLPPacket(conn, response); err != nil {
		return
	}

	pingFrame, err := readSLPPacket(conn, 32)
	if err != nil || len(pingFrame) != 9 || pingFrame[0] != 0x01 {
		return
	}
	_ = writeSLPPacket(conn, pingFrame)
}

func buildTestStatusJSON(t *testing.T, description any, favicon string, sampleCount int) string {
	t.Helper()
	samples := make([]map[string]string, 0, sampleCount)
	for index := 1; index <= sampleCount; index++ {
		samples = append(samples, map[string]string{"name": fmt.Sprintf("§bPlayer%d", index), "id": fmt.Sprintf("id-%d", index)})
	}
	payload := map[string]any{
		"version":     map[string]any{"name": "1.20.4", "protocol": 765},
		"players":     map[string]any{"max": 20, "online": 15, "sample": samples},
		"description": description,
		"favicon":     favicon,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal status json: %v", err)
	}
	return string(encoded)
}

func TestPingSLPStatusMOTDAndSamples(t *testing.T) {
	faviconData := []byte("fake-png-payload-for-uri-validation")
	favicon := "data:image/png;base64," + base64.StdEncoding.EncodeToString(faviconData)
	description := map[string]any{
		"text": "§aHello ",
		"extra": []any{
			map[string]any{
				"text":  "§lWorld",
				"extra": []any{" ext"},
			},
			map[string]any{"text": " §r!"},
		},
	}
	server := startMockSLPServer(t, mockSLPOptions{statusJSON: buildTestStatusJSON(t, description, favicon, 15)})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := pingSLP(ctx, server.addr, true)
	if err != nil {
		t.Fatalf("pingSLP returned error: %v", err)
	}
	if result.Address != server.addr {
		t.Fatalf("Address = %q, want %q", result.Address, server.addr)
	}
	if result.Version != "1.20.4" || result.Protocol != 765 {
		t.Fatalf("version = %q/%d, want 1.20.4/765", result.Version, result.Protocol)
	}
	if result.Online != 15 || result.Max != 20 {
		t.Fatalf("players = %d/%d, want 15/20", result.Online, result.Max)
	}
	if result.MOTD != "Hello World ext !" {
		t.Fatalf("MOTD = %q, want %q", result.MOTD, "Hello World ext !")
	}
	if result.FaviconDataURI != favicon {
		t.Fatalf("FaviconDataURI = %q, want valid data URI", result.FaviconDataURI)
	}
	if len(result.SamplePlayers) != 12 {
		t.Fatalf("SamplePlayers length = %d, want 12", len(result.SamplePlayers))
	}
	if result.SamplePlayers[0] != "Player1" || result.SamplePlayers[11] != "Player12" {
		t.Fatalf("SamplePlayers first/last = %q/%q", result.SamplePlayers[0], result.SamplePlayers[11])
	}
	if result.LatencyMS < 0 {
		t.Fatalf("LatencyMS = %d, want >= 0", result.LatencyMS)
	}
}

func TestSanitizeFavicon(t *testing.T) {
	validPayload := base64.StdEncoding.EncodeToString([]byte("png"))
	oversizePayload := base64.StdEncoding.EncodeToString(make([]byte, slpMaxFaviconBytes+1))
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"valid", "data:image/png;base64," + validPayload, "data:image/png;base64," + validPayload},
		{"http URL", "https://evil.example/icon.png", ""},
		{"wrong MIME", "data:image/jpeg;base64," + validPayload, ""},
		{"empty payload", "data:image/png;base64,", ""},
		{"invalid base64", "data:image/png;base64,@@@", ""},
		{"whitespace", "data:image/png;base64,AA BB", ""},
		{"oversize", "data:image/png;base64," + oversizePayload, ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := sanitizeFavicon(testCase.raw); got != testCase.want {
				t.Fatalf("sanitizeFavicon() = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestPingSLPRejectsInvalidFavicon(t *testing.T) {
	statusJSON := buildTestStatusJSON(t, "plain", "https://evil.example/icon.png", 0)
	server := startMockSLPServer(t, mockSLPOptions{statusJSON: statusJSON})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	result, err := pingSLP(ctx, server.addr, true)
	if err != nil {
		t.Fatalf("pingSLP returned error: %v", err)
	}
	if result.FaviconDataURI != "" {
		t.Fatalf("FaviconDataURI = %q, want empty", result.FaviconDataURI)
	}
	if result.MOTD != "plain" {
		t.Fatalf("MOTD = %q, want plain", result.MOTD)
	}
}

func TestPingSLPTimeout(t *testing.T) {
	server := startMockSLPServer(t, mockSLPOptions{block: true})
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := pingSLP(ctx, server.addr, true)
	if err == nil {
		t.Fatal("pingSLP succeeded against a stalled server")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestPingSLPSSRFProtection(t *testing.T) {
	statusJSON := buildTestStatusJSON(t, "secure", "", 0)
	server := startMockSLPServer(t, mockSLPOptions{statusJSON: statusJSON})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := pingSLP(ctx, server.addr, false)
	if err == nil {
		t.Fatal("pingSLP allowed loopback address with allowPrivate=false")
	}
	if !strings.Contains(err.Error(), "allow_private_hosts") {
		t.Fatalf("error %q should explain the allow_private_hosts switch", err)
	}
	if got := server.accepted.Load(); got != 0 {
		t.Fatalf("server accepted %d connections before SSRF rejection, want 0", got)
	}

	result, err := pingSLP(ctx, server.addr, true)
	if err != nil {
		t.Fatalf("pingSLP with allowPrivate=true returned error: %v", err)
	}
	if result.Version != "1.20.4" {
		t.Fatalf("Version = %q, want 1.20.4", result.Version)
	}
	if server.accepted.Load() == 0 {
		t.Fatal("server never accepted connection with allowPrivate=true")
	}
}

func TestBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.1.1", "0.0.0.0", "224.0.0.1",
		"::1", "fc00::1", "fe80::1", "ff02::1", "::",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test IP %q", raw)
		}
		if !blockedIP(ip) {
			t.Fatalf("blockedIP(%s) = false, want true", raw)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test IP %q", raw)
		}
		if blockedIP(ip) {
			t.Fatalf("blockedIP(%s) = true, want false", raw)
		}
	}
}

func TestPingSLPRejectsOversizedStatus(t *testing.T) {
	// Malicious frame declaring a 300 KiB payload must fail before allocation.
	reader := bytes.NewReader(appendVarInt(nil, slpMaxStatusJSON+1024))
	if _, err := readSLPPacket(reader, slpMaxStatusFrameSize); err == nil {
		t.Fatal("readSLPPacket accepted an oversized frame length")
	}

	// A status response whose JSON payload exceeds 256 KiB must be rejected.
	bigJSON := `{"description":"` + strings.Repeat("a", slpMaxStatusJSON) + `"}`
	payload := []byte{0x00}
	payload = appendMCString(payload, bigJSON)
	if _, err := decodeStatusResponse(payload); err == nil {
		t.Fatal("decodeStatusResponse accepted JSON over 256 KiB")
	}
}

func TestParseServerAddress(t *testing.T) {
	cases := []struct {
		raw      string
		host     string
		port     int
		explicit bool
		wantErr  bool
	}{
		{"example.com", "example.com", 25565, false, false},
		{"example.com:25566", "example.com", 25566, true, false},
		{"127.0.0.1:12345", "127.0.0.1", 12345, true, false},
		{"[::1]:25565", "::1", 25565, true, false},
		{"[::1]", "::1", 25565, false, false},
		{"::1", "::1", 25565, false, false},
		{"host:bad", "", 0, false, true},
		{"host:70000", "", 0, false, true},
		{"", "", 0, false, true},
		{"host with space", "", 0, false, true},
	}
	for _, testCase := range cases {
		parsed, err := parseServerAddress(testCase.raw)
		if testCase.wantErr {
			if err == nil {
				t.Fatalf("parseServerAddress(%q) succeeded, want error", testCase.raw)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseServerAddress(%q) error: %v", testCase.raw, err)
		}
		if parsed.Host != testCase.host || parsed.Port != testCase.port || parsed.ExplicitPort != testCase.explicit {
			t.Fatalf("parseServerAddress(%q) = %+v, want host=%s port=%d explicit=%v", testCase.raw, parsed, testCase.host, testCase.port, testCase.explicit)
		}
	}
}

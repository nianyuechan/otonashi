package onebotv11

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestReverseServerRequiresTokenPathAndSelfID(t *testing.T) {
	accepted := make(chan int64, 1)
	server, err := NewReverseServer(ReverseOptions{
		Listen: "127.0.0.1:0", Path: "/onebot/v11/ws", AccessToken: "reverse-secret",
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Accept: func(ctx context.Context, conn *websocket.Conn, selfID int64) error {
			accepted <- selfID
			for {
				if _, _, err := conn.Read(ctx); err != nil {
					return nil
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx) }()
	addr := waitReverseAddr(t, server)

	response, err := http.Get("http://" + addr + "/onebot/v11/ws")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("plain GET status = %d", response.StatusCode)
	}

	wrongPath := "ws://" + addr + "/wrong"
	if _, _, err := websocket.Dial(ctx, wrongPath, nil); err == nil {
		t.Fatal("reverse server accepted the wrong path")
	}
	noSelfID := http.Header{"Authorization": []string{"Bearer reverse-secret"}}
	if _, _, err := websocket.Dial(ctx, "ws://"+addr+"/onebot/v11/ws", &websocket.DialOptions{HTTPHeader: noSelfID}); err == nil {
		t.Fatal("reverse server accepted a missing X-Self-ID")
	}

	header := http.Header{
		"Authorization": []string{"Bearer reverse-secret"},
		"X-Self-ID":     []string{"10001"},
	}
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/onebot/v11/ws", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		t.Fatalf("authorized reverse dial error = %v", err)
	}
	select {
	case selfID := <-accepted:
		if selfID != 10001 {
			t.Fatalf("accepted self_id = %d", selfID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("accept callback was not invoked")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reverse server Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reverse server did not stop")
	}
	_ = conn.Close(websocket.StatusNormalClosure, "test done")
}

func waitReverseAddr(t *testing.T, server *ReverseServer) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if addr := server.Addr(); addr != "" && !strings.HasSuffix(addr, ":0") {
			return addr
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reverse server did not bind")
	return ""
}

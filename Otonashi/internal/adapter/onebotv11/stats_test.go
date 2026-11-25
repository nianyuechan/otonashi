package onebotv11

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func waitForCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", description)
}

// 统计必须成对反映连接生命周期：attach 计一次连接成功，detach 计一次断开，
// 解码失败的帧单独计数且不影响连接。
func TestStatsTrackConnectMalformedAndDisconnect(t *testing.T) {
	fake := newFakeOneBotServer(t, "stats-token")
	client, err := NewClient(Options{
		URL:            fake.url(),
		AccessToken:    "stats-token",
		Handler:        noopDispatcher{},
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		RequestTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("client Run did not return after cancel")
		}
	}()

	select {
	case <-fake.connected:
	case <-time.After(2 * time.Second):
		t.Fatal("fake server never accepted a connection")
	}
	waitForCondition(t, "connected stats", func() bool {
		stats := client.Stats()
		return stats.Connected && stats.ConnectTotal == 1 && stats.DisconnectTotal == 0
	})

	// 缺少 post_type 的帧会被 DecodeEvent 拒绝，但连接必须保持可用。
	fake.sendEvent(t, map[string]any{"self_id": 100})
	waitForCondition(t, "malformed event count", func() bool {
		return client.Stats().MalformedEventsTotal >= 1
	})
	if stats := client.Stats(); !stats.Connected || stats.ConnectTotal != 1 {
		t.Fatalf("malformed frame changed connection stats: %+v", stats)
	}

	fake.close()
	waitForCondition(t, "disconnect stats", func() bool {
		stats := client.Stats()
		return !stats.Connected && stats.DisconnectTotal >= 1
	})
}

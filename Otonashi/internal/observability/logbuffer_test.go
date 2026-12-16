package observability

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestLogger(buffer *LogBuffer) *slog.Logger {
	return slog.New(newBufferHandler(buffer, slog.LevelDebug))
}

func TestLogBufferRetainsRecordsInOrder(t *testing.T) {
	buffer := NewLogBuffer(8)
	logger := newTestLogger(buffer)
	logger.Info("first", "plugin", "memes.core")
	logger.Warn("second", "plugin", "memes.core")
	logger.Error("third")

	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(snapshot.Entries))
	}
	for index, want := range []string{"first", "second", "third"} {
		if snapshot.Entries[index].Message != want {
			t.Fatalf("entry %d message = %q, want %q", index, snapshot.Entries[index].Message, want)
		}
		if snapshot.Entries[index].Seq != uint64(index+1) {
			t.Fatalf("entry %d seq = %d", index, snapshot.Entries[index].Seq)
		}
	}
	if snapshot.LatestSeq != 3 || snapshot.TotalCaptured != 3 || snapshot.Capacity != 8 || snapshot.Dropped != 0 {
		t.Fatalf("snapshot metadata = %+v", snapshot)
	}
}

func TestLogBufferWrapsAndCountsDrops(t *testing.T) {
	buffer := NewLogBuffer(3)
	logger := newTestLogger(buffer)
	for _, message := range []string{"a", "b", "c", "d", "e"} {
		logger.Info(message)
	}
	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(snapshot.Entries))
	}
	if got := []string{snapshot.Entries[0].Message, snapshot.Entries[1].Message, snapshot.Entries[2].Message}; got[0] != "c" || got[1] != "d" || got[2] != "e" {
		t.Fatalf("wrapped entries = %v", got)
	}
	if snapshot.Dropped != 2 || snapshot.TotalCaptured != 5 || snapshot.LatestSeq != 5 {
		t.Fatalf("wrap metadata = %+v", snapshot)
	}
}

func TestLogBufferQueryFilters(t *testing.T) {
	buffer := NewLogBuffer(16)
	logger := newTestLogger(buffer)
	logger.Info("meme generation failed", "plugin", "memes.core", "key", "capoo_love")
	logger.Warn("render slow", "latency_ms", 686)
	logger.Error("render unreachable", "url", "http://127.0.0.1:18080/v1/render?token=abc")

	all := buffer.Query(LogQuery{})
	if len(all.Entries) != 3 {
		t.Fatalf("all entries = %d", len(all.Entries))
	}

	warn := buffer.Query(LogQuery{MinLevel: slog.LevelWarn})
	if len(warn.Entries) != 2 || warn.Entries[0].Message != "render slow" {
		t.Fatalf("warn entries = %+v", warn.Entries)
	}

	errOnly := buffer.Query(LogQuery{MinLevel: slog.LevelError})
	if len(errOnly.Entries) != 1 || errOnly.Entries[0].Level != slog.LevelError {
		t.Fatalf("error entries = %+v", errOnly.Entries)
	}

	byKeyword := buffer.Query(LogQuery{Keyword: "CAPOO"})
	if len(byKeyword.Entries) != 1 || byKeyword.Entries[0].Message != "meme generation failed" {
		t.Fatalf("keyword entries = %+v", byKeyword.Entries)
	}

	byLevel := buffer.Query(LogQuery{Keyword: "warn"})
	if len(byLevel.Entries) != 1 || byLevel.Entries[0].Message != "render slow" {
		t.Fatalf("level keyword entries = %+v", byLevel.Entries)
	}

	byKey := buffer.Query(LogQuery{Keyword: "latency_ms"})
	if len(byKey.Entries) != 1 {
		t.Fatalf("attr key keyword entries = %+v", byKey.Entries)
	}

	since := buffer.Query(LogQuery{Since: 2})
	if len(since.Entries) != 1 || since.Entries[0].Seq != 3 {
		t.Fatalf("since entries = %+v", since.Entries)
	}

	limited := buffer.Query(LogQuery{Limit: 1})
	if len(limited.Entries) != 1 || limited.Entries[0].Seq != 3 {
		t.Fatalf("limit must keep the newest entry, got %+v", limited.Entries)
	}
	if limited.LatestSeq != 3 {
		t.Fatalf("latest seq must stay authoritative, got %d", limited.LatestSeq)
	}

	if future := buffer.Query(LogQuery{Since: 99}); len(future.Entries) != 0 {
		t.Fatalf("since beyond latest returned %+v", future.Entries)
	}
}

func TestLogBufferDropsDebugRecords(t *testing.T) {
	buffer := NewLogBuffer(8)
	logger := newTestLogger(buffer)
	logger.Debug("debug payload", "raw", "message body")
	logger.Info("info payload")
	snapshot := buffer.Query(LogQuery{MinLevel: slog.LevelDebug})
	if len(snapshot.Entries) != 1 || snapshot.Entries[0].Message != "info payload" {
		t.Fatalf("debug records must never be retained: %+v", snapshot.Entries)
	}
}

func TestBufferHandlerPropagatesAttrsAndGroups(t *testing.T) {
	buffer := NewLogBuffer(8)
	logger := newTestLogger(buffer).
		With("plugin", "memes.core").
		WithGroup("request").
		With("account", 2012345677).
		WithGroup("timing").
		With("latency_ms", 686)
	logger.Info("generated", "key", "capoo_love")

	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 1 {
		t.Fatalf("entries = %d", len(snapshot.Entries))
	}
	attrs := map[string]string{}
	for _, attr := range snapshot.Entries[0].Attrs {
		attrs[attr.Key] = attr.Value
	}
	if attrs["plugin"] != "memes.core" {
		t.Fatalf("With attrs lost: %+v", attrs)
	}
	if attrs["request.account"] != "20******77" {
		t.Fatalf("grouped account attr = %q", attrs["request.account"])
	}
	if attrs["request.timing.latency_ms"] != "686" {
		t.Fatalf("nested group attr = %q", attrs["request.timing.latency_ms"])
	}
	if attrs["request.timing.key"] != "capoo_love" {
		t.Fatalf("record attr must land in the active group: %+v", attrs)
	}
}

func TestBufferHandlerSanitizesOnWrite(t *testing.T) {
	buffer := NewLogBuffer(4)
	logger := newTestLogger(buffer)
	logger.Warn("probe failed",
		"token", "super-secret",
		"path", `D:\Users\example\data\plugin-state.sqlite`,
		"url", "https://user:pw@example.com/v1/render?code=abc",
		"key", "capoo_love",
		"account", int64(2012345677),
	)

	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 1 {
		t.Fatalf("entries = %d", len(snapshot.Entries))
	}
	entry := snapshot.Entries[0]
	for _, attr := range entry.Attrs {
		switch attr.Key {
		case "token":
			if attr.Value != maskedSecret {
				t.Fatalf("token value = %q", attr.Value)
			}
		case "path":
			if attr.Value != pathPrefix+"plugin-state.sqlite" {
				t.Fatalf("path value = %q", attr.Value)
			}
		case "url":
			if attr.Value != "https://***@example.com/v1/render" {
				t.Fatalf("url value = %q", attr.Value)
			}
		case "key":
			if attr.Value != "capoo_love" {
				t.Fatalf("business key was masked: %q", attr.Value)
			}
		case "account":
			if attr.Value != "20******77" {
				t.Fatalf("account value = %q", attr.Value)
			}
		}
	}
	joined := entry.Message
	for _, attr := range entry.Attrs {
		joined += " " + attr.Key + "=" + attr.Value
	}
	for _, forbidden := range []string{"super-secret", "operator", "code=abc", "user:pw"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("retained unsanitized fragment %q in %q", forbidden, joined)
		}
	}
}

func TestLogBufferIsConcurrencySafe(t *testing.T) {
	buffer := NewLogBuffer(512)
	logger := newTestLogger(buffer)
	const writers = 8
	const perWriter = 50

	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			for index := 0; index < perWriter; index++ {
				logger.Info("concurrent", "writer", writer, "index", index)
			}
		}(writer)
	}
	// Readers run concurrently with the writers; -race must stay clean.
	stop := make(chan struct{})
	readers := sync.WaitGroup{}
	for reader := 0; reader < 2; reader++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = buffer.Query(LogQuery{Limit: 50})
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	readers.Wait()

	snapshot := buffer.Query(LogQuery{Limit: MaxLogQueryLimit})
	if snapshot.TotalCaptured != writers*perWriter {
		t.Fatalf("total captured = %d, want %d", snapshot.TotalCaptured, writers*perWriter)
	}
	if snapshot.LatestSeq != uint64(writers*perWriter) {
		t.Fatalf("latest seq = %d", snapshot.LatestSeq)
	}
	if snapshot.Dropped != 0 {
		t.Fatalf("unexpected drops = %d", snapshot.Dropped)
	}
	if len(snapshot.Entries) != MaxLogQueryLimit {
		t.Fatalf("limit entries = %d", len(snapshot.Entries))
	}
	for index := 1; index < len(snapshot.Entries); index++ {
		if snapshot.Entries[index].Seq <= snapshot.Entries[index-1].Seq {
			t.Fatalf("entries are not ascending at %d", index)
		}
	}
}

func TestNilLogBufferIsInert(t *testing.T) {
	var buffer *LogBuffer
	buffer.append(LogEntry{Message: "ignored"})
	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 0 || snapshot.Capacity != 0 {
		t.Fatalf("nil buffer snapshot = %+v", snapshot)
	}
	handler := newBufferHandler(nil, slog.LevelInfo)
	if handler.Enabled(context.Background(), slog.LevelError) {
		t.Fatal("nil buffer handler must be disabled")
	}
	if err := handler.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "x", 0)); err != nil {
		t.Fatalf("nil buffer handle: %v", err)
	}
}

func TestNewBufferedLoggerFeedsRingAndStderrHandler(t *testing.T) {
	buffer := NewLogBuffer(4)
	logger, err := NewBufferedLogger("info", buffer)
	if err != nil {
		t.Fatalf("new buffered logger: %v", err)
	}
	logger.Info("through tee", "plugin", "stats")
	snapshot := buffer.Query(LogQuery{})
	if len(snapshot.Entries) != 1 || snapshot.Entries[0].Message != "through tee" {
		t.Fatalf("tee entries = %+v", snapshot.Entries)
	}
	if _, err := NewBufferedLogger("not-a-level", buffer); err == nil {
		t.Fatal("invalid level must be rejected")
	}
}

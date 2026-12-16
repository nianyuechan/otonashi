package observability

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultLogBufferCapacity is the number of sanitized records the control
	// plane keeps in memory. It is deliberately small: the view exists for
	// live troubleshooting, not for long-term retention.
	DefaultLogBufferCapacity = 256
	// MaxLogBufferCapacity bounds a caller-supplied capacity. The ring is
	// always bounded; an unbounded log cache is a memory leak.
	MaxLogBufferCapacity = 4096
	// DefaultLogQueryLimit is used when a query does not ask for a limit.
	DefaultLogQueryLimit = 100
	// MaxLogQueryLimit bounds one query response.
	MaxLogQueryLimit = 200
	// MinRetainedLevel is the lowest level the ring keeps. Debug records are
	// the most likely to carry raw payloads, so they are never retained and
	// never leave the process through the control plane.
	MinRetainedLevel = slog.LevelInfo
)

// LogAttr is one sanitized structured field of a retained record.
type LogAttr struct {
	Key   string
	Value string
}

// LogEntry is one sanitized record retained in the ring.
type LogEntry struct {
	Seq     uint64
	Time    time.Time
	Level   slog.Level
	Message string
	Attrs   []LogAttr
}

// LogQuery selects records from the ring. Zero values mean "no filter".
type LogQuery struct {
	MinLevel slog.Level
	Keyword  string
	Since    uint64
	Limit    int
}

// LogSnapshot is one consistent read of the ring.
type LogSnapshot struct {
	Entries       []LogEntry
	LatestSeq     uint64
	TotalCaptured uint64
	Capacity      int
	Dropped       uint64
}

// LogBuffer is a concurrency-safe, bounded ring of sanitized log records.
// A nil *LogBuffer is valid and discards everything, which keeps the
// disabled-control-plane assembly at zero allocation and zero lock cost.
type LogBuffer struct {
	mu       sync.Mutex
	capacity int
	entries  []LogEntry
	head     int
	count    int
	seq      uint64
	total    uint64
	dropped  uint64
}

// NewLogBuffer returns a ring holding at most capacity records. A non-positive
// capacity falls back to DefaultLogBufferCapacity; anything above
// MaxLogBufferCapacity is clamped.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = DefaultLogBufferCapacity
	}
	if capacity > MaxLogBufferCapacity {
		capacity = MaxLogBufferCapacity
	}
	return &LogBuffer{capacity: capacity, entries: make([]LogEntry, capacity)}
}

// Capacity reports the configured ring size.
func (b *LogBuffer) Capacity() int {
	if b == nil {
		return 0
	}
	return b.capacity
}

// append stores one already sanitized record and assigns its sequence number.
func (b *LogBuffer) append(entry LogEntry) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	b.total++
	entry.Seq = b.seq
	if b.count == b.capacity {
		b.entries[b.head] = entry
		b.head = (b.head + 1) % b.capacity
		b.dropped++
		return
	}
	b.entries[(b.head+b.count)%b.capacity] = entry
	b.count++
}

// Query returns the newest matching records in ascending sequence order,
// together with the ring metadata the control plane reports.
func (b *LogBuffer) Query(query LogQuery) LogSnapshot {
	if b == nil {
		return LogSnapshot{}
	}
	limit := query.Limit
	if limit <= 0 {
		limit = DefaultLogQueryLimit
	}
	if limit > MaxLogQueryLimit {
		limit = MaxLogQueryLimit
	}
	minLevel := query.MinLevel
	if minLevel < MinRetainedLevel {
		minLevel = MinRetainedLevel
	}
	needle := strings.ToLower(strings.TrimSpace(query.Keyword))

	b.mu.Lock()
	defer b.mu.Unlock()

	snapshot := LogSnapshot{
		LatestSeq:     b.seq,
		TotalCaptured: b.total,
		Capacity:      b.capacity,
		Dropped:       b.dropped,
		Entries:       make([]LogEntry, 0, b.count),
	}
	for offset := 0; offset < b.count; offset++ {
		entry := b.entries[(b.head+offset)%b.capacity]
		if entry.Seq <= query.Since {
			continue
		}
		if entry.Level < minLevel {
			continue
		}
		if needle != "" && !entryMatches(entry, needle) {
			continue
		}
		snapshot.Entries = append(snapshot.Entries, cloneEntry(entry))
	}
	if len(snapshot.Entries) > limit {
		snapshot.Entries = snapshot.Entries[len(snapshot.Entries)-limit:]
	}
	return snapshot
}

func entryMatches(entry LogEntry, needle string) bool {
	if strings.Contains(strings.ToLower(entry.Message), needle) {
		return true
	}
	if strings.Contains(strings.ToLower(entry.Level.String()), needle) {
		return true
	}
	for _, attr := range entry.Attrs {
		if strings.Contains(strings.ToLower(attr.Key), needle) ||
			strings.Contains(strings.ToLower(attr.Value), needle) {
			return true
		}
	}
	return false
}

func cloneEntry(entry LogEntry) LogEntry {
	cloned := entry
	if entry.Attrs != nil {
		cloned.Attrs = append([]LogAttr(nil), entry.Attrs...)
	}
	return cloned
}

// boundAttr keeps the group prefix that was active when the attribute was
// bound, so WithGroup followed by WithAttrs nests exactly like slog does.
type boundAttr struct {
	groups []string
	attr   slog.Attr
}

// bufferHandler is a slog.Handler that appends sanitized records to a ring.
type bufferHandler struct {
	buffer *LogBuffer
	level  slog.Level
	attrs  []boundAttr
	groups []string
}

func newBufferHandler(buffer *LogBuffer, level slog.Level) *bufferHandler {
	return &bufferHandler{buffer: buffer, level: level}
}

func (h *bufferHandler) Enabled(_ context.Context, level slog.Level) bool {
	return h.buffer != nil && level >= h.level && level >= MinRetainedLevel
}

func (h *bufferHandler) Handle(_ context.Context, record slog.Record) error {
	if !h.Enabled(context.Background(), record.Level) {
		return nil
	}
	entry := LogEntry{
		Time:    record.Time,
		Level:   record.Level,
		Message: SanitizeMessage(record.Message),
	}
	for _, bound := range h.attrs {
		appendAttr(&entry, bound.groups, bound.attr)
	}
	record.Attrs(func(attr slog.Attr) bool {
		appendAttr(&entry, h.groups, attr)
		return true
	})
	h.buffer.append(entry)
	return nil
}

func (h *bufferHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := &bufferHandler{buffer: h.buffer, level: h.level, groups: h.groups}
	next.attrs = append(make([]boundAttr, 0, len(h.attrs)+len(attrs)), h.attrs...)
	for _, attr := range attrs {
		next.attrs = append(next.attrs, boundAttr{groups: h.groups, attr: attr})
	}
	return next
}

func (h *bufferHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := &bufferHandler{buffer: h.buffer, level: h.level, attrs: h.attrs}
	next.groups = append(append([]string(nil), h.groups...), name)
	return next
}

func appendAttr(entry *LogEntry, groups []string, attr slog.Attr) {
	attr.Value = attr.Value.Resolve()
	if attr.Equal(slog.Attr{}) {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		children := attr.Value.Group()
		if len(children) == 0 {
			return
		}
		nested := groups
		if attr.Key != "" {
			nested = append(append([]string(nil), groups...), attr.Key)
		}
		for _, child := range children {
			appendAttr(entry, nested, child)
		}
		return
	}
	key := attr.Key
	if len(groups) > 0 {
		key = strings.Join(append(append([]string(nil), groups...), attr.Key), ".")
	}
	entry.Attrs = append(entry.Attrs, LogAttr{
		Key:   SanitizeKey(key),
		Value: SanitizeAttr(key, attr.Value.String()),
	})
}

// teeHandler fans one record out to two handlers. The primary handler keeps the
// existing stderr behaviour; the secondary handler feeds the ring.
type teeHandler struct {
	primary   slog.Handler
	secondary slog.Handler
}

func (t teeHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return t.primary.Enabled(ctx, level) || t.secondary.Enabled(ctx, level)
}

func (t teeHandler) Handle(ctx context.Context, record slog.Record) error {
	var firstErr error
	if t.primary.Enabled(ctx, record.Level) {
		if err := t.primary.Handle(ctx, record); err != nil {
			firstErr = err
		}
	}
	if t.secondary.Enabled(ctx, record.Level) {
		if err := t.secondary.Handle(ctx, record); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (t teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return teeHandler{primary: t.primary.WithAttrs(attrs), secondary: t.secondary.WithAttrs(attrs)}
}

func (t teeHandler) WithGroup(name string) slog.Handler {
	return teeHandler{primary: t.primary.WithGroup(name), secondary: t.secondary.WithGroup(name)}
}

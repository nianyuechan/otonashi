package observability

import (
	"log/slog"
	"os"
)

// NewLogger returns the default stderr logger. It allocates no ring and takes
// no lock beyond what slog itself needs, which is what the bench assembly and
// every control-disabled deployment keep using.
func NewLogger(level string) (*slog.Logger, error) {
	parsed, err := parseLevel(level)
	if err != nil {
		return nil, err
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: parsed})), nil
}

// NewBufferedLogger returns a logger that keeps writing to stderr and
// additionally appends sanitized records to buffer. The ring only ever holds
// sanitized data: redaction happens on write, so nothing unredacted is kept in
// memory and nothing has to be un-redacted on read.
//
// A nil buffer degrades to NewLogger, so callers never need a second branch.
func NewBufferedLogger(level string, buffer *LogBuffer) (*slog.Logger, error) {
	parsed, err := parseLevel(level)
	if err != nil {
		return nil, err
	}
	primary := slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: parsed})
	if buffer == nil {
		return slog.New(primary), nil
	}
	return slog.New(teeHandler{primary: primary, secondary: newBufferHandler(buffer, parsed)}), nil
}

func parseLevel(level string) (slog.Level, error) {
	var parsed slog.Level
	if err := parsed.UnmarshalText([]byte(level)); err != nil {
		return 0, err
	}
	return parsed, nil
}

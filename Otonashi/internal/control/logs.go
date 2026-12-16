package control

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// Log level selectors. "all" and "info" both mean "INFO and above"; the
	// ring never retains DEBUG records, so the two are intentionally identical.
	LogLevelAll   = "all"
	LogLevelInfo  = "info"
	LogLevelWarn  = "warn"
	LogLevelError = "error"

	// DefaultLogLimit and MaxLogLimit bound one response.
	DefaultLogLimit = 100
	MaxLogLimit     = 200
	// MaxLogKeywordRunes bounds the free-text needle. Anything longer is a
	// client bug, not a query, and is rejected instead of silently truncated.
	MaxLogKeywordRunes = 128

	logsQueryTimeout = 2 * time.Second
)

// handleLogs serves the read-only, already sanitized in-memory runtime log
// ring. It never touches the filesystem: there is no log file endpoint, no
// path parameter and no directory enumeration anywhere in this handler.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	query, err := parseLogQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	if s.opts.Logs == nil {
		writeError(w, http.StatusServiceUnavailable, "logs_unavailable", "runtime log buffer is not available")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), logsQueryTimeout)
	defer cancel()
	response, err := s.opts.Logs(ctx, query)
	if err != nil {
		s.logger.Error("control log query failed", "error", withoutPath(err))
		writeError(w, http.StatusInternalServerError, "logs_failed", "runtime log query failed")
		return
	}
	if response.Entries == nil {
		response.Entries = []LogEntry{}
	}
	// writeJSON always sets Cache-Control: no-store; runtime logs must never be
	// stored by an intermediary or reused from the browser cache.
	writeJSON(w, http.StatusOK, response)
}

func parseLogQuery(values url.Values) (LogQuery, error) {
	query := LogQuery{Level: LogLevelAll, Limit: DefaultLogLimit}

	level, err := singleValue(values, "level")
	if err != nil {
		return LogQuery{}, err
	}
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", LogLevelAll:
		query.Level = LogLevelAll
	case LogLevelInfo:
		query.Level = LogLevelInfo
	case LogLevelWarn:
		query.Level = LogLevelWarn
	case LogLevelError:
		query.Level = LogLevelError
	default:
		return LogQuery{}, fmt.Errorf("level must be one of all, info, warn, error")
	}

	keyword, err := singleValue(values, "q")
	if err != nil {
		return LogQuery{}, err
	}
	keyword = strings.TrimSpace(keyword)
	if utf8.RuneCountInString(keyword) > MaxLogKeywordRunes {
		return LogQuery{}, fmt.Errorf("q must not exceed %d characters", MaxLogKeywordRunes)
	}
	query.Keyword = keyword

	since, err := singleValue(values, "since")
	if err != nil {
		return LogQuery{}, err
	}
	if strings.TrimSpace(since) != "" {
		parsed, parseErr := strconv.ParseUint(strings.TrimSpace(since), 10, 64)
		if parseErr != nil {
			return LogQuery{}, fmt.Errorf("since must be a non-negative integer")
		}
		query.Since = parsed
	}

	limit, err := singleValue(values, "limit")
	if err != nil {
		return LogQuery{}, err
	}
	if strings.TrimSpace(limit) != "" {
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(limit))
		if parseErr != nil {
			return LogQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxLogLimit)
		}
		if parsed < 1 || parsed > MaxLogLimit {
			return LogQuery{}, fmt.Errorf("limit must be an integer between 1 and %d", MaxLogLimit)
		}
		query.Limit = parsed
	}

	return query, nil
}

// singleValue rejects a repeated parameter instead of silently picking one.
// Unknown parameters are ignored: they cannot widen what this read-only view
// returns.
func singleValue(values url.Values, name string) (string, error) {
	raw, ok := values[name]
	if !ok {
		return "", nil
	}
	if len(raw) > 1 {
		return "", fmt.Errorf("%s must be supplied at most once", name)
	}
	return raw[0], nil
}

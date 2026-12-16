package storage

import (
	"context"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// normalizeContext keeps every storage entry safe for a nil caller context.
func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// validateKeyOp is the single entry validation shared by SQLite, Redis, legacy
// Redis and the in-memory backend. It returns the normalized context so callers
// always pass a non-nil context to the underlying driver or client.
func validateKeyOp(ctx context.Context, closed bool, key string) (context.Context, error) {
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	if closed {
		return ctx, sdk.ErrStoreClosed
	}
	if len(key) == 0 || len(key) > 1024 {
		return ctx, sdk.ErrInvalidKey
	}
	return ctx, nil
}

// normalizeRedisTTL raises sub-millisecond positive TTLs to one millisecond so
// Redis PX/SET expiry arguments never round a positive TTL down to "no expiry".
func normalizeRedisTTL(ttl time.Duration) time.Duration {
	if ttl > 0 && ttl < time.Millisecond {
		return time.Millisecond
	}
	return ttl
}

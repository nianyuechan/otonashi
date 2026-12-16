package profile

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestProfileTimingLogIsRedactedAndBounded(t *testing.T) {
	var output bytes.Buffer
	instance := &plugin{logger: slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelInfo}))}
	timing := newProfileTiming()
	timing.started = time.Now().Add(-5 * time.Millisecond)
	timing.game, timing.mode = "gs", "dmg"
	timing.generation = "3"
	timing.source = "mgg"
	timing.fetchMS, timing.calcMS, timing.renderMS, timing.sendMS = 12, 34, 56, 78
	timing.rawCacheHit, timing.imgCacheHit = true, false
	timing.cardBytes, timing.cardFormat = 400<<10, "jpeg"
	timing.finish(instance, "detail")
	line := output.String()
	for _, want := range []string{
		"operation=detail", "game=gs", "mode=dmg", "source=mgg",
		"raw_cache_hit=true", "img_cache_hit=false", "fetch_ms=12",
		"calc_ms=34", "render_ms=56", "send_ms=78",
		"card_bytes=409600", "card_fmt=jpeg", "total_ms=", "ok=true",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("timing log misses %q: %s", want, line)
		}
	}
	for _, forbidden := range []string{"100000001", "雷电将军", `D:\`, "token"} {
		if strings.Contains(line, forbidden) {
			t.Errorf("timing log leaks %q: %s", forbidden, line)
		}
	}
	if strings.Contains(line, "generation=") {
		t.Errorf("generation is not part of the redacted log contract: %s", line)
	}
}

func TestProfileTimingMarksTextFallbackAsNotOK(t *testing.T) {
	var output bytes.Buffer
	instance := &plugin{logger: slog.New(slog.NewTextHandler(&output, nil))}
	timing := newProfileTiming()
	timing.finish(instance, "detail")
	if !strings.Contains(output.String(), "ok=false") {
		t.Fatalf("failed/fallback timing reported ok: %s", output.String())
	}
}

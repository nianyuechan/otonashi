package profile

import (
	"time"
)

// profileTiming is the single redacted INFO record emitted per detail, list and
// refresh command. It deliberately has no field for UID, player name, account,
// group, token or local path.
type profileTiming struct {
	started     time.Time
	game        string
	mode        string
	generation  string
	source      string
	fetchMS     int64
	calcMS      int64
	renderMS    int64
	sendMS      int64
	rawCacheHit bool
	imgCacheHit bool
	cardBytes   int
	cardFormat  string
}

func newProfileTiming() *profileTiming {
	return &profileTiming{started: time.Now()}
}

func (t *profileTiming) markSend(started time.Time) {
	if t == nil {
		return
	}
	t.sendMS += time.Since(started).Milliseconds()
}

func (t *profileTiming) finish(p *plugin, operation string) {
	if t == nil || p == nil {
		return
	}
	total := time.Since(t.started).Milliseconds()
	p.logInfo("miao profile timing",
		"operation", operation,
		"game", t.game,
		"mode", t.mode,
		"source", t.source,
		"raw_cache_hit", t.rawCacheHit,
		"img_cache_hit", t.imgCacheHit,
		"fetch_ms", t.fetchMS,
		"calc_ms", t.calcMS,
		"render_ms", t.renderMS,
		"send_ms", t.sendMS,
		"card_bytes", t.cardBytes,
		"card_fmt", t.cardFormat,
		"total_ms", total,
		"ok", t.cardBytes > 0,
	)
}

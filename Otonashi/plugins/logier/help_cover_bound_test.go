package logier

import (
	"strconv"
	"testing"
	"time"
)

func TestHelpLocalCoverBound(t *testing.T) {
	r := newHelpCoverResolver(nil)
	now := time.Unix(1, 0)
	for i := 0; i < 128; i++ {
		r.storeLocal(strconv.Itoa(i), now, 1, "image", "", now)
	}
	if len(r.local) > 64 {
		t.Fatalf("kept %d paths", len(r.local))
	}
	r.storeLocal("current", now, 1, "image", "", now.Add(2*time.Minute))
	if len(r.local) != 1 {
		t.Fatalf("expired paths retained: %d", len(r.local))
	}
}

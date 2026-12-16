package dmg

import (
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func TestDMGConfiguredIdxPreservesZeroUserIdx(t *testing.T) {
	detail := jsmini.NewObject()
	detail.Set("userIdx", float64(0))

	if got := dmgConfiguredIdx(detail, "", 0); got != 0 {
		t.Fatalf("configuredIdx = %v, want 0 for first detail", got)
	}
	if got := dmgConfiguredIdx(map[string]any{"userIdx": float64(0)}, "", 0); got != 0 {
		t.Fatalf("configuredIdx from map = %v, want 0", got)
	}
	if got := dmgConfiguredIdx(map[string]any{}, "default", 0); got != 0 {
		t.Fatalf("configuredIdx from defDmgKey = %v, want selected index 0", got)
	}
	if got := dmgConfiguredIdx(map[string]any{}, "", 0); got != -1 {
		t.Fatalf("configuredIdx without userIdx/defDmgKey = %v, want -1", got)
	}
	if got := dmgConfiguredIdx(map[string]any{"userIdx": false}, "", 0); got != -1 {
		t.Fatalf("configuredIdx with falsy userIdx = %v, want -1", got)
	}
}

func TestDMGDefaultIdxPreservesZeroAndRejectsFalsy(t *testing.T) {
	if got := dmgDefaultIdx(float64(0)); got != 0 {
		t.Fatalf("dmgDefaultIdx(0) = %d, want 0", got)
	}
	if got := dmgDefaultIdx(float64(2)); got != 2 {
		t.Fatalf("dmgDefaultIdx(2) = %d, want 2", got)
	}
	for _, value := range []any{nil, false, ""} {
		if got := dmgDefaultIdx(value); got != -1 {
			t.Fatalf("dmgDefaultIdx(%#v) = %d, want -1", value, got)
		}
	}
}

func TestDMGNumericIntRejectsFalsyDefaultIdx(t *testing.T) {
	if got, ok := numericInt(float64(0)); !ok || got != 0 {
		t.Fatalf("numericInt(0) = %d, %v", got, ok)
	}
	if got, ok := numericInt(float64(2)); !ok || got != 2 {
		t.Fatalf("numericInt(2) = %d, %v", got, ok)
	}
	for _, value := range []any{nil, false, ""} {
		if _, ok := numericInt(value); ok {
			t.Fatalf("numericInt(%#v) accepted a falsy default index", value)
		}
	}
}

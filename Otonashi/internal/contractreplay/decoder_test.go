package contractreplay

import (
	"path/filepath"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/adapter/onebotv11"
)

func TestDecoderManifestMatchesRealDecoder(t *testing.T) {
	manifest, err := Load(filepath.Join("testdata", "decoder-manifest.json"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(manifest.Cases) == 0 {
		t.Fatal("decoder manifest has no cases")
	}
	for _, item := range manifest.Cases {
		fixture := item
		if !fixture.Runnable() {
			t.Fatalf("case %s is not runnable: %s", fixture.CaseID, fixture.NotRunReason())
		}
		actual := Observation{CaseID: fixture.CaseID, Completed: true}
		decoded, err := onebotv11.DecodeEvent(fixture.Event)
		if err != nil {
			actual.EventError = ClassifyDecodeError(err)
		} else {
			canonical, canonicalErr := CanonicalEvent(decoded)
			if canonicalErr != nil {
				t.Fatalf("case %s: CanonicalEvent() error = %v", fixture.CaseID, canonicalErr)
			}
			actual.Event = canonical
		}
		diffs := CompareObservation(fixture.Expected, actual, fixture.Transport, fixture.Trace)
		if len(diffs) != 0 {
			t.Fatalf("case %s diff: %v", fixture.CaseID, diffs)
		}
	}
}

func TestDecodeErrorCategoriesAreDistinct(t *testing.T) {
	manifest, err := Load(filepath.Join("testdata", "decoder-manifest.json"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	seen := make(map[string]bool)
	for _, item := range manifest.Cases {
		if item.Expected.EventError == "" {
			continue
		}
		seen[item.Expected.EventError] = true
	}
	for _, want := range []string{"decode.message_empty", "decode.segment_shape", "decode.message_required"} {
		if !seen[want] {
			t.Fatalf("decoder manifest is missing the %s category", want)
		}
	}
}

func TestUnknownSegmentFieldsSurviveDecode(t *testing.T) {
	manifest, err := Load(filepath.Join("testdata", "decoder-manifest.json"))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	var found bool
	for _, item := range manifest.Cases {
		if item.CaseID != "decoder/private/mixed/unknown-segment" {
			continue
		}
		found = true
		decoded, err := onebotv11.DecodeEvent(item.Event)
		if err != nil {
			t.Fatalf("DecodeEvent() error = %v", err)
		}
		if decoded.MessageID != 42 {
			t.Fatalf("message_id = %d, want 42", decoded.MessageID)
		}
		if len(decoded.Message) != 4 {
			t.Fatalf("message segments = %d, want 4", len(decoded.Message))
		}
		unknown := decoded.Message[2]
		if unknown.Type != "mface" {
			t.Fatalf("segment[2] type = %q, want mface", unknown.Type)
		}
		if _, ok := unknown.Data["emoji_package_id"]; !ok {
			t.Fatalf("unknown segment field was dropped: %+v", unknown.Data)
		}
		image := decoded.Message[1]
		if image.Type != "image" || image.Data["url"] != "fixture://image/1" {
			t.Fatalf("image segment = %+v", image)
		}
	}
	if !found {
		t.Fatal("unknown-segment case not found")
	}
}

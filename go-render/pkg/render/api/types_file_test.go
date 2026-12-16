package api

import (
	"encoding/json"
	"testing"
)

// TestRequestValidateFilePath pins the contract: file_path may replace inline
// HTML, but an empty document without either is still rejected.
func TestRequestValidateFilePath(t *testing.T) {
	withFile := Request{FilePath: "/tmp/card.html"}
	if err := withFile.Validate(0); err != nil {
		t.Fatalf("file_path without html rejected: %v", err)
	}
	empty := Request{}
	if err := empty.Validate(0); err == nil {
		t.Fatal("empty html without file_path was accepted")
	}
}

// TestRequestWireContract pins the JSON shape shared with the Otonashi client:
// file_path and the capture options cross the wire, while FileRoot stays
// server-only because the handler fills it from the configured allowlist.
func TestRequestWireContract(t *testing.T) {
	encoded, err := json.Marshal(Request{
		FilePath: "/trss/temp/card.html",
		FileRoot: "/trss",
		Options:  Options{CaptureSelector: "#container", ImageFormat: ImageFormatJPEG, ImageQuality: 88},
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if body["file_path"] != "/trss/temp/card.html" {
		t.Fatalf("file_path on the wire = %v", body["file_path"])
	}
	for _, key := range []string{"FileRoot", "file_root"} {
		if _, ok := body[key]; ok {
			t.Fatalf("server-only FileRoot was serialized as %q", key)
		}
	}
	options, _ := body["options"].(map[string]any)
	for key, want := range map[string]any{"capture_selector": "#container", "image_format": "jpeg", "image_quality": float64(88)} {
		if options[key] != want {
			t.Fatalf("options[%q] = %v, want %v", key, options[key], want)
		}
	}

	var decoded Request
	if err := json.Unmarshal([]byte(`{"html":"<p>ok</p>","file_root":"/etc"}`), &decoded); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	if decoded.FileRoot != "" {
		t.Fatalf("FileRoot accepted from the wire: %q", decoded.FileRoot)
	}
}

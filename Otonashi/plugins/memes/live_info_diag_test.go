package memes

import (
	"context"
	"os"
	"testing"
)

// TestLiveTemplateInfoDiagnostics prints the exact error returned by the live
// info endpoint so the accept path can be aligned with it.
func TestLiveTemplateInfoDiagnostics(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL for info diagnostics")
	}
	client := newMemeClient(memeClientOptions{BaseURL: base})
	for _, key := range []string{"do", "always"} {
		info, err := client.templateInfo(context.Background(), key)
		t.Logf("%s: info=%+v err=%v unknown=%v", key, info, err, err == errMemeUnknownTemplate)
	}
}

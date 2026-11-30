package memes

import (
	"context"
	"os"
	"testing"
)

// TestLivePluginTemplateInfoDiagnostics isolates p.templateInfo from accept.
func TestLivePluginTemplateInfoDiagnostics(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL for plugin info diagnostics")
	}
	p := New(Options{BaseURL: base}).(*plugin)
	for _, key := range []string{"do", "always"} {
		info, err := p.templateInfo(context.Background(), key)
		t.Logf("%s: info=%+v err=%v unknown=%v", key, info, err, err == errMemeUnknownTemplate)
	}
}

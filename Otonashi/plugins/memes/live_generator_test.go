package memes

// Live interlock against a real meme-generator HTTP service. It is skipped
// unless MEMES_LIVE_BASE_URL is set, so the default test suite stays offline.

import (
	"context"
	"os"
	"testing"
)

// TestLiveMemeGeneratorProducesImage proves the multipart content-type fix
// against the official service: Go's default application/octet-stream used to
// be rejected, so this end-to-end generation only passes with real image types.
func TestLiveMemeGeneratorProducesImage(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL to run the live generator interlock")
	}
	client := newMemeClient(memeClientOptions{BaseURL: base})
	data, err := client.Generate(context.Background(), memeRequest{
		Entry:    &memeEntry{Key: "petpet", MinImages: 1, Keywords: []string{"摸摸"}},
		Images:   [][]byte{testPNG(t)},
		UserName: "小明",
	})
	if err != nil {
		t.Fatalf("live Generate: %v", err)
	}
	if err := validateMemeImage(data); err != nil {
		t.Fatalf("live image is invalid: %v", err)
	}
	t.Logf("live generator produced %d bytes", len(data))
}

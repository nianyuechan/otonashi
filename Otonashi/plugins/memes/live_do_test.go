package memes

// Live proof that the rebuilt 撅 (do) template generates through the full Go
// accept path after being registered in the local generator.

import (
	"context"
	"os"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// TestLiveDoTemplateGenerates proves 撅 @某人 now returns a generated image
// instead of "template unavailable".
func TestLiveDoTemplateGenerates(t *testing.T) {
	base := os.Getenv("MEMES_LIVE_BASE_URL")
	if base == "" {
		t.Skip("set MEMES_LIVE_BASE_URL to run the rebuilt do generation")
	}
	sender := &fakeSender{}
	p := New(Options{BaseURL: base}).(*plugin)
	decision, err := p.accept(context.Background(), liveAcceptContext(sender, newFakeStore(), "撅"))
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if decision != sdk.AcceptReturn {
		t.Fatalf("decision = %v, want AcceptReturn", decision)
	}
	out := sender.last(t)
	if len(out.Message) != 1 || out.Message[0].Type != "image" {
		t.Fatalf("reply = %+v, want one generated image", out.Message)
	}
	t.Log("do template generated an image")
}

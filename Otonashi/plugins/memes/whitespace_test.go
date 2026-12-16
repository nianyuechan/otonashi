package memes

// whitespace_test.go pins the real QQ shape: tapping @ inserts a space before
// the keyword, so the text segment itself starts with a blank. Every case here
// builds its own segment order instead of using the "text then at" helper.

import (
	"context"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func (f *memeFixture) segmentsContext(segments ...sdk.Segment) *sdk.Context {
	c := f.context("")
	c.Event.Message = segments
	return c
}

func TestAcceptMentionBeforeKeyword(t *testing.T) {
	f := newMemeFixture(t)
	c := f.segmentsContext(sdk.At(30), sdk.Text(" 打棒球"))
	result, err := f.plugin.accept(context.Background(), c)
	if err != nil || result != sdk.AcceptReturn {
		t.Fatalf("result = %v/%v, want an accepted meme", result, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 30 {
		t.Fatalf("avatar downloads = %v, want [30]", f.avatarIDs)
	}
}

func TestAcceptTrailingSpaceAndQuotedLeadingSpace(t *testing.T) {
	f := newMemeFixture(t)
	if result, err := f.plugin.accept(context.Background(), f.segmentsContext(sdk.Text("打棒球 "), sdk.At(30))); err != nil || result != sdk.AcceptReturn {
		t.Fatalf("trailing space result = %v/%v", result, err)
	}
	f.mu.Lock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 30 {
		t.Fatalf("trailing space avatars = %v", f.avatarIDs)
	}
	f.mu.Unlock()

	quoted := newMemeFixture(t)
	quoted.query.message = sdk.MessageRecord{
		MessageID: -555,
		Message:   []sdk.Segment{{Type: "image", Data: map[string]any{"url": quoted.server.URL + "/avatar/99"}}},
	}
	if result, err := quoted.plugin.accept(context.Background(), quoted.segmentsContext(sdk.Reply(-555), sdk.Text(" 打棒球"))); err != nil || result != sdk.AcceptReturn {
		t.Fatalf("quoted leading space result = %v/%v", result, err)
	}
}

func TestAcceptPrefersNonSelfMention(t *testing.T) {
	f := newMemeFixture(t)
	// @机器人 @目标 打棒球：the first mention is the bot itself, which must not
	// become the template target.
	if result, err := f.plugin.accept(context.Background(), f.segmentsContext(sdk.At(10), sdk.At(30), sdk.Text(" 打棒球"))); err != nil || result != sdk.AcceptReturn {
		t.Fatalf("two mentions result = %v/%v", result, err)
	}
	f.mu.Lock()
	if len(f.avatarIDs) != 1 || f.avatarIDs[0] != 30 {
		t.Fatalf("two mentions avatars = %v, want [30]", f.avatarIDs)
	}
	f.mu.Unlock()

	onlySelf := newMemeFixture(t)
	if result, err := onlySelf.plugin.accept(context.Background(), onlySelf.segmentsContext(sdk.At(10), sdk.Text(" 打棒球"))); err != nil || result != sdk.AcceptReturn {
		t.Fatalf("self mention result = %v/%v", result, err)
	}
	onlySelf.mu.Lock()
	defer onlySelf.mu.Unlock()
	if len(onlySelf.avatarIDs) != 1 || onlySelf.avatarIDs[0] != 10 {
		t.Fatalf("self mention avatars = %v, want [10]", onlySelf.avatarIDs)
	}
}

func TestAcceptTwoTextsAcrossMention(t *testing.T) {
	cases := []struct {
		name     string
		segments []sdk.Segment
	}{
		{"mention first", []sdk.Segment{sdk.At(30), sdk.Text(" 5000兆 我去 洛天依")}},
		{"mention in the middle", []sdk.Segment{sdk.Text("5000兆 "), sdk.At(30), sdk.Text(" 我去 洛天依")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newMemeFixture(t)
			if result, err := f.plugin.accept(context.Background(), f.segmentsContext(tc.segments...)); err != nil || result != sdk.AcceptReturn {
				t.Fatalf("result = %v/%v", result, err)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.formTexts) != 2 || f.formTexts[0] != "我去" || f.formTexts[1] != "洛天依" {
				t.Fatalf("generator texts = %v, want [我去 洛天依]", f.formTexts)
			}
		})
	}
}

func TestAcceptLeadingSpaceStillRejectsProse(t *testing.T) {
	f := newMemeFixture(t)
	if result, err := f.plugin.accept(context.Background(), f.segmentsContext(sdk.At(30), sdk.Text(" 打棒球你好"))); err != nil || result != sdk.AcceptNextPlugin {
		t.Fatalf("glued prose result = %v/%v, want AcceptNextPlugin", result, err)
	}
	if result, err := f.plugin.accept(context.Background(), f.segmentsContext(sdk.Text("   今天想抱抱"))); err != nil || result != sdk.AcceptNextPlugin {
		t.Fatalf("ordinary prose result = %v/%v, want AcceptNextPlugin", result, err)
	}
	if f.sender.count() != 0 {
		t.Fatalf("prose produced %d replies", f.sender.count())
	}
}

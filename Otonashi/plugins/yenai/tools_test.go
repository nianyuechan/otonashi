package yenai

// tools_test.go covers #取直链, #取face and the four avatar commands, including
// the security filters (no local paths, no base64 payloads, no credentialed
// URLs) and the bounded avatar download with its 100 px fallback.

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

func testPNG(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, color.RGBA{R: 120, G: 160, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func imageSegment(url string) sdk.Segment {
	return sdk.Segment{Type: "image", Data: map[string]any{"url": url, "file": "abc.image"}}
}

func toolContext(text string, segments []sdk.Segment, sender sdk.Sender, querier sdk.Querier) *sdk.Context {
	event := textEvent(text)
	event.Message = append([]sdk.Segment{sdk.Text(text)}, segments...)
	c := newContext(event, &fakeSender{}, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Sender = sender
	c.Query = querier
	return c
}

// plainSender only implements the stable Sender, so the merged-forward path is
// unavailable and the tools must fall back to one plain message.
type plainSender struct{ sent []sdk.Outgoing }

func (s *plainSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.sent = append(s.sent, out)
	return sdk.SendResult{MessageID: int64(len(s.sent))}, nil
}

func (s *plainSender) DeleteMessage(context.Context, int64) error { return nil }

func TestImageLinkInlineAndQuoted(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	c := toolContext("#取直链", []sdk.Segment{imageSegment("https://cdn.example.com/a.png")}, sender, &fakeQuerier{})
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); text != "直链：\nhttps://cdn.example.com/a.png" {
		t.Fatalf("inline link = %q", text)
	}

	quoted := &fakeQuerier{messages: map[int64]sdk.MessageRecord{
		-77: {Message: []sdk.Segment{{Type: "file", Data: map[string]any{"file": "https://files.example.com/b.zip"}}}},
	}}
	sender = &fakeSender{}
	event := textEvent("#取直链")
	event.MessageID = 7001
	event.Message = []sdk.Segment{sdk.Reply(-77), sdk.Text("#取直链")}
	c = newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = quoted
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); !strings.Contains(text, "https://files.example.com/b.zip") {
		t.Fatalf("quoted link = %q", text)
	}
}

func TestImageLinkDropsUnsafeCandidates(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	segments := []sdk.Segment{
		{Type: "image", Data: map[string]any{"file": "C:\\tmp\\a.png"}},
		{Type: "image", Data: map[string]any{"file": "base64://AAAA"}},
		dummySegment("image", "https://user:pass@evil.example/x.png"),
		dummySegment("image", "https://ok.example/y.png"),
	}
	c := toolContext("#取直链", segments, sender, &fakeQuerier{})
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	text := textOf(sender.last())
	if !strings.Contains(text, "https://ok.example/y.png") {
		t.Fatalf("safe link missing: %q", text)
	}
	for _, leaked := range []string{"C:\\tmp", "base64://", "user:pass"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("reply leaked %q: %q", leaked, text)
		}
	}

	sender = &fakeSender{}
	c = toolContext("#取直链", []sdk.Segment{dummySegment("image", "ftp://host/a.png")}, sender, &fakeQuerier{})
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); text != toolLinkEmptyText {
		t.Fatalf("unsafe-only reply = %q", text)
	}
}

func dummySegment(kind, url string) sdk.Segment {
	return sdk.Segment{Type: kind, Data: map[string]any{"url": url}}
}

func TestImageLinkForwardAndFallback(t *testing.T) {
	plugin := &assistantPlugin{}
	segments := []sdk.Segment{
		dummySegment("image", "https://a.example/1.png"),
		dummySegment("video", "https://a.example/2.mp4"),
	}
	sender := &fakeSender{}
	c := toolContext("#取直链", segments, sender, &fakeQuerier{})
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if last := sender.last(); len(last.Message) == 0 || last.Message[0].Type != "forward" {
		t.Fatalf("multi-link reply is not a merged forward: %+v", last.Message)
	}

	plain := &plainSender{}
	c = toolContext("#取直链", segments, plain, &fakeQuerier{})
	if _, err := plugin.handleImageLink(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(plain.sent) != 1 {
		t.Fatalf("fallback messages = %d, want 1", len(plain.sent))
	}
	if text := textOf(plain.sent[0]); !strings.Contains(text, "https://a.example/1.png") || !strings.Contains(text, "https://a.example/2.mp4") {
		t.Fatalf("fallback lost a link: %q", text)
	}
}

func TestFaceExtraction(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	c := toolContext("#取face", []sdk.Segment{sdk.Face(14)}, sender, &fakeQuerier{})
	if _, err := plugin.handleFace(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	last := sender.last()
	types := make([]string, 0, len(last.Message))
	for _, segment := range last.Message {
		types = append(types, segment.Type)
	}
	if strings.Join(types, ",") != "text,face,text" {
		t.Fatalf("single face segments = %v", types)
	}
	if text := textOf(last); !strings.Contains(text, "ID：14") {
		t.Fatalf("single face text = %q", text)
	}

	multi := &fakeSender{}
	c = toolContext("#取face", []sdk.Segment{sdk.Face(14), sdk.Face(14), sdk.Face(5), {Type: "face", Data: map[string]any{"id": "oops"}}}, multi, &fakeQuerier{})
	if _, err := plugin.handleFace(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if last := multi.last(); len(last.Message) == 0 || last.Message[0].Type != "forward" {
		t.Fatalf("multi-face reply is not a forward: %+v", last.Message)
	}

	quoted := &fakeQuerier{messages: map[int64]sdk.MessageRecord{-9: {Message: []sdk.Segment{sdk.Face(7)}}}}
	event := textEvent("#取face")
	event.MessageID = 7101
	event.Message = []sdk.Segment{sdk.Reply(-9), sdk.Text("#取face")}
	c = newContext(event, &fakeSender{}, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	c.Query = quoted
	qm := &fakeSender{}
	c.Sender = qm
	if _, err := plugin.handleFace(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(qm.last()); !strings.Contains(text, "ID：7") {
		t.Fatalf("quoted face = %q", text)
	}

	empty := &fakeSender{}
	c = toolContext("#取face", nil, empty, &fakeQuerier{})
	if _, err := plugin.handleFace(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(empty.last()); text != toolFaceEmptyText {
		t.Fatalf("empty face text = %q", text)
	}
}

func TestAvatarLinksAndTargets(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	c := toolContext("#取头像 12345", nil, sender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); text != "https://q1.qlogo.cn/g?b=qq&nk=12345&s=640" {
		t.Fatalf("user link = %q", text)
	}

	sender = &fakeSender{}
	c = toolContext("#取群头像", nil, sender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); text != "https://p.qlogo.cn/gh/200/200/640" {
		t.Fatalf("group link = %q", text)
	}

	// A private chat without an explicit group id cannot guess one.
	private := textEvent("#取群头像")
	private.MessageType = "private"
	private.GroupID = 0
	privateCtx := newContext(private, &fakeSender{}, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	if _, err := plugin.handleAvatar(context.Background(), privateCtx); err != nil {
		t.Fatal(err)
	}
	if text := textOf(privateCtx.Sender.(*fakeSender).last()); text != avatarGroupText {
		t.Fatalf("private group text = %q", text)
	}

	all := sdk.Segment{Type: "at", Data: map[string]any{"qq": "all"}}
	sender = &fakeSender{}
	c = toolContext("#取头像", []sdk.Segment{all}, sender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); text != avatarAllText {
		t.Fatalf("all text = %q", text)
	}

	member := sdk.Segment{Type: "at", Data: map[string]any{"qq": "777"}}
	sender = &fakeSender{}
	c = toolContext("#取头像", []sdk.Segment{member}, sender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); !strings.Contains(text, "nk=777") {
		t.Fatalf("at target = %q", text)
	}
}

func TestAvatarDownloadAndFallback(t *testing.T) {
	payload := testPNG(t, 64)
	var paths []string
	client := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.String())
		if strings.Contains(request.URL.RawQuery, "s=640") {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("no")), Header: http.Header{}}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(payload)), Header: http.Header{}, ContentLength: int64(len(payload))}, nil
	})}
	plugin := NewAssistantWithOptions(AssistantOptions{HTTPClient: client}).(*assistantPlugin)
	sender := &fakeSender{}
	c := toolContext("#看头像 4242", nil, sender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || !strings.Contains(paths[0], "s=640") || !strings.Contains(paths[1], "s=100") {
		t.Fatalf("download attempts = %v", paths)
	}
	if !hasImageSegment(sender.last()) {
		t.Fatal("the 100 px fallback did not end as an image")
	}

	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("network down")
	})}
	plugin = NewAssistantWithOptions(AssistantOptions{HTTPClient: failing}).(*assistantPlugin)
	badSender := &fakeSender{}
	c = toolContext("#看群头像 200", nil, badSender, &fakeQuerier{})
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(badSender.last()); text != avatarFailText {
		t.Fatalf("failure text = %q", text)
	}
}

// TestAvatarAfterMentionWithLeadingSpace covers the real QQ shape: a tapped
// mention inserts a space, so "@成员 #取头像" arrives as [at, text(" #取头像")].
// The dispatcher trims the pattern view and the handler trims its own view, so
// the mention target must still win over the sender.
func TestAvatarAfterMentionWithLeadingSpace(t *testing.T) {
	plugin := &assistantPlugin{}
	sender := &fakeSender{}
	event := textEvent("#取头像")
	event.MessageID = 7301
	event.Message = []sdk.Segment{{Type: "at", Data: map[string]any{"qq": "777"}}, sdk.Text(" #取头像")}
	c := newContext(event, sender, newFakeStore(), newFakeConfig(map[string]any{"enabled": true}))
	if _, err := plugin.handleAvatar(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if text := textOf(sender.last()); !strings.Contains(text, "nk=777") {
		t.Fatalf("mention target after a leading space = %q", text)
	}
}

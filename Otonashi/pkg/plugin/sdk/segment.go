package sdk

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Text builds a "text" segment. It mirrors internal/message.Text so plugins
// never hand-build the Data map (or forget the key name).
func Text(text string) Segment {
	return Segment{Type: "text", Data: map[string]any{"text": text}}
}

// ImagePNG encodes PNG bytes as an "image" segment. OneBot v11 marks inline
// payloads with the "base64://" prefix; the encoding is the same as
// internal/message.ImagePNG, and the interlock test keeps both in step.
func ImagePNG(data []byte) Segment {
	return imageSegment(data)
}

// ImageJPEG encodes JPEG bytes as an "image" segment. OneBot v11 inline images
// are self-describing byte streams, so this is the same wire shape as ImagePNG
// with a smaller payload for photographic cards.
func ImageJPEG(data []byte) Segment {
	return imageSegment(data)
}

func imageSegment(data []byte) Segment {
	return Segment{
		Type: "image",
		Data: map[string]any{
			"file": "base64://" + base64.StdEncoding.EncodeToString(data),
		},
	}
}

// VideoFile builds a "video" segment from an absolute local path. OneBot v11
// implementations read the path on the protocol side, so relative paths are
// rejected instead of being silently resolved against the bot process
// directory. Callers own the file lifecycle; the SDK does not delete it.
func VideoFile(path string) (Segment, error) {
	return mediaFileSegment("video", path)
}

// VideoURL builds a "video" segment from an absolute http(s) URL. Query
// parameters are allowed because CDN links are signed, but callers must not log
// the full URL: it may contain a short-lived download token.
func VideoURL(rawURL string) (Segment, error) {
	return mediaURLSegment("video", rawURL)
}

// RecordFile builds a "record" (voice) segment from an absolute local path.
func RecordFile(path string) (Segment, error) {
	return mediaFileSegment("record", path)
}

// RecordURL builds a "record" (voice) segment from an absolute http(s) URL.
func RecordURL(rawURL string) (Segment, error) {
	return mediaURLSegment("record", rawURL)
}

func mediaFileSegment(kind, path string) (Segment, error) {
	if err := validateMediaPath(path); err != nil {
		return Segment{}, fmt.Errorf("%s file: %w", kind, err)
	}
	return Segment{Type: kind, Data: map[string]any{"file": path}}, nil
}

func mediaURLSegment(kind, rawURL string) (Segment, error) {
	if err := validateMediaURL(rawURL); err != nil {
		return Segment{}, fmt.Errorf("%s url: %w", kind, err)
	}
	return Segment{Type: kind, Data: map[string]any{"file": rawURL}}, nil
}

func validateMediaPath(path string) error {
	if path == "" {
		return errors.New("path is required")
	}
	if strings.TrimSpace(path) != path {
		return errors.New("path must not have surrounding whitespace")
	}
	if len(path) > 4096 {
		return errors.New("path is too long")
	}
	if strings.Contains(path, "://") {
		return errors.New("local path must not be a URL")
	}
	if !filepath.IsAbs(path) {
		return errors.New("path must be absolute")
	}
	for _, r := range path {
		if r < 0x20 || r == 0x7f {
			return errors.New("path contains a control character")
		}
	}
	return nil
}

func validateMediaURL(rawURL string) error {
	if rawURL == "" {
		return errors.New("url is required")
	}
	if strings.TrimSpace(rawURL) != rawURL {
		return errors.New("url must not have surrounding whitespace")
	}
	if len(rawURL) > 16384 {
		return errors.New("url is too long")
	}
	if strings.ContainsAny(rawURL, " \t\r\n") {
		return errors.New("url contains whitespace")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("url is malformed")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("url scheme must be http or https")
	}
	if parsed.Host == "" {
		return errors.New("url host is required")
	}
	if parsed.User != nil {
		return errors.New("url must not contain credentials")
	}
	return nil
}

// At builds an "at" segment for one user. OneBot v11 array segments encode the
// target as a string, so plugins never have to build raw Data maps.
func At(userID int64) Segment {
	return Segment{Type: "at", Data: map[string]any{"qq": strconv.FormatInt(userID, 10)}}
}

// AtAll builds an "at" segment that mentions every group member.
func AtAll() Segment {
	return Segment{Type: "at", Data: map[string]any{"qq": "all"}}
}

// Reply builds a "reply" segment quoting another message by its message id.
// It is a message segment, not a send helper; use Context.Reply to send.
func Reply(messageID int64) Segment {
	return Segment{Type: "reply", Data: map[string]any{"id": strconv.FormatInt(messageID, 10)}}
}

// Face builds a "face" segment for a OneBot face id.
func Face(id int) Segment {
	return Segment{Type: "face", Data: map[string]any{"id": strconv.Itoa(id)}}
}

// Forward builds a merged-forward "forward" segment. Each node is encoded as
// a OneBot v11 node object with lowercase type/data keys, so the payload stays
// valid when the core re-marshals it for send_forward_msg.
func Forward(nodes ...ForwardNode) Segment {
	content := make([]map[string]any, 0, len(nodes))
	for _, node := range nodes {
		body := make([]map[string]any, 0, len(node.Content))
		for _, segment := range node.Content {
			body = append(body, map[string]any{"type": segment.Type, "data": segment.Data})
		}
		data := map[string]any{
			"name":    node.Name,
			"uin":     strconv.FormatInt(node.UserID, 10),
			"content": body,
		}
		if node.Time > 0 {
			data["time"] = strconv.FormatInt(node.Time, 10)
		}
		content = append(content, map[string]any{"type": "node", "data": data})
	}
	return Segment{Type: "forward", Data: map[string]any{"content": content}}
}

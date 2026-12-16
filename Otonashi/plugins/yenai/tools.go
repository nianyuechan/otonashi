package yenai

// tools.go implements the three everyday assistant utilities that need no new
// protocol action: #取直链, #取face and #看头像 / #取头像 / #看群头像 /
// #取群头像. Everything here is original Go; the upstream other.js only served
// as a behaviour reference (ADR 0026 §3/§6).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// toolImageLinkPattern only matches the bare command; the media itself
	// comes from the same message or the quoted one.
	toolImageLinkPattern = "^#取直链\\s*$"
	// toolFacePattern accepts an optional tail so "#取face [表情]" works too.
	toolFacePattern = "^#取face(?:\\s+[\\s\\S]*)?$"
	// toolAvatarPattern covers 看/查看 × 取 × 个人/群 × optional id.
	toolAvatarPattern = "^#?(?:查?看|取)(群)?头像(?:\\s*(\\d+))?\\s*$"

	toolLinkLimit    = 10
	toolFaceLimit    = 10
	toolLinkMaxBytes = 16384

	avatarDownloadTimeout = 5 * time.Second
	avatarMaxBytes        = 2 << 20
	avatarPrimarySize     = 640
	avatarFallbackSize    = 100
	avatarMinSide         = 16
	avatarMaxSide         = 4096
)

var toolAvatarRegexp = regexp.MustCompile(toolAvatarPattern)

const (
	toolLinkEmptyText = "请附带图片/文件，或引用带图片/文件的消息后再发送 #取直链。"
	toolFaceEmptyText = "未检测到 QQ 表情，请附带或引用包含 QQ 表情的消息后再试。"
	avatarFailText    = "头像获取失败，请稍后重试。"
	avatarAllText     = "不能查看全体成员头像，请 @ 一位成员。"
	avatarGroupText   = "请指定正整数群号，或在群聊中使用。"
	avatarUserText    = "请指定正整数 QQ 号，或 @ 一位成员。"
)

// handleImageLink extracts safe direct URLs from image/file/video/record
// segments of the current message, falling back to the quoted one.
func (p *assistantPlugin) handleImageLink(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !loadAssistantConfig(c.Config).Enabled {
		return sdk.Next, nil
	}
	segments := c.Event.Message
	if !hasMediaSegments(segments) {
		if quoted, ok := p.quotedSegments(ctx, c); ok {
			segments = quoted
		}
	}
	links := toolDirectLinks(segments)
	if len(links) == 0 {
		return replyText(ctx, c, toolLinkEmptyText)
	}
	if len(links) == 1 {
		return replyText(ctx, c, "直链：\n"+links[0])
	}
	nodes := make([]sdk.ForwardNode, 0, len(links))
	for index, link := range links {
		nodes = append(nodes, sdk.ForwardNode{
			Name:    fmt.Sprintf("直链 %d", index+1),
			UserID:  accountID(c),
			Content: []sdk.Segment{sdk.Text(link)},
		})
	}
	if p.sendForwardNodes(ctx, c, nodes) {
		return sdk.Stop, nil
	}
	// The merged forward is optional: fall back to one plain message so the
	// links are never lost.
	var b strings.Builder
	for index, link := range links {
		if index > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "直链 %d：\n%s", index+1, link)
	}
	return replyText(ctx, c, b.String())
}

// handleFace lists the QQ face ids found in the message or the quoted one.
func (p *assistantPlugin) handleFace(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !loadAssistantConfig(c.Config).Enabled {
		return sdk.Next, nil
	}
	faces := toolFaces(c.Event.Message)
	if len(faces) == 0 {
		if quoted, ok := p.quotedSegments(ctx, c); ok {
			faces = toolFaces(quoted)
		}
	}
	if len(faces) == 0 {
		return replyText(ctx, c, toolFaceEmptyText)
	}
	if len(faces) == 1 {
		return p.replyOneFace(ctx, c, faces[0])
	}
	nodes := make([]sdk.ForwardNode, 0, len(faces))
	for _, id := range faces {
		nodes = append(nodes, sdk.ForwardNode{
			Name:   "QQ 表情",
			UserID: accountID(c),
			Content: []sdk.Segment{
				sdk.Text("表情："), sdk.Face(id), sdk.Text(fmt.Sprintf("\nID：%d", id)),
			},
		})
	}
	if p.sendForwardNodes(ctx, c, nodes) {
		return sdk.Stop, nil
	}
	segments := make([]sdk.Segment, 0, len(faces)*3)
	for _, id := range faces {
		if len(segments) > 0 {
			segments = append(segments, sdk.Text("\n"))
		}
		segments = append(segments, sdk.Text("表情："), sdk.Face(id), sdk.Text(fmt.Sprintf("\nID：%d", id)))
	}
	_, err := c.Reply(ctx, segments...)
	return sdk.Stop, err
}

func (p *assistantPlugin) replyOneFace(ctx context.Context, c *sdk.Context, id int) (sdk.Result, error) {
	_, err := c.Reply(ctx, sdk.Text("表情："), sdk.Face(id), sdk.Text(fmt.Sprintf("\nID：%d", id)))
	return sdk.Stop, err
}

// handleAvatar resolves 看头像 / 取头像 / 看群头像 / 取群头像. 取 returns the
// high-resolution URL, 看 downloads, validates and sends the picture itself.
func (p *assistantPlugin) handleAvatar(ctx context.Context, c *sdk.Context) (sdk.Result, error) {
	if c == nil || c.Event == nil {
		return sdk.Next, nil
	}
	if !loadAssistantConfig(c.Config).Enabled {
		return sdk.Next, nil
	}
	text := messageText(c.Event)
	match := toolAvatarRegexp.FindStringSubmatch(text)
	if len(match) < 3 {
		return sdk.Next, nil
	}
	groupMode := match[1] != ""
	wantLink := strings.Contains(text, "取")
	target, hasTarget := parsePositiveInt(match[2])
	if groupMode {
		if !hasTarget {
			target = c.Event.GroupID
		}
		if target <= 0 {
			return replyText(ctx, c, avatarGroupText)
		}
		primary := fmt.Sprintf("https://p.qlogo.cn/gh/%d/%d/%d", target, target, avatarPrimarySize)
		if wantLink {
			return replyText(ctx, c, primary)
		}
		fallback := fmt.Sprintf("https://p.qlogo.cn/gh/%d/%d/%d", target, target, avatarFallbackSize)
		return p.replyAvatarImage(ctx, c, primary, fallback)
	}
	if !hasTarget {
		if atID, all, found := toolAtTarget(c.Event.Message); found {
			if all {
				return replyText(ctx, c, avatarAllText)
			}
			target = atID
		}
	}
	if target <= 0 {
		if quoted, ok := p.quotedUserID(ctx, c); ok {
			target = quoted
		}
	}
	if target <= 0 {
		target = c.Event.UserID
	}
	if target <= 0 {
		return replyText(ctx, c, avatarUserText)
	}
	primary := fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=%d", target, avatarPrimarySize)
	if wantLink {
		return replyText(ctx, c, primary)
	}
	fallback := fmt.Sprintf("https://q1.qlogo.cn/g?b=qq&nk=%d&s=%d", target, avatarFallbackSize)
	return p.replyAvatarImage(ctx, c, primary, fallback)
}

func (p *assistantPlugin) replyAvatarImage(ctx context.Context, c *sdk.Context, primary, fallback string) (sdk.Result, error) {
	for _, target := range []string{primary, fallback} {
		if segment, ok := p.downloadAvatar(ctx, target); ok {
			_, err := c.Reply(ctx, segment)
			return sdk.Stop, err
		}
	}
	return replyText(ctx, c, avatarFailText)
}

// downloadAvatar fetches one bound avatar. The response is capped before it is
// read, decoded as a header only, and re-sent as verified bytes: the raw URL is
// never handed to the protocol side as an unvalidated image segment.
func (p *assistantPlugin) downloadAvatar(ctx context.Context, rawURL string) (sdk.Segment, bool) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return sdk.Segment{}, false
	}
	requestCtx, cancel := context.WithTimeout(ctx, avatarDownloadTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return sdk.Segment{}, false
	}
	response, err := p.httpClient().Do(request)
	if err != nil {
		return sdk.Segment{}, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > avatarMaxBytes {
		return sdk.Segment{}, false
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, avatarMaxBytes+1))
	if err != nil || len(data) == 0 || len(data) > avatarMaxBytes {
		return sdk.Segment{}, false
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return sdk.Segment{}, false
	}
	if config.Width < avatarMinSide || config.Height < avatarMinSide || config.Width > avatarMaxSide || config.Height > avatarMaxSide {
		return sdk.Segment{}, false
	}
	switch format {
	case "jpeg":
		return sdk.ImageJPEG(data), true
	case "png":
		return sdk.ImagePNG(data), true
	default:
		return sdk.Segment{}, false
	}
}

// sendForwardNodes sends a merged forward into the current conversation and
// reports whether the protocol side accepted it.
func (p *assistantPlugin) sendForwardNodes(ctx context.Context, c *sdk.Context, nodes []sdk.ForwardNode) bool {
	if c == nil || c.Event == nil || c.Sender == nil || len(nodes) == 0 {
		return false
	}
	forwarder, ok := c.Sender.(sdk.ForwardSender)
	if !ok {
		return false
	}
	out := sdk.Outgoing{Message: []sdk.Segment{sdk.Forward(nodes...)}, AccountID: accountID(c)}
	if c.Event.GroupID > 0 {
		out.MessageType = "group"
		out.GroupID = c.Event.GroupID
	} else if c.Event.UserID > 0 {
		out.MessageType = "private"
		out.UserID = c.Event.UserID
	} else {
		return false
	}
	_, err := forwarder.SendForwardMessage(ctx, out)
	return err == nil
}

// quotedSegments reads the quoted message body for read-only extraction. A
// missing query backend or a failed lookup is simply "nothing quoted".
func (p *assistantPlugin) quotedSegments(ctx context.Context, c *sdk.Context) ([]sdk.Segment, bool) {
	if c == nil || c.Event == nil || c.Query == nil {
		return nil, false
	}
	id, ok := sdk.ReplyTargetMessageID(c.Event)
	if !ok {
		return nil, false
	}
	record, err := c.Query.GetMessage(ctx, id)
	if err != nil || len(record.Message) == 0 {
		return nil, false
	}
	return record.Message, true
}

func (p *assistantPlugin) quotedUserID(ctx context.Context, c *sdk.Context) (int64, bool) {
	if c == nil || c.Event == nil || c.Query == nil {
		return 0, false
	}
	id, ok := sdk.ReplyTargetMessageID(c.Event)
	if !ok {
		return 0, false
	}
	record, err := c.Query.GetMessage(ctx, id)
	if err != nil {
		return 0, false
	}
	if record.UserID > 0 {
		return record.UserID, true
	}
	if record.Sender.UserID > 0 {
		return record.Sender.UserID, true
	}
	return 0, false
}

func hasMediaSegments(segments []sdk.Segment) bool {
	for _, segment := range segments {
		switch segment.Type {
		case "image", "file", "video", "record":
			return true
		}
	}
	return false
}

// toolDirectLinks keeps only public http(s) URLs with a host and no embedded
// credentials. Local paths and base64 payloads are dropped, never echoed.
func toolDirectLinks(segments []sdk.Segment) []string {
	seen := make(map[string]struct{}, len(segments))
	links := make([]string, 0, len(segments))
	for _, segment := range segments {
		switch segment.Type {
		case "image", "file", "video", "record":
		default:
			continue
		}
		candidate := ""
		if value, ok := segment.Data["url"].(string); ok {
			candidate = strings.TrimSpace(value)
		}
		if candidate == "" {
			if value, ok := segment.Data["file"].(string); ok {
				trimmed := strings.TrimSpace(value)
				lower := strings.ToLower(trimmed)
				if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
					candidate = trimmed
				}
			}
		}
		if candidate == "" {
			continue
		}
		link, ok := safeDirectLink(candidate)
		if !ok {
			continue
		}
		if _, duplicate := seen[link]; duplicate {
			continue
		}
		seen[link] = struct{}{}
		links = append(links, link)
		if len(links) >= toolLinkLimit {
			break
		}
	}
	return links
}

func safeDirectLink(raw string) (string, bool) {
	if raw == "" || len(raw) > toolLinkMaxBytes {
		return "", false
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return "", false
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	if parsed.User != nil {
		return "", false
	}
	return parsed.String(), true
}

// toolFaces collects positive face ids in first-seen order, deduplicated.
func toolFaces(segments []sdk.Segment) []int {
	seen := make(map[int]struct{}, len(segments))
	faces := make([]int, 0, len(segments))
	for _, segment := range segments {
		if segment.Type != "face" {
			continue
		}
		id, ok := toolFaceID(segment.Data["id"])
		if !ok {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		faces = append(faces, id)
		if len(faces) >= toolFaceLimit {
			break
		}
	}
	return faces
}

func toolFaceID(value any) (int, bool) {
	switch typed := value.(type) {
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil || parsed <= 0 {
			return 0, false
		}
		return parsed, true
	case int:
		return typed, typed > 0
	case int64:
		if typed <= 0 || typed > int64(^uint(0)>>1) {
			return 0, false
		}
		return int(typed), true
	case float64:
		if typed <= 0 || typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil || parsed <= 0 {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// toolAtTarget returns the first @ target. all reports an explicit @全体成员,
// which must be refused instead of guessing a user id.
func toolAtTarget(segments []sdk.Segment) (id int64, all bool, found bool) {
	for _, segment := range segments {
		if segment.Type != "at" {
			continue
		}
		value, ok := segment.Data["qq"].(string)
		if !ok {
			if number, okInt := segment.Data["qq"].(int64); okInt && number > 0 {
				return number, false, true
			}
			continue
		}
		trimmed := strings.TrimSpace(value)
		if strings.EqualFold(trimmed, "all") {
			return 0, true, true
		}
		if number, err := strconv.ParseInt(trimmed, 10, 64); err == nil && number > 0 {
			return number, false, true
		}
	}
	return 0, false, false
}

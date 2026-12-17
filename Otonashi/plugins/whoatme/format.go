package whoatme

import (
	"fmt"
	"strings"
	"time"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

const (
	// plainTextLimit 及以下条数直接纯文本列出，超过时优先合并转发。
	plainTextLimit = 3
	emptyReply     = "最近 7 天没人艾特你哦～"
)

func displayName(name string) string {
	if cleaned := collapseSpace(name); cleaned != "" {
		return cleaned
	}
	return "某位群友"
}

// relativeTime 把创建时间转成相对时间：一分钟内“刚刚”，一小时内“X分钟前”，
// 一天内“X小时前”，更早用“MM-DD HH:MM”（按 now 的时区展示）。
func relativeTime(createdAt int64, now time.Time) string {
	diff := now.Unix() - createdAt
	if diff < 60 {
		return "刚刚"
	}
	switch {
	case diff < 3600:
		return fmt.Sprintf("%d分钟前", diff/60)
	case diff < 86400:
		return fmt.Sprintf("%d小时前", diff/3600)
	default:
		return time.Unix(createdAt, 0).In(now.Location()).Format("01-02 15:04")
	}
}

func recordLine(index int, rec Record, now time.Time) string {
	name := displayName(rec.SenderName)
	tag := ""
	if rec.IsAtAll {
		tag = " [全体]"
	}
	snippet := collapseSpace(rec.Snippet)
	if snippet == "" {
		snippet = emptySnippet
	}
	return fmt.Sprintf("%d. [%s] %s%s：%s", index, relativeTime(rec.CreatedAt, now), name, tag, snippet)
}

// formatPlainText 生成 1–3 条时的纯文本列表，也用作合并转发失败时的降级文案。
func formatPlainText(records []Record, total int, now time.Time) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "最近 7 天共有 %d 条艾特你的记录", total)
	if len(records) < total {
		fmt.Fprintf(&builder, "（显示最近 %d 条）", len(records))
	}
	builder.WriteString("：")
	for index, rec := range records {
		builder.WriteByte('\n')
		builder.WriteString(recordLine(index+1, rec, now))
	}
	return builder.String()
}

// forwardNodes 把每条记录铺成一个合并转发节点，内容复用文本列表的行格式。
func forwardNodes(records []Record, now time.Time) []sdk.ForwardNode {
	nodes := make([]sdk.ForwardNode, 0, len(records))
	for index, rec := range records {
		nodes = append(nodes, sdk.ForwardNode{
			Name:    "谁艾特我",
			UserID:  rec.SenderID,
			Time:    rec.CreatedAt,
			Content: []sdk.Segment{sdk.Text(recordLine(index+1, rec, now))},
		})
	}
	return nodes
}

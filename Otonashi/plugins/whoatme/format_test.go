package whoatme

import (
	"strings"
	"testing"
	"time"
)

func TestRelativeTime(t *testing.T) {
	now := testBase // 2026-05-12 10:00:00 UTC
	cases := []struct {
		offset time.Duration
		want   string
	}{
		{0, "刚刚"},
		{59 * time.Second, "刚刚"},
		{-30 * time.Second, "刚刚"}, // future clock skew clamps to 刚刚
		{60 * time.Second, "1分钟前"},
		{59 * time.Minute, "59分钟前"},
		{time.Hour, "1小时前"},
		{23*time.Hour + 59*time.Minute, "23小时前"},
		{24 * time.Hour, "05-11 10:00"},
		{49 * time.Hour, "05-10 09:00"},
	}
	for _, tc := range cases {
		created := now.Add(-tc.offset).Unix()
		if got := relativeTime(created, now); got != tc.want {
			t.Fatalf("relativeTime(offset %s) = %q, want %q", tc.offset, got, tc.want)
		}
	}
}

func TestRecordLineAndPlainTextFormat(t *testing.T) {
	now := testBase
	recent := Record{SenderID: 30, SenderName: " 张  三 ", Snippet: "你好 [图片]", CreatedAt: now.Add(-5 * time.Minute).Unix()}
	if got, want := recordLine(1, recent, now), "1. [5分钟前] 张 三：你好 [图片]"; got != want {
		t.Fatalf("recordLine = %q, want %q", got, want)
	}
	all := Record{SenderID: 40, SenderName: "", Snippet: "", IsAtAll: true, CreatedAt: now.Add(-2 * time.Hour).Unix()}
	if got, want := recordLine(2, all, now), "2. [2小时前] 某位群友 [全体]：（无文字内容）"; got != want {
		t.Fatalf("all recordLine = %q, want %q", got, want)
	}
	old := Record{SenderID: 50, SenderName: "王五", Snippet: "旧消息", CreatedAt: now.Add(-48 * time.Hour).Unix()}
	if got, want := recordLine(3, old, now), "3. [05-10 10:00] 王五：旧消息"; got != want {
		t.Fatalf("old recordLine = %q, want %q", got, want)
	}

	records := []Record{all, recent, old}
	plain := formatPlainText(records, 6, now)
	want := "最近 7 天共有 6 条艾特你的记录（显示最近 3 条）：\n" +
		"1. [2小时前] 某位群友 [全体]：（无文字内容）\n" +
		"2. [5分钟前] 张 三：你好 [图片]\n" +
		"3. [05-10 10:00] 王五：旧消息"
	if plain != want {
		t.Fatalf("formatPlainText = %q, want %q", plain, want)
	}
	full := formatPlainText(records, 3, now)
	if !strings.HasPrefix(full, "最近 7 天共有 3 条艾特你的记录：\n") || strings.Contains(full, "显示最近") {
		t.Fatalf("full list header = %q", full)
	}

	nodes := forwardNodes(records, now)
	if len(nodes) != 3 {
		t.Fatalf("forward nodes = %d, want 3", len(nodes))
	}
	for index, node := range nodes {
		if node.Name != "谁艾特我" || node.UserID != records[index].SenderID || node.Time != records[index].CreatedAt {
			t.Fatalf("node[%d] metadata = %+v", index, node)
		}
		if len(node.Content) != 1 || node.Content[0].Type != "text" {
			t.Fatalf("node[%d] content = %+v", index, node.Content)
		}
		text, _ := node.Content[0].Data["text"].(string)
		if text != recordLine(index+1, records[index], now) {
			t.Fatalf("node[%d] text = %q", index, text)
		}
	}
}

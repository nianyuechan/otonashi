package loadgen

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// EventRecord 是一条事件的测量结果。
type EventRecord struct {
	Index       int    `json:"index"`
	Seq         int64  `json:"seq"`
	MessageType string `json:"message_type"`
	Text        string `json:"text"`
	// PlannedNS 是开环调度的计划时刻；closed-loop 与历史结果没有该字段。
	PlannedNS int64   `json:"planned_ns,omitempty"`
	SentNS    int64   `json:"sent_ns"`
	ReplyNS   int64   `json:"reply_ns,omitempty"`
	LatencyMS float64 `json:"latency_ms,omitempty"`
	// ScheduleSlipMS 是实际写入完成相对计划时刻的偏移，只对开环结果有意义。
	ScheduleSlipMS float64 `json:"schedule_slip_ms,omitempty"`
	// Dropped 表示该槽位未成功写入（反压丢弃或写失败）；它仍留在 events 里，
	// 因此缺失统计不会漏掉这一条。
	Dropped    bool   `json:"dropped,omitempty"`
	DropReason string `json:"drop_reason,omitempty"`
}

// SampleRecord 是一条进程资源采样。
type SampleRecord struct {
	AtMS       float64 `json:"at_ms"`
	CPUPercent float64 `json:"cpu_percent"`
	RSSBytes   uint64  `json:"rss_bytes"`
}

// Summary 是一次基准运行的汇总指标。
type Summary struct {
	Sent            int `json:"sent"`
	PairedReplies   int `json:"paired_replies"`
	UnpairedReplies int `json:"unpaired_replies"`
	ExpectedReplies int `json:"expected_replies"`
	MissingReplies  int `json:"missing_replies"`
	// ExpectedTextReplies 统计本应产生固定文本回复（#ping/#help 等）的事件数。
	// fixed text 没有唯一序号，不能与某一条事件精确配对。
	ExpectedTextReplies int `json:"expected_text_replies"`
	// MissingTextReplies 是固定文本回复的保守缺失下界：期望数减去已观察到的
	// 非序号文本回复数，最小为 0。它不等于“全量消息精确丢失数”。
	MissingTextReplies int     `json:"missing_text_replies"`
	ActionCount        int     `json:"action_count"`
	ActionErrors       int     `json:"action_errors"`
	ThroughputEPS      float64 `json:"throughput_eps"`
	LoadWallMS         float64 `json:"load_wall_ms"`
	// TextReplies 统计收到的非序号文本回复（#ping/#help 固定文本、渲染降级
	// 文本）；render 负载用它证明失败路径发出了可读降级文本。
	TextReplies      int      `json:"text_replies"`
	TextReplySamples []string `json:"text_reply_samples,omitempty"`
	// ActualInjectionEPS 由事件首尾 sent_ns 计算：负载窗口内的持续注入速率。
	// 与命令行 requested（目标速率）和 ThroughputEPS（分母含 grace）区分，
	// 容量判定以这个口径为准。
	ActualInjectionEPS float64 `json:"actual_injection_eps"`

	// PlannedCount 是计划发射槽位总数：开环=绝对时间表的槽位数，closed-loop=
	// 实际尝试推送的条数，burst=-count。
	PlannedCount int `json:"planned_count"`
	// DroppedBackpressure 是写队列已满被丢弃的槽位数；这些槽位计入缺失统计，
	// 不会从分母里消失。
	DroppedBackpressure int `json:"dropped_backpressure"`
	// WriteErrors 是经重连重试后仍失败的写入条数。
	WriteErrors int `json:"write_errors"`
	// AchievedRPS 是实测发射速率 = sent / 负载窗口（不含 grace），与 rate
	// （目标速率）并列展示。
	AchievedRPS float64 `json:"achieved_rps"`
	// ScheduleSlip*MS 是"实际写入完成时刻 − 计划时刻"的分布：开环下它同时包含
	// 调度启动延迟、排队等待与写阻塞。
	ScheduleSlipMeanMS float64 `json:"schedule_slip_mean_ms"`
	ScheduleSlipP95MS  float64 `json:"schedule_slip_p95_ms"`
	ScheduleSlipP99MS  float64 `json:"schedule_slip_p99_ms"`
	ScheduleSlipMaxMS  float64 `json:"schedule_slip_max_ms"`
	// WriteBlocked*MS 是单条 WebSocket 写的阻塞时长；反压窗口里它会明显抬升。
	WriteBlockedMeanMS float64 `json:"write_blocked_mean_ms"`
	WriteBlockedMaxMS  float64 `json:"write_blocked_max_ms"`

	LatencyCount  int     `json:"latency_count"`
	LatencyMeanMS float64 `json:"latency_mean_ms"`
	LatencyP50MS  float64 `json:"latency_p50_ms"`
	LatencyP90MS  float64 `json:"latency_p90_ms"`
	LatencyP95MS  float64 `json:"latency_p95_ms"`
	LatencyP99MS  float64 `json:"latency_p99_ms"`
	LatencyMaxMS  float64 `json:"latency_max_ms"`

	CPUAvgPercent float64 `json:"cpu_avg_percent"`
	CPUMaxPercent float64 `json:"cpu_max_percent"`
	RSSAvgBytes   float64 `json:"rss_avg_bytes"`
	RSSMaxBytes   uint64  `json:"rss_max_bytes"`
}

// ResultSchemaVersion 是结果 JSON 的契约版本，与工作负载协议版本
// ProtocolVersion 分开：前者约束结果字段，后者约束 OneBot 负载定义。
//
// v2（2026-11-15）：稳态默认开环调度，延迟起点改为计划时刻，新增
// pacing_mode/planned_count/dropped_backpressure/achieved_rps/schedule_slip 等
// 字段。延迟与 sent 的语义相对 v1 发生变化，按 ADR 0001 必须升版本；v1 结果
// （docs/evidence/*.json）只读兼容，不重写。
const ResultSchemaVersion = "2"

// Result 是写入磁盘的完整结果。
type Result struct {
	SchemaVersion   string `json:"schema_version"`
	ProtocolVersion string `json:"protocol_version"`
	Mode            string `json:"mode"`
	Workload        string `json:"workload"`
	Kind            string `json:"kind"`
	// PacingMode 是本次运行的调度模型：open-loop / closed-loop / burst。
	PacingMode string  `json:"pacing_mode"`
	Rate       float64 `json:"rate,omitempty"`
	DurationMS float64 `json:"duration_ms,omitempty"`
	Count      int     `json:"count,omitempty"`
	SelfID     int64   `json:"self_id"`
	// 消息构造参数自记录：容量验证的参数证据取自 JSON 本身，而不是文件名。
	UserID      int64          `json:"user_id,omitempty"`
	GroupID     int64          `json:"group_id,omitempty"`
	MessageType string         `json:"message_type,omitempty"`
	GroupCount  int            `json:"group_count,omitempty"`
	UserCount   int            `json:"user_count,omitempty"`
	StartedAt   string         `json:"started_at"`
	FinishedAt  string         `json:"finished_at"`
	Summary     Summary        `json:"summary"`
	Events      []EventRecord  `json:"events"`
	Samples     []SampleRecord `json:"samples"`
}

// percentile 对已排序切片取分位数（线性插值）。
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	rank := (p / 100) * float64(len(sorted)-1)
	lower := int(math.Floor(rank))
	upper := int(math.Ceil(rank))
	if lower == upper {
		return sorted[lower]
	}
	fraction := rank - float64(lower)
	return sorted[lower]*(1-fraction) + sorted[upper]*fraction
}

// latencies 返回所有已配对回复的延迟毫秒列表（保持推送顺序，未排序）。
// 零延迟样本同样保留：它们代表计时分辨率的下界，而不是“没有回复”。
func latencies(events []EventRecord) []float64 {
	out := make([]float64, 0, len(events))
	for _, event := range events {
		if event.ReplyNS <= 0 {
			continue
		}
		latency := event.LatencyMS
		if latency <= 0 && event.SentNS > 0 {
			latency = float64(event.ReplyNS-event.SentNS) / 1e6
		}
		if latency < 0 {
			latency = 0
		}
		out = append(out, latency)
	}
	return out
}

// actualInjectionEPS 用事件首尾 sent_ns 计算持续注入速率：sent / 事件时间跨度。
// 单一事件或时间跨度为 0 时返回 0（无法定义速率）。
func actualInjectionEPS(events []EventRecord, sent int) float64 {
	first, last := int64(0), int64(0)
	for _, event := range events {
		if event.SentNS <= 0 {
			continue
		}
		if first == 0 || event.SentNS < first {
			first = event.SentNS
		}
		if event.SentNS > last {
			last = event.SentNS
		}
	}
	if first == 0 || last <= first {
		return 0
	}
	return float64(sent) / (float64(last-first) / 1e9)
}

// BuildSummary 由事件与采样记录计算汇总。
func BuildSummary(events []EventRecord, samples []SampleRecord, actionCount, actionErrors, loadWallMS float64, sent int, textReplies int, textSamples []string) Summary {
	summary := Summary{
		Sent:             sent,
		ActionCount:      int(actionCount),
		ActionErrors:     int(actionErrors),
		LoadWallMS:       loadWallMS,
		TextReplies:      textReplies,
		TextReplySamples: textSamples,
	}
	if loadWallMS > 0 {
		summary.ThroughputEPS = float64(sent) / (loadWallMS / 1000)
	}
	summary.ActualInjectionEPS = actualInjectionEPS(events, sent)
	expectedTextReplies := 0
	for _, event := range events {
		if event.Seq > 0 {
			summary.ExpectedReplies++
			if event.ReplyNS > 0 {
				summary.PairedReplies++
			} else {
				summary.MissingReplies++
			}
		} else if expectedReplyText(messageSpec{Text: event.Text}) != "" {
			summary.UnpairedReplies++
			expectedTextReplies++
		}
	}
	summary.ExpectedTextReplies = expectedTextReplies
	if expectedTextReplies > textReplies {
		summary.MissingTextReplies = expectedTextReplies - textReplies
	}
	latencies := latencies(events)
	summary.LatencyCount = len(latencies)
	if len(latencies) > 0 {
		total := 0.0
		for _, value := range latencies {
			total += value
		}
		summary.LatencyMeanMS = total / float64(len(latencies))
		sorted := append([]float64(nil), latencies...)
		sort.Float64s(sorted)
		summary.LatencyP50MS = percentile(sorted, 50)
		summary.LatencyP90MS = percentile(sorted, 90)
		summary.LatencyP95MS = percentile(sorted, 95)
		summary.LatencyP99MS = percentile(sorted, 99)
		summary.LatencyMaxMS = sorted[len(sorted)-1]
	}
	if len(samples) > 0 {
		cpuTotal := 0.0
		var rssTotal, rssMax uint64
		cpuMax := 0.0
		for _, sample := range samples {
			cpuTotal += sample.CPUPercent
			if sample.CPUPercent > cpuMax {
				cpuMax = sample.CPUPercent
			}
			rssTotal += sample.RSSBytes
			if sample.RSSBytes > rssMax {
				rssMax = sample.RSSBytes
			}
		}
		summary.CPUAvgPercent = cpuTotal / float64(len(samples))
		summary.CPUMaxPercent = cpuMax
		summary.RSSAvgBytes = float64(rssTotal) / float64(len(samples))
		summary.RSSMaxBytes = rssMax
	}
	return summary
}

// sentCount 统计真正写入成功的记录：开环下被反压丢弃或写失败的槽位不计入，
// 但它们仍留在 events 里参与缺失统计。
func sentCount(events []EventRecord) int {
	count := 0
	for _, event := range events {
		if event.SentNS > 0 && !event.Dropped {
			count++
		}
	}
	return count
}

// ApplyPacing 把调度过程指标并入汇总。
func ApplyPacing(summary *Summary, stats pacingStats) {
	summary.PlannedCount = stats.PlannedCount
	summary.DroppedBackpressure = stats.DroppedBackpressure
	summary.WriteErrors = stats.WriteErrors
	if stats.WindowMS > 0 {
		summary.AchievedRPS = float64(summary.Sent) / (stats.WindowMS / 1000)
	}
	if len(stats.ScheduleSlipMS) > 0 {
		sorted := append([]float64(nil), stats.ScheduleSlipMS...)
		sort.Float64s(sorted)
		summary.ScheduleSlipMeanMS = mean(sorted)
		summary.ScheduleSlipP95MS = percentile(sorted, 95)
		summary.ScheduleSlipP99MS = percentile(sorted, 99)
		summary.ScheduleSlipMaxMS = sorted[len(sorted)-1]
	}
	if len(stats.WriteBlockedMS) > 0 {
		sorted := append([]float64(nil), stats.WriteBlockedMS...)
		sort.Float64s(sorted)
		summary.WriteBlockedMeanMS = mean(sorted)
		summary.WriteBlockedMaxMS = sorted[len(sorted)-1]
	}
}

func mean(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	total := 0.0
	for _, value := range values {
		total += value
	}
	return total / float64(len(values))
}

// Validate 校验新写入结果的最小契约。历史结果可能没有 schema_version；
// 读取历史 JSON 不调用本方法，只有 WriteResult 会拒绝缺版本的新结果。
func (r Result) Validate() error {
	if r.SchemaVersion == "" {
		return fmt.Errorf("schema_version is required")
	}
	if r.SchemaVersion != ResultSchemaVersion {
		return fmt.Errorf("unsupported schema_version %q (want %q)", r.SchemaVersion, ResultSchemaVersion)
	}
	if strings.TrimSpace(r.ProtocolVersion) == "" {
		return fmt.Errorf("protocol_version is required")
	}
	if r.Mode != string(ModeServer) && r.Mode != string(ModeClient) {
		return fmt.Errorf("mode must be server or client")
	}
	switch r.Workload {
	case string(WorkloadReply), string(WorkloadScan), string(WorkloadRender):
	default:
		return fmt.Errorf("workload must be reply, scan, or render")
	}
	if r.Kind != string(KindSteady) && r.Kind != string(KindBurst) {
		return fmt.Errorf("kind must be steady or burst")
	}
	switch r.PacingMode {
	case string(PacingOpenLoop), string(PacingClosedLoop), string(KindBurst):
	default:
		return fmt.Errorf("pacing_mode must be open-loop, closed-loop, or burst")
	}
	if strings.TrimSpace(r.StartedAt) == "" || strings.TrimSpace(r.FinishedAt) == "" {
		return fmt.Errorf("started_at and finished_at are required")
	}
	if r.Summary.Sent <= 0 {
		return fmt.Errorf("summary.sent must be positive")
	}
	if r.Summary.PlannedCount <= 0 {
		return fmt.Errorf("summary.planned_count must be positive")
	}
	if r.Summary.Sent > r.Summary.PlannedCount {
		return fmt.Errorf("summary.sent (%d) must not exceed summary.planned_count (%d)", r.Summary.Sent, r.Summary.PlannedCount)
	}
	if r.Summary.DroppedBackpressure > r.Summary.PlannedCount {
		return fmt.Errorf("summary.dropped_backpressure (%d) must not exceed summary.planned_count (%d)", r.Summary.DroppedBackpressure, r.Summary.PlannedCount)
	}
	nonNegative := []struct {
		name  string
		value int
	}{
		{"summary.planned_count", r.Summary.PlannedCount},
		{"summary.dropped_backpressure", r.Summary.DroppedBackpressure},
		{"summary.write_errors", r.Summary.WriteErrors},
		{"summary.paired_replies", r.Summary.PairedReplies},
		{"summary.unpaired_replies", r.Summary.UnpairedReplies},
		{"summary.expected_replies", r.Summary.ExpectedReplies},
		{"summary.missing_replies", r.Summary.MissingReplies},
		{"summary.expected_text_replies", r.Summary.ExpectedTextReplies},
		{"summary.missing_text_replies", r.Summary.MissingTextReplies},
		{"summary.action_count", r.Summary.ActionCount},
		{"summary.action_errors", r.Summary.ActionErrors},
		{"summary.text_replies", r.Summary.TextReplies},
	}
	for _, item := range nonNegative {
		if item.value < 0 {
			return fmt.Errorf("%s must be non-negative", item.name)
		}
	}
	return nil
}

// WriteResult 把结果写成 JSON 文件（自动创建父目录）。
func WriteResult(path string, result Result) error {
	if err := result.Validate(); err != nil {
		return fmt.Errorf("validate result: %w", err)
	}
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

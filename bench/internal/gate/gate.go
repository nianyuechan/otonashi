// Package gate 对 bench 的 schema v2 结果做阈值判定，供 CI/验收脚本拦截性能
// 回退。它只接受 schema_version="2" 且稳态为 open-loop 的结果：v1 与 closed-loop
// 的 p99/缺失口径是旧闭环的乐观值，拿来过门禁会把真实回退掩盖掉。
package gate

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// ResultSchemaVersion 是门禁唯一接受的 result schema 版本。
const ResultSchemaVersion = "2"

// Thresholds 是门禁阈值。零值不是有效配置，调用方应使用 DefaultThresholds。
type Thresholds struct {
	// MaxMissing 允许的缺失回复数上限。
	MaxMissing int
	// MaxActionErrors 允许的动作错误数上限。
	MaxActionErrors int
	// MaxWriteErrors 允许的写入失败条数上限。
	MaxWriteErrors int
	// MaxDroppedBackpressure 允许的反压丢弃槽位上限。
	MaxDroppedBackpressure int
	// MaxP99MS 允许的端到端 p99 延迟上限（毫秒）。
	MaxP99MS float64
	// MaxSlipP99MS 允许的调度滑移 p99 上限（毫秒）。Windows 定时器粒度为
	// ~15.6ms，留出余量避免单机抖动误红。
	MaxSlipP99MS float64
	// MinAchievedRatio 是 achieved_rps/rate 的下限，只对 steady 结果校验。
	MinAchievedRatio float64
}

// DefaultThresholds 是首份 v2 基线对应的默认门槛：零缺失、零错误、零反压丢弃，
// p99 10ms、滑移 p99 25ms、发射速率至少达到目标的 95%。
func DefaultThresholds() Thresholds {
	return Thresholds{
		MaxMissing:             0,
		MaxActionErrors:        0,
		MaxWriteErrors:         0,
		MaxDroppedBackpressure: 0,
		MaxP99MS:               10.0,
		MaxSlipP99MS:           25.0,
		MinAchievedRatio:       0.95,
	}
}

// Validate 拒绝负数、NaN、Inf 与不可能达成的比例下限。
func (t Thresholds) Validate() error {
	nonNegativeInt := []struct {
		name  string
		value int
	}{
		{"max-missing", t.MaxMissing},
		{"max-action-errors", t.MaxActionErrors},
		{"max-write-errors", t.MaxWriteErrors},
		{"max-dropped-backpressure", t.MaxDroppedBackpressure},
	}
	for _, item := range nonNegativeInt {
		if item.value < 0 {
			return fmt.Errorf("%s must be non-negative", item.name)
		}
	}
	nonNegativeFloat := []struct {
		name  string
		value float64
	}{
		{"max-p99-ms", t.MaxP99MS},
		{"max-slip-p99-ms", t.MaxSlipP99MS},
	}
	for _, item := range nonNegativeFloat {
		if math.IsNaN(item.value) || math.IsInf(item.value, 0) || item.value < 0 {
			return fmt.Errorf("%s must be a finite non-negative number", item.name)
		}
	}
	if math.IsNaN(t.MinAchievedRatio) || math.IsInf(t.MinAchievedRatio, 0) || t.MinAchievedRatio <= 0 || t.MinAchievedRatio > 1 {
		return fmt.Errorf("min-achieved-ratio must be in (0, 1]")
	}
	return nil
}

// Result 是门禁需要的结果视图。只声明用到的字段，避免把逐事件数组读进内存：
// 容量轮结果单个可达 67–70MB。字段名必须与 loadgen.Result / Summary 的 JSON
// 契约一致，由 gate_test.go 的反射契约测试守卫。
type Result struct {
	SchemaVersion string  `json:"schema_version"`
	Kind          string  `json:"kind"`
	Workload      string  `json:"workload"`
	PacingMode    string  `json:"pacing_mode"`
	Rate          float64 `json:"rate"`
	Summary       Summary `json:"summary"`
}

// Summary 是参与门禁判定的汇总字段。
type Summary struct {
	Sent                int     `json:"sent"`
	MissingReplies      int     `json:"missing_replies"`
	MissingTextReplies  int     `json:"missing_text_replies"`
	ActionErrors        int     `json:"action_errors"`
	WriteErrors         int     `json:"write_errors"`
	DroppedBackpressure int     `json:"dropped_backpressure"`
	AchievedRPS         float64 `json:"achieved_rps"`
	LatencyP99MS        float64 `json:"latency_p99_ms"`
	ScheduleSlipP99MS   float64 `json:"schedule_slip_p99_ms"`
}

// Check 是单项判定结果。
type Check struct {
	Name   string
	Detail string
	Pass   bool
}

// Report 是一次门禁判定的完整结果。
type Report struct {
	File          string
	SchemaVersion string
	Kind          string
	Workload      string
	PacingMode    string
	Checks        []Check
	Passed        bool
}

// Load 读取并校验一个结果文件。缺少版本、v1、未知版本、closed-loop 稳态结果
// 都在这里返回明确错误，而不是让后续阈值检查静默通过。
func Load(path string) (Result, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Result{}, fmt.Errorf("read result %s: %w", path, err)
	}
	return Decode(data)
}

// Decode 解析结果 JSON 并做版本与口径前置校验。
func Decode(data []byte) (Result, error) {
	var result Result
	if err := json.Unmarshal(data, &result); err != nil {
		return Result{}, fmt.Errorf("decode result: %w", err)
	}
	switch result.SchemaVersion {
	case ResultSchemaVersion:
	case "":
		return Result{}, fmt.Errorf("result has no schema_version; bench-gate requires %q (v1 results are not gate inputs)", ResultSchemaVersion)
	default:
		return Result{}, fmt.Errorf("result schema_version %q is not %q; v1/old results must not be used as a performance gate", result.SchemaVersion, ResultSchemaVersion)
	}
	switch result.Kind {
	case "steady", "burst":
	default:
		return Result{}, fmt.Errorf("result kind %q must be steady or burst", result.Kind)
	}
	switch result.Workload {
	case "reply", "scan", "render":
	default:
		return Result{}, fmt.Errorf("result workload %q must be reply, scan, or render", result.Workload)
	}
	if result.Kind == "steady" {
		if result.PacingMode != "open-loop" {
			return Result{}, fmt.Errorf("steady result pacing_mode %q is not open-loop; closed-loop numbers are optimistic and must not pass the gate", result.PacingMode)
		}
		if result.Rate <= 0 {
			return Result{}, fmt.Errorf("steady result has no positive rate")
		}
	}
	return result, nil
}

// Evaluate 逐项检查阈值并生成报告。调用前应已通过 Decode；这里仍对 sent 做
// 正数校验，避免零样本结果被当成达标。
func Evaluate(result Result, thresholds Thresholds) Report {
	report := Report{
		SchemaVersion: result.SchemaVersion,
		Kind:          result.Kind,
		Workload:      result.Workload,
		PacingMode:    result.PacingMode,
	}
	add := func(name, detail string, pass bool) {
		report.Checks = append(report.Checks, Check{Name: name, Detail: detail, Pass: pass})
	}

	add("schema_version", fmt.Sprintf("= %q", result.SchemaVersion), result.SchemaVersion == ResultSchemaVersion)
	if result.Summary.Sent > 0 {
		add("sent", fmt.Sprintf("= %d (must be > 0)", result.Summary.Sent), true)
	} else {
		add("sent", "= 0 (must be > 0)", false)
	}
	add("missing_replies", fmt.Sprintf("= %d (limit <= %d)", result.Summary.MissingReplies, thresholds.MaxMissing), result.Summary.MissingReplies <= thresholds.MaxMissing)
	add("missing_text_replies", fmt.Sprintf("= %d (limit <= %d)", result.Summary.MissingTextReplies, thresholds.MaxMissing), result.Summary.MissingTextReplies <= thresholds.MaxMissing)
	add("action_errors", fmt.Sprintf("= %d (limit <= %d)", result.Summary.ActionErrors, thresholds.MaxActionErrors), result.Summary.ActionErrors <= thresholds.MaxActionErrors)
	add("write_errors", fmt.Sprintf("= %d (limit <= %d)", result.Summary.WriteErrors, thresholds.MaxWriteErrors), result.Summary.WriteErrors <= thresholds.MaxWriteErrors)
	add("dropped_backpressure", fmt.Sprintf("= %d (limit <= %d)", result.Summary.DroppedBackpressure, thresholds.MaxDroppedBackpressure), result.Summary.DroppedBackpressure <= thresholds.MaxDroppedBackpressure)
	add("latency_p99_ms", fmt.Sprintf("= %s (limit <= %s)", formatFloat(result.Summary.LatencyP99MS), formatFloat(thresholds.MaxP99MS)), result.Summary.LatencyP99MS <= thresholds.MaxP99MS)
	add("schedule_slip_p99_ms", fmt.Sprintf("= %s (limit <= %s)", formatFloat(result.Summary.ScheduleSlipP99MS), formatFloat(thresholds.MaxSlipP99MS)), result.Summary.ScheduleSlipP99MS <= thresholds.MaxSlipP99MS)
	if result.Kind == "steady" {
		ratio := 0.0
		if result.Rate > 0 {
			ratio = result.Summary.AchievedRPS / result.Rate
		}
		add("achieved_ratio", fmt.Sprintf("= %s (achieved_rps %s / rate %s, limit >= %s)", formatFloat(ratio), formatFloat(result.Summary.AchievedRPS), formatFloat(result.Rate), formatFloat(thresholds.MinAchievedRatio)), ratio >= thresholds.MinAchievedRatio)
	} else {
		add("achieved_ratio", "skipped for burst results", true)
	}

	report.Passed = true
	for _, check := range report.Checks {
		if !check.Pass {
			report.Passed = false
		}
	}
	return report
}

// String 渲染逐项 PASS/FAIL 汇总。
func (r Report) String() string {
	var builder strings.Builder
	if r.File != "" {
		fmt.Fprintf(&builder, "bench-gate %s\n", r.File)
	}
	fmt.Fprintf(&builder, "schema=%s kind=%s workload=%s pacing=%s\n", r.SchemaVersion, r.Kind, r.Workload, r.PacingMode)
	for _, check := range r.Checks {
		status := "PASS"
		if !check.Pass {
			status = "FAIL"
		}
		fmt.Fprintf(&builder, "  %s %s %s\n", status, check.Name, check.Detail)
	}
	if r.Passed {
		fmt.Fprintf(&builder, "result: PASS (%d checks)\n", len(r.Checks))
	} else {
		fmt.Fprintf(&builder, "result: FAIL (%d checks)\n", len(r.Checks))
	}
	return builder.String()
}

func formatFloat(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1<<53 {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}

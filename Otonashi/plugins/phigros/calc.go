package phigros

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	minChartConstant = 1.0
	maxChartConstant = 18.0
	minScoreACC      = 70.0
	calcEpsilon      = 1e-9
)

var (
	errInvalidNumber  = errors.New("phigros: invalid number")
	errConstantRange  = errors.New("phigros: constant out of range")
	errACCRange       = errors.New("phigros: accuracy out of range")
	errTargetRKSRange = errors.New("phigros: target rks out of range")
)

func parseCalcNumber(raw string, allowPercent bool) (float64, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return 0, errInvalidNumber
	}
	if allowPercent {
		cleaned = strings.TrimSpace(strings.TrimSuffix(cleaned, "%"))
		if cleaned == "" {
			return 0, errInvalidNumber
		}
	}
	value, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, errInvalidNumber
	}
	return value, nil
}

// calcGrade returns the approximate Phigros grade for an accuracy in [0, 100].
func calcGrade(acc float64) string {
	switch {
	case acc >= 100.0-calcEpsilon:
		return "φ"
	case acc >= 96.0-calcEpsilon:
		return "V"
	case acc >= 92.0-calcEpsilon:
		return "S"
	case acc >= 88.0-calcEpsilon:
		return "A"
	case acc >= 82.0-calcEpsilon:
		return "B"
	case acc >= minScoreACC-calcEpsilon:
		return "C"
	default:
		return "F"
	}
}

// calcRKS computes single-chart RKS from difficulty constant and accuracy.
// ACC >= 70% uses ((acc - 55) / 45)^2 * diff; ACC < 70% yields 0.
func calcRKS(diff, acc float64) (float64, string, error) {
	if math.IsNaN(diff) || math.IsInf(diff, 0) || diff < minChartConstant || diff > maxChartConstant {
		return 0, "", errConstantRange
	}
	if math.IsNaN(acc) || math.IsInf(acc, 0) || acc < 0 || acc > 100 {
		return 0, "", errACCRange
	}
	grade := calcGrade(acc)
	if acc < minScoreACC-calcEpsilon {
		return 0, grade, nil
	}
	ratio := (acc - 55.0) / 45.0
	return ratio * ratio * diff, grade, nil
}

// reverseRKS solves for the accuracy required to achieve target RKS on a chart
// with difficulty constant diff. When target exceeds diff, possible is false.
// When the solved accuracy is below 70%, belowThreshold is true so callers can
// remind the user that ACC >= 70% is required to score any RKS.
func reverseRKS(diff, target float64) (acc float64, possible bool, belowThreshold bool, err error) {
	if math.IsNaN(diff) || math.IsInf(diff, 0) || diff < minChartConstant || diff > maxChartConstant {
		return 0, false, false, errConstantRange
	}
	if math.IsNaN(target) || math.IsInf(target, 0) || target < 0 {
		return 0, false, false, errTargetRKSRange
	}
	if target > diff+calcEpsilon {
		return 0, false, false, nil
	}
	ratio := target / diff
	if ratio > 1.0 {
		ratio = 1.0
	}
	acc = 55.0 + 45.0*math.Sqrt(ratio)
	if acc > 100.0 {
		acc = 100.0
	}
	return acc, true, acc < minScoreACC-calcEpsilon, nil
}

func formatCalcRKS(rawDiff, rawACC string) string {
	diff, err := parseCalcNumber(rawDiff, false)
	if err != nil {
		return "定数格式无效，请输入 1.0–18.0 之间的数字，例如：#phi算分 15.5 98.5%"
	}
	acc, err := parseCalcNumber(rawACC, true)
	if err != nil {
		return "ACC 格式无效，请输入 0–100 之间的数字（可带 %），例如：#phi算分 15.5 98.5%"
	}
	rks, grade, err := calcRKS(diff, acc)
	if errors.Is(err, errConstantRange) {
		return fmt.Sprintf("定数超出范围：%.2f（支持范围 %.1f–%.1f）。", diff, minChartConstant, maxChartConstant)
	}
	if errors.Is(err, errACCRange) {
		return fmt.Sprintf("ACC 超出范围：%.2f%%（支持范围 0–100）。", acc)
	}
	if err != nil {
		return "算分参数无效，请检查定数与 ACC。"
	}
	if acc < minScoreACC-calcEpsilon {
		return fmt.Sprintf("Phigros 单曲算分\n定数：%.1f · ACC：%.2f%%\n单曲 RKS：0.0000（参考评级：%s）\n提示：ACC 低于 70%% 时单曲 RKS 计为 0。", diff, acc, grade)
	}
	return fmt.Sprintf("Phigros 单曲算分\n定数：%.1f · ACC：%.2f%%\n单曲 RKS：%.4f（参考评级：%s）", diff, acc, rks, grade)
}

func formatReverseRKS(rawDiff, rawTarget string) string {
	diff, err := parseCalcNumber(rawDiff, false)
	if err != nil {
		return "定数格式无效，请输入 1.0–18.0 之间的数字，例如：#phi反推 15.5 14.2"
	}
	target, err := parseCalcNumber(rawTarget, false)
	if err != nil {
		return "目标 RKS 格式无效，请输入非负数字，例如：#phi反推 15.5 14.2"
	}
	acc, possible, belowThreshold, err := reverseRKS(diff, target)
	if errors.Is(err, errConstantRange) {
		return fmt.Sprintf("定数超出范围：%.2f（支持范围 %.1f–%.1f）。", diff, minChartConstant, maxChartConstant)
	}
	if errors.Is(err, errTargetRKSRange) {
		return fmt.Sprintf("目标 RKS 不能为负数：%.4f。", target)
	}
	if err != nil {
		return "反推参数无效，请检查定数与目标 RKS。"
	}
	if !possible {
		return fmt.Sprintf("无法达成：目标 RKS（%.4f）高于谱面定数（%.1f），满分（100.00%%）最高可得 %.4f。", target, diff, diff)
	}
	if belowThreshold {
		return fmt.Sprintf("Phigros RKS 反推\n定数：%.1f · 目标 RKS：%.4f\n公式结果：ACC ≈ %.2f%%\n提示：单曲需 ACC ≥ 70.00%% 才会开始计分（低于 70%% 时实际 RKS 为 0）。", diff, target, acc)
	}
	return fmt.Sprintf("Phigros RKS 反推\n定数：%.1f · 目标 RKS：%.4f\n所需 ACC：%.2f%%（参考评级：%s）", diff, target, acc, calcGrade(acc))
}

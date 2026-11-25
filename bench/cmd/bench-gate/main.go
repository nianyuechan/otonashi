// bench-gate 对一份 schema v2 的 Open-Loop 压测结果执行阈值判定。
//
// 退出码：0 全部通过；1 任一项不达标；2 参数/输入错误（含 v1 或 closed-loop
// 结果被拒绝）。
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/nianyuechan/otonashi/bench/internal/gate"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes one gate invocation and returns the documented exit code. It is
// separated from main so tests can exercise flag parsing, threshold overrides,
// file/schema failures, and the pass/fail exit codes without spawning a
// process.
func run(args []string, stdout, stderr io.Writer) int {
	thresholds := gate.DefaultThresholds()
	flags := flag.NewFlagSet("bench-gate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	resultPath := flags.String("result", "", "path to a schema v2 result JSON")
	flags.IntVar(&thresholds.MaxMissing, "max-missing", thresholds.MaxMissing, "max missing replies (applies to both missing_replies and missing_text_replies)")
	flags.IntVar(&thresholds.MaxActionErrors, "max-action-errors", thresholds.MaxActionErrors, "max action errors")
	flags.IntVar(&thresholds.MaxWriteErrors, "max-write-errors", thresholds.MaxWriteErrors, "max write errors")
	flags.IntVar(&thresholds.MaxDroppedBackpressure, "max-dropped-backpressure", thresholds.MaxDroppedBackpressure, "max slots dropped by backpressure")
	flags.Float64Var(&thresholds.MaxP99MS, "max-p99-ms", thresholds.MaxP99MS, "max end-to-end p99 latency in milliseconds")
	flags.Float64Var(&thresholds.MaxSlipP99MS, "max-slip-p99-ms", thresholds.MaxSlipP99MS, "max schedule slip p99 in milliseconds")
	flags.Float64Var(&thresholds.MinAchievedRatio, "min-achieved-ratio", thresholds.MinAchievedRatio, "min achieved_rps/rate for steady results, in (0, 1]")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if *resultPath == "" {
		fmt.Fprintln(stderr, "bench-gate: -result <path> is required")
		flags.Usage()
		return 2
	}
	if err := thresholds.Validate(); err != nil {
		fmt.Fprintf(stderr, "bench-gate: invalid thresholds: %v\n", err)
		return 2
	}
	result, err := gate.Load(*resultPath)
	if err != nil {
		fmt.Fprintf(stderr, "bench-gate: %v\n", err)
		return 2
	}
	report := gate.Evaluate(result, thresholds)
	report.File = *resultPath
	fmt.Fprint(stdout, report.String())
	if !report.Passed {
		return 1
	}
	return 0
}

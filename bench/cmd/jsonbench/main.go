// jsonbench 入口：在普通 main 中用 testing.Benchmark 对每条 OneBot v11
// 样例 payload 跑 encoding/json v1 / v2 × struct / map 四路解码，
// 打印 ns/op、B/op、allocs/op 以及 v2 相对 v1 的耗时倍数。
//
// 方法说明：
//   - 计时口径与 `go test -bench` 一致：每路解码独立跑 b.N 轮，循环内只做
//     解码，结果写入包级下沉变量避免死代码消除；b.ReportAllocs() 采集
//     B/op 与 allocs/op，b.SetBytes() 记录单轮处理字节数。
//   - 使用 testing.Benchmark 直接在 main 内驱动，未走 testing.Main，
//     因此不解析 -bench/-benchtime 等 flag；迭代轮次由 testing 按默认
//     基准时长自动选定。
//   - struct 路径为两段式解码（顶层事件结构体 + 消息段数组），与上游
//     onebotv11.DecodeEvent 真实路径一致；map 路径直接解到 map[string]any。
package main

import (
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/nianyuechan/otonashi/bench/internal/jsonbench"
)

type decoder func(data []byte) error

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "jsonbench:", err)
		os.Exit(1)
	}
}

func run() error {
	type result struct {
		label string
		res   testing.BenchmarkResult
	}

	structRatios := make([]float64, 0, len(jsonbench.Payloads))
	mapRatios := make([]float64, 0, len(jsonbench.Payloads))

	fmt.Println("encoding/json v1 vs v2 解码对照（testing.Benchmark，单线程）")
	fmt.Println("口径：struct=两段式解码（顶层事件 + 消息段数组），map=直接解 map[string]any")
	fmt.Println()

	for _, p := range jsonbench.Payloads {
		data := p.Data
		decoders := map[string]decoder{
			"v1 struct": func(d []byte) error {
				ev, segs, err := jsonbench.DecodeV1Struct(d)
				if err == nil {
					jsonbench.SinkStruct(ev, segs)
				}
				return err
			},
			"v2 struct": func(d []byte) error {
				ev, segs, err := jsonbench.DecodeV2Struct(d)
				if err == nil {
					jsonbench.SinkStruct(ev, segs)
				}
				return err
			},
			"v1 map": func(d []byte) error {
				m, err := jsonbench.DecodeV1Map(d)
				if err == nil {
					jsonbench.SinkMap(m)
				}
				return err
			},
			"v2 map": func(d []byte) error {
				m, err := jsonbench.DecodeV2Map(d)
				if err == nil {
					jsonbench.SinkMap(m)
				}
				return err
			},
		}

		// 预检：先把四路解码各跑一次，有错直接返回；testing.BenchmarkResult
		// 在本工具链版本上不暴露失败状态，正确性由预检保证。
		for _, label := range []string{"v1 struct", "v2 struct", "v1 map", "v2 map"} {
			if err := decoders[label](data); err != nil {
				return fmt.Errorf("preflight %s/%s: %w", p.Name, label, err)
			}
		}

		results := make([]result, 0, 4)
		for _, label := range []string{"v1 struct", "v2 struct", "v1 map", "v2 map"} {
			res := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(data)))
				for i := 0; i < b.N; i++ {
					if err := decoders[label](data); err != nil {
						b.Fatal(err)
					}
				}
			})
			results = append(results, result{label: label, res: res})
		}

		fmt.Printf("payload: %s（%d 字节）\n", p.Name, len(data))
		fmt.Println("  路径        ns/op        B/op       allocs/op")
		for _, r := range results {
			fmt.Printf("  %-10s  %-10d  %-10.1f  %-10.1f\n",
				r.label,
				r.res.NsPerOp(),
				float64(r.res.MemBytes)/float64(r.res.N),
				float64(r.res.MemAllocs)/float64(r.res.N),
			)
		}

		byLabel := map[string]testing.BenchmarkResult{}
		for _, r := range results {
			byLabel[r.label] = r.res
		}
		structRatio := float64(byLabel["v2 struct"].NsPerOp()) / float64(byLabel["v1 struct"].NsPerOp())
		mapRatio := float64(byLabel["v2 map"].NsPerOp()) / float64(byLabel["v1 map"].NsPerOp())
		structRatios = append(structRatios, structRatio)
		mapRatios = append(mapRatios, mapRatio)
		fmt.Printf("  v2/v1 倍数  struct=%.3f   map=%.3f\n", structRatio, mapRatio)
		fmt.Println()
	}

	fmt.Printf("几何平均 v2/v1 倍数  struct=%.3f   map=%.3f\n",
		geoMean(structRatios), geoMean(mapRatios))
	return nil
}

// geoMean 计算倍数序列的几何平均。
func geoMean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	prod := 1.0
	for _, x := range xs {
		prod *= x
	}
	return math.Pow(prod, 1/float64(len(xs)))
}

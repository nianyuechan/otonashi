package jsonbench

import (
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
)

// 包级下沉变量：防止编译器把解码结果优化掉，保证基准测量的是真实解码成本。
var (
	sinkEvent *wireEvent
	sinkSegs  []segment
	sinkMap   map[string]any
)

// DecodeV1Struct 用 encoding/json（v1）两段式解码到结构体：
// 先解顶层 wireEvent，再把 message 原始字节解成 []segment，
// 对齐上游 onebotv11.DecodeEvent 的真实路径。
func DecodeV1Struct(data []byte) (*wireEvent, []segment, error) {
	var w wireEvent
	if err := jsonv1.Unmarshal(data, &w); err != nil {
		return nil, nil, err
	}
	var segs []segment
	if len(w.Message) > 0 {
		if err := jsonv1.Unmarshal(w.Message, &segs); err != nil {
			return nil, nil, err
		}
	}
	return &w, segs, nil
}

// DecodeV2Struct 用 encoding/json/v2 两段式解码到结构体，口径同 DecodeV1Struct。
func DecodeV2Struct(data []byte) (*wireEvent, []segment, error) {
	var w wireEvent
	if err := jsonv2.Unmarshal(data, &w); err != nil {
		return nil, nil, err
	}
	var segs []segment
	if len(w.Message) > 0 {
		if err := jsonv2.Unmarshal(w.Message, &segs); err != nil {
			return nil, nil, err
		}
	}
	return &w, segs, nil
}

// DecodeV1Map 用 encoding/json（v1）解码到 map[string]any。
func DecodeV1Map(data []byte) (map[string]any, error) {
	var m map[string]any
	err := jsonv1.Unmarshal(data, &m)
	return m, err
}

// DecodeV2Map 用 encoding/json/v2 解码到 map[string]any。
func DecodeV2Map(data []byte) (map[string]any, error) {
	var m map[string]any
	err := jsonv2.Unmarshal(data, &m)
	return m, err
}

// SinkStruct / SinkMap 供基准循环把结果写入包级下沉变量，避免死代码消除。
func SinkStruct(ev *wireEvent, segs []segment) { sinkEvent, sinkSegs = ev, segs }
func SinkMap(m map[string]any)                 { sinkMap = m }

package jsonbench

import "testing"

// 四路基准：每条 payload 各一组（v1/v2 × struct/map），共 12 个。

func benchV1Struct(b *testing.B, data []byte) {
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		ev, segs, err := DecodeV1Struct(data)
		if err != nil {
			b.Fatal(err)
		}
		SinkStruct(ev, segs)
	}
}

func benchV2Struct(b *testing.B, data []byte) {
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		ev, segs, err := DecodeV2Struct(data)
		if err != nil {
			b.Fatal(err)
		}
		SinkStruct(ev, segs)
	}
}

func benchV1Map(b *testing.B, data []byte) {
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		m, err := DecodeV1Map(data)
		if err != nil {
			b.Fatal(err)
		}
		SinkMap(m)
	}
}

func benchV2Map(b *testing.B, data []byte) {
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for i := 0; i < b.N; i++ {
		m, err := DecodeV2Map(data)
		if err != nil {
			b.Fatal(err)
		}
		SinkMap(m)
	}
}

// ---- 私聊消息（private_message，短）----

func BenchmarkDecodePrivateV1Struct(b *testing.B) { benchV1Struct(b, []byte(PrivatePayload)) }
func BenchmarkDecodePrivateV1Map(b *testing.B)    { benchV1Map(b, []byte(PrivatePayload)) }
func BenchmarkDecodePrivateV2Struct(b *testing.B) { benchV2Struct(b, []byte(PrivatePayload)) }
func BenchmarkDecodePrivateV2Map(b *testing.B)    { benchV2Map(b, []byte(PrivatePayload)) }

// ---- 群聊消息（group_message，长，消息段数组）----

func BenchmarkDecodeGroupV1Struct(b *testing.B) { benchV1Struct(b, []byte(GroupPayload)) }
func BenchmarkDecodeGroupV1Map(b *testing.B)    { benchV1Map(b, []byte(GroupPayload)) }
func BenchmarkDecodeGroupV2Struct(b *testing.B) { benchV2Struct(b, []byte(GroupPayload)) }
func BenchmarkDecodeGroupV2Map(b *testing.B)    { benchV2Map(b, []byte(GroupPayload)) }

// ---- 心跳 meta_event（heartbeat，短）----

func BenchmarkDecodeHeartbeatV1Struct(b *testing.B) { benchV1Struct(b, []byte(HeartbeatPayload)) }
func BenchmarkDecodeHeartbeatV1Map(b *testing.B)    { benchV1Map(b, []byte(HeartbeatPayload)) }
func BenchmarkDecodeHeartbeatV2Struct(b *testing.B) { benchV2Struct(b, []byte(HeartbeatPayload)) }
func BenchmarkDecodeHeartbeatV2Map(b *testing.B)    { benchV2Map(b, []byte(HeartbeatPayload)) }

// TestDecodeAllPayloads  sanity：三条 payload 经四路解码都必须成功，
// 并核对关键字段与 event.go 的真实结构一致。
func TestDecodeAllPayloads(t *testing.T) {
	for _, p := range Payloads {
		ev, segs, err := DecodeV1Struct(p.Data)
		if err != nil {
			t.Fatalf("%s v1 struct: %v", p.Name, err)
		}
		if _, _, err := DecodeV2Struct(p.Data); err != nil {
			t.Fatalf("%s v2 struct: %v", p.Name, err)
		}
		if _, err := DecodeV1Map(p.Data); err != nil {
			t.Fatalf("%s v1 map: %v", p.Name, err)
		}
		if _, err := DecodeV2Map(p.Data); err != nil {
			t.Fatalf("%s v2 map: %v", p.Name, err)
		}
		switch p.Name {
		case "private_message":
			if ev.UserID != 10001 || ev.MessageType != "private" || len(segs) != 1 {
				t.Fatalf("private decoded mismatch: %+v", ev)
			}
		case "group_message":
			if ev.GroupID != 20001 || len(segs) != 8 {
				t.Fatalf("group decoded mismatch: %+v segs=%d", ev, len(segs))
			}
		case "heartbeat":
			if ev.MetaEventType != "heartbeat" || ev.Interval != 5000 {
				t.Fatalf("heartbeat decoded mismatch: %+v", ev)
			}
		}
	}
}

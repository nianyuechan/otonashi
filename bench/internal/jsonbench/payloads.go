package jsonbench

// 以下三条 payload 按 Otonashi/internal/adapter/onebotv11/event.go 的真实
// 字段形态构造，全部为脱敏假值（self_id=10002，user_id=10001，
// group_id=20001），不含任何真实 QQ 号 / 群号。
//
// 尺寸分档：
//   - PrivatePayload：短事件（私聊，单条文本消息段），约 200-400 字节；
//   - GroupPayload：长事件（群聊，reply/at/text/face/image/text 六个消息段），
//     约 1-2KB；
//   - HeartbeatPayload：短事件（meta_event heartbeat，带嵌套 status.stat），
//     约 200-400 字节。
//
// 实际字节数由程序在运行时用 len() 打印，不在此处硬编码。

// PrivatePayload 私聊消息事件（短）。
const PrivatePayload = `{"time":1731600000,"self_id":10002,"post_type":"message","message_type":"private","sub_type":"friend","message_id":10001,"user_id":10001,"message":[{"type":"text","data":{"text":"你好，在吗？"}}],"sender":{"user_id":10001,"nickname":"测试私聊用户","card":"","sex":"male","age":20,"role":"member"}}`

// GroupPayload 群聊消息事件（长，带消息段数组）。
const GroupPayload = `{"time":1731600001,"self_id":10002,"post_type":"message","message_type":"group","sub_type":"normal","message_id":20001,"user_id":10001,"group_id":20001,"message":[{"type":"reply","data":{"message_id":20000}},{"type":"at","data":{"qq":"10002"}},{"type":"text","data":{"text":"大家好，这是一条用于本地解码压测的较长群聊消息，由多个消息段拼接而成，用来衡量结构体解码与 map 解码在真实 OneBot v11 array 消息下的耗时与内存分配表现；这里继续补充一段描述性文字，尽量贴近真实群聊中较长的发言内容，避免短样本把解码成本压到噪声区间。"}},{"type":"face","data":{"id":"123"}},{"type":"image","data":{"file":"base64://iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==","subType":"0"}},{"type":"text","data":{"text":"再补充一段说明文字，用于拉大长事件体积，覆盖真实群聊中多条消息段连续下发、文本与表情与图片交替出现的形态。"}},{"type":"face","data":{"id":"64"}},{"type":"text","data":{"text":"[图片] 段顺序：reply、at、text、face、image、text、face、text。"}}],"sender":{"user_id":10001,"nickname":"测试群成员","card":"群名片示例","sex":"female","age":22,"role":"member"}}`

// HeartbeatPayload 心跳 meta_event（短，嵌套 status.stat）。
const HeartbeatPayload = `{"time":1731600002,"self_id":10002,"post_type":"meta_event","meta_event_type":"heartbeat","interval":5000,"status":{"online":true,"good":true,"stat":{"packet_received":12345,"packet_sent":12000,"packet_lost":0,"message_received":321,"message_sent":210,"disconnect_times":0,"last_message_time":1731599900}}}`

// Payloads 汇总三条样例，供入口程序与基准遍历使用。
var Payloads = []struct {
	Name string
	Data []byte
}{
	{Name: "private_message", Data: []byte(PrivatePayload)},
	{Name: "group_message", Data: []byte(GroupPayload)},
	{Name: "heartbeat", Data: []byte(HeartbeatPayload)},
}

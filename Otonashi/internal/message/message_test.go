package message

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestImagePNGUsesOneBotBase64File(t *testing.T) {
	pngData := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a}
	segment := ImagePNG(pngData)

	if segment.Type != "image" {
		t.Fatalf("segment type = %q, want image", segment.Type)
	}
	file, ok := segment.Data["file"].(string)
	if !ok {
		t.Fatalf("image file has unexpected type: %#v", segment.Data["file"])
	}
	if file != "base64://"+base64.StdEncoding.EncodeToString(pngData) {
		t.Fatalf("image file = %q", file)
	}

	payload, err := json.Marshal(segment)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if string(payload) != `{"type":"image","data":{"file":"base64://iVBORw0K"}}` {
		t.Fatalf("serialized segment = %s", payload)
	}
}

// TestSegmentConstructorsEncodeOneBotV11 锁定 array 段的线上格式：OneBot v11
// 的 at/reply/face 都把标识编成字符串，裸 map 手拼最容易在这里写错。
func TestSegmentConstructorsEncodeOneBotV11(t *testing.T) {
	cases := []struct {
		name      string
		segment   Segment
		wantType  string
		wantKey   string
		wantValue string
	}{
		{"at", At(10001), "at", "qq", "10001"},
		{"at_all", AtAll(), "at", "qq", "all"},
		{"reply", Reply(42), "reply", "id", "42"},
		{"face", Face(14), "face", "id", "14"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.segment.Type != test.wantType {
				t.Fatalf("type = %q, want %q", test.segment.Type, test.wantType)
			}
			if got, ok := test.segment.Data[test.wantKey].(string); !ok || got != test.wantValue {
				t.Fatalf("data[%q] = %#v, want string %q", test.wantKey, test.segment.Data[test.wantKey], test.wantValue)
			}
			if len(test.segment.Data) != 1 {
				t.Fatalf("data = %#v, want exactly one field", test.segment.Data)
			}
		})
	}

	payload, err := json.Marshal([]Segment{At(10001), AtAll(), Reply(42), Face(14)})
	if err != nil {
		t.Fatalf("marshal segments: %v", err)
	}
	want := `[{"type":"at","data":{"qq":"10001"}},{"type":"at","data":{"qq":"all"}},{"type":"reply","data":{"id":"42"}},{"type":"face","data":{"id":"14"}}]`
	if string(payload) != want {
		t.Fatalf("wire format = %s, want %s", payload, want)
	}
}

// TestSegmentConstructorsReturnIndependentData 防止构造器共享同一个 Data map：
// 调用方改一个段不能污染另一个。
func TestSegmentConstructorsReturnIndependentData(t *testing.T) {
	first := At(1)
	second := At(1)
	first.Data["qq"] = "mutated"
	if second.Data["qq"] != "1" {
		t.Fatalf("At() 共享了 Data map: %#v", second.Data)
	}
	reply := Reply(1)
	reply.Data["id"] = "mutated"
	if face := Face(1); face.Data["id"] != "1" {
		t.Fatalf("不同类型共享了 Data map: %#v", face.Data)
	}
}

func TestVideoAndRecordConstructors(t *testing.T) {
	path := filepath.Join(os.TempDir(), "clip.mp4")
	video, err := VideoFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if video.Type != "video" || video.Data["file"] != path {
		t.Fatalf("VideoFile = %#v", video)
	}
	record, err := RecordFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if record.Type != "record" || record.Data["file"] != path {
		t.Fatalf("RecordFile = %#v", record)
	}
	videoURL, err := VideoURL("https://www.bilibili.com/video/BV1xx411c7mD?p=2")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(videoURL)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"video","data":{"file":"https://www.bilibili.com/video/BV1xx411c7mD?p=2"}}`
	if string(payload) != want {
		t.Fatalf("video wire format = %s, want %s", payload, want)
	}
	recordURL, err := RecordURL("https://example.com/voice.amr")
	if err != nil {
		t.Fatal(err)
	}
	if recordURL.Type != "record" || recordURL.Data["file"] != "https://example.com/voice.amr" {
		t.Fatalf("RecordURL = %#v", recordURL)
	}
}

func TestVideoAndRecordConstructorsRejectInvalidSources(t *testing.T) {
	if _, err := VideoFile("relative/clip.mp4"); err == nil {
		t.Fatal("VideoFile accepted a relative path")
	}
	if _, err := RecordFile("file:///tmp/voice.amr"); err == nil {
		t.Fatal("RecordFile accepted a file URL")
	}
	if _, err := VideoURL("https://user:pass@example.com/clip.mp4"); err == nil {
		t.Fatal("VideoURL accepted credentials")
	}
	if _, err := RecordURL("ftp://example.com/voice.amr"); err == nil {
		t.Fatal("RecordURL accepted a non-http scheme")
	}
}

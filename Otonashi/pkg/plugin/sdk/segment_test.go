package sdk

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/internal/message"
)

// TestSegmentConstructorsMatchCoreEncoding 双向锁定 SDK 与核心适配器的线格式：
// 两个包各自提供构造器，任何一边改了字段名或字符串化方式都会在这里失败。
func TestSegmentConstructorsMatchCoreEncoding(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A}
	videoPath := filepath.Join(t.TempDir(), "clip.mp4")
	videoURL := "https://www.bilibili.com/video/BV1xx411c7mD"
	sdkVideoFile, err := VideoFile(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	coreVideoFile, err := message.VideoFile(videoPath)
	if err != nil {
		t.Fatal(err)
	}
	sdkVideoURL, err := VideoURL(videoURL)
	if err != nil {
		t.Fatal(err)
	}
	coreVideoURL, err := message.VideoURL(videoURL)
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(t.TempDir(), "voice.amr")
	sdkRecordFile, err := RecordFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	coreRecordFile, err := message.RecordFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	sdkRecordURL, err := RecordURL("https://example.com/voice.amr")
	if err != nil {
		t.Fatal(err)
	}
	coreRecordURL, err := message.RecordURL("https://example.com/voice.amr")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		sdk  Segment
		core message.Segment
	}{
		{"at", At(10001), message.At(10001)},
		{"at_all", AtAll(), message.AtAll()},
		{"reply", Reply(42), message.Reply(42)},
		{"face", Face(14), message.Face(14)},
		{"text", Text("<script>alert(1)</script>"), message.Text("<script>alert(1)</script>")},
		{"image_png", ImagePNG(png), message.ImagePNG(png)},
		{"video_file", sdkVideoFile, coreVideoFile},
		{"video_url", sdkVideoURL, coreVideoURL},
		{"record_file", sdkRecordFile, coreRecordFile},
		{"record_url", sdkRecordURL, coreRecordURL},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if test.sdk.Type != test.core.Type {
				t.Fatalf("type = %q, core = %q", test.sdk.Type, test.core.Type)
			}
			if !reflect.DeepEqual(test.sdk.Data, test.core.Data) {
				t.Fatalf("data = %#v, core = %#v", test.sdk.Data, test.core.Data)
			}
		})
	}
}

func TestMediaConstructorsRejectInvalidSources(t *testing.T) {
	if _, err := VideoFile(""); err == nil {
		t.Fatal("VideoFile accepted an empty path")
	}
	if _, err := VideoFile("relative/clip.mp4"); err == nil {
		t.Fatal("VideoFile accepted a relative path")
	}
	if _, err := VideoFile("https://example.com/clip.mp4"); err == nil {
		t.Fatal("VideoFile accepted a URL")
	}
	if _, err := RecordFile("relative/voice.amr"); err == nil {
		t.Fatal("RecordFile accepted a relative path")
	}
	if _, err := VideoURL("file:///tmp/clip.mp4"); err == nil {
		t.Fatal("VideoURL accepted a file URL")
	}
	if _, err := VideoURL("https://user:pass@example.com/clip.mp4"); err == nil {
		t.Fatal("VideoURL accepted credentials")
	}
	if _, err := RecordURL("ftp://example.com/voice.amr"); err == nil {
		t.Fatal("RecordURL accepted a non-http scheme")
	}
}

func TestMediaConstructorsReturnIndependentData(t *testing.T) {
	path := filepath.Join(os.TempDir(), "clip.mp4")
	first, err := VideoFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := VideoFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first.Data["file"] = "mutated"
	if second.Data["file"] != path {
		t.Fatalf("VideoFile() shared a Data map: %#v", second.Data)
	}
}

// TestSegmentConstructorsWireFormat 由内部段类型承担：SDK 段在发送时会被转换成
// internal/message.Segment 再序列化，因此上面的一致性测试就是插件侧的线格式保证。

func TestSegmentConstructorsReturnIndependentData(t *testing.T) {
	first := At(1)
	second := At(1)
	first.Data["qq"] = "mutated"
	if second.Data["qq"] != "1" {
		t.Fatalf("At() 共享了 Data map: %#v", second.Data)
	}
}

func TestTextAndImageSegmentsReturnIndependentData(t *testing.T) {
	first := Text("原文本")
	second := Text("原文本")
	first.Data["text"] = "mutated"
	if second.Data["text"] != "原文本" {
		t.Fatalf("Text() 共享了 Data map: %#v", second.Data)
	}

	image := ImagePNG([]byte{0x01})
	other := ImagePNG([]byte{0x01})
	image.Data["file"] = "mutated"
	if other.Data["file"] != "base64://AQ==" {
		t.Fatalf("ImagePNG() 共享了 Data map 或编码不符: %#v", other.Data)
	}
}

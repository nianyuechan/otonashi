package texttools

import (
	"strings"
	"testing"
)

func TestConvert(t *testing.T) {
	for in, want := range map[string]string{
		"#进制转换 FF 16 10": "255", "/进制转换 -101 2 10": "-5", "#进制转换 10000000000000001 16 10": "18446744073709551617",
		"#URL编码 a b+/!": "a%20b%2B%2F!", "#url解码 a+b%20c": "a+b c", "#去空格 一　 二\n三": "一二三",
		"#unicode编码 音😀": `\u97f3\ud83d\ude00`, `#Unicode解码 \ud83d\ude00`: "😀", "#HEX编码 音": "e99fb3", "#hex解码 e9 9f b3": "音", `#ASCII解码 \x41`: "A", "#ascii编码 !": `\x21`,
	} {
		if got := convert(in); got != want {
			t.Errorf("%s => %q want %q", in, got, want)
		}
	}
}
func TestReject(t *testing.T) {
	for _, in := range []string{"#hex解码 ff", "#url解码 %GG", "#URL解码 %00", "#进制转换 201 2 3", "#进制转换 1 37 2", `#Unicode解码 \udfff`, `#Unicode解码 \ud800\u0020`, `#ASCII解码 \xff`, "#HEX编码 " + strings.Repeat("字", 600)} {
		if got := convert(in); !strings.Contains(got, "请") {
			t.Errorf("missing hint %q", got)
		}
	}
	if command.MatchString("进制转换 1 2 3") {
		t.Fatal("unprefixed match")
	}
}

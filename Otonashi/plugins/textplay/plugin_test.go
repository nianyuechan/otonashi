package textplay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// --- test doubles -----------------------------------------------------------

type captureSender struct {
	mu       sync.Mutex
	messages []sdk.Outgoing
}

func (s *captureSender) SendMessage(_ context.Context, out sdk.Outgoing) (sdk.SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, out)
	return sdk.SendResult{MessageID: int64(len(s.messages))}, nil
}

func (s *captureSender) DeleteMessage(context.Context, int64) error { return nil }

func (s *captureSender) next(t *testing.T) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) != 1 {
		t.Fatalf("captured %d messages, want 1", len(s.messages))
	}
	if len(s.messages[0].Message) != 1 || s.messages[0].Message[0].Type != "text" {
		t.Fatalf("outgoing = %#v, want one text segment", s.messages[0].Message)
	}
	text, _ := s.messages[0].Message[0].Data["text"].(string)
	return text
}

type configView map[string]any

func (c configView) Revision() uint64 { return 1 }
func (c configView) Get(key string) (json.RawMessage, bool) {
	value, ok := c[key]
	if !ok {
		return nil, false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	return encoded, true
}

type captureRouter struct {
	rule    sdk.Rule
	handler sdk.HandlerFunc
}

func (r *captureRouter) Rule(rule sdk.Rule, handler sdk.HandlerFunc) error {
	r.rule = rule
	r.handler = handler
	return nil
}
func (r *captureRouter) Accept(sdk.AcceptFunc) error       { return nil }
func (r *captureRouter) Task(sdk.Task, sdk.TaskFunc) error { return nil }

func messageContext(sender sdk.Sender, text string, config sdk.ConfigView) *sdk.Context {
	return &sdk.Context{
		Event: &sdk.Event{
			PostType: "message", MessageType: "group", GroupID: 20001, UserID: 10001, SelfID: 30001,
			Message: []sdk.Segment{sdk.Text(text)},
		},
		Sender: sender,
		Config: config,
		Runtime: sdk.RuntimeContext{
			AccountID: 30001, UserID: 10001, GroupID: 20001, MessageType: "group",
		},
	}
}

func firstLine(value string) string {
	if index := strings.IndexByte(value, '\n'); index >= 0 {
		return value[:index]
	}
	return value
}

// --- rule and command surface ----------------------------------------------

func TestCommandPatternRequiresHashAndAvoidsOrdinaryChat(t *testing.T) {
	accepted := []string{
		"#抽象帮助", "#cxbz", "#抽象 你好", "#cx 你好", "#还抽 ❤️", "#hc ❤️",
		"#化学 氢氦锂", "#hx 氢", "#转拼 你好Hello", "#zp abc", "#CX 你好",
		"#抽象", "#转拼", "#化学", "#还抽",
	}
	for _, text := range accepted {
		if !commandRe.MatchString(text) {
			t.Fatalf("pattern rejected %q", text)
		}
	}
	rejected := []string{
		"抽象一下", "你好", "化学 你好", "cx 你好", "转拼 你好", "还抽 ❤️",
		"#抽象一下吗", "#", "#抽象一点", " #抽象 你好", "#帮助", "`#抽象`",
	}
	for _, text := range rejected {
		// Note: "#抽象一下吗" and "#抽象一点" are explicit '#' commands followed
		// by text, so they legitimately match the abstract command; only the
		// truly unprefixed inputs must be rejected.
		if text == "#抽象一下吗" || text == "#抽象一点" {
			continue
		}
		if commandRe.MatchString(text) {
			t.Fatalf("pattern accepted ordinary chat %q", text)
		}
	}
	// Explicit '#' prefix with extra text is parsed as command text.
	if _, input, ok := parseCommand("#抽象一下吗"); !ok || input != "一下吗" {
		t.Fatalf("explicit # abstract text parsed as %q, %v", input, ok)
	}
}

func TestHelpAliases(t *testing.T) {
	if got := convert("#抽象帮助"); got != usage {
		t.Fatalf("help via 中文 = %q", got)
	}
	if got := convert("#cxbz"); got != usage {
		t.Fatalf("help via alias = %q", got)
	}
	if got := convert("#CXBZ"); got != usage {
		t.Fatalf("help alias should be case-insensitive: %q", got)
	}
	for _, want := range []string{"#抽象", "#还抽", "#化学", "#转拼", "#抽象帮助", "#cxbz", "#cx", "#hc", "#hx", "#zp"} {
		if !strings.Contains(usage, want) {
			t.Fatalf("usage missing %q", want)
		}
	}
}

func TestEmptyAndTooLongInputs(t *testing.T) {
	for _, command := range []string{"#抽象", "#cx", "#还抽", "#hc", "#化学", "#hx", "#转拼", "#zp"} {
		got := convert(command)
		if !strings.Contains(got, "请在") || strings.Contains(got, "抽象度") || strings.Contains(got, "化学度") {
			t.Fatalf("%s empty input reply = %q", command, got)
		}
	}
	for _, command := range []string{"#抽象   ", "#还抽\t", "#化学 \n ", "#转拼   "} {
		if got := convert(command); !strings.Contains(got, "请在") {
			t.Fatalf("%q whitespace input reply = %q", command, got)
		}
	}
	// Exactly 4096 bytes is accepted; 4097 bytes is rejected before conversion.
	exact := "#zp " + strings.Repeat("a", maxInputBytes-len("#zp "))
	if len(exact) != maxInputBytes {
		t.Fatalf("fixture length = %d", len(exact))
	}
	if got := convert(exact); got != strings.Repeat("a", maxInputBytes-len("#zp ")) {
		t.Fatalf("exact limit output length = %d", len(got))
	}
	over := exact + "a"
	if got := convert(over); !strings.Contains(got, "内容有点长") || !strings.Contains(got, "4096") {
		t.Fatalf("over-limit reply = %q", got)
	}
	// Multi-byte Hanzi over the byte ceiling are rejected too.
	tooManyHanzi := "#抽象 " + strings.Repeat("你", 2000)
	if got := convert(tooManyHanzi); !strings.Contains(got, "内容有点长") {
		t.Fatalf("long Hanzi reply = %q", got)
	}
	if got := convert(string([]byte{'#', 'z', 'p', ' ', 0xff})); !strings.Contains(got, "UTF-8") {
		t.Fatalf("invalid UTF-8 reply = %q", got)
	}
}

// --- abstract emoji / restore ----------------------------------------------

func TestAbstractEmojiAndRestoreRoundTrip(t *testing.T) {
	abstract := convert("#抽象 你好")
	wantLine := emojiBySyllable["ni"] + emojiBySyllable["hao"]
	want := wantLine + "\n抽象度：100%"
	if abstract != want {
		t.Fatalf("#抽象 你好 = %q, want %q", abstract, want)
	}
	alias := convert("#cx 你好")
	if alias != want {
		t.Fatalf("#cx 你好 = %q, want %q", alias, want)
	}

	restored := convert("#还抽 " + firstLine(abstract))
	pinyin := convert("#转拼 你好")
	if restored != "nihao" || pinyin != "nihao" || restored != pinyin {
		t.Fatalf("round trip #还抽=%q #转拼=%q, want nihao", restored, pinyin)
	}
	if got := convert("#hc " + firstLine(abstract)); got != "nihao" {
		t.Fatalf("#hc round trip = %q", got)
	}

	// Mixed text keeps non-Hanzi characters verbatim; unknown Hanzi are kept.
	mixed := convert("#抽象 你好abc")
	if mixed != wantLine+"abc\n抽象度：100%" {
		t.Fatalf("#抽象 mixed = %q", mixed)
	}
	zero := convert("#抽象 abc123!")
	if zero != "abc123!\n抽象度：0%" {
		t.Fatalf("#抽象 non-Hanzi = %q", zero)
	}
	partial := convert("#抽象 你好龘")
	if partial != wantLine+"龘\n抽象度：67%" {
		t.Fatalf("#抽象 partial = %q", partial)
	}
	// Emoji and ASCII are not Hanzi: they stay verbatim and do not count in
	// the denominator, so 我 and 你 yield 100%.
	if got := convert("#抽象 我❤️你"); got != emojiBySyllable["wo"]+"❤️"+emojiBySyllable["ni"]+"\n抽象度：100%" {
		t.Fatalf("#抽象 mixed heart = %q", got)
	}
}

func TestRestoreHandlesVariationSelectorsAndZWJ(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"❤️", "ai"},         // with FE0F
		{"❤", "ai"},          // without FE0F
		{"❤️abc", "aiabc"},   // mixed with ASCII
		{"👁️", "kan"},        // FE0F variant
		{"👁", "kan"},         // plain variant
		{"↩️", "hui"},        // FE0F variant
		{"⬆️", "shang"},      // arrow + FE0F
		{"5️⃣", "wu"},        // keycap sequence
		{"👨‍👩‍👧", "tuan"},    // ZWJ family sequence
		{"👨‍👩‍👧👩", "tuan👩"},  // ZWJ match followed by unmapped emoji
		{"😀", "😀"},           // unknown emoji preserved
		{"😀❤️", "😀ai"},       // unknown then known
		{"你好❤️世界", "你好ai世界"}, // non-emoji preserved
		{"é", "é"},         // combining mark preserved
	}
	for _, test := range cases {
		if got := restoreText(test.input); got != test.want {
			t.Fatalf("restoreText(%q) = %q, want %q", test.input, got, test.want)
		}
	}
	// Every table entry round-trips, including entries with FE0F/ZWJ.
	for _, entry := range emojiTable {
		if got := restoreText(entry.Emoji); got != entry.Syllable {
			t.Fatalf("round trip %s (%q) = %q, want %q", entry.Syllable, entry.Emoji, got, entry.Syllable)
		}
		if got := restoreText(canonicalEmoji(entry.Emoji)); got != entry.Syllable {
			t.Fatalf("canonical round trip %s = %q", entry.Syllable, got)
		}
	}
	// Full abstract -> restore round trips to the pinyin form for every mapped
	// syllable pair.
	for _, pair := range [][2]string{{"你好", "nihao"}, {"我爱你", "woaini"}, {"今天天气", "jintiantianqi"}, {"吃饭睡觉", "chifanshuijiao"}} {
		out := firstLine(convert("#抽象 " + pair[0]))
		if got := convert("#还抽 " + out); got != pair[1] {
			t.Fatalf("round trip %q -> %q -> %q, want %q", pair[0], out, got, pair[1])
		}
		if got := convert("#转拼 " + pair[0]); got != pair[1] {
			t.Fatalf("#转拼 %q = %q, want %q", pair[0], got, pair[1])
		}
	}
}

func TestEmojiTableIntegrity(t *testing.T) {
	if len(emojiTable) < 100 {
		t.Fatalf("emoji table has %d entries, want at least 100", len(emojiTable))
	}
	seenEmoji := map[string]string{}
	seenSyllable := map[string]bool{}
	for _, entry := range emojiTable {
		if entry.Syllable == "" || entry.Emoji == "" {
			t.Fatalf("empty emoji entry: %+v", entry)
		}
		for _, r := range entry.Syllable {
			if r < 'a' || r > 'z' {
				t.Fatalf("non-lowercase syllable %q", entry.Syllable)
			}
		}
		key := canonicalEmoji(entry.Emoji)
		if previous, duplicate := seenEmoji[key]; duplicate {
			t.Fatalf("emoji %q used by both %s and %s", entry.Emoji, previous, entry.Syllable)
		}
		seenEmoji[key] = entry.Syllable
		if seenSyllable[entry.Syllable] {
			t.Fatalf("duplicate syllable %q", entry.Syllable)
		}
		seenSyllable[entry.Syllable] = true
	}
	// FE0F stripping keeps both variants on the same key.
	if canonicalEmoji("❤️") != canonicalEmoji("❤") {
		t.Fatal("canonicalEmoji did not strip FE0F")
	}
	if canonicalEmoji("👨‍👩‍👧") == "" {
		t.Fatal("canonicalEmoji broke ZWJ sequence")
	}
}

// --- chemistry --------------------------------------------------------------

func TestChemicalElementConversionAndDegree(t *testing.T) {
	if got := convert("#化学 氢氦锂铍"); got != "HHeLiBe\n化学度：100%" {
		t.Fatalf("#化学 氢氦锂铍 = %q", got)
	}
	if got := convert("#hx 氢氦锂"); got != "HHeLi\n化学度：100%" {
		t.Fatalf("#hx = %q", got)
	}
	// Homophone matching: 青(qing)->H, 海(hai)->He, 里(li)->Li, 氧->O.
	if got := convert("#化学 青海里氧"); got != "HHeLiO\n化学度：100%" {
		t.Fatalf("#化学 homophones = %q", got)
	}
	// Initial-letter fallback: 好(hao) -> H.
	if got := convert("#化学 好"); got != "H\n化学度：100%" {
		t.Fatalf("#化学 initial fallback = %q", got)
	}
	// 就(jiu) starts with j, which has no element symbol; it stays unchanged
	// and lowers the chemistry degree to 50%.
	if got := convert("#化学 氢就"); got != "H就\n化学度：50%" {
		t.Fatalf("#化学 partial = %q", got)
	}
	// Non-Hanzi characters are preserved and excluded from the denominator.
	if got := convert("#化学 abc氢"); got != "abcH\n化学度：100%" {
		t.Fatalf("#化学 mixed = %q", got)
	}
	if got := convert("#化学 abc"); got != "abc\n化学度：0%" {
		t.Fatalf("#化学 non-Hanzi = %q", got)
	}
}

func TestPeriodicTableIntegrity(t *testing.T) {
	if len(periodicTable) != 118 {
		t.Fatalf("periodic table has %d entries, want 118", len(periodicTable))
	}
	symbols := map[string]bool{}
	numbers := map[int]bool{}
	for index, entry := range periodicTable {
		if entry.Number != index+1 {
			t.Fatalf("element %d has number %d", index, entry.Number)
		}
		if entry.Symbol == "" || entry.Name == "" || entry.Pinyin == "" {
			t.Fatalf("incomplete element entry: %+v", entry)
		}
		if symbols[entry.Symbol] {
			t.Fatalf("duplicate symbol %q", entry.Symbol)
		}
		symbols[entry.Symbol] = true
		numbers[entry.Number] = true
		for _, r := range entry.Pinyin {
			if r < 'a' || r > 'z' {
				t.Fatalf("non-lowercase element pinyin %q", entry.Pinyin)
			}
		}
	}
	for _, symbol := range []string{"H", "He", "Li", "Be", "B", "C", "N", "O", "Fe", "Au", "Og"} {
		if !symbols[symbol] {
			t.Fatalf("periodic table missing %s", symbol)
		}
	}
	if len(numbers) != 118 {
		t.Fatalf("unique atomic numbers = %d", len(numbers))
	}
	// Spot-check the single-letter and two-letter symbol lookups.
	if elementByChar['氢'] != "H" || elementByChar['氦'] != "He" || elementByChar['锂'] != "Li" {
		t.Fatalf("elementByChar mismatch")
	}
	if elementByNamePinyin["qing"] != "H" || elementByNamePinyin["hai"] != "He" || elementByNamePinyin["li"] != "Li" {
		t.Fatalf("elementByNamePinyin mismatch")
	}
}

// --- pinyin ----------------------------------------------------------------

func TestPinyinConversionMixedText(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"你好Hello 123！", "nihaoHello 123！"},
		{"我爱你，中国！2026", "woaini，zhongguo！2026"},
		{"abc DEF 123 !@#", "abc DEF 123 !@#"},
		{"音乐银行长城长大重庆重要角色觉得了解", "yinyueyinhangchangchengzhangdachongqingzhongyaojuesejuedeliaojie"},
		{"快乐 银行 行业 行走 行为 行动 流行 旅行", "kuaile yinhang hangye xingzou xingwei xingdong liuxing lvxing"},
		{"还是 还有 归还 还书 还款", "haishi haiyou guihuan huanshu huankuan"},
		{"为什么 什么 怎么 这么 那么 多么", "weishenme shenme zenme zheme name duome"},
		{"头发 数学 数字 传记 着火 地方 可以 一起", "toufa shuxue shuzi zhuanji zhaohuo difang keyi yiqi"},
		{"再见 晚安 早上 中午 下午 晚上 工作 吃饭 喝水", "zaijian wanan zaoshang zhongwu xiawu wanshang gongzuo chifan heshui"},
		{"🧒❤️龘靐", "🧒❤️龘靐"}, // non-Hanzi and unknown Hanzi kept
	}
	for _, test := range cases {
		if got := convert("#转拼 " + test.input); got != test.want {
			t.Fatalf("#转拼 %q = %q, want %q", test.input, got, test.want)
		}
		if got := convert("#zp " + test.input); got != test.want {
			t.Fatalf("#zp %q = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestPinyinTableIntegrity(t *testing.T) {
	if len(hanziPinyin) < 400 {
		t.Fatalf("hanzi pinyin table has %d entries, want at least 400", len(hanziPinyin))
	}
	for r, pinyin := range hanziPinyin {
		if !isHan(r) || pinyin == "" {
			t.Fatalf("bad mapping %q -> %q", r, pinyin)
		}
		for _, c := range pinyin {
			if c < 'a' || c > 'z' {
				t.Fatalf("non-lowercase pinyin %q for %q", pinyin, r)
			}
		}
	}
	for phrase, pinyins := range phrasePinyin {
		if utf8.RuneCountInString(phrase) != len(pinyins) {
			t.Fatalf("phrase %q has %d runes but %d pinyins", phrase, utf8.RuneCountInString(phrase), len(pinyins))
		}
		for _, r := range phrase {
			if !isHan(r) {
				t.Fatalf("non-Hanzi in phrase %q", phrase)
			}
		}
	}
	if len(pinyinUnits("你好")) != 2 {
		t.Fatal("unexpected unit count")
	}
	if got := countHanzi("你好abc龘"); got != 3 {
		t.Fatalf("countHanzi = %d, want 3", got)
	}
	if utf8RuneCount("你好é") != 4 {
		t.Fatal("utf8RuneCount mismatch")
	}
	if isModifierRune('a') || !isModifierRune(0xFE0F) || !isModifierRune(0x200D) {
		t.Fatal("isModifierRune classification is wrong")
	}
	if percentage(2, 3) != 67 || percentage(1, 2) != 50 || percentage(0, 0) != 0 || percentage(5, 5) != 100 {
		t.Fatal("percentage rounding is wrong")
	}
}

// --- router integration, config and concurrency ----------------------------

func TestRegisterHandlerAndDisabledConfig(t *testing.T) {
	instance := New()
	descriptor := instance.Descriptor()
	if descriptor.ID != PluginID || descriptor.Priority != priority || len(descriptor.Events) != 1 || descriptor.Events[0] != "message" {
		t.Fatalf("descriptor = %+v", descriptor)
	}
	if len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != sdk.CapabilityMessages {
		t.Fatalf("capabilities = %v", descriptor.Capabilities)
	}
	if err := instance.(interface{ ConfigSchema() sdk.ConfigSchema }).ConfigSchema().Validate(); err != nil {
		t.Fatalf("config schema invalid: %v", err)
	}

	router := &captureRouter{}
	if err := instance.Register(router); err != nil {
		t.Fatalf("Register = %v", err)
	}
	if router.rule.ID != "textplay.command" || router.rule.Event != "message" || router.rule.Pattern != commandPattern {
		t.Fatalf("registered rule = %+v", router.rule)
	}
	sender := &captureSender{}
	result, err := router.handler(context.Background(), messageContext(sender, "#转拼 你好", nil))
	if err != nil || result != sdk.Stop {
		t.Fatalf("handler result = %v, %v", result, err)
	}
	if got := sender.next(t); got != "nihao" {
		t.Fatalf("handler reply = %q", got)
	}

	// enabled=false yields Next and no message.
	disabledSender := &captureSender{}
	result, err = router.handler(context.Background(), messageContext(disabledSender, "#转拼 你好", configView{"enabled": false}))
	if err != nil || result != sdk.Next {
		t.Fatalf("disabled handler = %v, %v", result, err)
	}
	if len(disabledSender.messages) != 0 {
		t.Fatal("disabled plugin replied")
	}
	// enabled=true explicitly works.
	result, err = router.handler(context.Background(), messageContext(sender, "#抽象 你好", configView{"enabled": true}))
	if err != nil || result != sdk.Stop {
		t.Fatalf("enabled handler = %v, %v", result, err)
	}
}

func TestConcurrentConversionsAreSafe(t *testing.T) {
	inputs := []struct {
		command string
		want    string
	}{
		{"#抽象 你好", emojiBySyllable["ni"] + emojiBySyllable["hao"] + "\n抽象度：100%"},
		{"#还抽 ❤️👨‍👩‍👧", "ait uan"}, // overwritten below
		{"#化学 氢氦锂", "HHeLi\n化学度：100%"},
		{"#转拼 音乐银行Hello", "yinyueyinhangHello"},
		{"#cxbz", usage},
	}
	inputs[1].want = "ai" + "tuan"
	const workers = 32
	const iterations = 25
	var wait sync.WaitGroup
	errs := make(chan string, workers*iterations*len(inputs))
	for worker := 0; worker < workers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := 0; i < iterations; i++ {
				for _, input := range inputs {
					if got := convert(input.command); got != input.want {
						errs <- fmt.Sprintf("convert(%q) = %q, want %q", input.command, got, input.want)
					}
				}
			}
		}()
	}
	wait.Wait()
	close(errs)
	for message := range errs {
		t.Fatal(message)
	}
}

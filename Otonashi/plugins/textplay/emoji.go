package textplay

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// emojiSyllable is one entry of the original, built-in syllable-to-emoji
// table. Emojis are arbitrary original choices picked for round-trip clarity;
// they do not copy any upstream mapping file.
type emojiSyllable struct {
	Syllable string
	Emoji    string
}

var emojiTable = []emojiSyllable{
	{"ni", "🧒"}, {"hao", "😋"}, {"wo", "🐌"}, {"ai", "❤️"}, {"de", "🦆"},
	{"le", "😆"}, {"shi", "🦁"}, {"bu", "🚫"}, {"zai", "🎯"}, {"you", "🈶"},
	{"ta", "👤"}, {"men", "🚪"}, {"zhe", "📦"}, {"he", "🥤"}, {"chi", "🍜"},
	{"fan", "🍱"}, {"shui", "💦"}, {"kan", "👁️"}, {"shuo", "💬"}, {"xin", "💖"},
	{"ren", "🧑"}, {"sheng", "🎂"}, {"huo", "🔥"}, {"ye", "🌙"}, {"yao", "💊"},
	{"hui", "↩️"}, {"qu", "🚶"}, {"lai", "🍬"}, {"da", "🥊"}, {"xiao", "😄"},
	{"duo", "🍇"}, {"tian", "🌅"}, {"qi", "🎈"}, {"zhi", "🕹️"}, {"jia", "🏡"},
	{"guo", "🍎"}, {"nian", "📅"}, {"yue", "🥮"}, {"ri", "📆"}, {"shang", "⬆️"},
	{"xia", "🦐"}, {"zhong", "🀄"}, {"qian", "💴"}, {"li", "🍐"}, {"wu", "5️⃣"},
	{"mei", "🌹"}, {"hua", "🌸"}, {"shu", "📚"}, {"che", "🚗"}, {"mao", "🐱"},
	{"gou", "🐶"}, {"niao", "🐦"}, {"yu", "🐟"}, {"shan", "⛰️"}, {"shou", "✋"},
	{"ji", "🐔"}, {"jiao", "🍌"}, {"zou", "🏃"}, {"ting", "🎧"}, {"xiang", "🐘"},
	{"chuan", "👕"}, {"zhu", "🐷"}, {"wan", "🎮"}, {"fen", "🧂"}, {"miao", "⏱️"},
	{"ge", "🎵"}, {"gei", "🎁"}, {"yong", "🪣"}, {"zuo", "🛠️"}, {"wen", "✍️"},
	{"du", "📖"}, {"xie", "🦀"}, {"jian", "✂️"}, {"ming", "🔆"}, {"kong", "🕳️"},
	{"xing", "⭐"}, {"yun", "☁️"}, {"feng", "🌪️"}, {"xue", "❄️"}, {"mu", "🪵"},
	{"zi", "🟣"}, {"se", "🎨"}, {"hong", "🧧"}, {"huang", "💛"}, {"lan", "💙"},
	{"lv", "🥬"}, {"bai", "🥛"}, {"hei", "🖤"}, {"jin", "💰"}, {"yin", "🎼"},
	{"tie", "🔩"}, {"liang", "🌡️"}, {"kuai", "⚡"}, {"man", "🈵"}, {"nan", "👨"},
	{"nv", "👧"}, {"shao", "🥄"}, {"chang", "🎤"}, {"gao", "📈"}, {"di", "📉"},
	{"lao", "👵"}, {"tong", "🍭"}, {"tuan", "👨‍👩‍👧"}, {"kai", "🔑"}, {"ke", "🉑"},
	{"ku", "😭"}, {"kuan", "💳"}, {"lang", "🐺"}, {"lei", "😢"}, {"ling", "🔔"},
	{"liu", "💧"}, {"long", "🐉"}, {"lou", "🏢"}, {"lu", "🦌"}, {"lun", "🛞"},
	{"luo", "🐫"}, {"ma", "🐴"}, {"mai", "🛒"}, {"mang", "🦯"}, {"meng", "💭"},
	{"mi", "🍯"}, {"mian", "🍝"}, {"min", "🏘️"}, {"mo", "🎩"}, {"mou", "🕵️"},
	{"na", "👉"}, {"nai", "🍼"}, {"peng", "👬"}, {"pian", "🎞️"}, {"pin", "📌"},
	{"ping", "🍏"}, {"qiu", "🏀"}, {"quan", "👊"}, {"que", "🦜"}, {"ran", "🧨"},
	{"re", "🥵"}, {"rong", "🧪"}, {"rou", "🥩"}, {"ru", "🛎️"}, {"san", "3️⃣"},
	{"sao", "🧹"}, {"sha", "🦈"}, {"she", "🐍"}, {"shen", "🧘"}, {"si", "4️⃣"},
	{"song", "🎶"}, {"su", "🥣"}, {"suan", "🍋"}, {"sui", "🧩"}, {"sun", "🌞"},
	{"tai", "🌕"}, {"tan", "🗨️"}, {"tao", "🍑"}, {"xi", "🎊"}, {"huan", "🎇"},
	{"gong", "🏗️"},
}

var (
	emojiBySyllable map[string]string
	syllableByEmoji map[string]string // canonical emoji key -> syllable
	sortedEmojiKeys []string          // longest canonical key first
)

func init() {
	emojiBySyllable = make(map[string]string, len(emojiTable))
	syllableByEmoji = make(map[string]string, len(emojiTable))
	for _, entry := range emojiTable {
		key := canonicalEmoji(entry.Emoji)
		if key == "" {
			panic("textplay: empty emoji in table")
		}
		if _, duplicate := syllableByEmoji[key]; duplicate {
			panic("textplay: duplicate emoji mapping: " + entry.Emoji)
		}
		if _, duplicate := emojiBySyllable[entry.Syllable]; duplicate {
			panic("textplay: duplicate syllable mapping: " + entry.Syllable)
		}
		emojiBySyllable[entry.Syllable] = entry.Emoji
		syllableByEmoji[key] = entry.Syllable
	}
	for key := range syllableByEmoji {
		sortedEmojiKeys = append(sortedEmojiKeys, key)
	}
	sort.Slice(sortedEmojiKeys, func(i, j int) bool {
		if len(sortedEmojiKeys[i]) != len(sortedEmojiKeys[j]) {
			return len(sortedEmojiKeys[i]) > len(sortedEmojiKeys[j])
		}
		return sortedEmojiKeys[i] < sortedEmojiKeys[j]
	})
}

// canonicalEmoji strips variation selectors (FE0F/FE0E) so ❤️ and ❤ match the
// same table key while leaving ZWJ sequences and modifiers intact.
func canonicalEmoji(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if r == 0xFE0F || r == 0xFE0E {
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func isRegionalIndicator(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }

func isSkinTone(r rune) bool { return r >= 0x1F3FB && r <= 0x1F3FF }

func isTagRune(r rune) bool { return r >= 0xE0020 && r <= 0xE007F }

func isEmojiExtender(r rune) bool {
	return r == 0xFE0F || r == 0xFE0E || r == 0x20E3 || isSkinTone(r) || isTagRune(r)
}

func isEmojiCandidate(r rune) bool {
	if r >= 0x80 {
		return true
	}
	// ASCII digits, '#' and '*' may start a keycap sequence such as 1️⃣.
	return (r >= '0' && r <= '9') || r == '#' || r == '*'
}

// nextCluster returns the next user-perceived cluster as a byte slice. It
// groups a base emoji with following variation selectors, skin tones, keycap
// combiners, tag sequences and ZWJ continuations, and keeps regional indicator
// flags together. Non-emoji runes are returned one rune at a time.
func nextCluster(input string) (string, int) {
	if input == "" {
		return "", 0
	}
	first, firstSize := utf8.DecodeRuneInString(input)
	if first == utf8.RuneError && firstSize == 0 {
		return "", 0
	}
	if !isEmojiCandidate(first) {
		return input[:firstSize], firstSize
	}
	size := firstSize
	if isRegionalIndicator(first) && len(input) > size {
		next, nextSize := utf8.DecodeRuneInString(input[size:])
		if isRegionalIndicator(next) {
			size += nextSize
		}
	}
	for {
		if size >= len(input) {
			break
		}
		next, nextSize := utf8.DecodeRuneInString(input[size:])
		switch {
		case isEmojiExtender(next):
			size += nextSize
		case next == 0x200D: // ZWJ joins the next rune into the same cluster
			size += nextSize
			if size < len(input) {
				joined, joinedSize := utf8.DecodeRuneInString(input[size:])
				_ = joined
				size += joinedSize
			}
		default:
			return input[:size], size
		}
	}
	return input[:size], size
}

// abstractText replaces Hanzi whose pinyin has a table emoji with that emoji.
// Other characters are kept verbatim. It returns the output, mapped Hanzi
// count and total Hanzi count.
func abstractText(input string) (string, int, int) {
	var builder strings.Builder
	mapped, total := 0, 0
	for _, unit := range pinyinUnits(input) {
		if !unit.isHanzi {
			builder.WriteString(unit.text)
			continue
		}
		total++
		if unit.pinyin != "" {
			if emoji, ok := emojiBySyllable[unit.pinyin]; ok {
				builder.WriteString(emoji)
				mapped++
				continue
			}
		}
		builder.WriteString(unit.text)
	}
	return builder.String(), mapped, total
}

// restoreText replaces table emojis in the input with their pinyin syllable.
// Unmapped emoji clusters and every other character are preserved verbatim.
func restoreText(input string) string {
	var builder strings.Builder
	for len(input) > 0 {
		cluster, size := nextCluster(input)
		if size == 0 {
			break
		}
		key := canonicalEmoji(cluster)
		if syllable, ok := syllableByEmoji[key]; ok {
			builder.WriteString(syllable)
		} else {
			builder.WriteString(cluster)
		}
		input = input[size:]
	}
	return builder.String()
}

// isModifierRune reports whether r belongs to emoji combining sequences handled
// by nextCluster. Kept for tests and for explaining cluster boundaries.
func isModifierRune(r rune) bool {
	return isEmojiExtender(r) || r == 0x200D || unicode.Is(unicode.Mn, r)
}

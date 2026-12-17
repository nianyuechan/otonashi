package textplay

// elementEntry is one row of the standard 118-element periodic table. Names
// for elements 104–118 use the official simplified Chinese characters where
// available; Pinyin is the toneless reading of the Chinese name.
type elementEntry struct {
	Number int
	Symbol string
	Name   string
	Pinyin string
}

var periodicTable = []elementEntry{
	{1, "H", "氢", "qing"}, {2, "He", "氦", "hai"}, {3, "Li", "锂", "li"},
	{4, "Be", "铍", "pi"}, {5, "B", "硼", "peng"}, {6, "C", "碳", "tan"},
	{7, "N", "氮", "dan"}, {8, "O", "氧", "yang"}, {9, "F", "氟", "fu"},
	{10, "Ne", "氖", "nai"}, {11, "Na", "钠", "na"}, {12, "Mg", "镁", "mei"},
	{13, "Al", "铝", "lv"}, {14, "Si", "硅", "gui"}, {15, "P", "磷", "lin"},
	{16, "S", "硫", "liu"}, {17, "Cl", "氯", "lv"}, {18, "Ar", "氩", "ya"},
	{19, "K", "钾", "jia"}, {20, "Ca", "钙", "gai"}, {21, "Sc", "钪", "kang"},
	{22, "Ti", "钛", "tai"}, {23, "V", "钒", "fan"}, {24, "Cr", "铬", "ge"},
	{25, "Mn", "锰", "meng"}, {26, "Fe", "铁", "tie"}, {27, "Co", "钴", "gu"},
	{28, "Ni", "镍", "nie"}, {29, "Cu", "铜", "tong"}, {30, "Zn", "锌", "xin"},
	{31, "Ga", "镓", "jia"}, {32, "Ge", "锗", "zhe"}, {33, "As", "砷", "shen"},
	{34, "Se", "硒", "xi"}, {35, "Br", "溴", "xiu"}, {36, "Kr", "氪", "ke"},
	{37, "Rb", "铷", "ru"}, {38, "Sr", "锶", "si"}, {39, "Y", "钇", "yi"},
	{40, "Zr", "锆", "gao"}, {41, "Nb", "铌", "ni"}, {42, "Mo", "钼", "mu"},
	{43, "Tc", "锝", "de"}, {44, "Ru", "钌", "liao"}, {45, "Rh", "铑", "lao"},
	{46, "Pd", "钯", "ba"}, {47, "Ag", "银", "yin"}, {48, "Cd", "镉", "ge"},
	{49, "In", "铟", "yin"}, {50, "Sn", "锡", "xi"}, {51, "Sb", "锑", "ti"},
	{52, "Te", "碲", "di"}, {53, "I", "碘", "dian"}, {54, "Xe", "氙", "xian"},
	{55, "Cs", "铯", "se"}, {56, "Ba", "钡", "bei"}, {57, "La", "镧", "lan"},
	{58, "Ce", "铈", "shi"}, {59, "Pr", "镨", "pu"}, {60, "Nd", "钕", "nv"},
	{61, "Pm", "钷", "po"}, {62, "Sm", "钐", "shan"}, {63, "Eu", "铕", "you"},
	{64, "Gd", "钆", "ga"}, {65, "Tb", "铽", "te"}, {66, "Dy", "镝", "di"},
	{67, "Ho", "钬", "huo"}, {68, "Er", "铒", "er"}, {69, "Tm", "铥", "diu"},
	{70, "Yb", "镱", "yi"}, {71, "Lu", "镥", "lu"}, {72, "Hf", "铪", "ha"},
	{73, "Ta", "钽", "tan"}, {74, "W", "钨", "wu"}, {75, "Re", "铼", "lai"},
	{76, "Os", "锇", "e"}, {77, "Ir", "铱", "yi"}, {78, "Pt", "铂", "bo"},
	{79, "Au", "金", "jin"}, {80, "Hg", "汞", "gong"}, {81, "Tl", "铊", "ta"},
	{82, "Pb", "铅", "qian"}, {83, "Bi", "铋", "bi"}, {84, "Po", "钋", "po"},
	{85, "At", "砹", "ai"}, {86, "Rn", "氡", "dong"}, {87, "Fr", "钫", "fang"},
	{88, "Ra", "镭", "lei"}, {89, "Ac", "锕", "a"}, {90, "Th", "钍", "tu"},
	{91, "Pa", "镤", "pu"}, {92, "U", "铀", "you"}, {93, "Np", "镎", "na"},
	{94, "Pu", "钚", "bu"}, {95, "Am", "镅", "mei"}, {96, "Cm", "锔", "ju"},
	{97, "Bk", "锫", "pei"}, {98, "Cf", "锎", "kai"}, {99, "Es", "锿", "ai"},
	{100, "Fm", "镄", "fei"}, {101, "Md", "钔", "men"}, {102, "No", "锘", "nuo"},
	{103, "Lr", "铹", "lao"}, {104, "Rf", "𬬻", "lu"}, {105, "Db", "𬭊", "du"},
	{106, "Sg", "𬭳", "xi"}, {107, "Bh", "𬭛", "bo"}, {108, "Hs", "𬭶", "hei"},
	{109, "Mt", "鿏", "mai"}, {110, "Ds", "𫟼", "da"}, {111, "Rg", "𬬭", "lun"},
	{112, "Cn", "鿔", "ge"}, {113, "Nh", "鿭", "ni"}, {114, "Fl", "𫓧", "fu"},
	{115, "Mc", "镆", "mo"}, {116, "Lv", "𫟷", "li"}, {117, "Ts", "鿬", "tian"},
	{118, "Og", "鿫", "ao"},
}

var (
	elementByChar        map[rune]string
	elementByNamePinyin  map[string]string
	elementInitialSymbol map[byte]string
)

func init() {
	elementByChar = make(map[rune]string, len(periodicTable))
	elementByNamePinyin = make(map[string]string, len(periodicTable))
	for _, entry := range periodicTable {
		for _, r := range entry.Name {
			if _, exists := elementByChar[r]; !exists {
				elementByChar[r] = entry.Symbol
			}
		}
		// Keep the lowest atomic number for homophonic element names
		// (for example lv: Al before Cl, xi: Se before Sn).
		if _, exists := elementByNamePinyin[entry.Pinyin]; !exists {
			elementByNamePinyin[entry.Pinyin] = entry.Symbol
		}
	}
	// Initial-letter fallback: prefer a one-letter symbol when one exists
	// (H, B, C, F, I, K, N, O, P, S, U, V, W, Y), otherwise the lowest-atomic
	// symbol whose letters begin with that initial.
	preferred := map[byte]string{
		'a': "Ac", 'b': "B", 'c': "C", 'd': "Dy", 'e': "Eu", 'f': "F",
		'g': "Ga", 'h': "H", 'i': "I", 'k': "K", 'l': "Li", 'm': "Mg",
		'n': "N", 'o': "O", 'p': "P", 'r': "Rb", 's': "S", 't': "Ti",
		'u': "U", 'v': "V", 'w': "W", 'x': "Xe", 'y': "Y", 'z': "Zn",
	}
	elementInitialSymbol = preferred
}

// chemicalText converts Hanzi to element symbols by (1) exact element-name
// character, (2) homophone against the Chinese element-name pinyin, then
// (3) first-letter fallback. Hanzi whose pinyin starts with j/q and has no
// homophone match are kept as-is. It returns the output, converted Hanzi
// count and total Hanzi count.
func chemicalText(input string) (string, int, int) {
	var builder stringsBuilder
	mapped, total := 0, 0
	for _, unit := range pinyinUnits(input) {
		if !unit.isHanzi {
			builder.WriteString(unit.text)
			continue
		}
		total++
		symbol := ""
		for _, r := range unit.text {
			if candidate, ok := elementByChar[r]; ok {
				symbol = candidate
			}
		}
		if symbol == "" && unit.pinyin != "" {
			if candidate, ok := elementByNamePinyin[unit.pinyin]; ok {
				symbol = candidate
			}
		}
		if symbol == "" && unit.pinyin != "" {
			if candidate, ok := elementInitialSymbol[unit.pinyin[0]]; ok {
				symbol = candidate
			}
		}
		if symbol != "" {
			builder.WriteString(symbol)
			mapped++
			continue
		}
		builder.WriteString(unit.text)
	}
	return builder.String(), mapped, total
}

// stringsBuilder is a tiny alias-free wrapper so the converter reads clearly
// without importing strings in multiple dictionary files.
type stringsBuilder struct {
	buf []byte
}

func (b *stringsBuilder) WriteString(value string) {
	b.buf = append(b.buf, value...)
}

func (b *stringsBuilder) String() string { return string(b.buf) }

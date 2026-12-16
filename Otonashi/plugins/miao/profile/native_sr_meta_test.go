package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func writeNativeSRMetaTestResources(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"meta-sr/artifact/calc.js": `export default {
  "测试套": {
    2: { isStatic: true, data: { atkPlus: 12 }, elem: "量子" },
    4: [
      { isStatic: true, data: { dmg: 10 } },
      { isStatic: true, data: { atkPct: 8 }, elem: "冰" }
    ]
  }
}`,
		"meta-sr/weapon/测试类型/calc.js": `export default (staticIdx, keyIdx) => ({
  "测试光锥": [
    staticIdx(0, "atkPct"),
    keyIdx("特效", "dmg", 1),
    (tables) => ({ title: "函数项", data: { atkPlus: tables[0] } })
  ]
})`,
		"meta-sr/character/alias.js": `export const abbr = { "测试": "测" }`,
	}
	for name, content := range files {
		path := filepath.Join(root, "plugins", "miao-plugin", "resources", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestNativeSRArtifactSetBuffsUsesStaticData(t *testing.T) {
	root := writeNativeSRMetaTestResources(t)
	resources := filepath.Join(root, "plugins", "miao-plugin", "resources")

	two := nativeSRArtifactSetBuffs(resources, "测试套", 2)
	if len(two) != 1 || two[0].Elem != "量子" || two[0].Data["atkPlus"] != 12 {
		t.Fatalf("two-piece buffs = %#v", two)
	}
	four := nativeSRArtifactSetBuffs(resources, "测试套", 4)
	if len(four) != 2 {
		t.Fatalf("four-piece buffs = %#v", four)
	}
	if four[0].Elem != "" || four[0].Data["dmg"] != 10 {
		t.Fatalf("four-piece first buff = %#v", four[0])
	}
	if four[1].Elem != "冰" || four[1].Data["atkPct"] != 8 {
		t.Fatalf("four-piece second buff = %#v", four[1])
	}
	if missing := nativeSRArtifactSetBuffs(resources, "测试套", 3); missing != nil {
		t.Fatalf("three-piece buffs = %#v, want nil", missing)
	}
}

func TestNativeSRWeaponStaticBuffsKeepsOnlyStaticEntries(t *testing.T) {
	root := writeNativeSRMetaTestResources(t)
	resources := filepath.Join(root, "plugins", "miao-plugin", "resources")
	tables := map[string][]float64{"0": {16, 20}}

	got := nativeSRWeaponStaticBuffs(resources, "测试类型", "测试光锥", tables, 2)
	if len(got) != 1 || got["atkPct"] != 20 {
		t.Fatalf("static buffs = %#v", got)
	}
	if _, ok := got["dmg"]; ok {
		t.Fatalf("non-static keyIdx entry leaked into %#v", got)
	}
	if _, ok := got["atkPlus"]; ok {
		t.Fatalf("function entry leaked into %#v", got)
	}
	if outOfRange := nativeSRWeaponStaticBuffs(resources, "测试类型", "测试光锥", tables, 3); len(outOfRange) != 0 {
		t.Fatalf("affix out of range buffs = %#v", outOfRange)
	}
}

func TestNativeSRCharacterAbbrReadsAliasTable(t *testing.T) {
	root := writeNativeSRMetaTestResources(t)
	resources := filepath.Join(root, "plugins", "miao-plugin", "resources")
	if got := nativeSRCharacterAbbr(resources, "测试"); got != "测" {
		t.Fatalf("abbr = %q", got)
	}
	if got := nativeSRCharacterAbbr(resources, "不存在"); got != "" {
		t.Fatalf("unknown abbr = %q", got)
	}
}

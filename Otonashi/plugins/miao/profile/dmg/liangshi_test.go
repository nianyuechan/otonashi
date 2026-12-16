package dmg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
)

func writeLiangshiFixture(t *testing.T, root string) string {
	t.Helper()
	base := filepath.Join(root, "plugins", "liangshi-calc")
	write := func(path, content string) {
		t.Helper()
		full := filepath.Join(base, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"type":"module","imports":{"#liangshi":"./components/index.js"}}`)
	write("config/config.yaml", "namemodel: 1\nrankingOnemodel: m\nenergymodel: 0\n")
	write("resources/CalcBuff/panel.js", `export const nested = { title: '外层', data: { atkPct: 5 } }`)
	write("resources/CalcBuff/index.js", `import { nested } from './panel.js'
export { nested }`)
	native := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-gs", "character", "测试")
	if err := os.MkdirAll(native, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(native, "data.json"), []byte(`{"weapon":"sword","talentData":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(native, "calc.js"), []byte(`export const details = [{title:'原生', dmg: ({talent}, dmg) => dmg(50, 'a')}]
export const defDmgIdx = 0
export const buffs = []`), 0o644); err != nil {
		t.Fatal(err)
	}
	rule := `import { Format, LSconfig } from '#liangshi'
import { nested } from '../../../resources/CalcBuff/index.js'
let cfg = LSconfig.getConfig('user', 'config')
export const details = [{ title: '测试伤害', dmg: ({ talent }, dmg) => dmg(100, 'a') }]
export const defDmgIdx = 0
export const mainAttr = 'atk,cpct'
export const percentText = Format.percent(0.5)
export const cfgName = cfg.namemodel
export const buffs = [nested, [{ title: '内层', data: { atkPct: 10 } }], 'vaporize']`
	path := filepath.Join(base, "damage", "liangshi-gs", "测试", "calc_complete.js")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(rule), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLiangshiLoaderResolvesAliasRelativeAndExports(t *testing.T) {
	root := t.TempDir()
	path := writeLiangshiFixture(t, root)
	module, err := runLiangshiScript(path, root)
	if err != nil {
		t.Fatal(err)
	}
	if module.Exports["percentText"] != "50.0%" {
		t.Fatalf("Format.percent = %#v", module.Exports["percentText"])
	}
	if module.Exports["cfgName"] != float64(1) {
		t.Fatalf("LSconfig value = %#v", module.Exports["cfgName"])
	}
	buffs := array(module.Exports["buffs"])
	if len(buffs) != 3 {
		t.Fatalf("buffs = %#v", buffs)
	}
	flat := make([]any, 0)
	flattenBuffs(buffs, &flat, 0)
	if len(flat) != 3 {
		t.Fatalf("flat buffs = %#v", flat)
	}
	if stringValue(get(flat[0], "title")) != "外层" || stringValue(get(flat[1], "title")) != "内层" {
		t.Fatalf("nested buff titles = %#v", flat)
	}
}

func TestLiangshiCharacterSwitchFallsBackToNative(t *testing.T) {
	root := t.TempDir()
	writeLiangshiFixture(t, root)
	base := Input{Game: "gs", CharacterName: "测试", Mode: "dmg", ResourceRoot: root}
	native, _, createdBy, err := loadCharacter(base)
	if err != nil {
		t.Fatal(err)
	}
	if native == nil || createdBy != "喵喵" {
		t.Fatalf("native module = %#v createdBy=%q", native, createdBy)
	}
	base.LiangshiCalc = true
	liangshi, _, createdBy, err := loadCharacter(base)
	if err != nil {
		t.Fatal(err)
	}
	if liangshi == nil || createdBy != "liangshi-calc" {
		t.Fatalf("liangshi module = %#v createdBy=%q", liangshi, createdBy)
	}
}

func TestLiangshiLoaderRejectsPathEscapeAndWriteModules(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "plugins", "liangshi-calc")
	charDir := filepath.Join(base, "damage", "liangshi-gs", "测试")
	if err := os.MkdirAll(charDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "secret.json")
	if err := os.WriteFile(outside, []byte(`{"secret":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeCase := func(name, content string) string {
		t.Helper()
		p := filepath.Join(charDir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := runLiangshiScript(writeCase("escape_import.js", `import x from '../../../../../../outside.js'
export const value = x`), root); err == nil || !strings.Contains(err.Error(), "escapes resource root") {
		t.Fatalf("path escape import err = %v, want escapes resource root", err)
	}
	if _, err := runLiangshiScript(writeCase("blocked_node.js", `import child from 'node:child_process'
export const value = child`), root); err == nil || !strings.Contains(err.Error(), "node:child_process") {
		t.Fatalf("node:child_process err = %v, want blocked node:child_process", err)
	}
	if _, err := runLiangshiScript(writeCase("escape_read.js", `import fs from 'node:fs'
export const data = fs.readFileSync('plugins/liangshi-calc/../../secret.json', 'utf8')`), root); err == nil || !strings.Contains(err.Error(), "escapes allowed resource root") {
		t.Fatalf("fs.readFileSync outside sandbox err = %v, want escapes allowed resource root", err)
	}
	mod, err := runLiangshiScript(writeCase("escape_write.js", `import fs from 'node:fs'
let writeErr = ''
try {
  fs.writeFileSync('plugins/miao-plugin/resources/evil.json', '{}')
} catch (err) {
  writeErr = err.message
}
export { writeErr }`), root)
	if err != nil {
		t.Fatal(err)
	}
	if msg := stringValue(mod.Exports["writeErr"]); !strings.Contains(msg, "escapes allowed resource root") {
		t.Fatalf("writeErr = %q, want escapes allowed resource root", msg)
	}
}

func TestLiangshiCalcBasicSandboxIndexAndInMemoryOverlay(t *testing.T) {
	root := t.TempDir()
	writeLiangshiFixture(t, root)
	base := filepath.Join(root, "plugins", "liangshi-calc")
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("config/system/calc_system.json", `{"示例":[0]}`)
	write("damage/liangshi-gs/index.js", `import LSconfig from '../../components/LSconfig.js'
import fs from 'node:fs'
import path from 'node:path'

function ObTalentName(name) {
  const jsonPath = path.join(process.cwd(), 'plugins/miao-plugin/resources/meta-gs/character', name, 'data.json')
  const parsed = JSON.parse(fs.readFileSync(jsonPath, 'utf8'))
  return (parsed.talent?.a.name ?? '普通攻击').replace('普通攻击·', '')
}
function RankingKey(name) {
  if (!fs.existsSync('plugins/liangshi-calc/config/calc.json')) {
    fs.writeFileSync('plugins/liangshi-calc/config/calc.json', fs.readFileSync('plugins/liangshi-calc/config/system/calc_system.json', 'utf8'))
  }
  const c = JSON.parse(fs.readFileSync('plugins/liangshi-calc/config/calc.json', 'utf8'))
  return c[name]?.[0] ?? 'q'
}
export const mainAttrData = { 示例: 'atk,cpct,cdmg' }
export { ObTalentName, RankingKey }`)
	write("damage/liangshi-gs/示例/TeamBuff.js", `import fs from 'node:fs'
let team = null
try {
  team = JSON.parse(fs.readFileSync('plugins/liangshi-calc/damage/liangshi-gs/示例/TeamData.json', 'utf8'))
} catch (err) {
  console.error('missing optional team data', err)
}
export const TeamBuff_Example = [{ title: team?.name ?? 'fallback', data: { atkPct: 5 } }]`)
	write("damage/liangshi-gs/示例/calc_basic.js", `import LSconfig from '../../../../../plugins/liangshi-calc/components/LSconfig.js'
import { mainAttrData, ObTalentName, RankingKey } from '../index.js'
import { recordData } from '../../../components/jsRecord.js'
import { TeamBuff_Example } from './TeamBuff.js'
const cfg = LSconfig.getConfig('user', 'config')
const aName = ObTalentName('示例')
recordData('ignored', '0', {}, '示例')
export const defDmgKey = RankingKey('示例')
export const mainAttr = mainAttrData['示例']
export const buffs = [TeamBuff_Example]
export const formattedNum = Format.number(1.2345, 2)
export const details = [{ title: aName + ':' + (cfg.namemodel ?? 0), dmgKey: 'q', dmg: ({ talent }, dmg) => dmg(100, 'a') }]`)

	miaoChar := filepath.Join(root, "plugins", "miao-plugin", "resources", "meta-gs", "character", "示例")
	if err := os.MkdirAll(miaoChar, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(miaoChar, "data.json"), []byte(`{"weapon":"sword","talent":{"a":{"name":"普通攻击·示例斩"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	script := filepath.Join(base, "damage", "liangshi-gs", "示例", "calc_basic.js")
	mod, err := runLiangshiScript(script, root)
	if err != nil {
		t.Fatal(err)
	}
	if mod.Exports["defDmgKey"] != 0.0 {
		t.Fatalf("defDmgKey = %#v, want 0", mod.Exports["defDmgKey"])
	}
	if _, err := os.Stat(filepath.Join(base, "config", "calc.json")); !os.IsNotExist(err) {
		t.Fatalf("in-memory writeFileSync leaked to disk: err=%v", err)
	}
	details := array(mod.Exports["details"])
	if len(details) != 1 || stringValue(get(details[0], "title")) != "示例斩:1" {
		t.Fatalf("details = %#v", details)
	}
	if mod.Exports["formattedNum"] != "1.23" {
		t.Fatalf("formattedNum = %#v, want 1.23", mod.Exports["formattedNum"])
	}
}

func TestLiangshiConfigObjectIsReadOnly(t *testing.T) {
	root := t.TempDir()
	writeLiangshiFixture(t, root)
	loader := &liangshiLoader{base: filepath.Join(root, "plugins", "liangshi-calc"), modules: map[string]map[string]any{}, loading: map[string]bool{}, config: map[string]*jsmini.Object{}}
	cfg := loader.configObject()
	result, err := jsmini.Call(get(cfg, "writeData"), "user", "config", jsmini.NewObject())
	if err != nil {
		t.Fatal(err)
	}
	if result != false {
		t.Fatalf("writeData = %#v", result)
	}
}

func TestLiangshiRuleNameSR(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"星·存护", "开拓者存护"},
		{"穹·存护", "开拓者存护"},
		{"星·毁灭", "开拓者毁灭"},
		{"穹·毁灭", "开拓者毁灭"},
		{"星·同谐", "开拓者同谐"},
		{"穹·同谐", "开拓者同谐"},
		{"三月七·巡猎", "三月七·巡猎"},
		{"丹恒•饮月", "丹恒•饮月"},
		{"托帕&账账", "托帕&账账"},
	}
	for _, tc := range cases {
		if got := liangshiRuleName("sr", tc.name); got != tc.want {
			t.Fatalf("liangshiRuleName(sr, %q) = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := liangshiRuleName("gs", "旅行者/anemo"); got != "旅行者/anemo" {
		t.Fatalf("liangshiRuleName(gs) = %q", got)
	}
}

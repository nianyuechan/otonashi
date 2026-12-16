package dmg

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLiveLiangshiHutaoAndFireflyModules(t *testing.T) {
	root := os.Getenv("OTONASHI_MIAO_RESOURCE_ROOT")
	if root == "" {
		t.Skip("OTONASHI_MIAO_RESOURCE_ROOT is required")
	}
	cases := []struct {
		game, name, rule string
		minDetails       int
	}{
		{"gs", "胡桃", "calc_complete.js", 40},
		{"sr", "流萤", "calc_basic.js", 3},
	}
	for _, tc := range cases {
		t.Run(tc.game+"/"+tc.name, func(t *testing.T) {
			path := filepath.Join(root, "plugins", "liangshi-calc", "damage", "liangshi-"+tc.game, tc.name, tc.rule)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("rule not present: %v", err)
			}
			module, err := runLiangshiScript(path, root)
			if err != nil {
				t.Fatal(err)
			}
			details := array(module.Exports["details"])
			if len(details) < tc.minDetails {
				t.Fatalf("details = %d, want at least %d", len(details), tc.minDetails)
			}
			if len(array(module.Exports["buffs"])) == 0 {
				t.Fatal("no buffs exported")
			}
		})
	}
}

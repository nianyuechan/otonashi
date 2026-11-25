package storage

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// containsPragma 判断 pragma 查询列表中是否包含指定条目。
func containsPragma(pragmas []string, want string) bool {
	for _, pragma := range pragmas {
		if pragma == want {
			return true
		}
	}
	return false
}

// TestResolveOpenPathRejectsEphemeralAndBlank 钉住路径层校验：空白/空串与
// ":memory:" 必须被拒绝。没有这条测试，路径校验若被挪到文件准备层之后，
// :memory: 可能被当成持久库打开，导致进程结束后插件状态静默丢失。
func TestResolveOpenPathRejectsEphemeralAndBlank(t *testing.T) {
	for _, path := range []string{"", "   ", ":memory:"} {
		if _, err := resolveOpenPath(path); err == nil {
			t.Fatalf("resolveOpenPath(%q) accepted ephemeral/blank path", path)
		}
	}
	abs, err := resolveOpenPath(filepath.Join(t.TempDir(), "nested", "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(abs) {
		t.Fatalf("resolved path = %q, want absolute", abs)
	}
}

// TestBuildDSNPragmasDefaultsToWALNormal 钉住 DSN/pragma 决策层的默认分支：
// 每个连接都必须带 WAL、synchronous(NORMAL) 与 busy_timeout(5000)。放宽这条
// 断言会让默认后端退回回滚日志 + FULL，每次写入重新引入全盘刷盘。
func TestBuildDSNPragmasDefaultsToWALNormal(t *testing.T) {
	dsn := buildDSN(filepath.Join(t.TempDir(), "default.sqlite"))
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse DSN %q: %v", dsn, err)
	}
	if u.Scheme != "file" {
		t.Fatalf("DSN scheme = %q, want file", u.Scheme)
	}
	pragmas := u.Query()["_pragma"]
	for _, want := range []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
	} {
		if !containsPragma(pragmas, want) {
			t.Fatalf("default pragmas = %v, missing %s", pragmas, want)
		}
	}
	for _, pragma := range pragmas {
		if strings.HasPrefix(pragma, "synchronous(FULL)") {
			t.Fatalf("default branch still sets FULL: %v", pragmas)
		}
	}
}

// TestBuildDSNPragmasNeverLeaksRollbackJournal 钉住"不再有回滚日志实验分支"：
// 无论环境变量如何，DSN 只能产生 WAL，避免旧的 YZGO_STORAGE_EXPERIMENT 开关
// 把某个部署悄悄退回 delete 模式。
func TestBuildDSNPragmasNeverLeaksRollbackJournal(t *testing.T) {
	t.Setenv("YZGO_STORAGE_EXPERIMENT", "wal-normal")
	dsn := buildDSN(filepath.Join(t.TempDir(), "wal.sqlite"))
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse DSN %q: %v", dsn, err)
	}
	pragmas := u.Query()["_pragma"]
	if !containsPragma(pragmas, "journal_mode(WAL)") {
		t.Fatalf("pragmas = %v, missing journal_mode(WAL)", pragmas)
	}
	if containsPragma(pragmas, "synchronous(FULL)") {
		t.Fatalf("pragmas = %v, must not set FULL", pragmas)
	}
}

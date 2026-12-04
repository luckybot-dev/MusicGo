package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/luckybot-dev/MusicGo/server/internal/filter"
)

func TestCmdAdminCreateUser_BlockedUsername(t *testing.T) {
	wordDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wordDir, "terms.txt"), []byte("测试禁词甲\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(filter.EnvFilterDir, wordDir)
	t.Setenv(filter.EnvFilterAllow, "")

	db := filepath.Join(t.TempDir(), "cli.db")
	err := cmdAdmin([]string{"create-user", "--db", db, "--kind", "human", "--name", "測試禁詞甲"})
	if err == nil {
		t.Fatal("expected blocked username to fail create-user")
	}
	if !strings.Contains(err.Error(), filter.CodeContentBlocked) ||
		!strings.Contains(err.Error(), filter.BlockedMessage) ||
		strings.Contains(err.Error(), "測試禁詞甲") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCmdServe_FailsClosedOnMissingOrEmptyFilterDir(t *testing.T) {
	t.Setenv(filter.EnvFilterDir, filepath.Join(t.TempDir(), "missing"))
	t.Setenv(filter.EnvFilterAllow, "")

	err := cmdServe([]string{"--db", filepath.Join(t.TempDir(), "s.db")})
	if err == nil {
		t.Fatal("expected cmdServe to fail when MUSICGO_FILTER_DIR is unreadable")
	}
}

func TestFetchFilterWordsScript_Validation(t *testing.T) {
	scriptPath := filepath.Join("..", "..", "..", "deploy", "scripts", "fetch-filter-words.sh")

	// 1. 合法外部配置 --check-only 通过
	extTarget := filepath.Join(t.TempDir(), "external-words")
	cfgOK := filepath.Join(t.TempDir(), "ok.conf")
	if err := os.WriteFile(cfgOK, []byte(
		"SOURCE_BASE_URL=\"https://example.invalid/raw/{commit}/{file}\"\n"+
			"SOURCE_COMMIT=\"0123456789abcdef0123456789abcdef01234567\"\n"+
			"TARGET_DIR=\""+extTarget+"\"\n"+
			"FILES=(\"list_a.txt\")\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", scriptPath, "--config", cfgOK, "--check-only").CombinedOutput()
	if err != nil {
		t.Fatalf("valid --check-only failed: %v\n%s", err, string(out))
	}

	// 2. 浮动分支（非 40 位 SHA）必须拒绝
	cfgBadRef := filepath.Join(t.TempDir(), "badref.conf")
	if err := os.WriteFile(cfgBadRef, []byte(
		"SOURCE_BASE_URL=\"https://example.invalid/raw/{commit}/{file}\"\n"+
			"SOURCE_COMMIT=\"main\"\n"+
			"TARGET_DIR=\""+extTarget+"\"\n"+
			"FILES=(\"list_a.txt\")\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("bash", scriptPath, "--config", cfgBadRef, "--check-only").CombinedOutput(); err == nil {
		t.Fatalf("expected non-pinned commit ref to fail, got ok: %s", string(out))
	}

	// 3. TARGET_DIR 位于 git 仓库内必须拒绝（在独立临时目录中 git init，不依赖当前源码目录存在 .git）
	tmpRepo := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", tmpRepo).CombinedOutput(); err != nil {
		t.Fatalf("git init tmp repo: %v\n%s", err, string(out))
	}
	cfgInRepo := filepath.Join(t.TempDir(), "inrepo.conf")
	if err := os.WriteFile(cfgInRepo, []byte(
		"SOURCE_BASE_URL=\"https://example.invalid/raw/{commit}/{file}\"\n"+
			"SOURCE_COMMIT=\"0123456789abcdef0123456789abcdef01234567\"\n"+
			"TARGET_DIR=\""+filepath.Join(tmpRepo, "nested", "filter-words")+"\"\n"+
			"FILES=(\"list_a.txt\")\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("bash", scriptPath, "--config", cfgInRepo, "--check-only").CombinedOutput(); err == nil {
		t.Fatalf("expected in-repo TARGET_DIR to fail, got ok: %s", string(out))
	}
}

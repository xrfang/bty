package internal

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestEnsureDataDirCreatesWhenMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "botany")
	if err := EnsureDataDir(dir, "serve", os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsDir() {
		t.Fatal("应当创建目录")
	}
	if st.Mode().Perm() != 0700 {
		t.Fatalf("目录权限应为 0700，实际 %v", st.Mode().Perm())
	}
}

func TestEnsureDataDirExistingOK(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDataDir(dir, "serve", os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("属主正确的已存在目录应直接通过: %v", err)
	}
}

func TestEnsureDataDirWrongOwnerRejected(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root 下无法构造属主不一致场景")
	}
	dir := t.TempDir()
	// 伪造成另一 uid（root），当前非 root 进程应拒绝且不做 chown
	if err := EnsureDataDir(dir, "serve", 0, 0); err == nil {
		t.Fatal("属主不一致应当报错")
	} else if !strings.Contains(err.Error(), "属主") {
		t.Fatalf("报错文案不符: %v", err)
	}
	// 确认未做 chown：目录属主仍是当前用户
	st, _ := os.Stat(dir)
	if got := int(st.Sys().(*syscall.Stat_t).Uid); got != os.Getuid() {
		t.Fatalf("不应 chown 目录，实际 uid=%d", got)
	}
}

func TestEnsureDataDirForeignGroupDBRejected(t *testing.T) {
	dir := t.TempDir()
	buildRawDB(t, filepath.Join(dir, "botany.db"), "gateway") // 目录里是 gateway 形态库
	if err := EnsureDataDir(dir, "serve", os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("含另一形态库的目录应当报错")
	} else if !strings.Contains(err.Error(), "禁止共享同一 workdir") {
		t.Fatalf("报错文案不符: %v", err)
	}
}

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// installTestWrite 在测试临时目录里写入文件内容。
func installTestWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("写入 %s 失败: %v", path, err)
	}
}

// installTestRead 读取文件内容，失败即终止测试。
func installTestRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return string(b)
}

// installTestNotExist 断言 path 不存在。
func installTestNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s 应当不存在，实际 err=%v", path, err)
	}
}

// installTestFakeSystemctl 在 dir 下放置一个假的 systemctl 脚本，并把 PATH 指向 dir。
// 目的：让回滚路径（restart + is-active 轮询）在测试中走通，而不碰真实 systemd 服务。
func installTestFakeSystemctl(t *testing.T, dir string) {
	t.Helper()
	const script = `#!/bin/sh
case "$1" in
  is-active) echo active ;;
  *) exit 0 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0755); err != nil {
		t.Fatalf("写入假 systemctl 失败: %v", err)
	}
	t.Setenv("PATH", dir)
}

// installTestFakeSystemctlLog 放置会记录每次调用的假 systemctl，并把 PATH 指向 dir。
// 日志同时记录 stop 调用时备份文件是否存在，用于验证「先停服、再备份改名」的顺序。
func installTestFakeSystemctlLog(t *testing.T, dir, bakPath, logPath string) {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/sh
{ printf '%%s' "$*"; for a in "$@"; do
    if [ "$a" = stop ]; then
      if [ -e '%s' ]; then printf ' bak=yes'; else printf ' bak=no'; fi
    fi
  done; printf '\n'; } >> '%s'
case "$1" in
  --user) shift ;;
esac
if [ "$1" = is-active ]; then echo active; fi
exit 0
`, bakPath, logPath)
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0755); err != nil {
		t.Fatalf("写入假 systemctl 失败: %v", err)
	}
	t.Setenv("PATH", dir)
}

// TestBackupBinFirstInstall 首次安装（目标不存在）时不应产生任何备份文件。
func TestBackupBinFirstInstall(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")

	if backupBin(dst) {
		t.Fatalf("目标不存在时 backupBin 应返回 false")
	}
	if entries, err := os.ReadDir(dir); err != nil {
		t.Fatalf("读取临时目录失败: %v", err)
	} else if len(entries) != 0 {
		t.Fatalf("首次安装不应创建文件，实际存在 %d 个", len(entries))
	}
}

// TestBackupBinRenames 有旧二进制时应改名到 .old，且目标位置腾空。
func TestBackupBinRenames(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "OLD")

	if !backupBin(dst) {
		t.Fatalf("目标存在时 backupBin 应返回 true")
	}
	installTestNotExist(t, dst)
	if got := installTestRead(t, dst+binBackupSuffix); got != "OLD" {
		t.Fatalf("备份内容应为 OLD，实际 %q", got)
	}
}

// TestBackupBinOverwritesPreviousBackup 备份只留一代：已有 .old 时被新备份原子替换。
func TestBackupBinOverwritesPreviousBackup(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "NEW2")
	installTestWrite(t, dst+binBackupSuffix, "OLD1")

	if !backupBin(dst) {
		t.Fatalf("目标存在时 backupBin 应返回 true")
	}
	if got := installTestRead(t, dst+binBackupSuffix); got != "NEW2" {
		t.Fatalf("备份应只剩一代（内容 NEW2），实际 %q", got)
	}
}

// TestRestoreBinRestores 回滚应删除新二进制并把备份改名回原名。
func TestRestoreBinRestores(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "BROKEN")
	installTestWrite(t, dst+binBackupSuffix, "OLD")

	if err := restoreBin(dst); err != nil {
		t.Fatalf("restoreBin 应成功，实际: %v", err)
	}
	if got := installTestRead(t, dst); got != "OLD" {
		t.Fatalf("恢复后内容应为 OLD，实际 %q", got)
	}
	installTestNotExist(t, dst+binBackupSuffix)
}

// TestRestoreBinWithoutBackup 无备份时 restoreBin 必须返回错误（而不是 panic），并删掉新二进制。
func TestRestoreBinWithoutBackup(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "BROKEN")

	if err := restoreBin(dst); err == nil {
		t.Fatalf("无备份时 restoreBin 应返回错误")
	}
	installTestNotExist(t, dst)
}

// TestInstallGuardRollsBackOnPanic 安装过程 panic 时，defer 的守卫必须恢复旧二进制，并把 panic 原样抛回。
// 回滚尾部会 restart 服务并轮询 is-active，故测试里用临时目录下的假 systemctl 替代真实 systemd，
// 全程不触碰真实服务。
func TestInstallGuardRollsBackOnPanic(t *testing.T) {
	dir := t.TempDir()
	installTestFakeSystemctl(t, dir)

	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "OLD")

	g := guardInstall(dst, false, "botany-gateway-test.service", 5*time.Second)
	if !g.hadBackup {
		t.Fatalf("guardInstall 应记录存在备份")
	}
	installTestWrite(t, dst, "NEW") // 模拟 copyBin 覆盖后的新二进制

	sentinel := errors.New("install boom")
	var got any
	func() {
		defer func() { got = recover() }()
		func() {
			defer g.Run()
			panic(sentinel)
		}()
	}()

	if got != sentinel {
		t.Fatalf("panic 应原样抛回 sentinel，实际 %v", got)
	}
	if content := installTestRead(t, dst); content != "OLD" {
		t.Fatalf("回滚后二进制内容应为 OLD，实际 %q", content)
	}
	installTestNotExist(t, dst+binBackupSuffix)
}

// TestInstallGuardSucceededSkipsRollback 标记成功后守卫不应再动二进制。
func TestInstallGuardSucceededSkipsRollback(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "OLD")
	installTestFakeSystemctl(t, dir) // guardInstall 会调 systemctl stop，不碰真实 systemd

	g := guardInstall(dst, false, "botany-gateway-test.service", time.Second)
	installTestWrite(t, dst, "NEW")
	g.Succeed()

	out := captureStdout(t, g.Run)
	if strings.Contains(out, "回滚") {
		t.Fatalf("成功后不应回滚，实际输出: %s", out)
	}
	if content := installTestRead(t, dst); content != "NEW" {
		t.Fatalf("成功后二进制应保留新版本，实际 %q", content)
	}
	if content := installTestRead(t, dst+binBackupSuffix); content != "OLD" {
		t.Fatalf("成功后 .old 应保留上一版本，实际 %q", content)
	}
}

// TestArmInstallStopsBeforeBackup 安装前必须先停服，再备份改名：stop 发起时 bty.old 尚不存在。
func TestArmInstallStopsBeforeBackup(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bty")
	installTestWrite(t, dst, "OLD")
	logPath := filepath.Join(dir, "systemctl.log")
	installTestFakeSystemctlLog(t, dir, dst+binBackupSuffix, logPath)

	g := guardInstall(dst, false, "botany-gateway-test.service", time.Second)
	g.Succeed() // 不回滚，只验证 guardInstall 自身顺序

	logs := installTestRead(t, logPath)
	if !strings.Contains(logs, "stop botany-gateway-test.service bak=no") {
		t.Fatalf("应先停服再备份改名，systemctl 调用记录为:\n%s", logs)
	}
	installTestNotExist(t, dst)
	if got := installTestRead(t, dst+binBackupSuffix); got != "OLD" {
		t.Fatalf("备份内容应为 OLD，实际 %q", got)
	}
}

// TestCopyBinAtomic 复制后目标文件完整、0755、无 .new 残留；写入中的半成品从不占目标路径。
func TestCopyBinAtomic(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "bin", "bty")
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	installTestWrite(t, dst+".new", "STALE") // 残留的临时文件应被覆盖并消失

	copyBin(dst)

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("取当前可执行文件失败: %v", err)
	}
	want, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", exe, err)
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", dst, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("dst 内容应与当前可执行文件一致（%d vs %d 字节）", len(got), len(want))
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat %s 失败: %v", dst, err)
	}
	if perm := st.Mode().Perm(); perm != 0755 {
		t.Fatalf("dst 权限应为 0755，实际 %o", perm)
	}
	installTestNotExist(t, dst+".new")
}

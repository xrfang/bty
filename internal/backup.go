package internal

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"go.xrfang.cn/yal"
)

// PreUpgradeBackup 是升级在动手前的唯一准备动作：建好固定备份目录
// <workDir>/backup/pre-upgrade/，把当前二进制存进该目录（与原二进制同名）并落
// upgrade.json 升级标记。库副本不在这里生成——它由启动自检通过后的 FinishUpgrade
// 这里生成——它由启动自检通过后的 FinishUpgrade 把换下来的 .old 归档过来，所以目录里
// 出现 <库名> 本身就意味着新版本已经跑起来了。返回备份目录。任一步失败都返回错误：
// 调用方据此中止升级，不装二进制、不重启、不碰主库。
func PreUpgradeBackup(workDir, version string) (string, error) {
	dir := UpgradeBackupPath(workDir)
	// 清空上轮遗留内容，避免旧备份被误当本轮备份
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return "", fmt.Errorf("清理旧备份失败: %w", err)
			}
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("读取备份目录失败: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建备份目录失败: %w", err)
	}
	exe, err := CurrentExecutable()
	if err != nil {
		return "", err
	}
	if err := savePrevBinary(exe, dir); err != nil {
		return "", err
	}
	// 落升级标记：FinishUpgrade 据此区分「本次启动是升级」与「平常启动/崩溃恢复」。
	// 有库结构变更时还会有 .old 归档进来；无变更时标记是升级发生过的唯一证据。
	marker := fmt.Sprintf(`{"version":%q}`, version)
	if err := os.WriteFile(filepath.Join(dir, upgradeMarker), []byte(marker), 0o644); err != nil {
		return "", fmt.Errorf("写升级标记失败: %w", err)
	}
	yal.Log("upgrade: 升级前备份完成 version={{ver}} dir={{dir}} prev={{prev}}",
		"ver", version, "dir", dir, "prev", filepath.Join(dir, filepath.Base(exe)))
	return dir, nil
}

// CurrentExecutable 返回当前进程二进制的真实路径（解析符号链接）。
func CurrentExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("定位自身失败: %w", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", fmt.Errorf("定位自身失败: %w", err)
	}
	return exe, nil
}

// savePrevBinary 把当前二进制另存到备份目录（文件名与原二进制同名），供人工回退时覆盖回来。
func savePrevBinary(exe, dir string) error {
	blob, err := os.ReadFile(exe)
	if err != nil {
		return fmt.Errorf("读取当前二进制失败: %w", err)
	}
	prev := filepath.Join(dir, filepath.Base(exe))
	if err := os.WriteFile(prev, blob, 0o755); err != nil {
		return fmt.Errorf("保存旧二进制失败: %w", err)
	}
	if err := os.Chmod(prev, 0o755); err != nil {
		return fmt.Errorf("设置旧二进制权限失败: %w", err)
	}
	return nil
}

// CopyLiveDBsToBackup 在升级动手前把活库以一致性副本复制到备份目录 backup。
// 用 VACUUM INTO 而非裸 cp：SQLite 在事务内生成无 WAL 依赖的快照，不会漏掉
// 尚未 checkpoint 到主库文件的 WAL 页。dbs 只接受白名单库名，防路径注入。
func CopyLiveDBsToBackup(workDir, backup string, dbs []string) error {
	for _, db := range dbs {
		if db != "botany.db" && db != "tasks.db" {
			return fmt.Errorf("非法数据库名: %q", db)
		}
	}
	if err := os.MkdirAll(backup, 0o755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}
	for _, db := range dbs {
		target := filepath.Join(backup, db)
		// VACUUM INTO 要求目标文件不存在；顺带清掉可能残留的 WAL/SHM/journal。
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			p := target + suffix
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("清理旧备份 %s 失败: %w", p, err)
			}
		}
		src := filepath.Join(workDir, db)
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("检查活库 %s 失败: %w", src, err)
		}
		conn, err := sql.Open("sqlite", src)
		if err != nil {
			return fmt.Errorf("打开活库 %s 失败: %w", src, err)
		}
		stmt := fmt.Sprintf("VACUUM INTO '%s'", strings.ReplaceAll(target, "'", "''"))
		_, execErr := conn.Exec(stmt)
		closeErr := conn.Close()
		if execErr != nil {
			return fmt.Errorf("复制活库 %s 到 %s 失败: %w", src, target, execErr)
		}
		if closeErr != nil {
			return fmt.Errorf("关闭活库 %s 失败: %w", src, closeErr)
		}
	}
	return nil
}

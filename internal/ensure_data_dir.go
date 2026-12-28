package internal

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// EnsureDataDir 启动期准备数据目录（workdir），带守卫：
//   - 目录不存在：MkdirAll(0700) 创建；root 进程且目标 uid 非零时 chown 到目标用户
//     （gateway 以 root 父进程 fork 非 root 子进程运行，/var/lib/botany 必须由 root 侧建好）
//   - 目录已存在：校验属主必须是目标用户（root 侧传目标用户 uid，非 root 侧传自身 uid），
//     并按 checkForeignGroupTables 同一口径检测库文件不属于另一部署形态
//
// MkdirAll 与 Chown 均先做存在性/属主校验再操作。
func EnsureDataDir(dir, group string, uid, gid int) error {
	st, err := os.Stat(dir)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(dir, DataDirPerm); err != nil {
			return err
		}
		if os.Getuid() == 0 && uid != 0 {
			return os.Chown(dir, uid, gid)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("数据目录路径已存在且不是目录: %s", dir)
	}
	owner := int(st.Sys().(*syscall.Stat_t).Uid)
	if owner != uid {
		return fmt.Errorf("数据目录属主与运行用户不一致（uid %d != %d）: %s", owner, uid, dir)
	}
	return checkForeignGroupTables(filepath.Join(dir, "botany.db"), group)
}

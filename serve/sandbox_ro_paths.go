package serve

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"go.xrfang.cn/dbop/v2"
)

// toolKeySandboxRoPaths 是沙箱额外只读路径在 config 表中的键名。
// 该行由现有 KeysTab 数据驱动机制自动暴露到工具配置界面；is_multi=1 时
// 编辑 modal 渲染为 textarea，每行一条路径，# 开头或仅前导空白后跟 # 的行
// 视为注释（解析细节见 parseMultilineLines）。配置全局生效，next round 生效
// （setupToolbox 每轮 chat 重建）。
const toolKeySandboxRoPaths = "sandbox.ro_paths"

// ensureSandboxRoPaths 注册沙箱额外只读路径配置行：仅确保该键存在于
// config 表（is_multi=1、redacted=0、usage 描述字段），val 留空——管理员可
// 在 KeysTab 内自行填写。不再预填 TeX Live / dpkg 等硬编码默认路径：旧版本
// serve/agent.go 中 quick&dirty 注入的默认路径已成为历史包袱，新策略是配置
// 一律"用户显式声明"，避免静默向沙箱暴露业务无关的系统目录。已存在不覆盖
// （保护管理界面已配置的值）。参照 ensureToolConfigs 的"注册时保行存在，运行
// 时读用户值"模式。
func ensureSandboxRoPaths(db *sql.DB) {
	var val string
	if db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySandboxRoPaths).Scan(&val) == nil {
		return
	}
	dbop.Exec(db,
		"INSERT INTO config (key, val, usage, redacted, is_multi) VALUES (?, ?, ?, 0, 1)",
		toolKeySandboxRoPaths,
		"",
		"沙箱全局只读路径（可指定多个，每行一个）",
	)
}

// sandboxRoPaths 读取 config 表中 sandbox.ro_paths 的当前值并委托
// parseMultilineLines 解析：返回每行 trim 后、首字符非 # 的非空路径列表。
// 行缺失（用户手动删除该配置）、val 为空或读取错误时均返回 nil，调用方在没有
// 额外路径注入时仍能正常运行。配置全局生效，next round 生效（setupToolbox
// 每轮 chat 重建 Config 时重新读取）。
func sandboxRoPaths(db *sql.DB) []string {
	var val string
	if err := db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySandboxRoPaths).Scan(&val); err != nil {
		return nil
	}
	return parseMultilineLines(val)
}

// toolKeySandboxAbiVer 是沙箱 Landlock ABI 版本在 config 表中的键名。
const toolKeySandboxAbiVer = "sandbox.abi_ver"

// defaultAbiVer 是 sandbox.abi_ver 的默认值：Landlock ABI 2。
const defaultAbiVer = 2

// ensureSandboxAbiVer 注册沙箱 ABI 版本配置行：仅确保该键存在于 config
// 表（is_multi=0、redacted=0），val 默认 "2"。允许数字，最小 -2（-1 表示
// 允许 Landlock 不存在，存在则使用；-2 表示禁用 Landlock 强制 fake 模式）。已存在不覆盖。
func ensureSandboxAbiVer(db *sql.DB) {
	var val string
	if db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySandboxAbiVer).Scan(&val) == nil {
		return
	}
	dbop.Exec(db,
		"INSERT INTO config (key, val, usage, redacted, is_multi) VALUES (?, ?, ?, 0, 0)",
		toolKeySandboxAbiVer,
		"2",
		"沙箱 Landlock ABI 最低版本（0和1同义，-1表示允许没有Landlock，-2表示禁用Landlock强制fake模式）",
	)
}

// sandboxAbiVer 读取 config 表中 sandbox.abi_ver 的当前值并解析为整数。
// 行缺失、val 为空、非数字或小于 -2 时回退默认值 2。
func sandboxAbiVer(db *sql.DB) int {
	var val string
	if err := db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySandboxAbiVer).Scan(&val); err != nil {
		return defaultAbiVer
	}
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil || n < -2 {
		return defaultAbiVer
	}
	return n
}

// toolKeySysFsRoot 是 picker 根目录限制在 config 表中的键名。usage 留空，
// 不出现在管理界面（仅运维直接改库配置）；val 为空表示不限制。
const toolKeySysFsRoot = "sys.fs_root"

// ensureSysFsRoot 注册 sys.fs_root 配置行：仅确保该键存在（usage=”、val=”），
// 已存在不覆盖。
func ensureSysFsRoot(db *sql.DB) {
	var val string
	if db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySysFsRoot).Scan(&val) == nil {
		return
	}
	dbop.Exec(db,
		"INSERT INTO config (key, val, usage, redacted, is_multi) VALUES (?, ?, '', 0, 0)",
		toolKeySysFsRoot,
		"",
	)
}

// sysFsRoot 读取 config 表中 sys.fs_root 的当前值：val 为空/行缺失时返回空串
// （不限制）；非空时返回 trim 后的值。调用方需自行确认目录存在。
func sysFsRoot(db *sql.DB) string {
	var val string
	if err := db.QueryRow("SELECT val FROM config WHERE key=?", toolKeySysFsRoot).Scan(&val); err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

// validateTaskWorkdir 校验 task_new 的 workdir 是否落在 sys.fs_root（物理路径）之内：
// fs_root 为空时不限制；fs_root 或 workdir 解析失败按 fail-closed 拒绝。判定口径与
// handleAddPath 一致。
func validateTaskWorkdir(workdir string) error {
	v := sysFsRoot(cf.DB())
	if v == "" {
		return nil
	}
	root, err := filepath.EvalSymlinks(v)
	if err != nil {
		return errors.New("路径超出允许的根目录范围")
	}
	fp, err := filepath.EvalSymlinks(workdir)
	if err != nil {
		return fmt.Errorf("workdir 解析失败：%s（%v）", workdir, err)
	}
	if fp != root && !strings.HasPrefix(fp, root+string(filepath.Separator)) {
		return errors.New("路径超出允许的根目录范围")
	}
	return nil
}

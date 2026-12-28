package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// SchemaProbeDiff 是单个库中的一处结构差异，DB 标明所属库文件名。
type SchemaProbeDiff struct {
	DB string `json:"db"`
	SchemaDiffItem
}

// SchemaProbe 是 `bty schema --json` 的输出，也是 ProbeSchema 的返回值。
// DDL 是拼接后的全文（供人工阅读），DDLs 按库文件名给出各自的 DDL（供逐库迁移使用）。
type SchemaProbe struct {
	DDL   string            `json:"ddl"`
	DDLs  map[string]string `json:"ddls,omitempty"`
	Diffs []SchemaProbeDiff `json:"diffs"`
}

// Changed 判断是否存在结构差异。gateway 侧安装/升级门（无动态 DB 升级）以本
// 方法为判据：任何差异都需人工迁移；agent 侧安装/升级门用 Blocking()（仅不可
// 自愈差异阻断）。Changed() 仍用于「有差异即进入解析/提示分支」
// 的场景（如 cmd_install.go 打印缺失清单）。
func (p SchemaProbe) Changed() bool { return len(p.Diffs) > 0 }

// Blocking 判断是否存在不可自愈的差异（安装/升级门的判据）：存在任一 !SelfHealable
// 的差异即阻断。注意：cmd_schema.go 中 Kind=="db" 的合成项（库文件不存在/打开失败/
// 比对失败）零值为 SelfHealable=false，必须保持为阻断。
func (p SchemaProbe) Blocking() bool {
	for _, d := range p.Diffs {
		if !d.SelfHealable {
			return true
		}
	}
	return false
}

// ProbeSchema 用新版本二进制 raw 执行 `schema --json <target>`（--workdir 显式指向
// workDir），得到新版本内置 DDL 与现有库的差异。二进制起不来或输出不可解析视为错误。
// 候选二进制放在 exe 同目录：与安装目标同文件系统，且该目录必然可执行。
func ProbeSchema(raw []byte, target, workDir string) (SchemaProbe, error) {
	var probe SchemaProbe
	exe, err := os.Executable()
	if err != nil {
		return probe, fmt.Errorf("定位自身失败: %w", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return probe, fmt.Errorf("定位自身失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".bty-probe-*")
	if err != nil {
		return probe, fmt.Errorf("写候选二进制失败: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return probe, fmt.Errorf("写候选二进制失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return probe, fmt.Errorf("写候选二进制失败: %w", err)
	}
	if err := os.Chmod(name, 0o755); err != nil {
		return probe, fmt.Errorf("设置候选二进制权限失败: %w", err)
	}
	// 显式传 --workdir：不传时 bty 回落到 ~/.local/share/botany，与实际库位置可能不符
	cmd := exec.Command(name, "--workdir", workDir, "schema", "--json", target)
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// 退出码 0=无差异、1=有差异，均属正常；其余（含信号）视为执行失败
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return probe, fmt.Errorf("schema 命令执行失败: %v；stderr: %s", err, clip(stderr.String()))
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &probe); err != nil {
		return probe, fmt.Errorf("schema 命令输出无法解析: %w；stderr: %s", err, clip(stderr.String()))
	}
	if probe.Diffs == nil {
		probe.Diffs = []SchemaProbeDiff{}
	}
	return probe, nil
}

// clip 截断过长的命令行输出，避免错误信息淹没日志。
func clip(s string) string {
	const max = 2048
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

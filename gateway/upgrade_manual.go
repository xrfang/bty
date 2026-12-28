package gateway

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.xrfang.cn/yal"

	btyinternal "bty/internal"
)

// 人工升级说明目录里的文件名。
const (
	manualUpgradeOldDDLFile = "old-schema.sql"
	manualUpgradeDDLFile    = "new-schema.sql"
	manualUpgradeDiffFile   = "diff.txt"
)

// formatProbeDiffs 把结构差异渲染成每行一条的说明文本。
func formatProbeDiffs(diffs []btyinternal.SchemaProbeDiff) string {
	var sb strings.Builder
	for _, d := range diffs {
		loc := d.Name
		if d.Table != "" && d.Table != d.Name {
			loc = d.Table + "." + d.Name
		}
		fmt.Fprintf(&sb, "[%s] %s: %s\n", d.Kind, loc, d.Detail)
	}
	return sb.String()
}

// dumpSchemaDDL 把现库中所有用户对象（表/索引/视图/触发器）的建库语句导出为 SQL 文本。
func dumpSchemaDDL(db *sql.DB) (string, error) {
	rows, err := db.Query(`SELECT sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY type DESC, name`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var sb strings.Builder
	for rows.Next() {
		var ddl string
		if err := rows.Scan(&ddl); err != nil {
			return "", err
		}
		sb.WriteString(ddl)
		sb.WriteString(";\n")
	}
	return sb.String(), rows.Err()
}

// writeManualUpgrade 为带库结构变更的升级写出人工升级说明目录：现库 DDL、新版 DDL、
// 差异说明。gateway 侧没有 LLM，结构迁移只能由人工完成后重新触发安装。
// 返回目录路径。
func writeManualUpgrade(db *sql.DB, workDir, version string, probe btyinternal.SchemaProbe) (string, error) {
	// 库文件缺失或打不开无法迁移，直接报错，不写无意义的说明目录
	for _, d := range probe.Diffs {
		if d.Kind == "db" {
			return "", fmt.Errorf("升级前数据库结构检查失败: %s", d.Detail)
		}
	}
	dir := filepath.Join(workDir, "upgrade-"+version)
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("清理旧说明目录失败: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建说明目录失败: %w", err)
	}
	oldDDL, err := dumpSchemaDDL(db)
	if err != nil {
		return "", fmt.Errorf("导出现库结构失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, manualUpgradeOldDDLFile), []byte(oldDDL), 0o600); err != nil {
		return "", fmt.Errorf("写入现库 DDL 失败: %w", err)
	}
	ddl := strings.TrimSpace(probe.DDL) + "\n"
	if err := os.WriteFile(filepath.Join(dir, manualUpgradeDDLFile), []byte(ddl), 0o600); err != nil {
		return "", fmt.Errorf("写入新版 DDL 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, manualUpgradeDiffFile), []byte(formatProbeDiffs(probe.Diffs)), 0o600); err != nil {
		return "", fmt.Errorf("写入差异说明失败: %w", err)
	}
	yal.Log("gateway: 升级 {{version}} 需要人工迁移数据库结构，说明目录 {{dir}}",
		"version", version, "dir", dir)
	return dir, nil
}

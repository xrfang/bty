package internal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// StagedTable 记录单表搬运结果：旧库行数、因冲突跳过的行数。
type StagedTable struct {
	Name    string `json:"name"`
	Rows    int64  `json:"rows"`
	Skipped int64  `json:"skipped,omitempty"`
}

// StagedColumn 记录被丢弃的旧库列（新库已无此列）及其非空行数。
type StagedColumn struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Rows   int64  `json:"rows"`
}

// StagedFile 是随 .new 落盘的清单文件：promote 只读 version 字段做新旧判定。
type StagedFile struct {
	Version   string         `json:"version"`
	Group     string         `json:"group"`
	DB        string         `json:"db"`
	BuiltAt   string         `json:"built_at"`
	Tables    []StagedTable  `json:"tables,omitempty"`
	Dropped   []StagedColumn `json:"dropped_columns,omitempty"`
	DDLDigest string         `json:"ddl_digest,omitempty"`
}

// stagedTarget 描述一个待判定/替换的库：期望 DDL 来源与差异比对函数。
type stagedTarget struct {
	name string
	diff func(*sql.DB) ([]SchemaDiffItem, error)
}

// stagedTargets 返回指定部署形态涉及的库。tasks.db 只属于 agent（serve）。
func stagedTargets(group string) []stagedTarget {
	t := []stagedTarget{{
		name: "botany.db",
		diff: func(db *sql.DB) ([]SchemaDiffItem, error) { return DiffDB(db, group) },
	}}
	if group == "serve" {
		t = append(t, stagedTarget{name: "tasks.db", diff: DiffTasksDB})
	}
	return t
}

// removeStagedFile 删除暂存库本体与清单；-wal/-shm/-journal 一并删：
// 残留的日志页会被当成库内容，-journal 还会让只读打开直接失败。
func removeStagedFile(path string) {
	for _, p := range []string{path, path + "-wal", path + "-shm", path + "-journal", path + ".json", path + ".md"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			LogStaged("stagedb: 删除暂存文件失败 [{{path}}] [{{err}}]", "path", p, "err", err.Error())
		}
	}
}

// RemoveStagedFiles 清理本组所有库的暂存产物：迁移被中断留下的 .new 及其清单、日志。
func RemoveStagedFiles(workDir, group string) {
	targets := stagedTargets(group)
	for _, t := range targets {
		removeStagedFile(filepath.Join(workDir, t.name+stagedSuffix))
	}
}

// openReadOnly 以只读方式打开库：比对与搬运全程不得对旧库有任何写入。
func openReadOnly(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		return nil, fmt.Errorf("打开库失败: %w", err)
	}
	return db, nil
}

// readOnlyDSN 生成只读 DSN：mode=ro 让任何写入当场报错，而不是悄悄改掉旧库。
func readOnlyDSN(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}).String()
}

// stagedManifestPath 返回暂存库清单文件路径（仅用于读取 version 做新旧判定）。
func stagedManifestPath(dbPath string) string {
	return dbPath + ".json"
}

// readStagedVersion 从暂存库清单读 version，读不到返回空串。
func readStagedVersion(dbPath string) string {
	b, err := os.ReadFile(stagedManifestPath(dbPath))
	if err != nil {
		return ""
	}
	var f StagedFile
	if json.Unmarshal(b, &f) != nil {
		return ""
	}
	return f.Version
}

// stagedRejectReason 判定清单不可用的具体原因，并返回清单原始内容（截断）供落盘留证。
func stagedRejectReason(dbPath string) (string, string) {
	b, err := os.ReadFile(stagedManifestPath(dbPath))
	if err != nil {
		return "清单缺失或不可读", ""
	}
	raw := string(b)
	if len(raw) > 512 {
		raw = raw[:512] + "...(截断)"
	}
	var f StagedFile
	if json.Unmarshal(b, &f) != nil {
		return "清单解析失败", raw
	}
	if f.Version == "" {
		return "清单 version 为空", raw
	}
	return "未知原因", raw
}

// archiveRejectedStaged 把清单不可用的暂存库整体改名归档（.rejected-<ts>），保留现场
// 供事后排查；改名失败仅记日志，不回退已改名的部分。返回值语义不变：仍视为无可用清单。
func archiveRejectedStaged(path string) {
	ts := time.Now().Format("20060102-150405")
	for _, p := range []string{path, path + ".json", path + "-wal", path + "-shm", path + "-journal"} {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		dst := p + ".rejected-" + ts
		if err := os.Rename(p, dst); err != nil {
			LogStaged("stagedb: 归档暂存文件失败 [{{path}}] [{{err}}]", "path", p, "err", err.Error())
			continue
		}
		LogStaged("stagedb: 已归档暂存文件 [{{src}}] -> [{{dst}}]", "src", p, "dst", dst)
	}
}

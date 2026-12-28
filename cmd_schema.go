package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"bty/internal"

	"github.com/urfave/cli/v3"
	_ "modernc.org/sqlite"
)

// schemaCmd 输出内嵌在二进制中的数据库 schema DDL，并与 workdir 中的实际库比对结构。
func schemaCmd() *cli.Command {
	return &cli.Command{
		Name:      "schema",
		Usage:     "输出内嵌的数据库 schema（DDL），并与 workdir 中的库比对结构",
		ArgsUsage: "<agent|gateway>",
		Arguments: []cli.Argument{
			&cli.StringArg{Name: "target", UsageText: "<agent|gateway>"},
		},
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "json", Usage: "以 JSON 输出 DDL 与差异清单（供升级流程程序化消费）"},
		},
		Action: schemaAction,
	}
}

func schemaAction(ctx context.Context, cmd *cli.Command) error {
	target := cmd.StringArg("target")
	ddls, err := schemaDDL(target)
	if err != nil {
		return err
	}
	asJSON := cmd.Bool("json")
	// 文本模式下差异逐条写到 stderr，JSON 模式下差异只在 stdout 的 JSON 里
	probe := internal.SchemaProbe{
		DDL:   joinDDL(ddls),
		DDLs:  ddls,
		Diffs: collectSchemaDiffs(target, resolveWorkDir(cmd), !asJSON),
	}
	if probe.Diffs == nil {
		probe.Diffs = []internal.SchemaProbeDiff{}
	}
	if asJSON {
		buf, err := json.Marshal(probe)
		if err != nil {
			return err
		}
		if _, err = os.Stdout.Write(buf); err != nil {
			return err
		}
	} else if _, err = os.Stdout.WriteString(joinDDL(ddls)); err != nil {
		return err
	}
	if len(probe.Diffs) > 0 {
		os.Exit(1)
	}
	return nil
}

// ddlOrder 是库的固定顺序：主库在前，任务库在后（gateway 只有主库）。
var ddlOrder = []string{"botany.db", "tasks.db"}

// schemaDDL 返回指定部署形态各库的内置 DDL 文本，键为库文件名。
func schemaDDL(target string) (map[string]string, error) {
	switch target {
	case "agent":
		serve, err := internal.SchemaSQL("serve")
		if err != nil {
			return nil, err
		}
		tasks, err := internal.TasksSchemaSQL()
		if err != nil {
			return nil, err
		}
		return map[string]string{"botany.db": serve, "tasks.db": tasks}, nil
	case "gateway":
		gw, err := internal.SchemaSQL("gateway")
		if err != nil {
			return nil, err
		}
		return map[string]string{"botany.db": gw}, nil
	}
	return nil, fmt.Errorf("未知目标 %q，可选值：agent | gateway", target)
}

// joinDDL 按 ddlOrder 把各库 DDL 拼接成全文。
func joinDDL(ddls map[string]string) string {
	var sb strings.Builder
	for _, name := range ddlOrder {
		sb.WriteString(ddls[name])
	}
	return sb.String()
}

// collectSchemaDiffs 比对 workdir 中的实际库与内嵌 DDL，返回差异清单。
// verbose 为 true 时把库文件缺失、打开/比对失败与差异逐条写入 stderr。
func collectSchemaDiffs(target, workDir string, verbose bool) []internal.SchemaProbeDiff {
	type check struct {
		name string
		fn   func(*sql.DB) ([]internal.SchemaDiffItem, error)
	}
	var checks []check
	switch target {
	case "agent":
		checks = []check{
			{"botany.db", func(db *sql.DB) ([]internal.SchemaDiffItem, error) { return internal.DiffDB(db, "serve") }},
			{"tasks.db", internal.DiffTasksDB},
		}
	case "gateway":
		checks = []check{
			{"botany.db", func(db *sql.DB) ([]internal.SchemaDiffItem, error) { return internal.DiffDB(db, "gateway") }},
		}
	}
	var out []internal.SchemaProbeDiff
	for _, c := range checks {
		path := filepath.Join(workDir, c.name)
		if _, err := os.Stat(path); err != nil {
			if verbose {
				fmt.Fprintf(os.Stderr, "%s: 库文件不存在\n", path)
			}
			out = append(out, internal.SchemaProbeDiff{
				DB:   c.name,
				Kind: "db", Name: c.name, Detail: "库文件不存在（全新库，启动时 InitTables 自动建表）", Fatal: true, SelfHealable: true,
			})
			continue
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			if verbose {
				fmt.Fprintf(os.Stderr, "%s: 打开失败: %v\n", path, err)
			}
			out = append(out, internal.SchemaProbeDiff{
				DB:   c.name,
				Kind: "db", Name: c.name, Detail: "打开失败: " + err.Error(), Fatal: true,
			})
			continue
		}
		diffs, err := c.fn(db)
		db.Close()
		if err != nil {
			if verbose {
				fmt.Fprintf(os.Stderr, "%s: 比对失败: %v\n", path, err)
			}
			out = append(out, internal.SchemaProbeDiff{
				DB:   c.name,
				Kind: "db", Name: c.name, Detail: "比对失败: " + err.Error(), Fatal: true,
			})
			continue
		}
		for _, d := range diffs {
			if verbose {
				loc := d.Name
				if d.Table != "" && d.Table != d.Name {
					loc = d.Table + "." + d.Name
				}
				fmt.Fprintf(os.Stderr, "%s: [%s] %s %s\n", path, d.Kind, loc, d.Detail)
			}
			out = append(out, internal.SchemaProbeDiff{DB: c.name, SchemaDiffItem: d})
		}
	}
	return out
}

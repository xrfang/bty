package main

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"bty/internal"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"

	"github.com/urfave/cli/v3"
)

// --- 配置项元数据 ---

// cfgEntry 描述一个配置项的静态元数据（可选注册）。注册表不决定
// 可见性：list/get/set 直接以 config 表为准，新 key 无需改 CLI 代码。
// 注册仅提供默认值显示与 set 时的值校验。
type cfgEntry struct {
	Default     string             // 静态默认值（DB 无此行时 get/list 显示）
	Description string             // 对人友好的说明（表内 usage 为空时回退显示）
	Validate    func(string) error // set 时值校验函数，nil 表示不做校验
}

// cfgRegistry 是可选的配置元数据注册表，key 为配置键。
var cfgRegistry = map[string]cfgEntry{
	"log.split": {
		Default:     "10485760",
		Description: "单个日志文件切分大小（字节）",
		Validate:    validatePositiveInt,
	},
	"log.keep": {
		Default:     "3",
		Description: "保留日志文件份数",
		Validate:    validateNonNegativeInt,
	},
	"log.debug": {
		Default:     "0",
		Description: "是否输出调试日志",
		Validate:    validateBool,
	},
	"log.trace": {
		Default:     "0",
		Description: "是否输出追踪日志",
		Validate:    validateBool,
	},
	"sandbox.abi_ver": {
		Default:     "2",
		Description: "沙箱 Landlock ABI 最低版本（-2禁止使用Landlock，-1允许没有Landlock，0和1同义）",
		Validate:    validateAbiVer,
	},
}

// --- 校验函数 ---

func validatePositiveInt(val string) error {
	n, err := strconv.Atoi(val)
	if err != nil {
		return fmt.Errorf("必须为整数: %w", err)
	}
	if n <= 0 {
		return fmt.Errorf("必须为正整数（>0），当前值: %d", n)
	}
	return nil
}

func validateNonNegativeInt(val string) error {
	n, err := strconv.Atoi(val)
	if err != nil {
		return fmt.Errorf("必须为整数: %w", err)
	}
	if n < 0 {
		return fmt.Errorf("不能为负数，当前值: %d", n)
	}
	return nil
}

func validateBool(val string) error {
	v := strings.TrimSpace(val)
	if v != "0" && v != "1" {
		return fmt.Errorf("必须为 0 或 1，当前值: %s", val)
	}
	return nil
}

// validateAbiVer 校验 Landlock ABI 版本：整数且 >= -2（-2 禁止使用 Landlock，
// -1 允许没有 Landlock）。
func validateAbiVer(val string) error {
	n, err := strconv.Atoi(strings.TrimSpace(val))
	if err != nil {
		return fmt.Errorf("必须为整数: %w", err)
	}
	if n < -2 {
		return fmt.Errorf("最小为 -2，当前值: %d", n)
	}
	return nil
}

// --- DB 读取 ---

// cfgRow 是 config 表一行的读取结果。
type cfgRow struct {
	Key      string
	Val      string
	Usage    string
	Redacted bool
	IsMulti  bool
}

// listCfgRows 读取 config 表全部行，按 key 排序。
func listCfgRows(db *sql.DB) ([]cfgRow, error) {
	rs, err := db.Query("SELECT key, val, usage, redacted, is_multi FROM config")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var rows []cfgRow
	for rs.Next() {
		var r cfgRow
		var redacted, isMulti int
		if err := rs.Scan(&r.Key, &r.Val, &r.Usage, &redacted, &isMulti); err != nil {
			return nil, err
		}
		r.Redacted = redacted != 0
		r.IsMulti = isMulti != 0
		rows = append(rows, r)
	}
	return rows, rs.Err()
}

// readCfgRow 读取单个 key 的行，第二个返回值表示是否存在。
func readCfgRow(db *sql.DB, key string) (cfgRow, bool, error) {
	var r cfgRow
	var redacted, isMulti int
	err := db.QueryRow("SELECT key, val, usage, redacted, is_multi FROM config WHERE key=?", key).
		Scan(&r.Key, &r.Val, &r.Usage, &redacted, &isMulti)
	if err == sql.ErrNoRows {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.Redacted = redacted != 0
	r.IsMulti = isMulti != 0
	return r, true, nil
}

// truncateForDisplay 截断过长的展示值，追加字节总数提示。
func truncateForDisplay(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + fmt.Sprintf("…(共 %d 字节，config get 查看全值)", len(s))
}

// --- CLI 命令 ---

func configListCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	workDir := resolveWorkDir(cmd)
	dbPath := filepath.Join(workDir, "botany.db")
	db := internal.OpenDB(dbPath, "")
	defer db.Close()

	rows, err := listCfgRows(db)
	if err != nil {
		return err
	}
	// 补充 registry 中注册但表里尚无行的 key（显示默认值）
	exist := map[string]bool{}
	for _, r := range rows {
		exist[r.Key] = true
	}
	for key, e := range cfgRegistry {
		if !exist[key] {
			rows = append(rows, cfgRow{Key: key, Usage: e.Description})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Key < rows[j].Key })

	fmt.Printf("%-12s %-20s %-16s %-14s  %s\n",
		"GROUP", "KEY", "VALUE", "DEFAULT", "DESCRIPTION")
	for _, r := range rows {
		group, _, _ := strings.Cut(r.Key, ".")
		val := r.Val
		if r.Redacted {
			val = "<redacted>"
		} else if r.IsMulti {
			val = "<多行>"
		} else if val == "" {
			val = "(not set)"
		} else {
			val = truncateForDisplay(val, 60)
		}
		def := "(not set)"
		if e, ok := cfgRegistry[r.Key]; ok && e.Default != "" {
			def = truncateForDisplay(e.Default, 60)
		}
		desc := r.Usage
		if desc == "" {
			if e, ok := cfgRegistry[r.Key]; ok {
				desc = e.Description
			}
		}
		fmt.Printf("%-12s %-20s %-16s %-14s  %s\n",
			group, r.Key, val, def, desc)
	}
	return nil
}

func configGetCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	key := cmd.Args().First()
	if key == "" {
		return fmt.Errorf("请指定 key，可用: bty config list")
	}
	workDir := resolveWorkDir(cmd)
	dbPath := filepath.Join(workDir, "botany.db")
	db := internal.OpenDB(dbPath, "")
	defer db.Close()

	r, ok, err := readCfgRow(db, key)
	if err != nil {
		return err
	}
	if !ok {
		if e, exists := cfgRegistry[key]; exists && e.Default != "" {
			fmt.Println(e.Default)
			return nil
		}
		return fmt.Errorf("key 不存在: %s", key)
	}
	if r.Redacted {
		fmt.Println("<redacted>")
		return nil
	}
	fmt.Println(r.Val)
	return nil
}

func configSetCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	args := cmd.Args().Slice()
	if len(args) < 2 {
		return fmt.Errorf("用法: bty config set <key> <val>")
	}
	key, val := args[0], args[1]
	if e, ok := cfgRegistry[key]; ok && e.Validate != nil {
		if err := e.Validate(val); err != nil {
			return fmt.Errorf("校验失败: %w", err)
		}
	}
	workDir := resolveWorkDir(cmd)
	dbPath := filepath.Join(workDir, "botany.db")
	db := internal.OpenDB(dbPath, "")
	defer db.Close()

	dbop.Exec(db, `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, key, val)
	fmt.Println("已保存（配置可能需要重启 botany 服务才生效）。")
	return nil
}

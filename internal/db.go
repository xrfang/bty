package internal

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"bty/assets"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/dbop/v2/sqlite"
)

// OpenDB 仅打开 DB 并初始化表结构，不初始化日志、token 等运行时组件。
// 供 config/reset 等不需要完整服务启动的命令使用。
// group 指定部署形态（"serve" / "gateway"）：schema 根目录的公共表总是初始化，
// group 对应子目录中的表一并初始化；group 为空时只建公共表（CLI 场景，不 upgrade、不自检）。
// 打开前先 promote 暂存库，建表后结构必须与内置 DDL 一致：带着对不上的结构继续跑只会把数据写坏。
func OpenDB(dbPath, group string) *sql.DB {
	// 日志系统尚未初始化（yal.InitLogging 在 config.Load 中、晚于 OpenDB），
	// 此处的 act.Assert panic 只会写 stderr；服务化部署下 stderr 常被丢弃，
	// 启动失败无从追查。recover 后落盘 boot-panic.log 再原样 re-panic。
	defer bootPanicGuard(filepath.Dir(dbPath))
	if group != "" {
		act.Assert(checkForeignGroupTables(dbPath, group))
		act.Assert(PromoteStaged(filepath.Dir(dbPath), group))
	}
	db, err := openDBAt(dbPath, &schemaFS{group: group})
	act.Assert(err)
	if group == "" {
		return db
	}
	// 启动自检对任何差异一律严格（len(diffs)>0 即 Assert）：走到这里之前 openDBAt
	// 已经通过 dbop.InitTables 重放全部 DDL（CREATE ... IF NOT EXISTS）把缺失对象
	// 自愈补齐，若仍有差异说明是不可自愈的问题（列/约束/索引/view/trigger 定义
	// 不一致、多余对象），带着对不上的结构继续跑只会把数据写坏。
	// 与此相对，安装/升级前的 schema 门按 target 区分判据：agent 侧
	// （cmd_install.go / serve/selfupdate.go）只按 SchemaProbe.Blocking() 阻断不可
	// 自愈差异，纯新增对象（缺失表/索引/视图/触发器）放行，由这里的 InitTables
	// 在启动时补齐；gateway 侧（cmd_install.go / gateway/api_admin_artifacts.go）
	// 无动态 DB 升级，按 Changed() 阻断任何差异，一律人工迁移。
	diffs, err := DiffDB(db, group)
	act.Assert(err)
	if len(diffs) > 0 {
		db.Close()
		act.Assert(fmt.Errorf("数据库结构与运行期 DDL 不一致: %s", DiffSummary(diffs)))
	}
	return db
}

// bootPanicGuard 启动早期 panic 兜底：把 panic 消息与调用栈追加写入数据目录
// boot-panic.log（O_APPEND，写失败静默忽略），随后原样 re-panic，不改变失败行为。
func bootPanicGuard(dir string) {
	r := recover()
	if r == nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "boot-panic.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err == nil {
		fmt.Fprintf(f, "%s boot-panic: %v\n%s\n", time.Now().Format(time.RFC3339), r, debug.Stack())
		f.Close()
	}
	panic(r)
}

// checkForeignGroupTables 在打开库之前兜底检测：若数据文件已存在且其中已有另一种部署
// 形态（serve/gateway）的表，说明两种形态在共享同一 workdir——这是严禁的，因为升级
// 整库重建会静默丢弃对方形态的数据。必须在 PromoteStaged 之前执行。
func checkForeignGroupTables(dbPath, group string) (err error) {
	defer act.Catch(&err)
	other := "serve"
	if group == "serve" {
		other = "gateway"
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return nil // 新库，无从共享
	}
	// 对方形态的 canonical 表名集合（kind=table，按对象名判定，不看 SQL 文本），
	// 扣除本形态也拥有的同名表（根级公共表在两种形态中同名，不算对方专属）。
	foreign := act.Ensure(canonicalTables(other)).Get[map[string]bool](0)
	own := act.Ensure(canonicalTables(group)).Get[map[string]bool](0)
	for name := range own {
		delete(foreign, name)
	}

	// 只读打开现存库文件，取真实表名求交集
	// 用 url.URL 构造 DSN：dbPath 含 ?/#/空格等特殊字符时路径部分由其自动转义
	abs := act.Ensure(filepath.Abs(dbPath)).Get[string](0)
	dsn := (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_busy_timeout=5000"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		act.Assert(fmt.Errorf("打开数据库失败: %w", err))
	}
	defer db.Close()
	rows, err2 := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err2 != nil {
		act.Assert(fmt.Errorf("打开数据库失败: %w", err2))
	}
	defer rows.Close()
	actual := map[string]bool{}
	for rows.Next() {
		var name string
		act.Assert(rows.Scan(&name))
		actual[name] = true
	}
	act.Assert(rows.Err())
	var hit []string
	for name := range foreign {
		if actual[name] {
			hit = append(hit, name)
		}
	}
	if len(hit) == 0 {
		return nil
	}
	return fmt.Errorf("检测到该数据目录中同时存在 serve 与 gateway 两种部署形态的表（如 %s），禁止共享同一 workdir；"+
		"请将 gateway 迁移到独立目录（如 %s，可用 --workdir 指定或重新安装）。"+
		"数据搬迁属运维动作，需手工完成，本程序不会自动迁移。", strings.Join(hit[:min(3, len(hit))], ", "), DefaultGatewayWorkdir)
}

// canonicalTables 取指定部署形态 canonical 结构中的全部表名。
func canonicalTables(group string) (out map[string]bool, err error) {
	defer act.Catch(&err)
	db := act.Ensure(canonicalDB(&schemaFS{group: group})).Get[*sql.DB](0)
	defer db.Close()
	rows := act.Ensure(db.Query("SELECT name FROM sqlite_master WHERE type='table'")).Get[*sql.Rows](0)
	defer rows.Close()
	out = map[string]bool{}
	for rows.Next() {
		var name string
		act.Assert(rows.Scan(&name))
		out[name] = true
	}
	act.Assert(rows.Err())
	return out, nil
}

// openDBAt 在 dbPath 处打开（必要时创建）库并按 fsys 建表，返回错误而非 panic。
// 暂存库构建复用本函数，保证 .new 的结构与运行期建库出自同一份代码。
func openDBAt(dbPath string, fsys fs.FS) (*sql.DB, error) {
	root := filepath.Dir(dbPath)
	act.Assert(os.MkdirAll(root, 0755), "创建数据目录失败")
	absPath := act.Ensure(filepath.Abs(dbPath)).Get[string](0)
	dsn := sqlite.DSN{Name: absPath, Args: map[string]string{
		"_foreign_keys": "1",
		"_journal_mode": "WAL",
		"_synchronous":  "NORMAL",    //WAL 下 NORMAL 使 commit 不逐次 fsync（仅在 checkpoint 时），写入提速近万倍；代价是掉电可能丢最后一个已提交事务，不会损坏库
		"_busy_timeout": "5000",      //WAL下写-写仍互斥，无等待窗口时竞争会立即返回 BUSY 并被 dbop 当作 panic；5 秒足够绝大多数抖动自愈
		"_txlock":       "immediate", //事务开头显式取写锁，消除"事务内先读(SHARED)后写(升级RESERVED)"被 SQLite 跳过 busy handler 而立即 BUSY 的死锁路径。
		// 关闭自动 checkpoint：连接池多连接轮换时 PASSIVE checkpoint 常因残留读标记无法 reset WAL，
		// 导致 WAL 持续高于阈值、几乎每次 commit 都同步触发 checkpoint 并 fsync 主库文件（实测写路径每次多耗 ~0.4s）。
		// checkpoint 改由 startCheckpointLoop 周期执行，移出写热路径。
		"_pragma": "wal_autocheckpoint=0",
	}, Conn: &dbop.ConnCtrl{MaxOpen: 8, MaxIdle: 4}} //限制连接池：无限连接在 WAL 下放大写-写竞争（多个写者连接抢同一把写锁）；8是保守经验值，注意不要设为 1（会让读请求也排队）。
	db := act.Ensure(dsn.Connect()).Get[*sql.DB](0)
	// 升级流程保证启动前 schema 已与新二进制 DDL 一致（先查后升），建表失败即 fail-fast
	if err := dbop.InitTables(db, fsys); err != nil {
		db.Close()
		act.Assert(fmt.Errorf("初始化表结构失败: %w", err))
	}
	startCheckpointLoop(db)
	return db, nil
}

// startCheckpointLoop 周期性地把 WAL 合并回主库（TRUNCATE 模式顺带回收 WAL 空间）。
// 自动 checkpoint 已在 DSN 中关闭（见 openDBAt），合并动作移到后台，避免占用写热路径。
// 库关闭后下一次 tick 的 PRAGMA 会报错，循环自行退出，无需显式停止机制。
func startCheckpointLoop(db *sql.DB) {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if _, err := db.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
				return
			}
		}
	}()
}

// schemaFS 实现 fs.FS，只暴露 assets.Schema 下与指定部署形态相关的表：
// 根目录的全部 .sql（公共表）和 group 子目录内的全部 .sql。
type schemaFS struct {
	group string // "serve" / "gateway"；空串表示只建公共表
}

func (s *schemaFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	name = path.Clean(name)
	if name == "." {
		return assets.Schema.Open("schema")
	}
	// 根目录 sql（公共）与 group 子目录 sql 一律放行，不做文件名特判
	if !strings.Contains(name, "/") && strings.HasSuffix(name, ".sql") ||
		s.group != "" && strings.HasPrefix(name, s.group+"/") {
		return assets.Schema.Open(path.Join("schema", name))
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (s *schemaFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	name = path.Clean(name)
	var dir string
	switch name {
	case ".":
		dir = "schema"
	case s.group:
		dir = path.Join("schema", name)
	default:
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	entries, err := assets.Schema.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var result []fs.DirEntry
	for _, e := range entries {
		if e.IsDir() {
			if name == "." && s.group != "" && e.Name() == s.group {
				result = append(result, e)
			}
			continue
		}
		if path.Ext(e.Name()) == ".sql" && (name == s.group || name == ".") {
			result = append(result, e)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name() < result[j].Name()
	})
	return result, nil
}

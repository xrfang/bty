package gateway

import (
	"database/sql"
	"net/http"
	"sort"

	"bty/internal"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/yal"
)

// schemaDiffs 是启动时对 gateway 主库的结构差异检查结果，供 admin 接口展示。
var schemaDiffs []internal.SchemaDiffItem

// checkSchema 启动时纯程序比对真实库与内置 DDL。
// gateway 只提醒不升级，差异仅记录供人工处理。
func checkSchema(db *sql.DB) {
	items, err := internal.DiffDB(db, "gateway")
	if err != nil {
		yal.Log("gateway: schema check failed: {{err}}", "err", err)
		return
	}
	schemaDiffs = items
	for _, it := range items {
		yal.Log("gateway: schema diff kind={{kind}} name={{name}} table={{table}} detail={{detail}}",
			"kind", it.Kind, "name", it.Name, "table", it.Table, "detail", it.Detail)
	}
}

// handleAdminSchemaDiff 返回 gateway 库的结构差异：差异明细 + 受影响表名集合。
// gateway 只提醒不升级，供 admin 页 banner 展示待人工处理的表。
func handleAdminSchemaDiff(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if reply := requireAdmin(r, false); reply != nil {
		return reply
	}
	// gateway 无动态 DB 升级，任何差异（表/索引/触发器/视图）都需人工迁移，
	// 判据与安装门一致用 Changed()；差异明细全部随 diffs 展示
	seen := map[string]bool{}
	for _, it := range schemaDiffs {
		seen[it.Table] = true
	}
	tables := make([]string, 0, len(seen))
	for name := range seen {
		tables = append(tables, name)
	}
	sort.Strings(tables)

	diffs := schemaDiffs
	if diffs == nil {
		diffs = []internal.SchemaDiffItem{}
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"required": len(diffs) > 0,
		"tables":   tables,
		"diffs":    diffs,
	})
}

// apiAdminSchema 注册管理面 schema 差异接口（长授权）。
func apiAdminSchema() {
	hap.Register(api.New("/api/admin/schema").WithHandlers(
		handler.GET().WithActions(handleAdminSchemaDiff).WithHelp("查询数据库结构差异（长授权）"),
	))
}

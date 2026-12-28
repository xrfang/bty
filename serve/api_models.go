package serve

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	sqlite3 "modernc.org/sqlite"
	sqlite3lib "modernc.org/sqlite/lib"
)

var (
	contextSizeCheck = param.ValueBetween(0, 1<<31-1).WithHelp("上下文大小必须为非负整数")
	priceCheck       = param.NewChecker(func(v float64) (*any, string, []any) {
		if math.IsNaN(v) || v < 0 {
			return nil, "价格不能为负数或非数字", nil
		}
		return nil, "", nil
	}).WithHelp("价格必须大于或等于 0")
)

// models 表不存 owner_uid，归属一律由所属 vendor 派生，故查询统一 join vendors。
const (
	modelCols   = `SELECT m.*, v.owner_uid AS owner_uid`
	modelFrom   = ` FROM models m JOIN vendors v ON v.id=m.vendor_id`
	modelSelect = modelCols + modelFrom
)

// parseDialect 从请求参数中解析 dialect JSON 字符串。
// 返回值 ("", true) 表示请求显式传了空值，应清空数据库中的 dialect。
// 返回值 ("", false) 表示请求未提供该字段，保持原值不变。
func parseDialect(a *arg.Args) (string, bool) {
	if !a.Has("dialect") {
		return "", false
	}
	s := arg.Get[string](a, "dialect")
	if s == "" || s == "null" {
		return "", true
	}
	if !json.Valid([]byte(s)) {
		return "", true
	}
	return s, true
}

// handleListModels GET /api/models — 列出模型（可选按 vendor 过滤）。
//
// 管理员：全局 vendor 下的全部 model。
// 非管理员 scope=mine（管理场景）：仅自己 vendor 下的全部 model（完整视图，含停用）。
// 非管理员无 scope（使用场景）：全局 active vendor 下的 active model（按可见字段裁剪，并在
// active 全集之上叠加 per-user 可用模型过滤，users.models 空 = 不限制），加上自己 vendor 下的
// 全部 model（完整视图）。别人的 vendor 下的 model 一律不出现。
func handleListModels(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	vendorID := arg.Get[int64](a, "vendor_id")
	models := make(dbop.Records, 0, 8)
	if currentUserIsAdmin(a) {
		rows := dbop.FetchRows(dbop.Query(cf.DB(), modelSelect+
			` WHERE v.owner_uid=0 AND (?<=0 OR m.vendor_id=?)
			 ORDER BY m.vendor_id, m.id`, vendorID, vendorID))
		for _, row := range rows {
			models = append(models, normalizeModelJSON(row))
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{"models": models})
	}
	uid := currentUserUID(a)
	if arg.Get[string](a, "scope") == "mine" {
		owns := dbop.FetchRows(dbop.Query(cf.DB(), modelSelect+
			` WHERE v.owner_uid=? AND (?<=0 OR m.vendor_id=?)
			 ORDER BY m.vendor_id, m.id`, uid, vendorID, vendorID))
		for _, row := range owns {
			models = append(models, normalizeModelJSON(row))
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{"models": models})
	}
	allowed := userAllowedModelIDs(uid)
	globals := dbop.FetchRows(dbop.Query(cf.DB(), modelSelect+
		` WHERE v.owner_uid=0 AND m.is_active=1 AND v.is_active=1 AND (?<=0 OR m.vendor_id=?)
		 ORDER BY m.vendor_id, m.id`, vendorID, vendorID))
	for _, row := range globals {
		if allowed == nil || allowed[row.Int("id")] {
			models = append(models, stripModelForUser(row))
		}
	}
	owns := dbop.FetchRows(dbop.Query(cf.DB(), modelSelect+
		` WHERE v.owner_uid=? AND (?<=0 OR m.vendor_id=?)
		 ORDER BY m.vendor_id, m.id`, uid, vendorID, vendorID))
	for _, row := range owns {
		models = append(models, normalizeModelJSON(row))
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"models": models})
}

// handleCreateModel POST /api/models — 创建模型（只能建在自己、或管理员建在全局的 vendor 下）
func handleCreateModel(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	vendorID := arg.Get[int64](a, "vendor_id")
	if _, deny := requireOwnedVendor(a, vendorID); deny != nil {
		return deny
	}
	fields := []string{"vendor_id", "name", "image", "thinking", "context_size",
		"is_active", "price_input", "price_cached", "price_output"}
	vals := []any{
		vendorID, arg.Get[string](a, "name"),
		arg.Get[int](a, "image"), arg.Get[int](a, "thinking"), arg.Get[int](a, "context_size"),
		arg.Get[int](a, "is_active"), arg.Get[float64](a, "price_input"),
		arg.Get[float64](a, "price_cached"), arg.Get[float64](a, "price_output"),
	}
	if s, ok := parseDialect(a); ok {
		fields = append(fields, "dialect")
		vals = append(vals, s)
	}
	placeholders := strings.Repeat("?,", len(fields)-1) + "?"
	res, err := cf.DB().Exec(`INSERT INTO models (`+strings.Join(fields, ",")+
		`) VALUES (`+placeholders+`)`, vals...)
	if err != nil {
		if le, _ := errors.AsType[*sqlite3.Error](err); le != nil &&
			le.Code() == sqlite3lib.SQLITE_CONSTRAINT_UNIQUE {
			return hap.Reply(http.StatusConflict).WithHelp("厂商+模型已存在")
		}
		panic(err)
	}
	id := dbop.LastInsertId(res)
	return hap.Reply(http.StatusOK).WithData(getModel(id))
}

// handleGetModel GET /api/models/{id} — 获取单个模型
//
// 管理员：仅全局 vendor 下的模型可读。
// 非管理员：全局行要求 model 与 vendor 均 active，返回只读子集；自己的行任意状态可读，
// 返回完整视图。其余（他人行、停用的全局行）一律 404，避免通过 id 探测别人的配置。
func handleGetModel(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	rows := dbop.FetchRows(dbop.Query(cf.DB(), modelCols+
		`, v.is_active AS vendor_active`+modelFrom+` WHERE m.id=?`, id))
	if len(rows) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("模型（id=%v）不存在", id)
	}
	row := rows[0]
	owner := row.Int("owner_uid")
	vendorActive := row.Bool("vendor_active")
	notFound := hap.Reply(http.StatusNotFound).WithHelp("模型（id=%v）不存在", id)
	if currentUserIsAdmin(a) {
		// 管理员的可见集里没有个人行，越界访问与不存在等价。
		if owner != 0 {
			return notFound
		}
		return hap.Reply(http.StatusOK).WithData(normalizeModelJSON(row))
	}
	if owner == 0 {
		if !row.Bool("is_active") || !vendorActive {
			return notFound
		}
		return hap.Reply(http.StatusOK).WithData(stripModelForUser(row))
	}
	if uint64(owner) != currentUserUID(a) {
		return notFound
	}
	return hap.Reply(http.StatusOK).WithData(normalizeModelJSON(row))
}

// handleUpdateModel POST /api/models/{id} — 更新模型
// models 按 id 被引用（不是 (vendor_id, name) 组合），
// 所以改 name / 改其它字段都不需要 cascade、不需要事务：直接 UPDATE 即可。
func handleUpdateModel(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if id <= 0 {
		return hap.Reply(http.StatusBadRequest).WithHelp("ID非法或没有提供")
	}
	if _, deny := requireOwnedModel(a, id); deny != nil {
		return deny
	}
	var keys []string
	var vals []any
	set := func(field string, val any) {
		keys = append(keys, field+"=?")
		vals = append(vals, val)
	}
	if name := arg.Get[string](a, "name"); name != "" {
		set("name", name)
	}
	if v := arg.Get[int](a, "image"); a.Has("image") {
		set("image", v)
	}
	if v := arg.Get[int](a, "thinking"); a.Has("thinking") {
		set("thinking", v)
	}
	if v := arg.Get[int](a, "context_size"); a.Has("context_size") {
		set("context_size", v)
	}
	if v := arg.Get[int](a, "is_active"); a.Has("is_active") {
		set("is_active", v)
	}
	if v := arg.Get[float64](a, "price_input"); a.Has("price_input") {
		set("price_input", v)
	}
	if v := arg.Get[float64](a, "price_cached"); a.Has("price_cached") {
		set("price_cached", v)
	}
	if v := arg.Get[float64](a, "price_output"); a.Has("price_output") {
		set("price_output", v)
	}
	if s, ok := parseDialect(a); ok {
		set("dialect", s)
	}
	if len(keys) == 0 {
		return hap.Reply(http.StatusOK).WithData(getModel(id))
	}
	keys = append(keys, "updated=?")
	vals = append(vals, time.Now().Unix())
	cmd := `UPDATE models SET ` + strings.Join(keys, ",") + ` WHERE id=?`
	vals = append(vals, id)
	if _, err := cf.DB().Exec(cmd, vals...); err != nil {
		if le, _ := errors.AsType[*sqlite3.Error](err); le != nil &&
			le.Code() == sqlite3lib.SQLITE_CONSTRAINT_UNIQUE {
			return hap.Reply(http.StatusConflict).WithHelp("厂商+模型已存在")
		}
		panic(err)
	}
	return hap.Reply(http.StatusOK).WithData(getModel(id))
}

// handleDeleteModel DELETE /api/models/{id} — 删除模型
func handleDeleteModel(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if _, deny := requireOwnedModel(a, id); deny != nil {
		return deny
	}
	dbop.Exec(cf.DB(), `DELETE FROM models WHERE id=?`, id)
	return hap.Reply(http.StatusOK)
}

// handleToggleModel POST /api/models/{id}/toggle — 切换模型启用状态
func handleToggleModel(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if _, deny := requireOwnedModel(a, id); deny != nil {
		return deny
	}
	dbop.Exec(cf.DB(), `UPDATE models SET is_active=1-is_active, updated=? WHERE id=?`, time.Now().Unix(), id)
	var active int
	row := cf.DB().QueryRow(`SELECT is_active FROM models WHERE id=?`, id)
	if !dbop.Scan(row, &active) {
		return hap.Reply(http.StatusNotFound).WithHelp("模型（id=%v）不存在", id)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"id": id, "active": active})
}
func registerModels() {
	hap.Register(api.New("/api/models").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("scope").WithHelp("scope=mine 时返回管理视图：管理员为全局配置，其他用户仅自己供应商下的全部模型；不传为使用视图（全局 active 裁剪 + 个人）"),
			param.New[int]("all").WithHelp("保留参数（不再区分视图）"),
		).WithActions(requireLogin, handleListModels).WithHelp("列出模型（使用视图：管理员看全局配置，其他用户看全局 active 只读子集 + 自己供应商下的全部模型；scope=mine 为管理视图）"),

		handler.POST().WithParams(
			param.New[int64]("vendor_id").IsRequired().WithHelp("所属供应商 ID（必须是自己的；管理员必须是全局的）"),
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 128).WithHelp("模型名称必须为1-128个字符"),
			).IsRequired().WithHelp("模型名称"),
			param.New[int]("image").WithHelp("是否支持图片输入 0/1"),
			param.New[int]("thinking").WithHelp("是否支持推理 0/1"),
			param.New[int]("context_size").WithCheckers(contextSizeCheck).WithHelp("上下文大小（token 数），0 表示未知"),
			param.New[int]("is_active").WithHelp("是否启用 0/1（默认 1）"),
			param.New[float64]("price_input").WithCheckers(priceCheck).WithHelp("每百万 token 输入价格（元）"),
			param.New[float64]("price_cached").WithCheckers(priceCheck).WithHelp("每百万 token 缓存命中价格（元）"),
			param.New[float64]("price_output").WithCheckers(priceCheck).WithHelp("每百万 token 输出价格（元）"),
			param.New[string]("dialect").WithHelp("参数方言映射（JSON 字符串）"),
		).WithActions(requireLogin, handleCreateModel).WithHelp("创建模型（只能建在自己的供应商下）"),
	))

	hap.Register(api.New("/api/models/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("模型 ID"),
		).WithActions(requireLogin, handleGetModel).WithHelp("获取单个模型（非管理员可读全局 active 行或自己供应商下的任意状态行）"),

		handler.POST().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("模型 ID"),
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 128).WithHelp("模型名称必须为1-128个字符"),
			).WithHelp("模型名称（可选）"),
			param.New[int]("image").WithHelp("支持图片输入 0/1（可选）"),
			param.New[int]("thinking").WithHelp("支持推理 0/1（可选）"),
			param.New[int]("context_size").WithCheckers(contextSizeCheck).WithHelp("上下文大小（token 数），0 表示未知（可选）"),
			param.New[int]("is_active").WithHelp("启用 0/1（可选）"),
			param.New[float64]("price_input").WithCheckers(priceCheck).WithHelp("输入价格（可选）"),
			param.New[float64]("price_cached").WithCheckers(priceCheck).WithHelp("缓存命中价格（可选）"),
			param.New[float64]("price_output").WithCheckers(priceCheck).WithHelp("输出价格（可选）"),
			param.New[string]("dialect").WithHelp("参数方言映射（JSON 字符串，可选）"),
		).WithActions(requireLogin, handleUpdateModel).WithHelp("更新模型（仅能操作自己的模型）"),

		handler.DELETE().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("模型 ID"),
		).WithActions(requireLogin, handleDeleteModel).WithHelp("删除模型（仅能操作自己的模型）"),
	))

	hap.Register(api.New("/api/models/{id}/toggle").WithHandlers(
		handler.POST().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("模型 ID"),
		).WithActions(requireLogin, handleToggleModel).WithHelp("切换模型启用状态（仅能操作自己的模型）"),
	))
}

package serve

import (
	"net/http"
	"strings"
	"time"

	"bty/internal"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/dbop/v2/sqlite"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

func handleGetUser(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	self := getUserByID(uid)
	delete(self, "passwd")
	isAdmin := self.Bool("admin")
	if id := arg.Get[uint64](a, "id"); id > 0 {
		if uid != id && !isAdmin {
			return hap.Reply(http.StatusForbidden).WithHelp("没有权限")
		}
		if user := getUserByID(id); user != nil {
			delete(user, "passwd")
			return hap.Reply(http.StatusOK).WithData(map[string]any{
				"user":     user,
				"work_dir": workDir})
		}
		return hap.Reply(http.StatusNotFound).WithHelp("用户不存在")
	}
	data := map[string]any{"user": self, "work_dir": workDir}
	if isAdmin {
		rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT id,login,name,admin,models,
		    created,updated FROM users ORDER BY id`))
		data["users"] = rows
	}
	return hap.Reply(http.StatusOK).WithData(data)
}

func handleCreateUser(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := arg.Get[string](a, "login")
	name := arg.Get[string](a, "name")
	passwd := arg.Get[string](a, "passwd")
	admin := arg.Get[int](a, "admin")
	if login == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("登录名不能为空")
	}
	if passwd == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("密码不能为空")
	}
	tx, done := dbop.Begin(cf.DB())
	defer done(nil)
	row := tx.QueryRow("SELECT COUNT(*) FROM users WHERE login=?", login)
	var cnt int
	act.Assert(row.Scan(&cnt))
	if cnt > 0 {
		return hap.Reply(http.StatusConflict).WithHelp("用户%s已存在", login)
	}
	passwd = internal.HashPassword(passwd)
	ur := dbop.Record{"login": login, "name": name, "passwd": passwd, "admin": admin}
	uid := sqlite.InsertRow(tx, "users", ur)
	ur["id"] = uid
	delete(ur, "passwd")
	return hap.Reply(http.StatusOK).WithData(map[string]any{"user": ur})
}

func handleUpdateUser(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	self := getUserByID(uid)
	id := arg.Get[uint64](a, "id")
	u := getUserByID(id)
	if u == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("用户（id=%v）不存在", id)
	}
	update := dbop.Record{"id": id}
	if id != uid {
		if !self.Bool("admin") {
			return hap.Reply(http.StatusForbidden).WithHelp("需要管理员权限")
		}
		if a.Has("admin") {
			update["admin"] = arg.Get[int](a, "admin")
		}
	}
	if a.Has("models") {
		models := strings.TrimSpace(arg.Get[string](a, "models"))
		if !validModelIDList(models) {
			return hap.Reply(http.StatusBadRequest).WithHelp(
				"models 必须是模型 id 的 JSON 数组（空值或 all=不限制）")
		}
		update["models"] = models
	}
	if name := arg.Get[string](a, "name"); name != "" {
		update["name"] = name
	}
	var randPasswd string
	if passwd := arg.Get[string](a, "passwd"); passwd != "" {
		if uid == id {
			oldpass := arg.Get[string](a, "oldpass")
			if !internal.VerifyPassword(u.Str("passwd"), oldpass) {
				return hap.Reply(http.StatusForbidden).WithHelp(
					"老密码不匹配（如果忘记密码请联系管理员）")
			}
		} else {
			randPasswd = internal.GenPassword(7)
			passwd = randPasswd
		}
		update["passwd"] = internal.HashPassword(passwd)
	}
	if len(update) > 0 {
		update["updated"] = time.Now().Unix()
		sqlite.UpdateRows(cf.DB(), "users", dbop.Records{update}, []string{"id"})
	}
	ret := hap.Reply(http.StatusOK)
	if len(randPasswd) > 0 {
		ret.WithData(dbop.Record{"password": randPasswd})
	}
	return ret
}

func handleDeleteUser(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[uint64](a, "id")
	if u := getUserByID(id); u != nil {
		if arg.GetContext[uint64](a, "uid") == u.Uint("id") {
			return hap.Reply(http.StatusForbidden).WithHelp("不能删除自己")
		}
		login := u.Str("login")
		tx, done := dbop.Begin(cf.DB())
		defer done(func() { archiveIndexDropUser(login) })
		dbop.Exec(tx, "DELETE FROM users WHERE id=?", id)
	}
	return hap.Reply(http.StatusOK)
}

func registerUser() {
	hap.Register(api.New("/api/user").WithHandlers(
		handler.GET().WithParams(
			param.New[uint64]("id").WithHelp("用户 ID（不传则返回用户本人信息，admin还附加返回所有用户列表）"),
		).WithActions(requireLogin, handleGetUser).WithHelp("获取用户信息或用户列表"),
		handler.POST().WithParams(
			param.New[string]("login").WithCheckers(
				param.TextMatches(`^\w{1,16}$`).WithHelp("登录名仅可包含1-16个字母数字或下划线"),
			).IsRequired().WithHelp("登录名"),
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 32).WithHelp("显示名称必须为1-32个字符"),
			).WithHelp("显示名称"),
			param.New[string]("passwd").IsRequired().WithHelp("密码"),
			param.New[int]("admin").WithCheckers(
				param.ValueIsOneOf(0, 1).WithHelp("0=不是管理员（默认）；1=是管理员"),
			).WithHelp("用户是否为管理员"),
		).WithActions(requireAdmin, handleCreateUser).WithHelp("创建用户"),
	))

	hap.Register(api.New("/api/user/{id}").WithHandlers(
		handler.POST().WithParams(
			param.New[uint64]("id").IsRequired().WithHelp("用户ID"),
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 32).WithHelp("显示名称必须为1-32个字符"),
			).WithHelp("显示名称"),
			param.New[string]("passwd").WithHelp("密码（留空不修改）"),
			param.New[string]("oldpass").WithHelp("老密码（修改时需要提供）"),
			param.New[int]("admin").WithCheckers(
				param.ValueIsOneOf(0, 1).WithHelp("0=不是管理员；1=是管理员"),
			).WithHelp("用户是否为管理员"),
			param.New[string]("models").WithHelp("可用模型 id 的 JSON 数组；空串或 all=不限制"),
		).WithActions(requireLogin, handleUpdateUser).WithHelp("更新用户"),
		handler.DELETE().WithParams(
			param.New[uint64]("id").IsRequired().WithHelp("用户ID"),
		).WithActions(requireAdmin, handleDeleteUser).WithHelp("删除用户"),
	))
}

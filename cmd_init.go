package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os/user"
	"path/filepath"
	"regexp"

	"bty/internal"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/dbop/v2/sqlite"

	"github.com/urfave/cli/v3"
)

// resolveWorkDir 解析 --workdir，缺省为 ~/.local/share/botany。
func resolveWorkDir(cmd *cli.Command) string {
	workDir := cmd.String("workdir")
	if workDir == "" {
		u, err := user.Current()
		act.Assert(err)
		if u.Uid == "0" {
			// root 模式（setup/install/gateway）默认操作 gateway 工作目录，
			// 不能落到 /root 下的 serve 目录。
			workDir = internal.DefaultGatewayWorkdir
		} else {
			workDir = filepath.Join(u.HomeDir, internal.DefaultServeWorkdirRel)
		}
	}
	return workDir
}

// openServeDB 打开 serve 数据库并初始化表结构。
func openServeDB(cmd *cli.Command) *sql.DB {
	return internal.OpenDB(filepath.Join(resolveWorkDir(cmd), "botany.db"), "serve")
}

// 与 /api/user 创建用户的登录名校验保持一致。
var userLoginRe = regexp.MustCompile(`^\w{1,16}$`)

// userInitCmd 是 `bty init <admin>` 的实现：
// 确保该帐号存在且为管理员：不存在则创建，已存在则重置密码并提升为 admin，均打印临时密码。
func userInitCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	login := cmd.StringArg("admin")
	if !userLoginRe.MatchString(login) {
		return errors.New("登录名仅可包含1-16个字母数字或下划线")
	}
	db := openServeDB(cmd)
	defer db.Close()
	passwd := internal.GenPassword(7)
	row := db.QueryRow("SELECT id FROM users WHERE login=?", login)
	var id int64
	switch err := row.Scan(&id); err {
	case nil: // 已存在：重置密码并确保是管理员
		sqlite.UpdateRows(db, "users", dbop.Records{{
			"id":     id,
			"passwd": internal.HashPassword(passwd),
			"admin":  1,
		}}, []string{"id"})
		fmt.Printf("管理员 %s 的密码已重置为：%s\n", login, passwd)
	case sql.ErrNoRows: // 不存在：创建为管理员
		sqlite.InsertRow(db, "users", dbop.Record{
			"login":  login,
			"passwd": internal.HashPassword(passwd),
			"admin":  1,
			"name":   "",
		})
		fmt.Printf("管理员 %s 已创建，临时密码：%s\n", login, passwd)
	default:
		act.Assert(err)
	}
	return nil
}

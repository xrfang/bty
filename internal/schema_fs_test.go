package internal

import (
	"database/sql"
	"io/fs"
	"sort"
	"testing"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	_ "modernc.org/sqlite"
)

// TestSchemaInitGroups 验证不同部署形态只建各自的表（config 总是建）。
func TestSchemaInitGroups(t *testing.T) {
	cases := []struct {
		group  string
		expect []string
		absent []string
	}{
		{"serve",
			[]string{"config", "users", "sessions", "session_paths", "escape_audit",
				"models", "vendors", "token_usage", "chatroom_roles"},
			[]string{"agents"}},
		{"gateway",
			[]string{"config", "agents", "participants", "channels", "channel_members", "channel_messages", "message_mentions"},
			[]string{"users", "sessions", "models"}},
		{"",
			[]string{"config"},
			[]string{"agents", "users", "sessions", "models"}},
	}
	for _, c := range cases {
		t.Run(c.group, func(t *testing.T) {
			db, err := sql.Open("sqlite", ":memory:")
			act.Assert(err)
			defer db.Close()
			act.Assert(dbop.InitTables(db, &schemaFS{group: c.group}))
			for _, tbl := range c.expect {
				assertTable(t, db, tbl, true)
			}
			for _, tbl := range c.absent {
				assertTable(t, db, tbl, false)
			}
		})
	}
}

// assertTable 断言表 tbl 是否存在（want=true 存在，false 不存在）。
func assertTable(t *testing.T, db *sql.DB, tbl string, want bool) {
	t.Helper()
	var n int
	act.Assert(db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&n))
	if (n == 1) != want {
		t.Fatalf("表 %s 存在=%v，期望 %v", tbl, n == 1, want)
	}
}

// TestSchemaInitIdempotent 重复初始化不报错、不丢表（DDL 全为 IF NOT EXISTS）。
func TestSchemaInitIdempotent(t *testing.T) {
	for _, group := range []string{"serve", "gateway", ""} {
		db, err := sql.Open("sqlite", ":memory:")
		act.Assert(err)
		act.Assert(dbop.InitTables(db, &schemaFS{group: group}))
		act.Assert(dbop.InitTables(db, &schemaFS{group: group}))
		db.Close()
	}
}

// TestSchemaFSContents 校验 schemaFS 暴露的文件集合与目录结构一致，
// 防止新增表时漏分组或错分组（serve/gateway 目录漂移）。
func TestSchemaFSContents(t *testing.T) {
	cases := []struct {
		group string
		want  []string
	}{
		{"serve", []string{"config.sql", "device.sql",
			"serve/escape_audit.sql", "serve/models.sql", "serve/notifications.sql", "serve/pref.sql",
			"serve/session_paths.sql", "serve/sessions.sql",
			"serve/skill.sql",
			"serve/token_usage.sql", "serve/users.sql", "serve/vendors.sql",
			"serve/scheduled_tasks.sql", "serve/schedule_exec.sql",
			"serve/chatroom_roles.sql"}},
		{"gateway", []string{"config.sql", "device.sql", "gateway/agents.sql", "gateway/artifacts.sql",
			"gateway/participants.sql", "gateway/channels.sql", "gateway/channel_members.sql", "gateway/channel_messages.sql",
			"gateway/message_mentions.sql"}},
		{"", []string{"config.sql", "device.sql"}},
	}
	for _, c := range cases {
		t.Run(c.group, func(t *testing.T) {
			var got []string
			act.Assert(fs.WalkDir(&schemaFS{group: c.group}, ".", func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() {
					got = append(got, p)
				}
				return nil
			}))
			sort.Strings(got)
			sort.Strings(c.want)
			if len(got) != len(c.want) {
				t.Fatalf("暴露文件=%v，期望 %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("暴露文件=%v，期望 %v", got, c.want)
				}
			}
			// 越权访问其他部署形态的子目录应被拒绝
			forbidden := "serve/users.sql"
			if c.group == "serve" || c.group == "" {
				forbidden = "gateway/agents.sql"
			}
			if _, err := fs.Stat(&schemaFS{group: c.group}, forbidden); err == nil {
				t.Fatalf("不应能访问其他部署形态的表 %s", forbidden)
			}
		})
	}
}

// TestObjectSQLWithComments 内置 DDL 中 CREATE 语句前均有注释行，验证仍能命中。
func TestObjectSQLWithComments(t *testing.T) {
	cases := []struct{ group, kind, name string }{
		{"serve", "table", "pref"},
		{"serve", "table", "config"},
		{"", "table", "config"},
		{"tasks", "table", "tasks"},
	}
	for _, c := range cases {
		var got string
		var err error
		if c.group == "tasks" {
			got, err = TasksObjectSQL(c.kind, c.name)
		} else {
			got, err = ObjectSQL(c.group, c.kind, c.name)
		}
		act.Assert(err)
		if got == "" {
			t.Fatalf("未命中对象 %s %s（group=%s）", c.kind, c.name, c.group)
		}
		if !matchObject(got, c.kind, c.name) {
			t.Fatalf("提取的语句自校验失败：%s %s", c.kind, c.name)
		}
	}
}

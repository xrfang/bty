package internal

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"go.xrfang.cn/dbop/v2"
)

// buildRawDB 直接在 dbPath 处按指定形态建库（不走 OpenDB，模拟已存在的存量库）。
func buildRawDB(t *testing.T, dbPath, group string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := dbop.InitTables(db, &schemaFS{group: group}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenDBRejectsMixedGroup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "botany.db")
	buildRawDB(t, dbPath, "gateway") // 先按 gateway 建库
	// 再混入 serve 形态的表
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbop.InitTables(db, &schemaFS{group: "serve"}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("OpenDB 应当拒绝混合形态库")
		}
		msg, ok := r.(error)
		if !ok || !strings.Contains(msg.Error(), "禁止共享同一 workdir") {
			t.Fatalf("报错文案不符: %v", r)
		}
	}()
	OpenDB(dbPath, "serve")
}

func TestOpenDBAllowsPureServe(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "botany.db")
	buildRawDB(t, dbPath, "serve")
	db := OpenDB(dbPath, "serve")
	db.Close()
}

func TestOpenDBSkipsCheckWithoutGroup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "botany.db")
	buildRawDB(t, dbPath, "gateway")
	db := OpenDB(dbPath, "") // CLI 场景不检测
	db.Close()
}

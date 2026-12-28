package internal

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestCopyLiveDBsToBackup 验证升级前活库一致性副本：VACUUM INTO 必须把尚未
// checkpoint 到主库文件的 WAL 数据也复制进备份，且备份目录不留 -wal/-shm/-journal。
func TestCopyLiveDBsToBackup(t *testing.T) {
	work := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup", "pre-upgrade")
	dbs := []string{"botany.db", "tasks.db"}

	// 造两份活库：WAL 模式、关掉自动 checkpoint，写入数据后保持连接打开，
	// 让数据停留在 WAL 里——若用裸 cp 复制主库文件就会漏掉这些数据。
	var live []*sql.DB
	for _, name := range dbs {
		db, err := sql.Open("sqlite", filepath.Join(work, name))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1) // 保证 PRAGMA 与写入落在同一连接
		live = append(live, db)
		for _, q := range []string{
			"PRAGMA journal_mode=WAL",
			"PRAGMA wal_autocheckpoint=0",
			"CREATE TABLE t (v TEXT)",
			"INSERT INTO t VALUES ('hello-" + name + "')",
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer func() {
		for _, db := range live {
			db.Close()
		}
	}()

	if err := CopyLiveDBsToBackup(work, backup, dbs); err != nil {
		t.Fatal(err)
	}

	for _, name := range dbs {
		target := filepath.Join(backup, name)
		// 副本必须能被只读打开并读到写入的数据（含未 checkpoint 的 WAL 内容）
		db, err := openReadOnly(target)
		if err != nil {
			t.Fatal(err)
		}
		var v string
		if err := db.QueryRow("SELECT v FROM t").Scan(&v); err != nil {
			db.Close()
			t.Fatalf("%s 副本读回失败: %v", name, err)
		}
		if v != "hello-"+name {
			db.Close()
			t.Fatalf("%s 副本数据 = %q, 期望 %q", name, v, "hello-"+name)
		}
		db.Close()

		// 副本旁不得有 -wal/-shm/-journal 残留
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(target + suffix); !os.IsNotExist(err) {
				t.Fatalf("%s%s 不应残留: %v", target, suffix, err)
			}
		}
	}
}

// TestCopyLiveDBsToBackupRejectsBadName 库名白名单必须拒绝路径注入。
func TestCopyLiveDBsToBackupRejectsBadName(t *testing.T) {
	work := t.TempDir()
	backup := filepath.Join(t.TempDir(), "backup")
	for _, bad := range []string{"", "../x.db", "a/b.db", "a\\b.db", "..", "other.db"} {
		if err := CopyLiveDBsToBackup(work, backup, []string{bad}); err == nil {
			t.Fatalf("非法库名 %q 应返回错误", bad)
		}
	}
}

package main

import (
	"context"
	"database/sql"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"bty/internal"
	"bty/task"

	"github.com/urfave/cli/v3"
	_ "modernc.org/sqlite"
)

// captureStdout 捕获 fn 执行期间写入 os.Stdout 的内容
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	fn()
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// captureStderr 捕获 fn 执行期间写入 os.Stderr 的内容
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败: %v", err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()

	fn()
	w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

// newConsistentWorkdir 创建临时 workdir，并按内嵌 schema 初始化 botany.db（group 指定部署形态）与 tasks.db
func newConsistentWorkdir(t *testing.T, group string) string {
	t.Helper()
	dir := t.TempDir()
	db := internal.OpenDB(filepath.Join(dir, "botany.db"), group)
	db.Close()
	ts, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatalf("初始化 tasks.db 失败: %v", err)
	}
	ts.Close()
	return dir
}

// runSchema 通过带全局 --workdir flag 的根命令执行 schema 子命令，返回 stdout 内容
func runSchema(t *testing.T, workdir, target string) string {
	t.Helper()
	app := &cli.Command{
		Flags:    []cli.Flag{&cli.StringFlag{Name: "workdir"}},
		Commands: []*cli.Command{schemaCmd()},
	}
	out := captureStdout(t, func() {
		if err := app.Run(context.Background(), []string{"bty", "--workdir", workdir, "schema", target}); err != nil {
			t.Errorf("%s 不应报错: %v", target, err)
		}
	})
	return out
}

func TestSchemaActionAgent(t *testing.T) {
	dir := newConsistentWorkdir(t, "serve")
	out := runSchema(t, dir, "agent")
	if !strings.Contains(out, "CREATE TABLE") {
		t.Errorf("agent 输出应包含 CREATE TABLE，实际长度 %d", len(out))
	}
	// serve 与 tasks 两套 schema 都应输出，二者 DDL 不同，拼接后应明显长于单套
	if len(out) < 200 {
		t.Errorf("agent 输出过短，可能缺少 serve 或 tasks schema: %d 字节", len(out))
	}
}

func TestSchemaActionGateway(t *testing.T) {
	dir := newConsistentWorkdir(t, "gateway")
	out := runSchema(t, dir, "gateway")
	if !strings.Contains(out, "CREATE TABLE") {
		t.Errorf("gateway 输出应包含 CREATE TABLE，实际长度 %d", len(out))
	}
}

func TestSchemaActionInvalidTarget(t *testing.T) {
	err := schemaCmd().Run(context.Background(), []string{"schema", "foo"})
	if err == nil {
		t.Fatal("非法 target 应返回错误")
	}
	if !strings.Contains(err.Error(), "agent | gateway") {
		t.Errorf("错误信息应提示可选值，实际: %v", err)
	}
}

// checkWorkdirSchema 是 collectSchemaDiffs 的布尔包装：库文件缺失或存在任一差异即不一致。
func checkWorkdirSchema(target, workDir string) bool {
	return len(collectSchemaDiffs(target, workDir, true)) == 0
}

func TestCheckWorkdirSchemaConsistent(t *testing.T) {
	dir := newConsistentWorkdir(t, "serve")
	if !checkWorkdirSchema("agent", dir) {
		t.Error("结构与内嵌 schema 一致的库应返回 true")
	}
	gwDir := newConsistentWorkdir(t, "gateway")
	if !checkWorkdirSchema("gateway", gwDir) {
		t.Error("gateway 比对 botany.db 应返回 true")
	}
}

func TestCheckWorkdirSchemaMissingFile(t *testing.T) {
	dir := t.TempDir()
	var msg string
	var ok bool
	msg = captureStderr(t, func() { ok = checkWorkdirSchema("agent", dir) })
	if ok {
		t.Error("库文件缺失应返回 false")
	}
	if !strings.Contains(msg, "库文件不存在") {
		t.Errorf("stderr 应说明库文件缺失，实际: %s", msg)
	}
}

func TestCheckWorkdirSchemaInconsistent(t *testing.T) {
	dir := t.TempDir()
	// 空库（无任何表）与内嵌 schema 必然不一致
	path := filepath.Join(dir, "botany.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("创建空库失败: %v", err)
	}
	if err := db.Ping(); err != nil {
		t.Fatalf("创建空库文件失败: %v", err)
	}
	db.Close()

	var msg string
	var ok bool
	msg = captureStderr(t, func() { ok = checkWorkdirSchema("gateway", dir) })
	if ok {
		t.Error("空库与内嵌 schema 比对应返回 false")
	}
	if !strings.Contains(msg, "缺失") {
		t.Errorf("stderr 应输出差异明细，实际: %s", msg)
	}
}

// TestCheckWorkdirSchemaReportsExtraObject 真实库中多出的对象必须出现在差异输出里
func TestCheckWorkdirSchemaReportsExtraObject(t *testing.T) {
	dir := newConsistentWorkdir(t, "gateway")
	db, err := sql.Open("sqlite", filepath.Join(dir, "botany.db"))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	if _, err := db.Exec("CREATE TABLE stray (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("建多余表失败: %v", err)
	}
	db.Close()

	var msg string
	var ok bool
	msg = captureStderr(t, func() { ok = checkWorkdirSchema("gateway", dir) })
	if ok {
		t.Error("存在多余表时应返回 false")
	}
	if !strings.Contains(msg, "[table] stray 多余") {
		t.Errorf("stderr 应报告多余表，实际: %s", msg)
	}
}

// TestCheckWorkdirSchemaReportsExtraColumn 真实库中多出的列必须出现在差异输出里
func TestCheckWorkdirSchemaReportsExtraColumn(t *testing.T) {
	dir := newConsistentWorkdir(t, "serve")
	db, err := sql.Open("sqlite", filepath.Join(dir, "botany.db"))
	if err != nil {
		t.Fatalf("打开库失败: %v", err)
	}
	if _, err := db.Exec("ALTER TABLE users ADD COLUMN extra_note TEXT"); err != nil {
		t.Fatalf("加多余列失败: %v", err)
	}
	db.Close()

	var msg string
	var ok bool
	msg = captureStderr(t, func() { ok = checkWorkdirSchema("agent", dir) })
	if ok {
		t.Error("存在多余列时应返回 false")
	}
	if !strings.Contains(msg, "多余列 extra_note") {
		t.Errorf("stderr 应报告多余列，实际: %s", msg)
	}
}

// TestSchemaExitCode 在子进程中验证退出码：有差异时 schemaAction 直接 os.Exit(1)，同进程无法断言
func TestSchemaExitCode(t *testing.T) {
	if dir := os.Getenv("BTY_SCHEMA_TEST_WORKDIR"); dir != "" {
		app := &cli.Command{
			Flags:    []cli.Flag{&cli.StringFlag{Name: "workdir"}},
			Commands: []*cli.Command{schemaCmd()},
		}
		target := os.Getenv("BTY_SCHEMA_TEST_TARGET")
		if err := app.Run(context.Background(), []string{"bty", "--workdir", dir, "schema", target}); err != nil {
			os.Exit(2)
		}
		return
	}

	// runInChild 以当前测试二进制重新执行本用例，返回子进程退出码
	runInChild := func(dir, target string) int {
		child := exec.Command(os.Args[0], "-test.run=TestSchemaExitCode")
		child.Env = append(os.Environ(),
			"BTY_SCHEMA_TEST_WORKDIR="+dir,
			"BTY_SCHEMA_TEST_TARGET="+target)
		err := child.Run()
		if err == nil {
			return 0
		}
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		t.Fatalf("启动子进程失败: %v", err)
		return -1
	}

	if code := runInChild(newConsistentWorkdir(t, "serve"), "agent"); code != 0 {
		t.Errorf("结构一致的 agent 库退出码应为 0，实际 %d", code)
	}
	if code := runInChild(newConsistentWorkdir(t, "gateway"), "gateway"); code != 0 {
		t.Errorf("结构一致的 gateway 库退出码应为 0，实际 %d", code)
	}

	// 空库与内嵌 schema 必然有差异，退出码应为 1
	emptyDir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(emptyDir, "botany.db"))
	if err != nil {
		t.Fatalf("创建空库失败: %v", err)
	}
	if err := db.Ping(); err != nil {
		t.Fatalf("创建空库文件失败: %v", err)
	}
	db.Close()
	if code := runInChild(emptyDir, "gateway"); code != 1 {
		t.Errorf("有差异时退出码应为 1，实际 %d", code)
	}
}

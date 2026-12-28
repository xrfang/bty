package task

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestCreateTask 验证程序化建任务：INSERT 语义与 task_new 一致，
// sync_key 由 BelongKeyFor 派生，空 title/description 报错。
func TestCreateTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	repo := initGitRepo(t, t.TempDir(), "git@example.com:user/repo.git")

	id, err := store.CreateTask(repo, "标题", "描述", "约束", false, false)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if !strings.HasPrefix(id, "task-") {
		t.Fatalf("task id 前缀错误: %q", id)
	}
	got, err := store.getTask(id)
	if err != nil {
		t.Fatalf("getTask: %v", err)
	}
	if got.Title != "标题" || got.Description != "描述" || got.Constraints != "约束" {
		t.Fatalf("字段不匹配: %+v", got)
	}
	if got.Status != StatusPlanning {
		t.Fatalf("初始状态应为 planning, got %q", got.Status)
	}
	if got.SyncKey != "example.com/user/repo#"+gitBranch(t, repo) {
		t.Fatalf("sync_key 派生错误: %q", got.SyncKey)
	}
	if got.Workdir != repo {
		t.Fatalf("workdir 不匹配: %q", got.Workdir)
	}

	// 空 title / description 报错
	if _, err := store.CreateTask(repo, "  ", "d", "", false, false); err == nil {
		t.Fatal("空 title 应报错")
	}
	if _, err := store.CreateTask(repo, "t", "", "", false, false); err == nil {
		t.Fatal("空 description 应报错")
	}
	// 非法 workdir（相对路径）报错
	if _, err := store.CreateTask("relative/path", "t", "d", "", false, false); err == nil {
		t.Fatal("相对路径 workdir 应报错")
	}
}

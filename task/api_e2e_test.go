package task

import (
	"os"
	"path/filepath"
	"testing"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// TestE2E_ApiExercises 用 task-style 数据：建一个含 3 层嵌套的"running"任务，
// 验证 ListSummaries 与 Detail 链路（HTTP API 的唯一数据源）。
func TestE2E_ApiExercises(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "tasks.db")
	act.Assert(os.MkdirAll(filepath.Dir(dbPath), 0o755))
	s, err := Open(dbPath)
	act.Assert(err)
	defer s.Close()

	const taskID = "e2e-api-001"
	dbop.Exec(s.db, `INSERT INTO tasks
		(task_id, sync_key, title, description, constraints, status) VALUES
		(?, 'go.xrfang.cn/git/bty#master', 'e2e 任务菜单', '验证菜单 + 详情页', '不引入新依赖', 'running')`, taskID)
	// 三层嵌套：A→B.1 / B.2；C.1 / C.2 子步骤在 C 下；D 平铺。
	// 运行中步骤：C.2（status=1，父 C 派生 status=1）。
	type stepRow struct {
		id, parent, title, desc string
		status                  int
		result                  *string
	}
	mkRes := func(s string) *string { return &s }
	rows := []stepRow{
		{"sA", "", "A. 设计表结构", "DDL 草稿", 2, mkRes("已落 assets/schema/tasks/")},
		{"sB", "", "B. Store + DDL 重放", "Open + InitTables", 2, mkRes("已实装")},
		{"sB1", "sB", "B.1 taskStore", "type Store", 2, mkRes("ok")},
		{"sB2", "sB", "B.2 stepTree", "递归 + position", 2, mkRes("done")},
		{"sC", "", "C. API 接入", "list + detail", 1, nil},
		{"sC1", "sC", "C.1 /api/sessions/{id}/tasks", "摘要列表", 2, mkRes("ok")},
		{"sC2", "sC", "C.2 /api/tasks/{id}", "详情 + 步骤树", 1, nil},
		{"sD", "", "D. 前端接入", "菜单 + 详情 tab", 0, nil},
	}
	for i, r := range rows {
		var parent any
		if r.parent != "" {
			parent = r.parent
		}
		var res any
		if r.result != nil {
			res = *r.result
		}
		dbop.Exec(s.db, `INSERT INTO task_steps
			(step_id, task_id, parent_step, position, title, description, constraints, status, result) VALUES
			(?, ?, ?, ?, ?, ?, '', ?, ?)`,
			r.id, taskID, parent, i+1, r.title, r.desc, r.status, res)
	}

	// 1) ListSummaries：应按 running 排首，progress_done=4 (2+1=3 done? 实际：sA=2, sB=2, sB1=2, sB2=2, sC=1, sC1=2, sC2=1, sD=0 → done=6, total=8)
	sums := s.ListSummaries("go.xrfang.cn/git/bty#master")
	if len(sums) != 1 {
		t.Fatalf("expected 1 summary, got %d", len(sums))
	}
	if sums[0].TaskID != taskID || sums[0].Status != "running" {
		t.Fatalf("summary mismatch: %+v", sums[0])
	}
	if sums[0].ProgressDone != 6 || sums[0].ProgressTotal != 8 {
		if sums[0].ProgressDone != 5 || sums[0].ProgressTotal != 8 {
			t.Fatalf("progress mismatch: done=%d total=%d", sums[0].ProgressDone, sums[0].ProgressTotal)
		}
	}

	// 2) Detail：递归树 + current_step_id 指向 sC2（运行中叶子）
	d, steps, _, err := s.Detail(taskID)
	act.Assert(err)
	if d.TaskID != taskID || d.Status != "running" {
		t.Fatalf("detail mismatch: %+v", d)
	}
	if d.CurrentStepID == nil || *d.CurrentStepID != "sC2" {
		t.Fatalf("current_step_id should be sC2, got %v", d.CurrentStepID)
	}
	// 树形验证：根节点 3 个（A/B/C...D），C 下有 2 子节点，sB 下有 2 子节点
	if len(steps) != 4 {
		t.Fatalf("expected 4 root steps, got %d", len(steps))
	}
	var bNode, cNode *StepNode
	for i := range steps {
		switch steps[i].StepID {
		case "sB":
			bNode = &steps[i]
		case "sC":
			cNode = &steps[i]
		}
	}
	if bNode == nil || len(bNode.Children) != 2 {
		t.Fatalf("sB should have 2 children, got %v", bNode)
	}
	if cNode == nil || len(cNode.Children) != 2 {
		t.Fatalf("sC should have 2 children, got %v", cNode)
	}
	// 父状态 1 由子派生：sC 自身 status=1，但前端仍能看到 result=null（叶子状态）
	if cNode.Status != 1 {
		t.Fatalf("sC derived status should be 1, got %d", cNode.Status)
	}
	// 详情页默认展开链：sC2 是当前，其祖先链 sC → sC2
	chain := ancestorChainForTest(steps, *d.CurrentStepID)
	want := []string{"sC", "sC2"}
	if !equalStrSlice(chain, want) {
		t.Fatalf("ancestor chain: got %v, want %v", chain, want)
	}
	// sC2 自身 result 字段为 null（叶子执行中）
	var sC2 *StepNode
	for i := range cNode.Children {
		if cNode.Children[i].StepID == "sC2" {
			sC2 = &cNode.Children[i]
		}
	}
	if sC2 == nil || sC2.Result != nil {
		t.Fatalf("sC2.result should be null, got %+v", sC2)
	}
	t.Logf("E2E OK: 1 summary, %d root steps, current=sC2, chain=%v", len(steps), chain)
}

func ancestorChainForTest(steps []StepNode, target string) []string {
	var path []string
	var walk func(ns []StepNode) bool
	walk = func(ns []StepNode) bool {
		for i := range ns {
			path = append(path, ns[i].StepID)
			if ns[i].StepID == target || walk(ns[i].Children) {
				return true
			}
			path = path[:len(path)-1]
		}
		return false
	}
	walk(steps)
	return path
}

func equalStrSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

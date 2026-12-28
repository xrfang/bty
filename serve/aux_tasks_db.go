package serve

import (
	"fmt"
	"path/filepath"

	"bty/internal"
	"bty/task"

	"go.xrfang.cn/act"
)

// tasksStore 是任务拆解机制的存储层（<workdir>/tasks.db，与 botany.db 平级）。
// 独立于主库：终态清理的高频写不污染主库事务；task_* 工具集走本连接。
var tasksStore *task.Store

// initTasksDB 打开（必要时创建）tasks.db 并应用 DDL（幂等）。
// serve 启动时调用一次；setupToolbox 据此挂载 task_* 工具集。
func initTasksDB() {
	s, err := task.Open(filepath.Join(workDir, "tasks.db"))
	act.Assert(err)
	tasksStore = s
}

// assertTasksSchema 启动期结构自检：tasks.db 与当前二进制内置 DDL 不一致即拒绝启动。
// 与主库同一策略——结构对不上就停，不带半套库继续跑。
func assertTasksSchema() error {
	diffs, err := internal.DiffTasksDB(tasksStore.DB())
	if err != nil {
		return fmt.Errorf("tasks.db 结构比对失败: %w", err)
	}
	if len(diffs) > 0 {
		return fmt.Errorf("tasks.db 结构与运行期 DDL 不一致: %s", internal.DiffSummary(diffs))
	}
	return nil
}

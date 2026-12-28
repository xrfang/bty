package serve

import (
	"path/filepath"
	"strings"
	"testing"

	"bty/internal"
)

// TestUpgradeDocPaths 手册里的备份/回退路径必须与程序实际使用的备份目录逐字一致：
// 用户在服务起不来时照着文档抄命令，路径差一个字就是数据丢失。
func TestUpgradeDocPaths(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18941, tmp)
	backup := internal.UpgradeBackupPath(tmp)
	dbs := []string{"botany.db", "tasks.db"}
	doc := buildUpgradeDoc(
		upgradeDocHeader(updVersion{Version: "V99"}, dbs),
		upgradeBackupNote(backup), "", dbs,
		upgradeRollbackSection(backup, filepath.Join(tmp, "bty")))

	want := []string{
		backup,                             // 备份目录
		filepath.Join(backup, "botany.db"), // 两库副本
		filepath.Join(backup, "tasks.db"),  // 两库副本
		filepath.Join(backup, "bty"),       // 旧二进制副本
		filepath.Join(tmp, "botany.db"),    // 回退目标
		filepath.Join(tmp, "tasks.db"),     // 回退目标
		"promote-error.log",                // 换库失败现场
		"<库名>.old 改回主库名",
		"旧库必须以只读方式打开", // 只读打开方式由 LLM 自定
		"typeof()",    // 逐列存储类型校验
		"两份旧库的一致性副本",  // 备份说明：建任务前已生成副本
		"前置条件：备份目录里的库副本在建迁移任务前已生成", // 回退前置条件新文案
	}
	for _, w := range want {
		if !strings.Contains(doc, w) {
			t.Fatalf("手册缺少路径 %q", w)
		}
	}
	if filepath.Dir(backup) != filepath.Join(tmp, "backup") {
		t.Fatalf("备份目录应在 <数据目录>/backup 下，得到 %s", backup)
	}
	// 快照式回滚文档已取消：手册不得再指向 rollback.md
	if strings.Contains(doc, "rollback.md") {
		t.Fatal("手册不应再引用 rollback.md")
	}
}

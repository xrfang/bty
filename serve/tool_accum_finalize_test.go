package serve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Finalize 同回合多次调用应分段累积（不覆盖），且清缓存要覆盖三个 .ctx 文件。
func TestFinalizeMergesSegmentsAndClearsCtxCache(t *testing.T) {
	hist := t.TempDir()
	ctxFiles := []string{"path.ctx", "tree.ctx"}
	for _, name := range ctxFiles {
		if err := os.WriteFile(filepath.Join(hist, name), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	acc := newToolCallAccum(nil, "SYS", hist)
	if err := acc.Finalize("SEG-A"); err != nil {
		t.Fatal(err)
	}
	if err := acc.Finalize("SEG-B"); err != nil {
		t.Fatal(err)
	}
	for _, name := range ctxFiles {
		if _, err := os.Stat(filepath.Join(hist, name)); !os.IsNotExist(err) {
			t.Fatalf("%s 未被清除: %v", name, err)
		}
	}
	pend := acc.TakePendingFinalize()
	if !strings.Contains(pend, "SYS") {
		t.Fatalf("挂起段落缺静态提示词: %q", pend)
	}
	i, j := strings.Index(pend, "SEG-A"), strings.Index(pend, "SEG-B")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("段落未按调用顺序累积: %q", pend)
	}
	if again := acc.TakePendingFinalize(); again != "" {
		t.Fatalf("TakePendingFinalize 未清空: %q", again)
	}
}

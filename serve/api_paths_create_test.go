package serve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 验证 ensureCreateBasename 的 5 个分支：
//   1. 路径已存在          → (false, "")
//   2. 路径不存在 + 父目录在 → (true, "") + 物理创建
//   3. 路径不存在 + 父目录失踪 → (false, 含 "父目录不存在")
//   4. 父路径不是目录      → (false, 含 "不是目录")
//   5. 路径不存在 + 父目录是 file, basename 不存在 → (false, 含 "不是目录") (case 4 同一类)
//
// 确保函数限制"仅允许创建最后一段"，即便后端 canonicalize 已做一些防御。

func TestEnsureCreateBasename(t *testing.T) {
	tmp := t.TempDir()

	// case 1：path 已存在 → 报错（picker "新建" 按钮语义就是新建；已存在让用户改名字）
	existing := filepath.Join(tmp, "exists")
	if err := os.MkdirAll(existing, 0755); err != nil {
		t.Fatal(err)
	}
	ok, msg := ensureCreateBasename(existing)
	if ok {
		t.Fatalf("case1: expected ok=false")
	}
	if !strings.Contains(msg, "已存在") {
		t.Fatalf("case1: 错误信息应含 '已存在'，实际：%q", msg)
	}

	// case 2：path 不存在，父目录存在 → 创建
	case2 := filepath.Join(tmp, "new_subdir")
	ok, msg = ensureCreateBasename(case2)
	if !ok || msg != "" {
		t.Fatalf("case2: expected (true, ''), got (%v, %q)", ok, msg)
	}
	if _, err := os.Stat(case2); err != nil {
		t.Fatalf("case2: 目录未物理创建：%v", err)
	}
	// 清理
	os.Remove(case2)

	// case 3：path 不存在，父目录也不存在
	case3 := filepath.Join(tmp, "ghost", "leaf")
	ok, msg = ensureCreateBasename(case3)
	if ok {
		t.Fatalf("case3: expected ok=false, got true")
	}
	if !strings.Contains(msg, "父目录不存在") {
		t.Fatalf("case3: 错误信息应含 '父目录不存在'，实际：%q", msg)
	}

	// case 4：父路径是文件，不是目录
	case4Parent := filepath.Join(tmp, "not_a_dir")
	if err := os.WriteFile(case4Parent, []byte("file"), 0644); err != nil {
		t.Fatal(err)
	}
	case4 := filepath.Join(case4Parent, "leaf")
	ok, msg = ensureCreateBasename(case4)
	if ok {
		t.Fatalf("case4: expected ok=false")
	}
	if !strings.Contains(msg, "不是目录") {
		t.Fatalf("case4: 错误信息应含 '不是目录'，实际：%q", msg)
	}
}

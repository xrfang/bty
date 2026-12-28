package serve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateTaskWorkdir task_new 的 workdir 校验：fs_root 为空恒放行；
// 非空时仅放行根目录及其子目录，越界与解析失败一律拒绝（fail-closed）。
func TestValidateTaskWorkdir(t *testing.T) {
	env := setupTraversalEnv(t)
	root := filepath.Join(env.tmp, "root")
	inside := filepath.Join(root, "proj")
	outside := filepath.Join(env.tmp, "other")
	for _, d := range []string{root, inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// fs_root 为空：不限制
	t.Cleanup(func() { setFsRoot(t, "") })
	setFsRoot(t, "")
	if err := validateTaskWorkdir(outside); err != nil {
		t.Fatalf("fs_root 为空应放行: %v", err)
	}

	setFsRoot(t, root)
	if err := validateTaskWorkdir(root); err != nil {
		t.Fatalf("根目录本身应放行: %v", err)
	}
	if err := validateTaskWorkdir(inside); err != nil {
		t.Fatalf("子目录应放行: %v", err)
	}
	if err := validateTaskWorkdir(outside); err == nil ||
		!strings.Contains(err.Error(), "路径超出允许的根目录范围") {
		t.Fatalf("越界路径应拒绝: %v", err)
	}
	if err := validateTaskWorkdir(filepath.Join(root, "no-such-dir")); err == nil {
		t.Fatal("workdir 不存在应拒绝")
	}

	// fs_root 解析失败：fail-closed
	setFsRoot(t, filepath.Join(env.tmp, "no-such-root"))
	if err := validateTaskWorkdir(inside); err == nil ||
		!strings.Contains(err.Error(), "路径超出允许的根目录范围") {
		t.Fatalf("fs_root 解析失败应 fail-closed 拒绝: %v", err)
	}
}

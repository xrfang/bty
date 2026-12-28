package serve

import (
	"slices"
	"testing"

	"go.xrfang.cn/sandbox"
)

// TestNewSandboxConfig_EnvDir 验证 bty 不再显式设置 EnvDir，
// 交由 sandbox 默认值（basename ".env"，解析到 HOME 下）处理。
//
// 端到端语义由 sandbox 包自身的 environ_test.go 保证；此处只验证
// bty 这一侧的接线（Config 构造）不再覆盖默认值。
func TestNewSandboxConfig_EnvDir(t *testing.T) {
	paths := sessionPaths{
		Home:    "/workdir",
		Sandbox: "/sandbox-home",
	}
	cfg := newSandboxConfig(paths)

	if cfg.EnvDir != "" {
		t.Errorf("EnvDir = %q, want empty (sandbox default)", cfg.EnvDir)
	}
}

// TestNewSandboxConfig_ExistingFieldsSanity 验证现有字段未受 EnvDir 改动影响。
func TestNewSandboxConfig_ExistingFieldsSanity(t *testing.T) {
	paths := sessionPaths{
		Home:    "/workdir",
		Sandbox: "/sandbox-home",
	}
	cfg := newSandboxConfig(paths)
	// Environ 仍然存在且包含 PATH
	if len(cfg.Environ) == 0 {
		t.Fatal("Environ should not be empty")
	}
	foundPath := slices.Contains(cfg.Environ, "PATH=/root/bin:/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin")
	if !foundPath {
		t.Errorf("expected PATH in Environ, got %v", cfg.Environ)
	}

	// HomeDir / WorkDir / TempDir 应与 paths 一致
	if cfg.HomeDir != paths.Sandbox {
		t.Errorf("HomeDir = %q, want %q", cfg.HomeDir, paths.Sandbox)
	}
	if cfg.WorkDir != paths.Home {
		t.Errorf("WorkDir = %q, want %q", cfg.WorkDir, paths.Home)
	}
	wantTemp := paths.Sandbox + "/tmp"
	if cfg.TempDir != wantTemp {
		t.Errorf("TempDir = %q, want %q", cfg.TempDir, wantTemp)
	}

	// 关键：cfg 必须是非 nil 且类型正确（编译期已保证，这里再加一个运行时检查）
	var _ *sandbox.Config = cfg
}

// TestNewSandboxConfig_ExtraRO 验证 variadic extraRO 路径被注入 cfg.RoPaths：
// 这是 sandbox.ro_paths 配置项在 bty 这一侧接线的最终落点——setupToolbox 把
// sandboxRoPaths() 的返回值展开传入，paths 全部进 RoPaths 后沙箱按 RO bind。
func TestNewSandboxConfig_ExtraRO(t *testing.T) {
	paths := sessionPaths{
		Home:    "/workdir",
		Sandbox: "/sandbox-home",
	}
	cfg := newSandboxConfig(paths, "/etc/extra1", "/etc/extra2")
	list := cfg.RoPaths.List()
	for _, want := range []string{"/etc/extra1", "/etc/extra2"} {
		if !slices.Contains(list, want) {
			t.Errorf("RoPaths missing %q; got %v", want, list)
		}
	}
}

func TestNewSandboxConfig_GlobalSkillsReadOnly(t *testing.T) {
	paths := sessionPaths{
		Home:    "/workdir",
		Sandbox: "/sandbox-home",
	}
	cfg := newSandboxConfig(paths)
	root := skillsRoot()
	if !slices.Contains(cfg.RoPaths.List(), root) {
		t.Errorf("RoPaths missing global skills root %q; got %v", root, cfg.RoPaths.List())
	}
	if slices.Contains(cfg.RoxPaths.List(), root) {
		t.Errorf("global skills root %q must not be executable", root)
	}
}

// TestNewSandboxConfig_SystemRootsExecutable 验证系统二进制目录位于 RoxPaths，
// 否则 Landlock 会拒绝 exec shell。
func TestNewSandboxConfig_SystemRootsExecutable(t *testing.T) {
	paths := sessionPaths{Home: "/workdir", Sandbox: "/sandbox-home"}
	cfg := newSandboxConfig(paths)
	for _, want := range []string{"/usr", "/bin", "/lib", "/lib64"} {
		if !slices.Contains(cfg.RoxPaths.List(), want) {
			t.Errorf("RoxPaths missing %q; got %v", want, cfg.RoxPaths.List())
		}
		if slices.Contains(cfg.RoPaths.List(), want) {
			t.Errorf("system root %q must not be in RoPaths", want)
		}
	}
}

// TestNewSandboxConfig_NoExtraRO 验证不传 extraRO 时 cfg.RoPaths 不会自动注入
// 用户路径：行为收敛到「仅 paths.RO + 内置 RoxPaths 等默认白名单」。同时
// 验证旧版本硬编码的 TeX Live / dpkg 路径已彻底从默认白名单中移除——这条断言
// 是文档化的"已不再为 pandoc + xelatex 站台"合同。
func TestNewSandboxConfig_NoExtraRO(t *testing.T) {
	paths := sessionPaths{
		Home:    "/workdir",
		Sandbox: "/sandbox-home",
	}
	cfg := newSandboxConfig(paths)
	list := cfg.RoPaths.List()
	for _, unwanted := range []string{"/etc/extra1", "/etc/extra2", "/etc/texmf", "/var/lib/texmf", "/etc/dpkg"} {
		if slices.Contains(list, unwanted) {
			t.Errorf("RoPaths unexpectedly contains %q; got %v", unwanted, list)
		}
	}
}

package serve

import (
	"errors"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// installTestSystem 返回一个固定系统指纹，避免单测依赖宿主环境。
func installTestSystem() recSystem {
	return recSystem{
		DistroID: "ubuntu", DistroIDLike: "debian", DistroVersion: "24.04",
		PrettyName: "Ubuntu 24.04 LTS", Manager: "apt",
		PythonPath: "/usr/bin/python3", PythonPrefix: "/usr", PythonVersion: "3.12.3",
	}
}

// installTestItems 返回两个固定条目。
func installTestItems() []recItem {
	return []recItem{
		{ID: "pandoc", Name: "pandoc", Desc: "文档格式转换"},
		{ID: "python3-numpy", Name: "python3-numpy", Desc: "数值计算的基础库"},
	}
}

// seedInstallTestModels 种两个全局可用模型，返回 uid（不需要 users 行，查询只用 owner 排序）。
func seedInstallTestModels(t *testing.T) uint64 {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO vendors (name, base_url, api_key, charge_by)
		SELECT 'vendor-inst', 'https://x.example', 'k', 'token'
		WHERE NOT EXISTS (SELECT 1 FROM vendors WHERE name='vendor-inst')`)
	for _, name := range []string{"model-a", "model-b"} {
		dbop.Exec(cf.DB(), `INSERT INTO models (vendor_id, name)
			SELECT v.id, ? FROM vendors v
			WHERE v.name='vendor-inst' AND NOT EXISTS
			  (SELECT 1 FROM models m JOIN vendors v2 ON v2.id=m.vendor_id
			   WHERE v2.name='vendor-inst' AND m.name=?)`, name, name)
	}
	return 42
}

// stubInstallCmdCall 替换模型调用实现，测试结束自动还原。
func stubInstallCmdCall(t *testing.T, fn func(m *modelInfo, def *SystemTaskDef, prompt string) (string, error)) {
	t.Helper()
	prev := installCmdCall
	installCmdCall = fn
	t.Cleanup(func() { installCmdCall = prev })
}

func TestValidateInstallCmd(t *testing.T) {
	good := []struct{ cmd, manager string }{
		{"sudo apt install -y pandoc libreoffice", "apt"},
		{"sudo apt-get install -y pandoc", "apt"},
		{"sudo dnf install -y python3-numpy python3-pandas", "dnf"},
		{"sudo dnf install -y -y ffmpeg", "dnf"},
		{"sudo apt install -y pandoc", ""},
		{"  sudo apt install -y fonts-noto-cjk  ", "apt"},
	}
	for _, c := range good {
		if err := validateInstallCmd(c.cmd, c.manager); err != nil {
			t.Errorf("应通过：%q (manager=%s)，got %v", c.cmd, c.manager, err)
		}
	}
	bad := []struct{ cmd, manager, why string }{
		{"", "apt", "空命令"},
		{"sudo apt install -y pandoc\nsudo apt install -y jq", "apt", "多行"},
		{"sudo apt install -y pandoc | tee /tmp/x", "apt", "管道"},
		{"sudo apt install -y pandoc && sudo apt install -y jq", "apt", "&& 串联"},
		{"sudo apt install -y pandoc; rm -rf /", "apt", "分号"},
		{"sudo apt install -y pa$ndoc", "apt", "非法字符"},
		{"sudo apt install -y 'pandoc'", "apt", "引号"},
		{"sudo dnf install -y pandoc", "apt", "管理器不匹配"},
		{"apt install -y pandoc", "apt", "缺 sudo"},
		{"sudo apt install pandoc", "apt", "缺 -y"},
		{"sudo apt install -y", "apt", "没有包名"},
		{"sudo apt remove -y pandoc", "apt", "不是 install"},
	}
	for _, c := range bad {
		if err := validateInstallCmd(c.cmd, c.manager); err == nil {
			t.Errorf("应拒绝（%s）：%q (manager=%s)", c.why, c.cmd, c.manager)
		}
	}
}

func TestInstallCmdCacheHit(t *testing.T) {
	loadConfig(18971, t.TempDir())
	resetInstallCmdCache()
	t.Cleanup(resetInstallCmdCache)
	uid := seedInstallTestModels(t)

	calls := 0
	stubInstallCmdCall(t, func(m *modelInfo, def *SystemTaskDef, prompt string) (string, error) {
		calls++
		return "sudo apt install -y pandoc python3-numpy", nil
	})
	sys := installTestSystem()
	items := installTestItems()
	req := installCmdRequest{Items: []string{"pandoc", "python3-numpy"}, Vendor: "vendor-inst", Model: "model-a"}

	first := generateInstallCmd(uid, sys, items, req)
	if first.Error != "" || first.Cached {
		t.Fatalf("首次应生成成功且未命中缓存，got %+v", first)
	}
	if first.Command != "sudo apt install -y pandoc python3-numpy" {
		t.Fatalf("命令不符：%q", first.Command)
	}
	if len(first.Items) != 2 || first.Items[0] != "pandoc" || first.Items[1] != "python3-numpy" {
		t.Fatalf("包名列表不符：%v", first.Items)
	}
	if first.Model != "model-a" {
		t.Fatalf("应记录命中的模型，got %q", first.Model)
	}

	second := generateInstallCmd(uid, sys, items, req)
	if !second.Cached {
		t.Fatalf("第二次应命中缓存：%+v", second)
	}
	if second.Command != first.Command {
		t.Fatalf("缓存命令不一致：%q vs %q", second.Command, first.Command)
	}
	if calls != 1 {
		t.Fatalf("命中缓存不应再调模型，calls=%d", calls)
	}
}

func TestGenerateInstallCmdFallback(t *testing.T) {
	loadConfig(18972, t.TempDir())
	resetInstallCmdCache()
	t.Cleanup(resetInstallCmdCache)
	uid := seedInstallTestModels(t)

	var tried []string
	stubInstallCmdCall(t, func(m *modelInfo, def *SystemTaskDef, prompt string) (string, error) {
		tried = append(tried, m.Model)
		if m.Model == "model-a" {
			return "", errors.New("上游 401")
		}
		return "sudo apt install -y pandoc python3-numpy", nil
	})
	res := generateInstallCmd(uid, installTestSystem(), installTestItems(),
		installCmdRequest{Items: []string{"pandoc", "python3-numpy"}, Vendor: "vendor-inst", Model: "model-a"})
	if res.Error != "" {
		t.Fatalf("退避后应成功，got error=%q", res.Error)
	}
	if res.Model != "model-b" {
		t.Fatalf("应退避到 model-b，got %q（tried=%v）", res.Model, tried)
	}
	if len(tried) != 2 || tried[0] != "model-a" || tried[1] != "model-b" {
		t.Fatalf("调用顺序不符：%v", tried)
	}
	if len(res.Manual) != 0 {
		t.Fatalf("成功时不应返回手动清单：%v", res.Manual)
	}
}

func TestGenerateInstallCmdAllFailManual(t *testing.T) {
	loadConfig(18973, t.TempDir())
	resetInstallCmdCache()
	t.Cleanup(resetInstallCmdCache)
	uid := seedInstallTestModels(t)

	// 所有模型都返回不合规命令（含管道），校验必须拦住并走降级。
	stubInstallCmdCall(t, func(m *modelInfo, def *SystemTaskDef, prompt string) (string, error) {
		return "sudo apt install -y pandoc | tee /tmp/x", nil
	})
	res := generateInstallCmd(uid, installTestSystem(), installTestItems(),
		installCmdRequest{Items: []string{"pandoc", "python3-numpy"}, Vendor: "vendor-inst", Model: "model-a"})
	if res.Command != "" {
		t.Fatalf("校验不通过不应返回命令：%q", res.Command)
	}
	if res.Error == "" {
		t.Fatal("降级应带失败原因")
	}
	if len(res.Manual) != 2 || res.Manual[0] != "pandoc" || res.Manual[1] != "python3-numpy" {
		t.Fatalf("降级应返回手动物品清单：%v", res.Manual)
	}
	// 失败不缓存：换个可用的模型桩后，同一输入应能重新生成。
	key := installCmdCacheKey(installTestSystem(), installTestItems())
	installCmdCache.mu.Lock()
	_, cached := installCmdCache.m[key]
	installCmdCache.mu.Unlock()
	if cached {
		t.Fatal("失败结果不应进缓存")
	}
}

func TestGenerateInstallCmdErrorTruncated(t *testing.T) {
	loadConfig(18974, t.TempDir())
	resetInstallCmdCache()
	t.Cleanup(resetInstallCmdCache)
	uid := seedInstallTestModels(t)

	long := strings.Repeat("错", 400)
	stubInstallCmdCall(t, func(m *modelInfo, def *SystemTaskDef, prompt string) (string, error) {
		return "", errors.New(long)
	})
	res := generateInstallCmd(uid, installTestSystem(), installTestItems(), installCmdRequest{})
	if n := len([]rune(res.Error)); n == 0 || n > installCmdErrMax {
		t.Fatalf("失败原因应非空且截断到 %d rune，got %d", installCmdErrMax, n)
	}
}

func TestGenerateInstallCmdNoItems(t *testing.T) {
	res := generateInstallCmd(1, installTestSystem(), nil, installCmdRequest{})
	if res.Error == "" || res.Command != "" {
		t.Fatalf("空清单应直接降级：%+v", res)
	}
}

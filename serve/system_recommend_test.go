package serve

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestRecGroupsCatalog 校验推荐目录的结构完整性。
func TestRecGroupsCatalog(t *testing.T) {
	if len(recGroups) != 5 {
		t.Fatalf("want 5 个套餐, got %d", len(recGroups))
	}
	seen := map[string]string{}
	for _, g := range recGroups {
		if g.Key == "" || g.Name == "" || g.Desc == "" {
			t.Errorf("套餐字段不完整: %+v", g)
		}
		if len(g.Items) == 0 {
			t.Errorf("套餐 %s 没有条目", g.Key)
			continue
		}
		must, optional := g.counts()
		if must == 0 {
			t.Errorf("套餐 %s 没有推荐条目", g.Key)
		}
		if must+optional != len(g.Items) {
			t.Errorf("套餐 %s 计数不一致: %d+%d != %d", g.Key, must, optional, len(g.Items))
		}
		if ct := g.countText(); !strings.Contains(ct, "项必装") {
			t.Errorf("套餐 %s countText 异常: %q", g.Key, ct)
		} else if optional > 0 && !strings.Contains(ct, "项可选") {
			t.Errorf("套餐 %s countText 缺可选计数: %q", g.Key, ct)
		}
		for _, it := range g.Items {
			if it.ID == "" || it.Name == "" || it.Desc == "" {
				t.Errorf("条目字段不完整: %+v", it)
			}
			if prev, dup := seen[it.ID]; dup {
				t.Errorf("条目 ID 重复: %s（%s 与 %s）", it.ID, prev, g.Key)
			}
			seen[it.ID] = g.Key
			// 每个条目都必须有已装探测途径
			_, isPy := recPyModules[it.ID]
			_, isCmd := recCmds[it.ID]
			if !isPy && !isCmd && it.ID != "fonts-noto-cjk" {
				t.Errorf("条目 %s 没有已装探测途径", it.ID)
			}
		}
	}
	// 探测表里不能有目录之外的孤儿条目
	for id := range recCmds {
		if _, ok := seen[id]; !ok {
			t.Errorf("recCmds 里的 %s 不在目录中", id)
		}
	}
	for id := range recPyModules {
		if _, ok := seen[id]; !ok {
			t.Errorf("recPyModules 里的 %s 不在目录中", id)
		}
	}
}

// TestRecCatalogCopies 校验 recCatalog 返回副本且填上了已装标记。
func TestRecCatalogCopies(t *testing.T) {
	before := recGroups[0].Items[0].Installed
	got := recCatalog()
	if len(got) != len(recGroups) {
		t.Fatalf("want %d 组, got %d", len(recGroups), len(got))
	}
	for _, g := range got {
		for _, it := range g.Items {
			if it.Installed != recInstalled(it.ID) {
				t.Errorf("%s 的 installed 与探测结果不一致", it.ID)
			}
		}
	}
	got[0].Items[0].Installed = !before
	if recGroups[0].Items[0].Installed != before {
		t.Fatal("recCatalog 改动了静态目录")
	}
}

// TestRecInstalledUnknown 未知条目（不存在的命令）判为未安装。
func TestRecInstalledUnknown(t *testing.T) {
	for _, id := range []string{"", "no-such-binary-xyz", "python3-no-such-module"} {
		if recInstalled(id) {
			t.Errorf("recInstalled(%q) 应为 false", id)
		}
	}
}

// TestDetectSystem 校验系统指纹探测（读不到 os-release 时允许发行版字段为空）。
func TestDetectSystem(t *testing.T) {
	sys := detectSystem()
	t.Logf("system: %+v", sys)
	if sys.Manager == "" {
		t.Error("未探测到包管理器")
	}
	if rel := readOSRelease(); rel["ID"] != "" && sys.DistroID == "" {
		t.Errorf("os-release 有 ID=%q，但 DistroID 为空", rel["ID"])
	}
	if _, err := exec.LookPath("python3"); err == nil {
		if sys.PythonPath == "" || sys.PythonVersion == "" || sys.PythonPrefix == "" {
			t.Errorf("python3 存在但指纹不全: %+v", sys)
		}
	}
}

// TestParseOSRelease 校验 os-release 解析（剥引号、忽略注释与空行）。
func TestParseOSRelease(t *testing.T) {
	const src = `# comment

NAME="Ubuntu"
ID=ubuntu
ID_LIKE='debian'
VERSION_ID="26.10"
PRETTY_NAME="Ubuntu 26.10"
NOEQUALS
`
	kv := parseOSRelease(strings.NewReader(src))
	want := map[string]string{
		"NAME":        "Ubuntu",
		"ID":          "ubuntu",
		"ID_LIKE":     "debian",
		"VERSION_ID":  "26.10",
		"PRETTY_NAME": "Ubuntu 26.10",
	}
	for k, v := range want {
		if kv[k] != v {
			t.Errorf("kv[%s] = %q, want %q", k, kv[k], v)
		}
	}
	if _, ok := kv["NOEQUALS"]; ok {
		t.Error("无等号的行不应入表")
	}
	if len(kv) != len(want) {
		t.Errorf("条目数 %d, want %d", len(kv), len(want))
	}
}

// TestRecPyScript 校验生成的探测脚本是合法 Python（无 python3 时跳过）。
func TestRecPyScript(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("无 python3")
	}
	script := recPyScript()
	if !strings.Contains(script, "importlib.import_module") {
		t.Fatalf("脚本内容异常: %s", script)
	}
	cmd := exec.Command("python3", "-c", script)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("探测脚本执行失败: %v\n%s", err, out)
	}
	// 脚本输出只应是目录里的 python3-* 条目 ID
	set := recPyInstalledSet()
	for id := range set {
		if _, ok := recPyModules[id]; !ok {
			t.Errorf("探测结果里有未知条目 %q", id)
		}
	}
}

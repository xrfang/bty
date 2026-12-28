package serve

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// recItem 是推荐清单里的一个可选软件。
type recItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Desc        string `json:"desc"`
	Recommended bool   `json:"recommended"`
	Installed   bool   `json:"installed"`
}

// recGroup 是一个套餐分组（顺序即界面展示顺序）。
type recGroup struct {
	Key   string    `json:"key"`
	Name  string    `json:"name"`
	Desc  string    `json:"desc"`
	Items []recItem `json:"items"`
}

// recGroups 是推荐目录的静态定义：条目 ID 即系统包名。
var recGroups = []recGroup{
	{Key: "doc", Name: "文档处理", Desc: "Word、Excel、PDF、网页之间互相转，导出的中文和图表不出乱码", Items: []recItem{
		{ID: "pandoc", Name: "pandoc", Desc: "文档格式转换：Markdown、Word、网页、幻灯片之间互转", Recommended: true},
		{ID: "libreoffice", Name: "libreoffice", Desc: "把 Word / Excel / PPT 导出成 PDF，也能打开这些文件", Recommended: true},
		{ID: "poppler-utils", Name: "poppler-utils", Desc: "从 PDF 里提取文字、把 PDF 页面转成图片", Recommended: true},
		{ID: "fonts-noto-cjk", Name: "fonts-noto-cjk", Desc: "中文字体，否则导出的 PDF 和图表里中文会变成方块", Recommended: true},
		{ID: "texlive-xetex", Name: "texlive-xetex", Desc: "专业排版用的 LaTeX 引擎（写论文、书籍级排版，体积较大）"},
		{ID: "python3-docx", Name: "python3-docx", Desc: "用脚本批量生成 Word 文档"},
	}},
	{Key: "data", Name: "数据分析", Desc: "读表格、做统计、画图表，不用你自己写代码", Items: []recItem{
		{ID: "python3-numpy", Name: "python3-numpy", Desc: "数值计算的基础库（矩阵、数组、科学计算）", Recommended: true},
		{ID: "python3-pandas", Name: "python3-pandas", Desc: "表格处理：读 CSV / Excel，筛选、分组、统计", Recommended: true},
		{ID: "python3-openpyxl", Name: "python3-openpyxl", Desc: "读写 Excel 的 .xlsx 文件", Recommended: true},
		{ID: "python3-matplotlib", Name: "python3-matplotlib", Desc: "画图表：折线图、柱状图、饼图等"},
		{ID: "python3-bs4", Name: "python3-bs4", Desc: "解析网页内容，抓取网页数据用"},
		{ID: "python3-lxml", Name: "python3-lxml", Desc: "解析网页 / XML 的高速引擎（配合上面的抓取用）"},
	}},
	{Key: "av", Name: "音视频", Desc: "视频转格式、剪片段、抽音轨、截图里认字", Items: []recItem{
		{ID: "ffmpeg", Name: "ffmpeg", Desc: "音视频万能工具：转格式、剪片段、抽音轨、按秒抽图", Recommended: true},
		{ID: "imagemagick", Name: "imagemagick", Desc: "图片批处理：转格式、缩放、拼图、加水印"},
		{ID: "tesseract-ocr", Name: "tesseract-ocr", Desc: "从图片或截图里认出文字（OCR）"},
	}},
	{Key: "dev", Name: "开发基础", Desc: "下载网页、解压缩包、管代码版本、看数据库", Items: []recItem{
		{ID: "git", Name: "git", Desc: "代码版本管理，保存/回退每次修改", Recommended: true},
		{ID: "curl", Name: "curl", Desc: "在命令行里下载网页、调用接口", Recommended: true},
		{ID: "jq", Name: "jq", Desc: "筛选和整理 JSON 数据的命令行工具", Recommended: true},
		{ID: "unzip", Name: "unzip", Desc: "解压 .zip 压缩包", Recommended: true},
		{ID: "nodejs", Name: "nodejs", Desc: "运行 JavaScript 的环境（前端工程常用）", Recommended: true},
		{ID: "sqlite3", Name: "sqlite3", Desc: "命令行查看和修改 SQLite 数据库", Recommended: true},
	}},
	{Key: "3d", Name: "3D 渲染", Desc: "三维建模与渲染出图", Items: []recItem{
		{ID: "blender", Name: "blender", Desc: "三维建模、动画与渲染出图", Recommended: true},
	}},
}

// counts 统计套餐里必装与可选的条目数。
func (g recGroup) counts() (must, optional int) {
	for _, it := range g.Items {
		if it.Recommended {
			must++
		} else {
			optional++
		}
	}
	return must, optional
}

// countText 是套餐卡底部的人话计数（如 4 项必装 + 2 项可选）。
func (g recGroup) countText() string {
	must, optional := g.counts()
	if optional == 0 {
		return fmt.Sprintf("%d 项必装", must)
	}
	return fmt.Sprintf("%d 项必装 + %d 项可选", must, optional)
}

// recCmds 是命令类条目对应的可执行文件名（多数与包名同名，少数不同）。
var recCmds = map[string]string{
	"pandoc":        "pandoc",
	"libreoffice":   "soffice",
	"poppler-utils": "pdftotext",
	"texlive-xetex": "xelatex",
	"ffmpeg":        "ffmpeg",
	"imagemagick":   "convert",
	"tesseract-ocr": "tesseract",
	"git":           "git",
	"curl":          "curl",
	"jq":            "jq",
	"unzip":         "unzip",
	"nodejs":        "node",
	"sqlite3":       "sqlite3",
	"blender":       "blender",
}

// recPyOrder 固定 python3-* 条目的探测顺序（脚本生成与结果解析都按它来）。
var recPyOrder = []string{
	"python3-numpy", "python3-pandas", "python3-openpyxl",
	"python3-matplotlib", "python3-bs4", "python3-lxml", "python3-docx",
}

// recPyModules 是 python3-* 条目对应的 import 模块名。
var recPyModules = map[string]string{
	"python3-numpy":      "numpy",
	"python3-pandas":     "pandas",
	"python3-openpyxl":   "openpyxl",
	"python3-matplotlib": "matplotlib",
	"python3-bs4":        "bs4",
	"python3-lxml":       "lxml",
	"python3-docx":       "docx",
}

// recProbeTimeout 是单次探测命令的超时。
const recProbeTimeout = 8 * time.Second

// recRun 跑一个短命令取标准输出；超时或非零退出都算失败。
func recRun(d time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// recPyScript 生成一次跑完所有 python3-* 条目 import 探测的脚本，输出成功导入的条目 ID。
func recPyScript() string {
	var b strings.Builder
	b.WriteString("import importlib\n")
	for _, id := range recPyOrder {
		// 单空格缩进在 Python 里合法，避免脚本里出现多层制表符
		fmt.Fprintf(&b, "try:\n importlib.import_module(%q)\n print(%q)\nexcept Exception:\n pass\n",
			recPyModules[id], id)
	}
	return b.String()
}

var (
	recPyOnce sync.Once
	recPySet  map[string]bool
)

// recPyInstalledSet 返回已装 python3-* 条目集合，整个进程只探测一次。
func recPyInstalledSet() map[string]bool {
	recPyOnce.Do(func() {
		recPySet = make(map[string]bool, len(recPyOrder))
		out, err := recRun(recProbeTimeout, "python3", "-c", recPyScript())
		if err != nil {
			return
		}
		for line := range strings.SplitSeq(out, "\n") {
			if id := strings.TrimSpace(line); id != "" {
				recPySet[id] = true
			}
		}
	})
	return recPySet
}

// recHasCJKFont 判断本机是否有中文字体（fc-list :lang=zh 有输出即算有）。
func recHasCJKFont() bool {
	if _, err := exec.LookPath("fc-list"); err != nil {
		return false
	}
	out, err := recRun(recProbeTimeout, "fc-list", ":lang=zh")
	return err == nil && strings.TrimSpace(out) != ""
}

// recInstalled 判断某个条目对应的软件是否已装在本机。
func recInstalled(id string) bool {
	if _, ok := recPyModules[id]; ok {
		return recPyInstalledSet()[id]
	}
	if id == "fonts-noto-cjk" {
		return recHasCJKFont()
	}
	bin, ok := recCmds[id]
	if !ok {
		return false
	}
	_, err := exec.LookPath(bin)
	return err == nil
}

// recCatalog 返回带已装探测结果的推荐目录（返回副本，不改静态定义）。
func recCatalog() []recGroup {
	groups := make([]recGroup, 0, len(recGroups))
	for _, g := range recGroups {
		g.Items = append([]recItem(nil), g.Items...)
		for i := range g.Items {
			g.Items[i].Installed = recInstalled(g.Items[i].ID)
		}
		groups = append(groups, g)
	}
	return groups
}

// recSystem 是生成安装命令所依据的当前系统指纹。
type recSystem struct {
	DistroID      string `json:"distro_id"`
	DistroIDLike  string `json:"distro_id_like"`
	DistroVersion string `json:"distro_version"`
	PrettyName    string `json:"pretty_name"`
	Manager       string `json:"manager"`
	PythonPath    string `json:"python_path"`
	PythonPrefix  string `json:"python_prefix"`
	PythonVersion string `json:"python_version"`
	HasPip        bool   `json:"has_pip"`
}

// recOSReleasePaths 是 os-release 的候选路径。
var recOSReleasePaths = []string{"/etc/os-release", "/usr/lib/os-release"}

// recManagers 是包管理器探测顺序：对外名称 → 可执行文件名。
var recManagers = []struct{ name, bin string }{
	{"apt", "apt-get"},
	{"dnf", "dnf"},
	{"yum", "yum"},
	{"pacman", "pacman"},
	{"zypper", "zypper"},
	{"apk", "apk"},
}

// detectPkgManager 按顺序探测本机包管理器，都没有则返回空串。
func detectPkgManager() string {
	for _, m := range recManagers {
		if _, err := exec.LookPath(m.bin); err == nil {
			return m.name
		}
	}
	return ""
}

// readOSRelease 读取 os-release 的键值（引号已剥掉），读不到返回空表。
func readOSRelease() map[string]string {
	for _, p := range recOSReleasePaths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		kv := parseOSRelease(f)
		f.Close()
		return kv
	}
	return map[string]string{}
}

// parseOSRelease 解析 KEY=VALUE 形式的 os-release 内容。
func parseOSRelease(r io.Reader) map[string]string {
	kv := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kv[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(val), `"'`)
	}
	return kv
}

// detectSystem 探测当前系统指纹：发行版、包管理器、python 环境。
func detectSystem() recSystem {
	rel := readOSRelease()
	sys := recSystem{
		DistroID:      rel["ID"],
		DistroIDLike:  rel["ID_LIKE"],
		DistroVersion: rel["VERSION_ID"],
		PrettyName:    rel["PRETTY_NAME"],
		Manager:       detectPkgManager(),
	}
	p, err := exec.LookPath("python3")
	if err != nil {
		return sys
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	sys.PythonPath = p
	// 前缀与版本号一次调用取回，避免多 fork 一次 python3
	out, err := recRun(recProbeTimeout, p, "-c",
		`import sys;print(sys.prefix);print(".".join(map(str,sys.version_info[:3])))`)
	if err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 0 {
			sys.PythonPrefix = strings.TrimSpace(lines[0])
		}
		if len(lines) > 1 {
			sys.PythonVersion = strings.TrimSpace(lines[1])
		}
	}
	if _, err := recRun(recProbeTimeout, p, "-m", "pip", "--version"); err == nil {
		sys.HasPip = true
	}
	return sys
}

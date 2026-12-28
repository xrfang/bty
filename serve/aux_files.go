package serve

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// ========== 常量 ==========

// diff 输出大小上限（防恶意 / 异常 ref 拉爆内存；超出后返 too_large=true，前端降级到信息卡）。
const diffMaxBytes = 1 * 1024 * 1024

// 文件预览的体积上限（图片 5MB / 文本 1MB；超出强制走"信息卡片"）。
const (
	imageMaxBytes = 5 * 1024 * 1024
	textMaxBytes  = 1 * 1024 * 1024
)

// ========== 类型 ==========

// DiffType 是 diff 的语义分类。
type DiffType string

const (
	DiffUntracked DiffType = "untracked"
	DiffDeleted   DiffType = "deleted"
	DiffModified  DiffType = "modified"
)

// DiffStatusKind 是文件在 git 视角下的"展示状态"。
type DiffStatusKind string

const (
	DiffStatusNone      DiffStatusKind = ""
	DiffStatusUnstaged  DiffStatusKind = "unstaged"  // 工作区修改
	DiffStatusStaged    DiffStatusKind = "staged"    // 已 git add
	DiffStatusUntracked DiffStatusKind = "untracked" // 未纳入 git 管控
)

// ========== 扩展名/文件名分类表 ==========

// 浏览器可直接 inline 显示的图片扩展名（小写，含点）。
var imageExts = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".avif": "image/avif",
	".ico":  "image/x-icon",
}

// 源代码扩展名 → Prism 语言名（小写，含点）。与 components/FilePreview.tsx 严格对齐。
// 删除某一扩展名后，对应文件会经 plainExts / classifyByContent 兜底降级为 plain 或 unsupported（前端无高亮）。
// 这是有意为之的"明确不要就降级"策略，不是 bug。
var sourceExts = map[string]string{
	// bash
	".sh": "bash", ".bash": "bash", ".zsh": "bash",
	// c / cpp
	".c": "c", ".h": "c",
	".cpp": "cpp", ".cc": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp",
	// css
	".css": "css",
	// go
	".go": "go",
	// java
	".java": "java",
	// javascript / jsx / typescript / tsx
	".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".jsx": "jsx",
	".ts":  "typescript", ".tsx": "tsx",
	// json
	".json": "json", ".jsonc": "json",
	// kotlin
	".kt": "kotlin", ".kts": "kotlin",
	// lua
	".lua": "lua",
	// markup (HTML / XML / Vue / Svelte)
	".html": "markup", ".htm": "markup",
	".xml": "markup",
	".vue": "markup", ".svelte": "markup",
	// makefile
	".mk": "makefile", ".mak": "makefile",
	// pascal
	".pas": "pascal", ".pp": "pascal",
	// python
	".py": "python",
	// sql
	".sql": "sql",
	// yaml
	".yaml": "yaml", ".yml": "yaml",
}

// 源代码 basename → Prism 语言名（小写，不含路径）。用于扩展名缺失的常见构建/部署文件。
// 与前端 FilePreview.tsx 的 ALIASES 表一一对应。
var sourceNames = map[string]string{
	"makefile":     "makefile",
	"gnumakefile":  "makefile",
	"makefile.am":  "makefile",
	"makefile.in":  "makefile",
	"makefile.mak": "makefile",
	"procfile":     "yaml", // Procfile 内容是 YAML 风格
	"go.mod":       "go-module",
	"go.sum":       "go-module",
}

var csvExts = map[string]struct{}{
	".csv": {},
	".tsv": {},
}

var markdownExts = map[string]struct{}{
	".md": {}, ".markdown": {}, ".mdown": {}, ".mkd": {},
}

var plainExts = map[string]struct{}{
	".txt": {}, ".log": {}, ".env": {},
	".gitignore": {}, ".dockerignore": {}, ".editorconfig": {}, ".gitattributes": {},
}

// ========== git 相关 helpers ==========

// findGitRoot 从 startDir 向上逐级找 .git（含 .git 文件——worktree/submodule）。
func findGitRoot(startDir string) string {
	dir := startDir
	for {
		p := filepath.Join(dir, ".git")
		if _, err := os.Stat(p); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// classifyDiffType 用 `git status --porcelain -- <rel>` 判定 diff 类别。
func classifyDiffType(gitRoot, relToGit string) DiffType {
	cmd := exec.Command("git", "-C", gitRoot, "status", "--porcelain", "--", relToGit)
	out, err := cmd.Output()
	if err != nil {
		return DiffModified
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return DiffModified
	}
	if len(line) < 2 {
		return DiffModified
	}
	x, y := line[0], line[1]
	switch {
	case x == '?' && y == '?':
		return DiffUntracked
	case x == ' ' && y == ' ':
		return DiffModified
	case y == 'D' || x == 'D' && y == ' ':
		return DiffDeleted
	case x == 'A':
		return DiffUntracked
	default:
		return DiffModified
	}
}

// runGitDiff 执行 `git diff <base> -- <rel>` 并返回 stdout。
func runGitDiff(gitRoot, base, relToGit string, diffType DiffType, useStaged bool) (string, error) {
	if diffType == DiffUntracked && !useStaged {
		cmd := exec.Command("git", "-C", gitRoot, "diff", "--no-index", "--no-color", "--", "/dev/null", relToGit)
		out, err := cmd.Output()
		if err != nil {
			if len(out) > 0 {
				return string(out), nil
			}
			return "", fmt.Errorf("git diff (untracked): %v", err)
		}
		return string(out), nil
	}
	var cmd *exec.Cmd
	switch {
	case useStaged:
		cmd = exec.Command("git", "-C", gitRoot, "diff", "--cached", "--no-color", "--", relToGit)
	case base != "":
		cmd = exec.Command("git", "-C", gitRoot, "diff", "--no-color", base, "--", relToGit)
	default:
		cmd = exec.Command("git", "-C", gitRoot, "diff", "--no-color", "--", relToGit)
	}
	out, err := cmd.Output()
	if err != nil {
		var stderr strings.Builder
		if ee, ok := err.(*exec.ExitError); ok {
			stderr.Write(ee.Stderr)
		}
		return "", fmt.Errorf("git diff 失败: %s", stderr.String())
	}
	return string(out), nil
}

// classifyPorcelain 把 `git status --porcelain` 的两字符 XY 转换为展示用状态。
// y == '?' 表示文件未纳入 git（即 `git status` 的 `??` 标记），单独作为 untracked 走橙色显示；
// 否则 y != ' ' 为工作区修改（含 M/MM/A/A 等所有非问号 unstaged 情形）。
func classifyPorcelain(x, y byte) DiffStatusKind {
	if y == '?' {
		return DiffStatusUntracked
	}
	if y != ' ' {
		return DiffStatusUnstaged
	}
	if x != ' ' {
		return DiffStatusStaged
	}
	return DiffStatusNone
}

// scanGitStatus 对 gitRoot 跑 `git status --porcelain -z`，返回 map[relpath]DiffStatusKind。
//
// 选用 `-z` 的关键原因：默认 --porcelain（v1）会对含特殊字符的路径做 C 风格八进制转义 + 双引号包裹。
//
// 转义后的 key 与 os.ReadDir 给出的原始 UTF-8 名字不一致，导致含中文 / 日文 / emoji 等
// 路径的目录条目在 aggregateDirStatus 里永远前缀不命中，目录项 git_status 始终为空、
// 前端不染色。`-z` 用 NUL 分隔、文件名原样输出（无引号、无转义），UTF-8 字节序列与
// filepath.Rel 出来的 dirRel 完全一致，聚合恢复正常。
//
// `-z` 模式下重命名被拆成两个 NUL token：第一个是 "XY dest"，第二个是裸的 "source"
// （无 XY 前缀）。我们只关心 dest（当前文件系统存在的名字），所以直接跳过裸 token。
func scanGitStatus(gitRoot string) map[string]DiffStatusKind {
	cmd := exec.Command("git", "-C", gitRoot, "status", "--porcelain", "--untracked-files=all", "-z")
	out, err := cmd.Output()
	if err != nil {
		return map[string]DiffStatusKind{}
	}
	res := make(map[string]DiffStatusKind)
	for tok := range strings.SplitSeq(string(out), "\x00") {
		if len(tok) < 4 {
			continue // 末尾尾随 NUL 产生的空 token，以及任何长度不足的垃圾行
		}
		// 不是 "XY " 格式 → 重命名的 source 裸 token，跳过
		if tok[2] != ' ' {
			continue
		}
		x, y := tok[0], tok[1]
		if x == 'S' || y == 'S' || (x == 'U' && y == 'U') || (x == 'A' && y == 'A') {
			continue
		}
		res[tok[3:]] = classifyPorcelain(x, y)
	}
	return res
}

// ========== 文件分类 helpers ==========

// classifyByExt 根据扩展名判定预览 kind。
func classifyByExt(ext string) (kind, textType, language, mime string) {
	ext = strings.ToLower(ext)
	if m, ok := imageExts[ext]; ok {
		return "image", "", "", m
	}
	if lang, ok := sourceExts[ext]; ok {
		return "text", "source", lang, ""
	}
	if _, ok := csvExts[ext]; ok {
		lang := "csv"
		mime := "text/csv; charset=utf-8"
		if ext == ".tsv" {
			lang = "tsv"
			mime = "text/tab-separated-values; charset=utf-8"
		}
		return "text", "csv", lang, mime
	}
	if _, ok := markdownExts[ext]; ok {
		return "text", "markdown", "", ""
	}
	if _, ok := plainExts[ext]; ok {
		return "text", "plain", "", ""
	}
	return "unsupported", "", "", ""
}

// classifyByName 对扩展名为空但 basename 有约定语义的文件做兜底（Makefile/Dockerfile 等）。
func classifyByName(name string) (kind, textType, language, mime string) {
	name = strings.ToLower(name)
	if lang, ok := sourceNames[name]; ok {
		return "text", "source", lang, ""
	}
	return "unsupported", "", "", ""
}

// classifyByContent 对扩展名 + basename 都未命中的文件做内容嗅探（http.DetectContentType）。
func classifyByContent(fp string) (kind, textType, language, mime string) {
	f, err := os.Open(fp)
	if err != nil {
		return "unsupported", "", "", ""
	}
	defer f.Close()
	var buf [512]byte
	n, _ := io.ReadFull(f, buf[:])
	if n == 0 {
		return "text", "plain", "", "text/plain; charset=utf-8"
	}
	detected := http.DetectContentType(buf[:n])
	switch detected {
	case "application/json":
		return "text", "source", "json", detected
	}
	if strings.HasPrefix(detected, "application/xml") || strings.HasPrefix(detected, "text/xml") {
		return "text", "source", "markup", detected
	}
	if strings.HasPrefix(detected, "text/html") {
		return "text", "source", "markup", detected
	}
	if strings.HasPrefix(detected, "text/") {
		return "text", "plain", "", detected
	}
	return "unsupported", "", "", ""
}

// isLikelyUTF8 简化版 utf-8 校验：拒绝 NUL 字节（绝大多数文本不应含 NUL；二进制必含）。
func isLikelyUTF8(buf []byte) bool {
	return !slices.Contains(buf, 0)
}

// canonicalizeAny 把 path 规范化到绝对、物理、可读的形式（不要求是目录）。
// 与 canonicalizePath 区别：不强制 IsDir（单文件预览需处理 regular file）。
// 错误码：400 用户输入非法，404 文件不存在。
func canonicalizeAny(path string) (string, hap.ReplySpec) {
	if path == "" {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径不能为空")
	}
	path = filepath.Clean(path)
	fp, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", hap.Reply(http.StatusNotFound).WithHelp("文件不存在")
	}
	if !filepath.IsAbs(fp) {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径必须是绝对路径")
	}
	if isProhibited(fp) {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("不允许该路径")
	}
	if _, err := os.Stat(fp); err != nil {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径不存在")
	}
	return fp, nil
}

// resolveFileForServe 解析并校验单文件预览/下载请求的物理路径。
// 返回 cleaned 后的绝对路径或 HAP 错误回复。
func resolveFileForServe(a *arg.Args) (string, hap.ReplySpec) {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return "", hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	pid := arg.Get[int64](a, "pid")
	relpath := arg.Get[string](a, "relpath")

	rootPath, errRep := resolveDrawerRoot(uid, sid, pid)
	if errRep != nil {
		return "", errRep
	}
	full := filepath.Join(rootPath, relpath)
	fp, errRep2 := canonicalizeAny(full)
	if errRep2 != nil {
		return "", errRep2
	}
	if fp != rootPath && !strings.HasPrefix(fp, rootPath+string(filepath.Separator)) {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}

	st, err := os.Stat(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return "", hap.Reply(http.StatusNotFound).WithHelp("文件不存在")
		}
		return "", hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}
	if !st.Mode().IsRegular() {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("不是常规文件")
	}
	return fp, nil
}

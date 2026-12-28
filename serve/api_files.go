package serve

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleGetFileDiff GET /api/files/{sid}/diff?pid=X&relpath=Y&base=HEAD
//
// 返回单个文件相对指定 git ref 的 unified diff。
//
// 安全约束：
//   - pid 必须属于 sid（防越权）
//   - 文件必须在 pid 子树内（防 ../）
//   - 找到 .git 根后必须仍在 pid 子树内或等于 pid 子树（防 .git 路径逃逸）
//   - git 命令走数组化参数 exec.Command，不走 shell（防命令注入）
//
// 参数：
//   - base  ：任意 git ref（HEAD / HEAD~3 / commit hash / branch）。仅在 staged=false 且显式提供时生效。
//   - staged：=true 时返回 "index vs HEAD"，=false（默认）时返回 "worktree vs index"。
//
// 不做 ref 存在性校验——git 自己会报错，我们把 stderr 透出给前端。
func handleGetFileDiff(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	pid := arg.Get[int64](a, "pid")
	relpath := arg.Get[string](a, "relpath")
	base := arg.Get[string](a, "base")
	useStaged := arg.Get[string](a, "staged") == "true"
	rootPath, errRep := resolveDrawerRoot(uid, sid, pid)
	if errRep != nil {
		return errRep
	}
	if isProhibited(rootPath) {
		return hap.Reply(http.StatusBadRequest).WithHelp("不允许该工作目录")
	}

	full := filepath.Join(rootPath, relpath)
	parent := filepath.Dir(full)
	parentReal, errRep2 := canonicalizeAny(parent)
	if errRep2 != nil {
		return errRep2
	}
	if parentReal != rootPath && !strings.HasPrefix(parentReal, rootPath+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}

	fp := filepath.Clean(full)
	if !filepath.IsAbs(fp) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径必须是绝对路径")
	}
	if isProhibited(fp) {
		return hap.Reply(http.StatusBadRequest).WithHelp("不允许该路径")
	}
	if fp != rootPath && !strings.HasPrefix(fp, rootPath+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}

	gitRoot := findGitRoot(parentReal)
	if gitRoot == "" {
		return hap.Reply(http.StatusNotFound).WithHelp("该文件不在 git 仓库内")
	}
	if gitRoot != rootPath && !strings.HasPrefix(gitRoot, rootPath+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}

	relToGit, err := filepath.Rel(gitRoot, fp)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}
	diffType := classifyDiffType(gitRoot, relToGit)
	stdout, err := runGitDiff(gitRoot, base, relToGit, diffType, useStaged)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}
	binary := strings.Contains(stdout, "Binary files")
	tooLarge := len(stdout) > diffMaxBytes
	content := stdout
	if tooLarge {
		content = ""
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"path":      fp,
		"git_root":  gitRoot,
		"base":      base,
		"diff_type": string(diffType),
		"content":   content,
		"binary":    binary,
		"too_large": tooLarge,
		"size":      len(stdout),
	})
}

// handleGetFileDiffStatus GET /api/files/{sid}/diff-status?pid=X&relpath=Y
//
// 返回单个文件的 diff "展示意图"（是否有 diff + 应走哪种语义 + diff 类型）。
// 不返回 diff 内容（避免大文件浪费带宽）。
func handleGetFileDiffStatus(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	pid := arg.Get[int64](a, "pid")
	relpath := arg.Get[string](a, "relpath")
	rootPath, errRep := resolveDrawerRoot(uid, sid, pid)
	if errRep != nil {
		return errRep
	}
	if isProhibited(rootPath) {
		return hap.Reply(http.StatusBadRequest).WithHelp("不允许该工作目录")
	}

	full := filepath.Join(rootPath, relpath)
	parent := filepath.Dir(full)
	parentReal, errRep2 := canonicalizeAny(parent)
	if errRep2 != nil {
		return errRep2
	}
	if parentReal != rootPath && !strings.HasPrefix(parentReal, rootPath+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}

	gitRoot := findGitRoot(parentReal)
	if gitRoot == "" {
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"path":      filepath.Clean(full),
			"has_diff":  false,
			"staged":    false,
			"diff_type": "none",
		})
	}
	if gitRoot != rootPath && !strings.HasPrefix(gitRoot, rootPath+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}
	relToGit, err := filepath.Rel(gitRoot, filepath.Clean(full))
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	statuses := scanGitStatus(gitRoot)
	status, ok := statuses[relToGit]
	if !ok || status == DiffStatusNone {
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"path":      filepath.Clean(full),
			"has_diff":  false,
			"staged":    false,
			"diff_type": "none",
		})
	}
	diffType := string(classifyDiffType(gitRoot, relToGit))
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"path":      filepath.Clean(full),
		"has_diff":  true,
		"staged":    status == DiffStatusStaged,
		"diff_type": diffType,
	})
}

// handleGetFile GET /api/files/{sid}/file?pid=X&relpath=Y — 返回文件元信息（JSON），按 kind 限制内容返回。
func handleGetFile(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	fp, errRep := resolveFileForServe(a)
	if errRep != nil {
		return errRep
	}

	st, err := os.Stat(fp)
	if err != nil {
		if os.IsNotExist(err) {
			return hap.Reply(http.StatusNotFound).WithHelp("文件不存在")
		}
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	size := st.Size()
	updated := st.ModTime().Unix()
	name := filepath.Base(fp)
	ext := filepath.Ext(fp)

	resp := map[string]any{
		"path":    fp,
		"name":    name,
		"size":    size,
		"updated": updated,
	}
	kind, textType, language, mime := classifyByExt(ext)
	if kind == "unsupported" {
		kind, textType, language, mime = classifyByName(name)
	}
	if kind == "unsupported" {
		kind, textType, language, mime = classifyByContent(fp)
	}
	resp["kind"] = kind
	resp["text_type"] = textType
	resp["language"] = language
	resp["mime"] = mime
	resp["content"] = ""
	resp["reason"] = ""

	switch kind {
	case "unsupported":
		return hap.Reply(http.StatusOK).WithData(resp)
	case "image":
		if size > imageMaxBytes {
			resp["reason"] = "too-large"
			return hap.Reply(http.StatusOK).WithData(resp)
		}
		buf, err := os.ReadFile(fp)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		resp["content"] = base64.StdEncoding.EncodeToString(buf)
		return hap.Reply(http.StatusOK).WithData(resp)
	case "text":
		if size > textMaxBytes {
			resp["reason"] = "too-large"
			return hap.Reply(http.StatusOK).WithData(resp)
		}
		buf, err := os.ReadFile(fp)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		if !isLikelyUTF8(buf) {
			resp["kind"] = "unsupported"
			resp["text_type"] = ""
			resp["language"] = ""
			resp["content"] = ""
			return hap.Reply(http.StatusOK).WithData(resp)
		}
		resp["content"] = string(buf)
		return hap.Reply(http.StatusOK).WithData(resp)
	}
	return hap.Reply(http.StatusOK).WithData(resp)
}

// handleGetFileRaw GET /api/files/{sid}/file/raw?pid=X&relpath=Y — 返回文件原始字节（流式传输，不限大小）。
func handleGetFileRaw(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	fp, errRep := resolveFileForServe(a)
	if errRep != nil {
		return errRep
	}
	http.ServeFile(w, r, fp)
	return nil
}

func registerFiles() {
	hap.Register(api.New("/api/files/{sid}/diff").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("pid").IsRequired().WithHelp("抽屉条目 ID"),
			param.New[string]("relpath").WithHelp("相对 pid 根的子路径"),
			param.New[string]("base").WithHelp("git ref（默认 HEAD；仅 staged=false 时生效）"),
			param.New[string]("staged").WithHelp("=true 返回 index vs HEAD；=false 返回 worktree vs index（默认 false）"),
		).WithActions(requireLogin, handleGetFileDiff).WithHelp("取单个文件的 unified diff（按 staged 参数切语义）"),
	))

	hap.Register(api.New("/api/files/{sid}/diff-status").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("pid").IsRequired().WithHelp("抽屉条目 ID"),
			param.New[string]("relpath").WithHelp("相对 pid 根的子路径"),
		).WithActions(requireLogin, handleGetFileDiffStatus).WithHelp("取单个文件的 diff 状态（是否有 diff + 应走 staged 还是 unstaged）"),
	))

	hap.Register(api.New("/api/files/{sid}/file").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("pid").IsRequired().WithHelp("抽屉条目 ID"),
			param.New[string]("relpath").WithHelp("相对 pid 根的子路径（默认空=pid 自己）"),
		).WithActions(requireLogin, handleGetFile).WithHelp("预览单个文件元信息（JSON：path/size/updated/kind）"),
	))

	hap.Register(api.New("/api/files/{sid}/file/raw").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("pid").IsRequired().WithHelp("抽屉条目 ID"),
			param.New[string]("relpath").WithHelp("相对 pid 根的子路径（默认空=pid 自己）"),
		).WithRawReply().WithActions(requireLogin, handleGetFileRaw).WithHelp("预览单个文件原始字节（Content-Type=mime，供 <img>/<iframe> 使用）"),
	))
}

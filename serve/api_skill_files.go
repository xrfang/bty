package serve

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// resolveSkillFile 校验 skill 名称与附件相对路径，返回绝对路径。
// filepath.Join 会中和绝对路径，Clean+前缀校验拦截 ../ 穿越。
func resolveSkillFile(scope, name, rel string) (string, any) {
	if !skillNameRe.MatchString(name) {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("非法 skill 名称 %q", name)
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "..") {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}
	base := skillBodyDir(scope, name)
	p := filepath.Clean(filepath.Join(base, rel))
	if !strings.HasPrefix(p, base+string(os.PathSeparator)) {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
	}
	return p, nil
}

// isTextFile UTF-8 有效且不含 NUL 视为文本。
func isTextFile(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

// handleGetSkillFile GET /api/skills/{name}/files/{path...} - 读附件内容（仅文本）。
func handleGetSkillFile(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	p, bad := resolveSkillFile(scope, arg.Get[string](a, "name"), arg.Get[string](a, "path"))
	if bad != nil {
		return bad
	}
	fi, err := os.Stat(p)
	if err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("文件不存在")
	}
	if fi.IsDir() {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径指向目录")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("读取失败：%v", err)
	}
	if !isTextFile(data) {
		return hap.Reply(http.StatusBadRequest).WithHelp("二进制文件不支持在线查看/编辑")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"content": string(data)})
}

// handlePutSkillFile PUT /api/skills/{name}/files/{path...} - 创建或覆盖文本附件。
// body 为 JSON object {"content": "..."}，父目录不存在时自动创建。
func handlePutSkillFile(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	p, bad := resolveSkillFile(scope, arg.Get[string](a, "name"), arg.Get[string](a, "path"))
	if bad != nil {
		return bad
	}
	fi, err := os.Stat(p)
	if err == nil && fi.IsDir() {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径指向目录")
	}
	content := arg.Get[string](a, "content")
	// JSON 字符串解码后必为合法 UTF-8，唯一二进制风险是 NUL 字符。
	if strings.ContainsRune(content, 0) {
		return hap.Reply(http.StatusBadRequest).WithHelp("仅支持写入文本内容")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("创建目录失败：%v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("写入失败：%v", err)
	}
	return hap.Reply(http.StatusOK)
}

// handleUploadSkillFile POST /api/skills/{name}/files?path=... - multipart 上传单个附件。
func handleUploadSkillFile(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	p, bad := resolveSkillFile(scope, arg.Get[string](a, "name"), arg.Get[string](a, "path"))
	if bad != nil {
		return bad
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("缺少 multipart 文件字段 file")
	}
	defer f.Close()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("创建目录失败：%v", err)
	}
	out, err := os.Create(p)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("创建文件失败：%v", err)
	}
	defer out.Close()
	if _, err := io.Copy(out, f); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("写入失败：%v", err)
	}
	return hap.Reply(http.StatusOK)
}

// handleDeleteSkillFile DELETE /api/skills/{name}/files/{path...} - 删除文件或空目录，
// 并连带清理向上逐级变空的父目录，直到 skill 根目录（根目录本身保留）。
func handleDeleteSkillFile(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	p, bad := resolveSkillFile(scope, arg.Get[string](a, "name"), arg.Get[string](a, "path"))
	if bad != nil {
		return bad
	}
	if _, err := os.Stat(p); err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("文件不存在")
	}
	if err := os.Remove(p); err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("删除失败（目录非空？）：%v", err)
	}
	// 目标已删除：向上逐级删除变空的父目录。删除非空目录报错，
	// 该错误只是“到此为止”的信号而非失败，直接结束上溯。
	base := skillBodyDir(scope, arg.Get[string](a, "name"))
	for dir := filepath.Dir(p); dir != base && strings.HasPrefix(dir, base+string(os.PathSeparator)); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			break
		}
	}
	return hap.Reply(http.StatusOK)
}

func registerSkillFiles() {
	scopeParam := param.New[string]("scope").WithHelp("项目分区（workdir 绝对路径）；缺省为全局分区")
	pathParam := param.New[string]("path").IsRequired().WithHelp("skill 内相对路径，可含子目录")
	hap.Register(api.New("/api/skills/{name}/files").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			pathParam,
			scopeParam,
		).WithActions(requireSkillWrite, handleUploadSkillFile).WithHelp("上传 skill 附件（multipart 字段 file）"),
	))
	hap.Register(api.New("/api/skills/{name}/files/{path...}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			pathParam,
			scopeParam,
		).WithActions(requireLogin, handleGetSkillFile).WithHelp("读取 skill 附件内容（仅文本）"),
		handler.New("PUT").WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			pathParam,
			scopeParam,
			param.New[string]("content").WithHelp("文件文本内容（JSON body）"),
		).WithActions(requireSkillWrite, handlePutSkillFile).WithHelp("创建或覆盖 skill 附件内容（JSON body: {\"content\":...}）"),
		handler.DELETE().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			pathParam,
			scopeParam,
		).WithActions(requireSkillWrite, handleDeleteSkillFile).WithHelp("删除 skill 附件（文件或目录），并清理向上变空的父目录"),
	))
}

package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// exportStamp 生成导出文件名的时间戳段（YYYYMMDD-HHmmss）。
func exportStamp() string {
	return time.Now().Format("20060102-150405")
}

// serveExportZip 将 zip 字节流以附件形式写回客户端。
// Content-Disposition 在返回 RawReply 前直接写入 w.Header()：
// hap Raw 模式 Emit 只覆盖 Content-Type 等少数头，已设置的 header 会保留。
func serveExportZip(w http.ResponseWriter, kind string, zipBytes []byte) any {
	filename := fmt.Sprintf("bty-export-%s-%s.zip", kind, exportStamp())
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	return hap.RawReply(http.StatusOK).WithData(zipBytes).WithMimeType("application/zip")
}

// handleExportPrefs POST /api/prefs/export - 将指定 pref 条目打包为 zip 下载。
func handleExportPrefs(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	// JSON body 下 names 数组的每个元素会被 hap 存为独立参数值，直接取字符串切片
	names := arg.Gets[string](a, "names")
	for _, n := range names {
		if !skillNameRe.MatchString(strings.TrimSpace(n)) {
			return hap.Reply(http.StatusBadRequest).WithHelp("pref 名称 %q 不合法（须为 kebab-case）", n)
		}
	}
	zipBytes, err := buildPrefsZip(prefLogin(a), names)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("%v", err)
	}
	return serveExportZip(w, "prefs", zipBytes)
}

// handleExportSkills POST /api/skills/export - 将指定 skill 条目打包为 zip 下载。
// names 为 JSON 数组字符串，每项 {"name": "...", "scope": "..."}；scope 为空表示全局。
func handleExportSkills(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	// JSON body 中对象数组无法映射为 url.Values，hap 会将原始 JSON 文本作为单个字符串值传入
	var raw []struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if s := arg.Get[string](a, "names"); s != "" {
		if err := json.Unmarshal([]byte(s), &raw); err != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("names 参数不是合法的 JSON 数组: %v", err)
		}
	}
	entries := make([]skillExportEntry, 0, len(raw))
	for _, it := range raw {
		name := strings.TrimSpace(it.Name)
		if !skillNameRe.MatchString(name) {
			return hap.Reply(http.StatusBadRequest).WithHelp("skill 名称 %q 不合法（须为 kebab-case）", it.Name)
		}
		entries = append(entries, skillExportEntry{Name: name, Scope: strings.TrimSpace(it.Scope)})
	}
	zipBytes, err := buildSkillsZip(entries)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("%v", err)
	}
	return serveExportZip(w, "skills", zipBytes)
}

func registerExport() {
	hap.Register(api.New("/api/prefs/export").WithHandlers(
		handler.POST().WithParams(
			param.New[int]("uid").WithCheckers(uidCheck).WithHelp("用户 id；0 = 全局行"),
			param.New[string]("names").IsRequired().WithHelp(`JSON 字符串数组，如 '["behavior-rules"]'`),
		).WithRawReply().WithActions(requireSelfOrAdmin, handleExportPrefs).WithHelp("导出指定偏好为 zip（attachment 下载）"),
	))
	hap.Register(api.New("/api/skills/export").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("names").IsRequired().WithHelp(`JSON 数组字符串，每项 {"name":"...","scope":"..."}；scope 空=全局`),
		).WithRawReply().WithActions(requireLogin, handleExportSkills).WithHelp("导出指定技能为 zip（attachment 下载）"),
	))
}

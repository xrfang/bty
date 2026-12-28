package serve

import (
	"net/http"
	"os"
	"regexp"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// skillNameRe 校验 skill/pref 名称：字母开头，仅含小写字母/数字/连字符，
// 长度 3~64，末字符不能是连字符，且不允许连续连字符。名称与目录名一致，
// 必须可安全用作路径段。
var skillNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}[a-z0-9]$`)

// resolveScope 解析可选的 scope 查询参数：缺省为全局分区；
// 非空时必须是真实存在的目录（项目 workdir）。
func resolveScope(a *arg.Args) (string, any) {
	scope := strings.TrimSpace(arg.Get[string](a, "scope"))
	if scope == "" {
		return "", nil
	}
	fi, err := os.Stat(scope)
	if err != nil || !fi.IsDir() {
		return "", hap.Reply(http.StatusBadRequest).WithHelp("scope %q 不是已存在的目录", scope)
	}
	return scope, nil
}

// handleListSkills GET /api/skills - 列出 skill（不含正文）。
// 带 scope（必须是存在目录）时返回合并视图：项目条目 + 未被 shadow 的全局条目；
// 缺省时返回全局 + 所有项目分区的平铺视图。列表前惰性重建相关索引。
func handleListSkills(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	rebuildSkillIndex("")
	skills := listAllSkills()
	if scope != "" {
		rebuildSkillIndex(scope)
		skills = listMergedSkills(scope)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"skills": skills})
}

// handleGetSkill GET /api/skills/{name} - 详情（含正文与附属文件）。
func handleGetSkill(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	name := arg.Get[string](a, "name")
	if it := getSkillIn(scope, name); it != nil {
		return hap.Reply(http.StatusOK).WithData(it)
	}
	return hap.Reply(http.StatusNotFound).WithHelp("skill %q 不存在", name)
}

// handleSaveSkill POST /api/skills - 创建/更新 skill（写 SKILL.md + 索引）。
func handleSaveSkill(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	name := strings.TrimSpace(arg.Get[string](a, "name"))
	desc := strings.TrimSpace(arg.Get[string](a, "description"))
	body := arg.Get[string](a, "body")
	if err := saveSkillIn(scope, name, desc, body); err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	return hap.Reply(http.StatusOK).WithData(getSkillIn(scope, name))
}

// handleDeleteSkill DELETE /api/skills/{name}?scope=...
func handleDeleteSkill(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	name := arg.Get[string](a, "name")
	if getSkillIn(scope, name) == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("skill %q 不存在", name)
	}
	if err := deleteSkillIn(scope, name); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("删除 skill 失败：%v", err)
	}
	return hap.Reply(http.StatusOK)
}

// handleScanSkills GET /api/skills/scan - 扫描全局 skills 目录，返回未入索引候选。
func handleScanSkills(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"candidates": scanSkillDirs()})
}

func registerSkills() {
	scopeParam := param.New[string]("scope").WithHelp("项目分区（workdir 绝对路径）；缺省为全局分区")
	hap.Register(api.New("/api/skills").WithHandlers(
		handler.GET().WithParams(scopeParam).
			WithActions(requireLogin, handleListSkills).WithHelp("列出 skill（带 scope 时为全局+项目合并视图）"),

		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称（kebab-case，与目录名一致）"),
			param.New[string]("description").WithHelp("一句话描述"),
			param.New[string]("body").WithHelp("SKILL.md 正文"),
			scopeParam,
		).WithActions(requireSkillWrite, handleSaveSkill).WithHelp("创建/更新 skill（项目分区人人可写，全局仅 admin）"),
	))

	hap.Register(api.New("/api/skills/scan").WithHandlers(
		handler.GET().WithActions(requireAdmin, handleScanSkills).WithHelp("扫描全局 skills 目录，返回未入索引的候选"),
	))

	hap.Register(api.New("/api/skills/{name}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			scopeParam,
		).WithActions(requireLogin, handleGetSkill).WithHelp("获取 skill 详情（含正文与附属文件）"),

		handler.DELETE().WithParams(
			param.New[string]("name").IsRequired().WithHelp("skill 名称"),
			scopeParam,
		).WithActions(requireSkillWrite, handleDeleteSkill).WithHelp("删除 skill（项目分区人人可写，全局仅 admin）"),
	))
}

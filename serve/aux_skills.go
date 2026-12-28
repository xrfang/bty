package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"gopkg.in/yaml.v3"
)

// skillsRoot 返回全局 skill 目录：<serve 数据目录>/skills。
// 项目 skill 目录固定为 <workdir>/.botany/skills（convention over configuration）。
func skillsRoot() string {
	return filepath.Join(cf.Path(), "skills")
}

// projectSkillsRoot 返回项目 skill 目录。
func projectSkillsRoot(workdir string) string {
	return filepath.Join(workdir, ".botany", "skills")
}

// skillFrontmatter 是 SKILL.md 的 YAML frontmatter（name/description）。
type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// skillItem 是 skill 的对外视图：DB 索引 + 文件系统内容。
type skillItem struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Body        string   `json:"body,omitempty"` // 列表接口不返回
	Files       []string `json:"files,omitempty"`
	Usage       int64    `json:"usage"`
	Rank        int64    `json:"rank"`
	Scope       string   `json:"scope,omitempty"` // 项目分区（workdir）；空=全局
	Updated     int64    `json:"updated"`
}

// skillEntry 是 rebuild 时从 FS 扫出的条目。
type skillEntry struct {
	Name        string
	Description string
	Project     bool // 项目段条目（恒排在全局段之前）
}

// listSkills 返回全局 skill（rank 升序），不含 body。
func listSkills() []skillItem {
	return listSkillsIn("")
}

// listSkillsIn 返回指定分区（scope）的 skill 索引，不含 body。
func listSkillsIn(scope string) []skillItem {
	items := []skillItem{}
	rows := dbop.Query(cf.DB(), `SELECT name, description, usage, rank, updated
		FROM skill WHERE scope = ? ORDER BY rank, name`, scope)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		items = append(items, skillItem{
			Name:        r.Str("name"),
			Description: r.Str("description"),
			Usage:       r.Int("usage"),
			Rank:        r.Int("rank"),
			Updated:     r.Int("updated"),
		})
		return true
	})
	return items
}

// listAllSkills 返回全局 + 所有已知项目分区自有条目的平铺视图（每条带 scope）。
// 项目分区只取该项目 .botany/skills 下实际存在的条目（全局条目已单列，不随项目分区重复出现）。
func listAllSkills() []skillItem {
	items := listSkillsIn("")
	for _, scope := range listSkillScopes() {
		rebuildSkillIndex(scope)
		proj := scanSkillEntries(projectSkillsRoot(scope))
		for _, it := range listSkillsIn(scope) {
			if _, ok := proj[it.Name]; ok {
				it.Scope = scope
				items = append(items, it)
			}
		}
	}
	return items
}

// listMergedSkills 返回合并视图：项目自有条目在前（scope=workdir），
// 其后为未被 shadow 的全局条目（scope为空串）；各段内按各自分区 rank 排序。
func listMergedSkills(scope string) []skillItem {
	proj := map[string]bool{}
	for name := range scanSkillEntries(projectSkillsRoot(scope)) {
		proj[name] = true
	}
	items := []skillItem{}
	for _, it := range listSkillsIn(scope) {
		if proj[it.Name] {
			it.Scope = scope
			items = append(items, it)
		}
	}
	for _, it := range listSkillsIn("") {
		if !proj[it.Name] {
			items = append(items, it)
		}
	}
	return items
}

// listSkillScopes 返回索引中所有非空的项目分区（workdir 绝对路径）。
func listSkillScopes() []string {
	scopes := []string{}
	rows := dbop.Query(cf.DB(), `SELECT DISTINCT scope FROM skill WHERE scope != '' ORDER BY scope`)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		scopes = append(scopes, r.Str("scope"))
		return true
	})
	return scopes
}

// getSkill 返回单个全局 skill（含 body 与附属文件清单）；不存在返 nil。
func getSkill(name string) *skillItem {
	return getSkillIn("", name)
}

// getSkillIn 返回指定分区的单个 skill；不存在返 nil。
func getSkillIn(scope, name string) *skillItem {
	r := dbop.QueryRow(cf.DB(), `SELECT name, description, usage, rank, updated
		FROM skill WHERE scope = ? AND name = ?`, scope, name)
	if r == nil {
		return nil
	}
	it := &skillItem{
		Name:        r.Str("name"),
		Description: r.Str("description"),
		Usage:       r.Int("usage"),
		Rank:        r.Int("rank"),
		Updated:     r.Int("updated"),
	}
	it.Body = readSkillBody(skillBodyDir(scope, name))
	it.Files = listSkillFiles(skillBodyDir(scope, name))
	return it
}

// skillBodyDir 返回 skill 正文目录：scope=” 为全局，否则项目 .botany/skills。
func skillBodyDir(scope, name string) string {
	if scope == "" {
		return filepath.Join(skillsRoot(), name)
	}
	return filepath.Join(projectSkillsRoot(scope), name)
}

// bumpSkillUsage skill 使用计数 +1。
func bumpSkillUsage(scope, name string) {
	dbop.Exec(cf.DB(), `UPDATE skill SET usage = usage + 1, updated = ? WHERE scope = ? AND name = ?`, time.Now().Unix(), scope, name)
}

// scanSkillEntries 扫描一个 skill 目录的各子目录，读 frontmatter 得到条目清单。
// 条目名取 SKILL.md frontmatter 的 name（经 checkEntryName 校验规整）：非法或为空
// 的目录不进索引；目录名仅用于定位 SKILL.md，不作为条目主键。
func scanSkillEntries(root string) map[string]string {
	entries := map[string]string{}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return entries
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, d.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		fm, _ := splitSkillMD(string(data))
		name, err := checkEntryName(fm.Name)
		if err != nil {
			continue // frontmatter name 非法（空/非 kebab-case/超长），不进索引
		}
		entries[name] = fm.Description
	}
	return entries
}

// migrateProjectSkillDirs 项目分区扫描 + 目录名自动迁移（仅项目分区调用，全局分区走
// scanSkillEntries 行为不变）。以 SKILL.md frontmatter name 为权威：
//   - 无 SKILL.md：不是 skill，静默忽略；
//   - 无 frontmatter name / name 非法：跳过并发布 skill-invalid:<scope>:<dir> 通知（body 含原因）；
//   - name 合法但目录名不一致：目标目录空闲则 os.Rename 迁移后按新名收录；目标已存在或
//     rename 失败则跳过并发布 skill-conflict:<scope>:<dir> 通知（绝不覆盖已存在目录）；
//   - 问题解除后（本轮扫描不再报）清除对应 ident 的历史通知。
//
// 通知经 PublishNotification fan-out，level=notifImportant、class=warning、不设过期；
// 同 ident 再发布取代旧行。通知发布失败不阻塞 rebuild 主流程。
func migrateProjectSkillDirs(scope string) map[string]string {
	root := projectSkillsRoot(scope)
	entries := map[string]string{}
	problems := map[string]bool{} // 本轮仍存在的问题 ident，用于清理已解除的历史通知
	dirs, err := os.ReadDir(root)
	if err != nil {
		return entries
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, d.Name(), "SKILL.md"))
		if err != nil {
			continue // 无 SKILL.md：静默忽略
		}
		fm, _ := splitSkillMD(string(data))
		name, err := checkEntryName(fm.Name)
		if err != nil {
			reason := "SKILL.md frontmatter 缺少 name 字段"
			if strings.TrimSpace(fm.Name) != "" {
				reason = fmt.Sprintf("SKILL.md frontmatter name 非法（%q）：%v", fm.Name, err)
			}
			publishSkillIssue("skill-invalid", scope, d.Name(), reason)
			problems["skill-invalid:"+scope+":"+d.Name()] = true
			continue
		}
		if name != d.Name() {
			dst := filepath.Join(root, name)
			if _, err := os.Lstat(dst); err == nil {
				publishSkillIssue("skill-conflict", scope, d.Name(),
					fmt.Sprintf("目录名 %q 与 frontmatter name %q 不一致，且目标目录已存在，无法自动迁移", d.Name(), name))
				problems["skill-conflict:"+scope+":"+d.Name()] = true
				continue
			}
			if err := os.Rename(filepath.Join(root, d.Name()), dst); err != nil {
				// rename 失败降级为跳过，按冲突通知处理
				publishSkillIssue("skill-conflict", scope, d.Name(),
					fmt.Sprintf("目录 %q 迁移为 %q 失败：%v", d.Name(), name, err))
				problems["skill-conflict:"+scope+":"+d.Name()] = true
				continue
			}
		}
		entries[name] = fm.Description
	}
	cleanSkillIssueNotifications(scope, problems)
	return entries
}

// publishSkillIssue 发布一条项目 skill 目录异常/冲突通知。ident 确定性
// （<kind>:<scope>:<dir>），同 ident 再发布取代旧行；发布失败静默（不阻塞 rebuild）。
func publishSkillIssue(kind, scope, dir, body string) {
	head := "项目 skill 目录异常"
	if kind == "skill-conflict" {
		head = "项目 skill 目录冲突"
	}
	_ = PublishNotification(kind+":"+scope+":"+dir, head, body, notifImportant, "warning", time.Now().Add(48*time.Hour))
}

// cleanSkillIssueNotifications 清除本项目分区已解除问题的历史通知：ident 前缀为
// skill-invalid/skill-conflict + 本 scope，但不在本轮 problems 集合中的行删除。
func cleanSkillIssueNotifications(scope string, keep map[string]bool) {
	for _, kind := range []string{"skill-invalid", "skill-conflict"} {
		rows := dbop.Query(cf.DB(), `SELECT DISTINCT ident FROM notifications WHERE ident LIKE ?`, kind+":"+scope+":%")
		dbop.FetchRow(rows, func(r dbop.Record) bool {
			if !keep[r.Str("ident")] {
				dbop.Exec(cf.DB(), `DELETE FROM notifications WHERE ident=?`, r.Str("ident"))
			}
			return true
		})
	}
}

// checkSkillRoot 校验 skill 源目录可读（import 前置检查）：不可读（不存在/无权限）
// 直接 panic（由 tool.Exec 的 act.Catch 转成 error），不静默。
func checkSkillRoot(root string) {
	act.Ensure(os.ReadDir(root))
}

// importSkillFiles 把源目录下各 <src-name>/SKILL.md 子目录整体拷贝到全局 skill 目录
// （skillsRoot()），随后重建全局索引。主键取 SKILL.md frontmatter 的 name（经
// checkEntryName 校验规整）：非法（空/非 kebab-case/超长）条目跳过，不阻塞其余导入；
// 源目录名仅用于定位 SKILL.md，不作为主键或落盘目录名。仅处理含 SKILL.md 的子目录；
// 拷贝失败直接 panic（由 act.Catch 转成 error），不静默。返回导入条目清单（name/description）。
func importSkillFiles(root string) []map[string]any {
	checkSkillRoot(root)
	dirs, err := os.ReadDir(root)
	act.Ensure(err)
	out := []map[string]any{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		src := filepath.Join(root, d.Name())
		data, err := os.ReadFile(filepath.Join(src, "SKILL.md"))
		if err != nil {
			continue // 无 SKILL.md 的目录不是 skill，跳过
		}
		fm, _ := splitSkillMD(string(data))
		name, err := checkEntryName(fm.Name)
		if err != nil {
			continue // frontmatter name 非法（空/非 kebab-case/超长），跳过该目录
		}
		act.Ensure(importSingleSkill("", name, src))
		out = append(out, map[string]any{"name": name, "description": fm.Description})
		// 同名去重：多个源目录 frontmatter name 相同时，后者覆盖前者，清单仅一条
		for i := len(out) - 2; i >= 0; i-- {
			if out[i]["name"] == name {
				out = append(out[:i], out[i+1:]...)
				break
			}
		}
	}
	rebuildSkillIndex("")
	return out
}

// copyDir 递归拷贝目录（整体覆盖语义：目标同名目录先删除再拷贝）。
func copyDir(src, dst string) (err error) {
	defer act.Catch(&err)
	act.Assert(os.RemoveAll(dst))
	act.Assert(filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		act.Assert(err)
		rel := act.Ensure(filepath.Rel(src, path)).Get[string](0)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data := act.Ensure(os.ReadFile(path)).Get[[]byte](0)
		return os.WriteFile(target, data, 0o644)
	}))
	return nil
}

// rebuildSkillIndex 重建 skill 索引分区：扫 FS frontmatter → 写 skill 表。
// scope=” 为全局分区；scope=<workdir> 分区 = 项目条目 + 未被 shadow 的全局条目。
// roots 可选：覆盖全局分区的扫描根目录（skill_manage import 从指定源目录导入时使用），
// 缺省扫 skillsRoot()；仅 scope="" 时生效。
// 分区内排序：项目段恒在全局段前，各段内部 usage DESC, name ASC，rank 为分区内唯一序号（1 起）。
// usage 从既有行继承；新旧全序相同则不写盘。
//
// 禁止在持有写锁的事务内调用：本函数经 cf.DB() 连接池另取连接写 skill 表，
// 事务持有 botany.db 写锁时会写-写自等待直至 SQLITE_BUSY panic（见 switchSessionHome）。
func rebuildSkillIndex(scope string, roots ...string) {
	// 并发互斥：同一回合的并行工具调用可能同时触发 rebuild，
	// DELETE+INSERT 非原子，竞争会导致 UNIQUE(scope,name) 冲突。
	rebuildMu.Lock()
	defer rebuildMu.Unlock()

	var entries []skillEntry
	if scope == "" {
		root := skillsRoot()
		if len(roots) > 0 && roots[0] != "" {
			root = roots[0]
		}
		for name, desc := range scanSkillEntries(root) {
			entries = append(entries, skillEntry{Name: name, Description: desc})
		}
	} else {
		proj := migrateProjectSkillDirs(scope)
		for name, desc := range proj {
			entries = append(entries, skillEntry{Name: name, Description: desc, Project: true})
		}
		// 全局条目进入项目分区，但被同名项目条目 shadow 的除外
		for name, desc := range scanSkillEntries(skillsRoot()) {
			if _, shadowed := proj[name]; !shadowed {
				entries = append(entries, skillEntry{Name: name, Description: desc})
			}
		}
	}

	// 继承既有 usage（不随 FS 重建丢失）
	oldUsage := map[string]int64{}
	rows := dbop.Query(cf.DB(), `SELECT name, usage FROM skill WHERE scope = ?`, scope)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		oldUsage[r.Str("name")] = r.Int("usage")
		return true
	})

	// 排序：项目段在前，段内 usage DESC, name ASC
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Project != entries[j].Project {
			return entries[i].Project
		}
		ui, uj := oldUsage[entries[i].Name], oldUsage[entries[j].Name]
		if ui != uj {
			return ui > uj
		}
		return entries[i].Name < entries[j].Name
	})

	// 全序相同则不写盘
	type row struct {
		name string
		desc string
		rank int64
	}
	newRows := make([]row, len(entries))
	for i, e := range entries {
		newRows[i] = row{e.Name, e.Description, int64(i + 1)}
	}
	changed := len(newRows) != len(oldUsage)
	if !changed {
		existing := listSkillsIn(scope)
		for i, nr := range newRows {
			if existing[i].Name != nr.name || existing[i].Description != nr.desc || existing[i].Rank != nr.rank {
				changed = true
				break
			}
		}
	}
	if !changed {
		return
	}
	dbop.Exec(cf.DB(), `DELETE FROM skill WHERE scope = ?`, scope)
	for _, nr := range newRows {
		dbop.Exec(cf.DB(), `INSERT INTO skill(scope, name, description, usage, rank) VALUES(?, ?, ?, ?, ?)`,
			scope, nr.name, nr.desc, oldUsage[nr.name], nr.rank)
	}
}

// cleanOrphanScopes 清除孤儿分区（workdir 目录已不存在的项目分区）。
// 禁止在持有写锁的事务内调用（同 rebuildSkillIndex：另取连接写库会自死锁）。
func cleanOrphanScopes() {
	rows := dbop.Query(cf.DB(), `SELECT DISTINCT scope FROM skill WHERE scope != ''`)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		scope := r.Str("scope")
		if _, err := os.Stat(scope); err != nil {
			dbop.Exec(cf.DB(), `DELETE FROM skill WHERE scope = ?`, scope)
		}
		return true
	})
}

// readSkillBody 读取 SKILL.md 的正文（frontmatter 之后的部分）；文件缺失返回空串。
func readSkillBody(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return ""
	}
	_, body := splitSkillMD(string(data))
	return body
}

// splitSkillMD 把 SKILL.md 内容拆成 frontmatter 与正文。
// 非标准格式（不以 --- 开头）按空 frontmatter、全文为正文处理。
func splitSkillMD(content string) (skillFrontmatter, string) {
	var fm skillFrontmatter
	rest := content
	if strings.HasPrefix(content, "---\n") {
		if idx := strings.Index(content[4:], "\n---"); idx >= 0 {
			head := content[4 : 4+idx]
			rest = content[4+idx+4:]
			// frontmatter 解析失败不阻塞正文读取
			_ = yaml.Unmarshal([]byte(head), &fm)
		}
	}
	return fm, strings.TrimPrefix(rest, "\n")
}

// listSkillFiles 列出 skill 目录内全部文件（相对路径，目录以 / 结尾），含 SKILL.md。
func listSkillFiles(dir string) []string {
	files := []string{}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 目录不存在时静默跳过
		}
		if path == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			files = append(files, rel+"/")
		} else {
			files = append(files, rel)
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// saveSkill 创建/更新全局 skill。
func saveSkill(name, description, body string) error {
	return saveSkillIn("", name, description, body)
}

// saveSkillIn 创建/更新指定分区的 skill：写 SKILL.md 后重建该分区索引。
// skillQuota 单分区 skill 条目上限（按索引行计）。
const skillQuota = 200

// rebuildMu 串行化 rebuildSkillIndex，避免并行工具调用的 DELETE/INSERT 竞争。
var rebuildMu sync.Mutex

func saveSkillIn(scope, name, description, body string) (err error) {
	defer act.Catch(&err)
	// 名称/描述校验下沉至此，工具与 HTTP 层走同一入口
	name = act.Ensure(checkEntryName(name)).Get[string](0)
	description = act.Ensure(checkEntryDesc(description)).Get[string](0)
	if getSkillIn(scope, name) == nil {
		var n int64
		cf.DB().QueryRow(`SELECT COUNT(*) FROM skill WHERE scope = ?`, scope).Scan(&n)
		if n >= skillQuota {
			return fmt.Errorf("skill 条目已达上限 %d，请删除或合并现有条目", skillQuota)
		}
	}
	act.Assert(saveSkillFiles(scope, name, description, body, nil))
	rebuildSkillIndex(scope)
	return nil
}

// deleteSkill 删除全局 skill。
func deleteSkill(name string) error {
	return deleteSkillIn("", name)
}

// skillExistsOnDisk 判断 skill 是否真实落盘（正文目录存在），而非仅看 DB 镜像行。
func skillExistsOnDisk(scope, name string) bool {
	_, err := os.Stat(skillBodyDir(scope, name))
	return err == nil
}

// deleteSkillIn 删除指定分区的 skill：连同目录一起删，随后重建该分区索引。
// 正文目录不存在时报错（DB 行可能是全局条目镜像进项目分区的镜像行，不代表真实落盘）。
func deleteSkillIn(scope, name string) error {
	dir := skillBodyDir(scope, name)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("skill %q 在该分区不存在（无落盘目录）", name)
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	rebuildSkillIndex(scope)
	if scope == "" {
		// 全局条目会被 rebuildSkillIndex 镜像进各项目分区，删除后需同步重建，清理镜像行
		for _, s := range listSkillScopes() {
			rebuildSkillIndex(s)
		}
	}
	return nil
}

// skillCandidate 是本地目录扫描的候选条目（尚未入索引的 skill 目录）。
type skillCandidate struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Conflict    bool   `json:"conflict"` // 同名已入索引，导入将覆盖
}

// scanSkillDirs 扫描全局 skills 目录下未入索引的目录，返回候选列表。
func scanSkillDirs() []skillCandidate {
	root := skillsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return []skillCandidate{}
	}
	indexed := map[string]bool{}
	for _, it := range listSkills() {
		indexed[it.Name] = true
	}
	cands := []skillCandidate{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		c := skillCandidate{Name: name, Conflict: indexed[name]}
		if data, err := os.ReadFile(filepath.Join(root, name, "SKILL.md")); err == nil {
			if fm, _ := splitSkillMD(string(data)); fm.Description != "" {
				c.Description = fm.Description
			}
		}
		cands = append(cands, c)
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Name < cands[j].Name })
	return cands
}

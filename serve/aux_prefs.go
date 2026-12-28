package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"gopkg.in/yaml.v3"
)

// prefItem 是 pref 行的对外视图（全量入 DB，权威用户数据，无文件系统）。
type prefItem struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Body    string `json:"body,omitempty"` // 列表接口不返回
	Usage   int64  `json:"usage"`
	Rank    int64  `json:"rank"`
	Updated int64  `json:"updated"`
	Source  string `json:"source,omitempty"` // private/shared/overridden（合并视图标注）
}

// prefScope 归一化 pref 操作的作用域：admin 即全局——admin 用户的一切 pref 读写
// 都作用于 login=” 的全局记录，不存在 admin 的私人 pref；普通用户不变。
func prefScope(login string) string {
	if isAdminLogin(login) {
		return ""
	}
	return login
}

// listPrefs 返回指定用户的合并视图（rank 升序），不含 body：
// 本人非墓碑行 + 其他 admin 用户下的共享行。
// 本人删掉某个共享条目后会留 title 为空的墓碑行：该 name 整体不出现（不回落共享版）。
// source 标注：private=本人私有；shared=共享池独有；overridden=共享条目且本人有同名副本（标题取本人副本）。
func listPrefs(login string) []prefItem {
	login = prefScope(login) // admin 即全局：admin 视图直接读 login='' 全局行
	items := []prefItem{}
	priv := map[string]int{}  // name -> items 下标
	dead := map[string]bool{} // 本人墓碑名：不再参与合并
	rows := dbop.Query(cf.DB(), `SELECT name, title, usage, rank, updated
		FROM pref WHERE login = ? ORDER BY rank, name`, login)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		if r.Str("title") == "" {
			dead[r.Str("name")] = true
			return true
		}
		priv[r.Str("name")] = len(items)
		items = append(items, prefItem{
			Name:    r.Str("name"),
			Title:   r.Str("title"),
			Usage:   r.Int("usage"),
			Rank:    r.Int("rank"),
			Updated: r.Int("updated"),
			Source:  "private",
		})
		return true
	})
	shared := dbop.Query(cf.DB(), `SELECT p.name, p.title, p.usage, p.rank, p.updated
		FROM pref p JOIN users u ON u.login = p.login
		WHERE u.admin = 1 AND p.login != ? AND p.title <> ''
		ORDER BY p.rank, p.name`, login)
	dbop.FetchRow(shared, func(r dbop.Record) bool {
		name := r.Str("name")
		if dead[name] {
			return true
		}
		it := prefItem{
			Name:    name,
			Title:   r.Str("title"),
			Usage:   r.Int("usage"),
			Rank:    r.Int("rank"),
			Updated: r.Int("updated"),
		}
		if i, ok := priv[name]; ok {
			items[i].Source = "overridden"
		} else {
			it.Source = "shared"
			items = append(items, it)
		}
		return true
	})
	// login='' 全局行（含经 importPrefFiles 导入的出厂 pref 与 admin 保存的 pref）对所有人可见，
	// 优先级低于本人行；admin 本人（login=''）看自己的全局行标 private，
	// 普通用户有同名副本时标 overridden。
	if login != "" { // admin（login=''）的全局行已在本人行循环中列为 private，无需重复
		for _, r := range dbop.FetchRows(dbop.Query(cf.DB(), `SELECT name, title, usage, rank, updated
			FROM pref WHERE login = '' AND title <> '' ORDER BY rank, name`)) {
			name := r.Str("name")
			if dead[name] {
				continue
			}
			if i, ok := priv[name]; ok {
				items[i].Source = "overridden"
				continue
			}
			src := "shared"
			if login == "" {
				src = "private"
			}
			items = append(items, prefItem{
				Name:    name,
				Title:   r.Str("title"),
				Usage:   r.Int("usage"),
				Rank:    r.Int("rank"),
				Updated: r.Int("updated"),
				Source:  src,
			})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Rank < items[j].Rank })
	return items
}

// getPrefMerged 取单个偏好：本人行优先（墓碑即终结，不回落共享池），本人无行才查共享池。
// 返回实际命中行的归属 login（usage bump 用）；不存在或本人已删除返 nil。
func getPrefMerged(login, name string) (*prefItem, string) {
	login = prefScope(login) // admin 即全局：admin 读取归一化到 login='' 全局行
	if it := getPrefRaw(login, name); it != nil {
		if it.Title == "" { // 墓碑：本人已删除，共享版不再复活
			return nil, ""
		}
		it.Source = "private"
		return it, login
	}
	r := dbop.QueryRow(cf.DB(), `SELECT p.name, p.title, p.body, p.usage, p.rank, p.updated, p.login
		FROM pref p JOIN users u ON u.login = p.login
		WHERE u.admin = 1 AND p.name = ? AND p.title <> ''
		ORDER BY p.updated DESC LIMIT 1`, name)
	if r == nil {
		// admin 共享池未命中，回落全局行（login=''）
		r = dbop.QueryRow(cf.DB(), `SELECT name, title, body, usage, rank, updated
			FROM pref WHERE login = '' AND name = ? AND title <> ''`, name)
		if r == nil {
			return nil, ""
		}
		return &prefItem{
			Name:    r.Str("name"),
			Title:   r.Str("title"),
			Body:    r.Str("body"),
			Usage:   r.Int("usage"),
			Rank:    r.Int("rank"),
			Updated: r.Int("updated"),
			Source:  "shared",
		}, ""
	}
	return &prefItem{
		Name:    r.Str("name"),
		Title:   r.Str("title"),
		Body:    r.Str("body"),
		Usage:   r.Int("usage"),
		Rank:    r.Int("rank"),
		Updated: r.Int("updated"),
		Source:  "shared",
	}, r.Str("login")
}

// getPref 返回指定用户的单个偏好（含 body）；墓碑行视作不存在。
func getPref(login, name string) *prefItem {
	if it := getPrefRaw(login, name); it != nil && it.Title != "" {
		return it
	}
	return nil
}

// getPrefRaw 返回指定用户的原始 pref 行（含 body），不区分墓碑。
func getPrefRaw(login, name string) *prefItem {
	r := dbop.QueryRow(cf.DB(), `SELECT name, title, body, usage, rank, updated
		FROM pref WHERE login = ? AND name = ?`, login, name)
	if r == nil {
		return nil
	}
	return &prefItem{
		Name:    r.Str("name"),
		Title:   r.Str("title"),
		Body:    r.Str("body"),
		Usage:   r.Int("usage"),
		Rank:    r.Int("rank"),
		Updated: r.Int("updated"),
	}
}

// prefQuota 每用户 pref 条目上限（墓碑不计数）。
const prefQuota = 200

// savePref 创建/更新偏好：upsert pref 行，title 随每次保存更新。
// title 必须非空——title 为空的行是删除留下的墓碑，只有 deletePref 能写出来。
// admin 保存时禁止与其他 admin 重名（共享池唯一）；
// 新建时超过每用户上限则报错（提示删除或合并）。
func savePref(login, name, title, body string) error {
	// 名称/标题校验下沉至此，工具与 HTTP 层走同一入口
	name, err := checkEntryName(name)
	if err != nil {
		return err
	}
	title, err = checkEntryDesc(title)
	if err != nil {
		return err
	}
	if title == "" {
		return fmt.Errorf("title 不能为空")
	}
	if isAdminLogin(login) {
		// 其他 admin 名下同名（非墓碑）即拒绝（本人同名走 upsert 覆盖）
		r := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS c FROM pref p JOIN users u ON u.login = p.login
			WHERE u.admin = 1 AND p.name = ? AND p.login != ? AND p.title <> ''`, name, login)
		if r != nil && r.Int("c") > 0 {
			return fmt.Errorf("pref 名称 %q 已被其他 admin 使用，禁止重名", name)
		}
	}
	if getPref(login, name) == nil {
		var n int64
		cf.DB().QueryRow(`SELECT COUNT(*) FROM pref WHERE login = ? AND title <> ''`, login).Scan(&n)
		if n >= prefQuota {
			return fmt.Errorf("偏好条目已达上限 %d，请删除或合并现有条目", prefQuota)
		}
	}
	dbop.Exec(cf.DB(), `INSERT INTO pref(login, name, title, body, updated) VALUES(?, ?, ?, ?, ?)
		ON CONFLICT(login, name) DO UPDATE SET body=excluded.body, title=excluded.title, updated=excluded.updated`,
		login, name, title, body, time.Now().Unix())
	return nil
}

// deletePref 删除偏好（对用户即彻底删除）：先按 name 查共享池——
// 共享池有同名时落一条空壳墓碑（title/body 为空、计数与排序归零），压制合并视图；
// 共享池无同名时直接删行，不留残渣。admin 之后重建同名共享条目不会解除墓碑。
func deletePref(login, name string) error {
	// admin 归一化后 login=''，prefShared 对全局行也返回 true；
	// admin 删全局 pref 应真删，不能落墓碑（墓碑会压制全局行本身）。
	if login == "" || !prefShared(name) {
		dbop.Exec(cf.DB(), `DELETE FROM pref WHERE login = ? AND name = ?`, login, name)
		return nil
	}
	dbop.Exec(cf.DB(), `INSERT INTO pref(login, name, title, body, usage, rank, updated) VALUES(?, ?, '', '', 0, 0, ?)
		ON CONFLICT(login, name) DO UPDATE SET title='', body='', usage=0, rank=0, updated=excluded.updated`, login, name, time.Now().Unix())
	return nil
}

// prefShared 判断共享池（任意 admin 名下的非墓碑行，或 login=” 全局行）是否存在同名 pref。
// 与 prefExists 的区别：后者不限 login，只用于 not_found 提示，不能用于权限判定。
func prefShared(name string) bool {
	return dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref p JOIN users u ON u.login = p.login
		WHERE u.admin = 1 AND p.name = ? AND p.title <> '' LIMIT 1`, name) != nil ||
		dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref
			WHERE login = '' AND name = ? AND title <> '' LIMIT 1`, name) != nil
}

// bumpPrefUsage pref 使用计数 +1。
func bumpPrefUsage(login, name string) {
	dbop.Exec(cf.DB(), `UPDATE pref SET usage = usage + 1, updated = ? WHERE login = ? AND name = ?`, time.Now().Unix(), login, name)
}

// prefsRoot 返回出厂 pref 源文件目录：<serve 数据目录>/prefs（与 skillsRoot 同构）。
func prefsRoot() string {
	return filepath.Join(cf.Path(), "prefs")
}

// prefGlobalRankBase 全局行（login=”）rank 起点：用户/admin 行 rank 为 1..n 物化序，
// 全局行从 1000 起编，在合并清单中排后（出厂默认最低优先级）。
const prefGlobalRankBase = 1000

// prefFrontmatter 是 PREF.md 的 YAML frontmatter（name/title/description）。
type prefFrontmatter struct {
	Name        string `yaml:"name"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
}

// splitPrefMD 把 PREF.md 内容拆成 frontmatter 与正文。
// 非标准格式（不以 --- 开头）按空 frontmatter、全文为正文处理。
func splitPrefMD(content string) (prefFrontmatter, string) {
	var fm prefFrontmatter
	rest := content
	if strings.HasPrefix(content, "---\n") {
		if idx := strings.Index(content[4:], "\n---"); idx >= 0 {
			head := content[4 : 4+idx]
			rest = content[4+idx+4:]
			_ = yaml.Unmarshal([]byte(head), &fm)
		}
	}
	return fm, strings.TrimLeft(rest, "\n")
}

// prefFile 是从 prefs 源目录扫出的单条 pref。
type prefFile struct {
	Name  string
	Title string
	Body  string
}

// scanPrefFiles 扫描 pref 源目录，返回按 name 排序的有效条目。
// 主键取 frontmatter name（经 checkEntryName 校验规整，非法条目跳过）；
// 目录名仅用于定位 PREF.md，不参与主键；
// title 缺失时回落 description；校验不过的条目跳过。
// 目录不可读（不存在/无权限）时 panic，不静默。
func scanPrefFiles(root string) []prefFile {
	dirs, err := os.ReadDir(root)
	act.Assert(err)
	files := []prefFile{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, d.Name(), "PREF.md"))
		if err != nil {
			continue
		}
		fm, body := splitPrefMD(string(data))
		name, err := checkEntryName(fm.Name)
		if err != nil {
			continue // frontmatter name 缺失/非法，跳过该条目
		}
		title := fm.Title
		if title == "" {
			title = fm.Description
		}
		if title == "" {
			continue
		}
		files = append(files, prefFile{Name: name, Title: title, Body: body})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files
}

// importPrefFiles 把指定源目录（path 参数）的 pref 导入到指定区域：
// admin 导入到全局（login=”，与设置页 uid=0 同层，对所有人可见）；
// 普通用户导入到本人 login 名下（私有副本）。逐条 upsert，
// 返回导入清单（name/title/是否覆盖已有行）；全局行不参与每用户配额。
// 源目录不可读时 panic（由 tool.Exec 的 act.Catch 转成 error）。
// 目录名不参与主键，upsert 一律以 frontmatter name（f.Name）为准。
func importPrefFiles(login, root string) []map[string]any {
	files := scanPrefFiles(root)
	out := []map[string]any{}
	for i, f := range files {
		title, err := checkEntryDesc(f.Title)
		if err != nil {
			continue // title 非法的条目跳过，不阻塞其余导入
		}
		existed := dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref WHERE login = ? AND name = ?`, login, f.Name) != nil
		rank := int64(0)
		if login == "" {
			rank = prefGlobalRankBase + int64(i)
		}
		dbop.Exec(cf.DB(), `INSERT INTO pref(login, name, title, body, rank, updated) VALUES(?, ?, ?, ?, ?, ?)
			ON CONFLICT(login, name) DO UPDATE SET title=excluded.title, body=excluded.body, rank=excluded.rank, updated=excluded.updated`,
			login, f.Name, title, f.Body, rank, time.Now().Unix())
		out = append(out, map[string]any{"name": f.Name, "title": title, "overwritten": existed})
	}
	return out
}

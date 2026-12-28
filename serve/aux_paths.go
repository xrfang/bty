package serve

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// /root（userHomePath(login)）与会话历史（userDataDir(login)）是后端注入的固定抽屉条目，
// 通过哨兵 id 识别，不再写入 session_paths；project home 用 session_paths.is_home 表达。

// maxDirEntries 是 browsePath 单次返回的最大条目数。
// 超过时最后一条会替换为 "ERROR：文件数量超过256" 错误标记。
const maxDirEntries = 256

// readDirLimit 是 os.ReadDir 的内部读取上限，比 maxDirEntries 多 1，
// 用于检测目录条目是否超过显示上限。
const readDirLimit = maxDirEntries + 1

// userDataDir 返回该用户数据目录的根：<workDir>/users/<login>。
// 所有该用户的 session 目录、sandbox、uploads 都以此为根。
// 单独的 users/ 层让顶层目录更清爽（区分系统目录 archive/logs/certs/db 与用户目录）。
func userDataDir(login string) string {
	return filepath.Join(workDir, "users", login)
}

// userHomePath 返回该用户的"持久 HOME"物理路径：<workDir>/users/<login>/sandbox。
//
// 这是用户在沙箱内看到的 /root 的真实来源（沙箱启动时 bind-mount 到 /root）。
// 跨 session 共享：go 模块缓存、bash 历史、~/.cache 等落在这里，下次 session 直接复用。
//
// 与 sessionPaths.Sandbox 同源（aux_chat.loadSessionPaths 也从 session_paths 读），
// 本函数是唯一权威派生点：handler / listDrawerEntries / chat tools 全走它。
func userHomePath(login string) string {
	return filepath.Join(userDataDir(login), "sandbox")

}

// isSystemDrawerPath 判定 path 是否为后端注入的固定抽屉条目路径（/root、会话历史）。
// 这两条只由 listDrawerEntries 动态注入，任何写入 session_paths 的入口都应拒绝。
func isSystemDrawerPath(login string, path string) bool {
	return path == userDataDir(login) || path == userHomePath(login)
}

// isProhibited 判定 path 是否属于系统禁止目录。给 path drawer / browse 流程共用。
func isProhibited(path string) bool {
	//注意：/bin等路径是因为它们已经被
	//沙箱landlock规则默认添加为只读目录了（而且不允许更改为读写授权），所以不让用户再次选择。
	for _, pfx := range []string{"/bin", "/lib", "/lib64", "/lost+found", "/proc", "/run", "/sbin", "/sys", "/usr"} {
		if path == pfx || strings.HasPrefix(path, pfx+"/") {
			return true
		}
	}
	return false
}

// pathWithin 判定 path 是否等于 dir 或位于 dir 之下（清理后按前缀+分隔符比较）。
func pathWithin(path string, dir string) bool {
	p, d := filepath.Clean(path), filepath.Clean(dir)
	return p == d || strings.HasPrefix(p, d+string(filepath.Separator))
}

// writableRejected 判定把 path 设为可写是否必须被服务端拒绝：空串=允许，否则为拒绝原因。
// 系统固定条目、用户数据目录、botany 数据根、isProhibited 目录、fs_root 之外一律硬禁止可写；
// symlink 解析失败按 fail-closed 拒绝，物理路径同样受检。
func writableRejected(uid uint64, sid, path string) string {
	login := LoginOf(uid)
	fp := filepath.Clean(path)
	if path == "" || !filepath.IsAbs(fp) {
		return "路径必须是绝对路径"
	}
	resolved, err := filepath.EvalSymlinks(fp)
	if err != nil {
		return "路径解析失败：" + err.Error()
	}
	for _, p := range []string{fp, resolved} {
		if isSystemDrawerPath(login, p) {
			return "系统固定目录不允许更改写权限"
		}
		if pathWithin(p, userDataDir(login)) {
			return "该路径属于系统管理目录，不允许设为可写"
		}
		if pathWithin(p, workDir) {
			return "该路径属于 botany 数据目录，不允许设为可写"
		}
		if isProhibited(p) {
			return "系统目录不允许设为可写"
		}
	}
	if v := sysFsRoot(cf.DB()); v != "" {
		p, err := filepath.EvalSymlinks(v)
		if err != nil || !pathWithin(resolved, p) {
			return "路径超出允许的根目录范围"
		}
	}
	return ""
}

// sessionOwned 校验 sid 存在且属于 uid。失败返 NotFound（不区分"不存在"和
// "不属于"，避免泄露其他 user 的 session id）。
func sessionOwned(uid uint64, sid string) bool {
	rec := dbop.QueryRow(cf.DB(), "SELECT user_id FROM sessions WHERE id=?", sid)
	return rec != nil && rec.Uint("user_id") == uid
}

// canonicalizePath 把 path 规范化到绝对、物理、可读、可目录的形式。
// 失败抛 400（路径不存在抛 404）。供 insert drawer / browse listing 共用。
func canonicalizePath(path string) string {
	if path == "" {
		panic(hap.Reply(http.StatusBadRequest).WithHelp("路径不能为空"))
	}
	path = filepath.Clean(path)
	fp, err := filepath.EvalSymlinks(path)
	if err != nil {
		// EvalSymlinks 失败绝大多数是路径不存在（也可能是权限等 I/O 错误），
		// 不能与"非绝对路径"混报，否则误导排查。
		panic(hap.Reply(http.StatusNotFound).WithHelp("路径不存在"))
	}
	if !filepath.IsAbs(fp) {
		panic(hap.Reply(http.StatusBadRequest).WithHelp("路径必须是绝对路径"))
	}
	if isProhibited(fp) {
		panic(hap.Reply(http.StatusBadRequest).WithHelp("不允许该路径"))
	}
	st, err := os.Stat(fp)
	if err != nil || !st.IsDir() {
		panic(hap.Reply(http.StatusBadRequest).WithHelp("路径不存在或不是目录"))
	}
	return fp
}

// resolveGitTopLevel 用 `git rev-parse --show-toplevel` 找到 path 最近的 git 边界。
//
// 行为契约：
//   - 普通仓库的子目录 → 该仓库的工作树根
//   - 仓库根本身       → 自己（不变）
//   - submodule 内部   → 该 submodule 的工作树根（不爬出到外层主仓库）
//   - worktree         → 该 worktree 的工作树根
//   - 非 git 路径 / git 调用失败 / 超时 → 返回空串（调用方按"不升级"处理）
//
// picker 调用：升级 proj 行；chat/ask 自动派生路径不入此函数。
// 超时 3s：picker 是同步请求，不能卡死。git 命令本身秒级返回，3s 是宽松上限。
func resolveGitTopLevel(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return ""
	}
	return filepath.Clean(root)
}

// aggregateDirStatus 扫描整个 repo 的 statuses map，
// 计算 dirRel（相对 gitRoot 的目录路径）下所有后代修改文件的聚合状态。
//
// 规则（优先级从高到低）：
//   - 任一后代为 unstaged → "unstaged"（红色优先，短路返回）
//   - 任一后代为 untracked → "untracked"（橙色，短路返回。仅在目录无任何 unstaged 时显示）
//   - 否则任一后代为 staged → "staged"（绿色）
//   - 否则 → ""（无颜色）
//
// 设计要点：
//   - 复用 scanGitStatus 一次性产出的 map，零额外 IO
//   - 字符串前缀匹配即递归语义（"a/b/c" 是 "a/" 的后代）
//   - dirRel 为空表示根目录，此时 prefix=""，所有路径都是后代
//   - 短路策略：遇到第一个 unstaged 或 untracked 立即返回，正常仓库极少有几十个修改文件，
//     最坏情况也只需扫一遍 |statuses|（即整个 repo 的修改文件数）
//
// 时间复杂度：O(|statuses|)。正常仓库 |statuses| ≪ 当前目录的子条目数。
func aggregateDirStatus(statuses map[string]DiffStatusKind, dirRel string) string {
	prefix := dirRel + "/"
	if dirRel == "" {
		prefix = "" // 根：所有路径都是后代
	}
	sawStaged := false
	for rel, st := range statuses {
		if st == DiffStatusNone || !strings.HasPrefix(rel, prefix) {
			continue
		}
		if st == DiffStatusUnstaged {
			return "unstaged" // 红优先，短路
		}
		if st == DiffStatusUntracked {
			return "untracked" // 橙色，仅次于红
		}
		sawStaged = true
	}
	if sawStaged {
		return "staged"
	}
	return ""
}

// listDrawerEntries GET /api/paths/{sid}（无 pid）— 列出 session 的所有抽屉条目。
//
// 角色规则：
//   - /root（userHomePath(login)，沙箱 bind-mount 成 /root）与"会话历史"（userDataDir(login)）
//     是后端注入的固定条目（哨兵 id），不进 session_paths，不可删除。
//   - session_paths 中 is_home=1 的行 → role=proj（项目目录，恒可写、不可关闭）
//   - 其余 session_paths 行 → role=""（普通授权目录，写权限取 writable 列）
//   - uploads 目录（存在时）→ role=uploads（哨兵 id，恒只读）
//
// 排序规则：proj > home > hist > uploads > 其余按 path 字典序。
type drawerEntry struct {
	ID                int64  `json:"id"`
	Path              string `json:"path"`
	Role              string `json:"role"`               // "proj" | "home" | "hist" | "uploads" | ""
	Writable          bool   `json:"writable"`           // 用户设定的写权限
	EffectiveWritable bool   `json:"effective_writable"` // 归一化后真正生效的写权限
	Locked            bool   `json:"locked"`             // 写权限不可由用户切换
}

// uploadsDirPid / rootDirPid / histDirPid 是固定抽屉条目的哨兵 id：
// 它们由 listDrawerEntries 动态注入、不进 session_paths，browsePath 据此锁定物理路径。
const (
	uploadsDirPid = -1
	rootDirPid    = -2
	histDirPid    = -3
)

// uploadsDirPath 返回某 session 的上传目录绝对路径：<workDir>/users/<login>/<sid>/uploads。
func uploadsDirPath(login string, sid string) string {
	return filepath.Join(userDataDir(login), sid, "uploads")
}

// resolveDrawerRoot 解析抽屉条目 pid 对应的物理根路径。
// 哨兵 pid（uploads/root/hist）直接拼路径，其余查 session_paths。
// 返回 rootPath；失败时 rootPath 为空串且携带 HAP 错误回复。
func resolveDrawerRoot(uid uint64, sid string, pid int64) (string, hap.ReplySpec) {
	switch {
	case pid == 0:
		return "", hap.Reply(http.StatusBadRequest).WithHelp("不支持根路径（pid=0）")
	case pid == uploadsDirPid:
		return uploadsDirPath(LoginOf(uid), sid), nil
	case pid == rootDirPid:
		return userHomePath(LoginOf(uid)), nil
	case pid == histDirPid:
		return userDataDir(LoginOf(uid)), nil
	default:
		rec := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE id=? AND session_id=?`, pid, sid)
		if rec == nil {
			return "", hap.Reply(http.StatusNotFound).WithHelp("路径ID=%d不存在或不属于当前会话", pid)
		}
		return rec.Str("path"), nil
	}
}

func listDrawerEntries(uid uint64, sid string) []drawerEntry {
	login := LoginOf(uid)
	// 注入两条固定条目：/root 与"会话历史"（跨 session 共享）
	entries := []drawerEntry{
		{ID: rootDirPid, Path: userHomePath(login), Role: "home", Writable: true, Locked: true},
		{ID: histDirPid, Path: userDataDir(login), Role: "hist", Locked: true},
	}
	rows := dbop.Query(cf.DB(), `SELECT id,path,is_home,writable FROM session_paths WHERE session_id=? ORDER BY path`, sid)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		de := drawerEntry{ID: r.Int("id"), Path: r.Str("path"), Role: "", Writable: r.Int("writable") != 0}
		if r.Int("is_home") != 0 {
			// 项目目录恒可写，写权限不可单独关闭
			de.Role = "proj"
			de.Writable = true
			de.Locked = true
		}
		entries = append(entries, de)
		return true
	})
	// uploads 目录：上传文件动态生成，不进 session_paths；pid 用哨兵值供 browsePath 识别。
	uploadsDir := uploadsDirPath(login, sid)
	if st, err := os.Stat(uploadsDir); err == nil && st.IsDir() {
		entries = append(entries, drawerEntry{ID: uploadsDirPid, Path: uploadsDir, Role: "uploads", Locked: true})
	}
	// 排序：proj(0) > home(1) > hist(2) > uploads(3) > 其他(4)，同优先级按 path 字典序。
	sort.Slice(entries, func(i, j int) bool {
		rank := func(r string) int {
			switch r {
			case "proj":
				return 0
			case "home":
				return 1
			case "hist":
				return 2
			case "uploads":
				return 3
			default:
				return 4
			}
		}
		ri, rj := rank(entries[i].Role), rank(entries[j].Role)
		if ri != rj {
			return ri < rj
		}
		return entries[i].Path < entries[j].Path
	})
	// 归一化：祖先可写时子条目的只读不生效（与 pathguard 判定口径一致）。
	drows := make([]drawerRow, len(entries))
	for i, e := range entries {
		drows[i] = drawerRow{ID: e.ID, Path: e.Path, Writable: e.Writable}
	}
	eff := effectiveWritable(drows)
	for i := range entries {
		entries[i].EffectiveWritable = eff[entries[i].ID]
	}
	return entries
}

// drawerRow 是抽屉条目的最小投影，用于写权限归一化计算。
type drawerRow struct {
	ID       int64
	Path     string
	Writable bool
}

// effectiveWritable 计算每条目实际生效的写权限：自身可写，或存在任意祖先目录可写。
// 与 pathguard 写判定一致（向上找祖先命中可写即放行），故不递归求值：
// 祖先若只是被更上层归一化出来的可写，那更上层本身也是自己的祖先。
func effectiveWritable(rows []drawerRow) map[int64]bool {
	out := make(map[int64]bool, len(rows))
	for _, r := range rows {
		if r.Writable {
			out[r.ID] = true
		}
	}
	for _, r := range rows {
		if out[r.ID] {
			continue
		}
		for _, a := range rows {
			if !a.Writable || filepath.Clean(a.Path) == filepath.Clean(r.Path) {
				continue
			}
			if pathWithin(r.Path, a.Path) {
				out[r.ID] = true
				break
			}
		}
	}
	return out
}

// shouldUpgradeToGitRoot 判断本次添加是否为"首次 picker"（session_paths 无任何行）。
// 首次添加时把用户选中的目录升级到 git 根：抽屉只显示 git 根，.botany 落在 git 根，
// 可跟 git 一起版本化/跨机器共享。之后添加的 extras 不再升级，避免扩大授权范围。
// 单一真值源：session_paths 表里该 sid 的行数。
func shouldUpgradeToGitRoot(sid string) bool {
	rec := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS count FROM session_paths WHERE session_id=?`, sid)
	if rec == nil {
		return false
	}
	return rec.Int("count") == 0
}

// lastProjectHomeParent 返回用户最近一个已设 project home 的父目录。
//
// "最近" = sessions.updated DESC（最近用户操作过的 session）。
// "project home" = session_paths 中 is_home=1 的行（首个添加目录自动成为 home，可换绑）。
//
// 候选被丢弃的四种情况：
//   - Home 路径为空或为 "/"（拿不到有效的父目录）
//   - 父目录 == Home 本身（filepath.Dir("/") == "/" 的边界）
//   - 父目录落在系统禁止目录里（如 /usr/local...）
//   - 父目录磁盘上不存在（picker 时合法但后续被 rm -rf 的 stale 路径）
//
// 无任何可用候选时返回空串，由 browsePath 兜底为 "/"。
func lastProjectHomeParent(uid uint64) string {
	// 排除隐式派生 workdir（<userDataDir>/<sid>/workdir）：新建 session 即落库，
	// updated 最新，不排除会抢占"最近项目"，让 picker 落到 botany 内部路径。
	rows := dbop.Query(cf.DB(), `
		SELECT sp.path FROM session_paths sp
		JOIN sessions s ON s.id = sp.session_id
		WHERE s.user_id = ? AND sp.is_home = 1 AND sp.path NOT LIKE ?
		ORDER BY s.updated DESC
		LIMIT 1
	`, uid, userDataDir(LoginOf(uid))+"/%")
	defer rows.Close()
	if rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			p = filepath.Clean(p)
			if p != "" && p != "/" {
				parent := filepath.Dir(p)
				if parent != "" && parent != p && !isProhibited(parent) {
					// 父目录必须磁盘真实存在（picker 验证过的 Home 可能后来被 rm -rf）；
					// 失败就当作"无候选"，让 browsePath 兜底为 "/"。
					if _, err := os.Stat(parent); err == nil {
						return parent
					}
				}
			}
		}
	}
	return ""
}

// browsePath GET /api/paths/{sid}?pid=&dir=&hidden=&base= — 列出某目录内容，供前端 picker 共用。
//
// 参数：
//   - pid:   0=根；>0=某 session_paths.id（必须属于本 sid）。
//   - dir:   可选，默认 ""。dir 是 root 所代表目录下的子路径，最终列的路径是
//     filepath.Join(root, dir)。
//   - hidden: 可选，默认 0。=1 时把 dotfile/dotdir（首字符 "."）也列入。
//   - base:  可选，绝对路径。pid=0 时若带则用其作为 root（替换默认推荐目录），
//     让前端可"切根"——例如点 breadcrumb 上的 "/" 就能跳到真正的文件系统根。
//     pid>0 时忽略（抽屉条目路径锁死）。
//
// 返回：{ path, parent, root, mode, hidden, entries:[{name,kind}] }
//   - path   当前正在列的目录（root + dir 拼接后 canonicalize）。
//   - root   实际生效的 root 路径（canonicalize 后）。前端用来展示/切根。
//   - parent path 的父目录，根的 parent 为空串。
//   - mode   "browse" 当 pid=0（添加授权场景，仅列目录）；
//     "view"   当 pid>0（查看抽屉条目场景，列目录+文件）。
func browsePath(a *arg.Args) any {
	sid := arg.Get[string](a, "sid")
	pid := arg.Get[int64](a, "pid")
	dir := arg.Get[string](a, "dir")
	hidden := arg.Get[int64](a, "hidden") != 0
	base := strings.TrimSpace(arg.Get[string](a, "base"))
	uid := arg.GetContext[uint64](a, "uid")

	// sys.fs_root 非空时启用 picker 根目录限制：所有浏览路径必须落在其物理路径内。
	// fs_root 配置了但解析失败（不存在/权限）时保持 fail-closed：fsRootSet=true 且
	// fsRootPhys 为空，后续检查会拒绝一切浏览。
	fsRootSet := false
	var fsRootPhys string
	if v := sysFsRoot(cf.DB()); v != "" {
		fsRootSet = true
		if p, err := filepath.EvalSymlinks(v); err == nil {
			fsRootPhys = p
		}
	}

	// 1) 锚定 root 对应的基础路径
	var rootPath string
	switch {
	case pid == uploadsDirPid:
		// uploads 目录（哨兵 pid，不进 session_paths）：锁定到该 session 的上传目录
		rootPath = uploadsDirPath(LoginOf(uid), sid)
	case pid == rootDirPid:
		// /root 固定条目：锁定到用户持久 HOME（沙箱 bind-mount 成 /root）
		rootPath = userHomePath(LoginOf(uid))
	case pid == histDirPid:
		// 会话历史固定条目：锁定到 botany-home 子目录（跨 session 共享）
		rootPath = userDataDir(LoginOf(uid))
	case pid > 0:
		// 抽屉条目场景（proj/普通都行）：root 锁死为该条目的路径，base 参数忽略
		rec := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE id=? AND session_id=?`, pid, sid)
		if rec == nil {
			return hap.Reply(http.StatusNotFound).WithHelp("路径ID=%d不存在或不属于当前会话", pid)
		}
		rootPath = rec.Str("path")
	case base != "":
		// 显式 base：前端主动选定的"根"（用于切根场景，如点 breadcrumb 上的 "/"）
		// canonicalize 要求路径必须存在且是目录，否则 400。
		rootPath = canonicalizePath(base)
	default:
		// 默认根目录：仅在首次打开（dir 为空）时使用最近 session 的 project home 父目录，
		// 让用户能从"上次的工作环境"快速继续授权。dir 非空说明前端已经基于某个
		// root 钻过目录但忘记传 base，此时为安全起见回退到 "/"，
		// 避免拼接出不存在的路径。
		if dir == "" {
			if fsRootPhys != "" {
				rootPath = fsRootPhys
			} else {
				rootPath = lastProjectHomeParent(uid)
			}
		}
		if rootPath == "" {
			rootPath = "/"
		}
	}

	// 2) 拼接目标路径。dir 为空就是 root 自己那一层。
	full := rootPath
	if dir != "" {
		full = filepath.Join(rootPath, dir)
	}

	// 3) 规范化+校验。
	fp := canonicalizePath(full)

	// 3.5) 前缀检查：防 dir 含 .. 穿越到 rootPath 之外（缺口 1）。
	// 把 rootPath 也 canonicalize 一次，与 fp 在同一物理基准上做比较，
	// 避免 rootPath 含 symlink 时合法浏览被误杀。"/" 是 default fallback 分支的自然根，
	// 任何路径都"在"它之下，前缀检查无意义、跳过；返回字段仍用原 rootPath，不破坏前端约定。
	if rootPath != "/" {
		canonicalRoot := canonicalizePath(rootPath)
		if fp != canonicalRoot && !strings.HasPrefix(fp, canonicalRoot+string(filepath.Separator)) {
			return hap.Reply(http.StatusBadRequest).WithHelp("路径越界")
		}
	}

	// 3.6) fs_root 限制：sys.fs_root 非空时，浏览（含切根）必须落在该目录（物理路径）内。
	// 例外：uploads//root/history 三个服务端固定哨兵条目豁免——它们是产品功能路径
	// （上传、历史、沙箱 HOME），由服务端派生而非用户自由选择，不属于 fs_root
	// 要约束的"可授权目录"范围。
	fsRootExempt := pid == uploadsDirPid || pid == rootDirPid || pid == histDirPid
	if fsRootSet && !fsRootExempt {
		if fsRootPhys == "" || (fp != fsRootPhys && !strings.HasPrefix(fp, fsRootPhys+string(filepath.Separator))) {
			return hap.Reply(http.StatusBadRequest).WithHelp("路径超出允许的根目录范围")
		}
	}

	// 4) 列目录（带数量上限，防大目录 OOM）
	f, err := os.Open(fp)
	act.Assert(err)
	defer f.Close()
	des, _ := f.ReadDir(readDirLimit)

	// 5) 模式决定过滤：browse 只要 dir，view 要 dir+file
	mode := "browse"
	showFiles := false
	if pid != 0 {
		mode = "view"
		showFiles = true
	}

	type entry struct {
		Name      string `json:"name"`
		Kind      string `json:"kind"`                 // "dir" | "file"
		GitStatus string `json:"git_status,omitempty"` // "unstaged" | "staged" | "untracked" | ""（仅 file；非 git 仓库则缺省）
		Size      int64  `json:"size,omitempty"`       // 字节数；dir 时缺省（json omitempty）
		Mtime     int64  `json:"mtime"`                // 修改时间 Unix 秒；dir 与 file 都返回，供前端按时间排序
	}
	entries := []entry{}
	for _, de := range des {
		isDir := de.IsDir()
		if !showFiles && !isDir {
			continue
		}
		kind := "file"
		if isDir {
			kind = "dir"
		}
		if isProhibited(filepath.Join(fp, de.Name())) {
			continue
		}
		if !hidden && strings.HasPrefix(de.Name(), ".") {
			continue
		}
		if isDir {
			probe, perr := os.Open(filepath.Join(fp, de.Name()))
			if perr != nil {
				continue
			}
			probe.Close()
		}
		// 取文件 size 与 mtime：de.Info() 是 syscall (lstat)，列表通常是 O(几十)，单次调用无明显开销；dir 也照样取值但因 omitempty 不会出现在 JSON 上。
		var size, mtime int64
		if info, err := de.Info(); err == nil {
			size = info.Size()
			mtime = info.ModTime().Unix()
		}
		entries = append(entries, entry{Name: de.Name(), Kind: kind, Size: size, Mtime: mtime})
	}
	sort.Slice(entries, func(i, j int) bool {
		// 1) Kind 不同 → 目录 (dir) 排前面
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind < entries[j].Kind
		}
		// 2) 同 Kind：先按大小写无关排序
		li, lj := strings.ToLower(entries[i].Name), strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		// 3) 字母相同 → 按原字符串字典序：ASCII 中 'A'(65) < 'a'(97)，
		//    所以"Apple" < "apple"、"APPLE" < "Apple"，等价于"大写排前面"。
		return entries[i].Name < entries[j].Name
	})

	// 5.5) 批量附 git 状态（仅 file 项；只在 git 仓库内才填）
	if showFiles {
		gitRoot := findGitRoot(fp)
		if gitRoot != "" && (gitRoot == fp || strings.HasPrefix(fp, gitRoot+string(filepath.Separator))) {
			statuses := scanGitStatus(gitRoot)
			for i := range entries {
				if entries[i].Kind != "file" {
					continue
				}
				// 注意：statuses 的 key 是相对 gitRoot 的全路径（来自 git status --porcelain），
				// 不是相对 fp。所以 dir=="" 且 basePath 是 gitRoot 子目录时不能用 basenamelookup。
				rel, rerr := filepath.Rel(gitRoot, filepath.Join(fp, entries[i].Name))
				if rerr != nil || strings.HasPrefix(rel, "..") {
					continue
				}
				rel = filepath.ToSlash(rel)
				if st, ok := statuses[rel]; ok && st != DiffStatusNone {
					entries[i].GitStatus = string(st)
				}
			}
			// 5.6) 目录项聚合状态（递归）
			for i := range entries {
				if entries[i].Kind != "dir" {
					continue
				}
				dRel, rerr := filepath.Rel(gitRoot, filepath.Join(fp, entries[i].Name))
				if rerr != nil || strings.HasPrefix(dRel, "..") {
					continue
				}
				entries[i].GitStatus = aggregateDirStatus(statuses, filepath.ToSlash(dRel))
			}
		}
	}

	// 6) 目录条目溢出保护：若内部读到 readDirLimit 条，说明目录实际条目数超过 maxDirEntries，
	// 此时把最后一条替换为错误标记，让前端知道存在截断。
	if len(des) == readDirLimit {
		if len(entries) >= maxDirEntries {
			entries = entries[:maxDirEntries-1]
		}
		entries = append(entries, entry{Name: "ERROR：文件数量超过256", Kind: "file"})
	}

	// 7) parent = dirname，根的 parent 设为空串
	parent := filepath.Dir(fp)
	if parent == fp {
		parent = ""
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"path":    fp,
		"parent":  parent,
		"root":    rootPath,
		"mode":    mode,
		"hidden":  hidden,
		"entries": entries,
	})
}

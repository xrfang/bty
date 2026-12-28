package serve

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleGetPaths GET /api/paths/{sid} — 单 URL 双语义分发
//
//   - 无 pid 参数：列出 session 的抽屉条目（= 旧 handleListSessionPaths）
//   - 显式 pid=0  ：浏览文件系统根（添加路径场景）
//   - 显式 pid>0  ：浏览抽屉条目内部（查看场景）
//
// 用 pid "是否在 query 中" 区分，避免引入动词式参数（如 ?mode=browse）。
func handleGetPaths(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	if a.Has("pid") {
		return browsePath(a)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"entries": listDrawerEntries(uid, sid)})
}

// handleAddPath POST /api/paths/{sid}?create=true — 加入一条路径。
//
// create=true（query 参数）时允许自动 mkdir "basename 段"：
//   - 路径已存在                → 400"目录已存在"。
//   - 路径不存在，父目录也存在 → 自动 MkdirAll(basename, 0755)，记 created=true。
//   - 路径不存在，父目录也失踪 → 400"父目录不存在，禁止凭空创建多层路径"。
//   - 父路径不是目录            → 400"父路径不是目录"。
//   - 其它 stat 错误（权限 / I/O）→ 400。
//
// create=false（默认）时：保留原行为——路径必须已存在且是目录（与 picker 浏览兼容）。
//
// home=1（query 参数）表示"设为/更换项目根目录"：原子清旧 is_home 并置新。
// 无 project home 时，本次添加的目录自动成为 home（首个目录自动置 home）。
//
// 校验失败 400；session 不存在 404；UNIQUE 冲突静默（返已存在行）。
//
// 返回：{id, path, created}。created 仅在 create=true 且本函数新建目录时为 true；
// create=false 或路径已存在时为 false。
//
// 注意：本函数不直接调 canonicalizePath——它的 os.Stat(IsDir) 校验会与 create=true
// 的"路径不存在"语义冲突，EvalSymlinks + isProhibited 的最终防线位于 upgrade 后、
// 写库前（见函数末尾相关代码块）。这里只内联 "Clean + IsAbs +
func handleAddPath(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	rawPath := arg.Get[string](a, "path")
	fp := filepath.Clean(rawPath)
	if rawPath == "" || fp == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径不能为空")
	}
	if !filepath.IsAbs(fp) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径必须是绝对路径")
	}
	if isProhibited(fp) {
		return hap.Reply(http.StatusBadRequest).WithHelp("不允许该路径")
	}
	create := arg.Get[bool](a, "create")
	created := false
	if create {
		ok, errMsg := ensureCreateBasename(fp)
		if errMsg != "" {
			return hap.Reply(http.StatusBadRequest).WithHelp(errMsg)
		}
		created = ok
	} else {
		// create=false：保持原行为——目标必须存在且是目录（不破坏 picker 浏览体验）
		st, err := os.Stat(fp)
		if err != nil || !st.IsDir() {
			return hap.Reply(http.StatusBadRequest).WithHelp("路径不存在或不是目录")
		}
	}
	// 仅在"首次 picker"（session_paths 尚未有任何行）时升级到 git 根：
	// 这样抽屉只显示 git 根，.botany 落在 git 根，可跟 git 一起版本化/跨机器共享。
	// 之后添加的 extras 不再升级，避免给非 home 路径意外扩大权限范围。
	// 升级失败（非 git / git 不可用）→ fp 保持原值，按旧行为写库。
	if shouldUpgradeToGitRoot(sid) {
		if root := resolveGitTopLevel(fp); root != "" {
			fp = root
		}
	}
	// EvalSymlinks + isProhibited：在 upgraded 后的 fp 上做一次最终 symlink 解析与禁止目录检查，
	// 覆盖（a）create=false 直接使用 symlink 路径（read-only 变体）、（b）shouldUpgradeToGitRoot 升级到
	// 经 symlink 的 git 根、（c）create=true 已成功 MkdirAll 的目录其父路径含 symlink。EvalSymlinks 失败
	// 按 fail-closed 拒绝；解析后路径落入禁止目录也拒绝；通过的 fp 用解析后物理路径写入 session_paths。
	resolved, err := filepath.EvalSymlinks(fp)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径解析失败：%s（%v）", fp, err)
	}
	if isProhibited(resolved) {
		return hap.Reply(http.StatusBadRequest).WithHelp("路径解析后不允许该路径")
	}
	fp = resolved
	// 用户数据目录子树（含 /root、会话历史、各 session 的 workdir/uploads）全部是
	// 系统管理目录：workdir 由 ensureImplicitHome 自动派生，uploads 是哨兵条目，
	// 都不允许通过 picker 加入授权。
	if udd := userDataDir(LoginOf(uid)); fp == udd || strings.HasPrefix(fp, udd+string(filepath.Separator)) {
		return hap.Reply(http.StatusBadRequest).WithHelp("该路径属于系统管理目录，无需添加授权")
	}
	// sys.fs_root 非空时，最终选择也必须落在 fs_root（物理路径）之内，
	// 防止绕过 browsePath 直接 POST 添加越界路径。fs_root 解析失败按 fail-closed 拒绝。
	if v := sysFsRoot(cf.DB()); v != "" {
		p, err := filepath.EvalSymlinks(v)
		if err != nil || (fp != p && !strings.HasPrefix(fp, p+string(filepath.Separator))) {
			return hap.Reply(http.StatusBadRequest).WithHelp("路径超出允许的根目录范围")
		}
	}

	// 决定 home 语义：显式 home=1、目标行已是 home（重复添加不降级）、
	// 或当前 home 仅为隐式 workdir（系统派生，非用户选择）时自动置 home——
	// 用户显式选择永远压过系统隐式派生。
	wantsHome := arg.Get[bool](a, "home")
	curRec := dbop.QueryRow(cf.DB(), `SELECT is_home FROM session_paths WHERE session_id=? AND path=?`, sid, fp)
	if curRec != nil && curRec.Int("is_home") == 1 {
		wantsHome = true
	}
	implicitHome := filepath.Join(userDataDir(LoginOf(uid)), sid, "workdir")
	homeRec := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE session_id=? AND is_home=1 LIMIT 1`, sid)
	hasUserHome := homeRec != nil && homeRec.Str("path") != implicitHome
	if !hasUserHome {
		wantsHome = true
	}
	tx, done := dbop.Begin(cf.DB())
	var afterCommit func()
	defer func() { done(afterCommit) }()
	if wantsHome {
		// 设为/更换项目根目录：隐式 workdir 为空才删除，有内容则随下面的 UPDATE
		// 降级为只读条目保留；被换下的原项目目录同样降级为只读（不再随 is_home 一起保留写权限）
		if !dirHasContent(implicitHome) {
			dbop.Exec(tx, `DELETE FROM session_paths WHERE session_id=? AND path=?`, sid, implicitHome)
		}
		dbop.Exec(tx, `UPDATE session_paths SET is_home=0, writable=0 WHERE session_id=? AND is_home=1`, sid)
	}
	isHome := 0
	writable := 0
	if wantsHome {
		isHome = 1
		writable = 1
	}
	if curRec != nil {
		dbop.Exec(tx, `UPDATE session_paths SET is_home=? WHERE session_id=? AND path=?`, isHome, sid, fp)
	} else {
		dbop.Exec(tx, `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,?,?)`, sid, fp, writable, isHome)
	}
	if wantsHome {
		// 项目目录必须可写：is_home 与 writable 独立，已存在的行需一并置位
		dbop.Exec(tx, `UPDATE session_paths SET writable=1 WHERE session_id=? AND path=?`, sid, fp)
	}
	// 事务提交后刷新运行态：home 变更刷新 meta（proj 随 jsonl 归档走），
	// 写权限集合变化则热更新本回合的 guard 与沙箱配置（setSessionMeta 经
	// cf.DB() 读 session_paths，必须在提交后执行）。
	afterCommit = func() {
		if wantsHome {
			act.Assert(setSessionMeta(uid, sid))
		}
		applySessionPathPerms(sid)
	}
	// 事务内查询刚写入的行（cf.DB() 是另一连接，读不到未提交数据）
	rec := dbop.QueryRow(tx, `SELECT id FROM session_paths WHERE session_id=? AND path=?`, sid, fp)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"id": rec.Int("id"), "path": fp, "created": created})
}

// ensureCreateBasename 是"允许自动创建 basename 段"的纯逻辑，独立函数便于单元测。
// 规则：仅当最末一段不存在、且父目录存在且为目录时，才 MkdirAll(basename, 0755)。
// 返 (created, errMsg)：created=true 表示新建；errMsg 非空即拒绝并附中文原因。
//
// 在执行 MkdirAll 之前，先 EvalSymlinks(parent) 并对解析后路径做 isProhibited 检查：
// 父路径含 symlink 指向禁止目录时（如 /home/user/link → /proc/self），如果直接 MkdirAll
// 会跟随 symlink 在禁止目录落地。早期拒绝既保证拒绝语义清晰，也避免产生可被旁路的残留目录。
func ensureCreateBasename(fp string) (bool, string) {
	_, statErr := os.Stat(fp)
	if statErr == nil {
		// 已存在：拒绝创建（picker 的"新建"按钮语义就是新建，已存在就让用户换名字）
		return false, fmt.Sprintf("目录已存在：%s", fp)
	}
	// 两种"不存在"语义都被接受：ENOENT（中间含不存在段）或 ENOTDIR（中间是文件）。
	canMk := errors.Is(statErr, os.ErrNotExist) || errors.Is(statErr, syscall.ENOTDIR)
	if !canMk {
		return false, fmt.Sprintf("无法访问路径 %q：%v", fp, statErr)
	}
	parent := filepath.Dir(fp)
	pInfo, pErr := os.Stat(parent)
	if pErr != nil {
		if errors.Is(pErr, os.ErrNotExist) {
			return false, fmt.Sprintf("父目录不存在：%s（仅允许创建最后一层）", parent)
		}
		return false, fmt.Sprintf("无法访问父目录 %q：%v", parent, pErr)
	}
	if !pInfo.IsDir() {
		return false, fmt.Sprintf("父路径不是目录：%s", parent)
	}
	// 解析父路径 symlink：若解析后落入禁止目录，拒绝创建，避免在禁止区域落地 MkdirAll。
	// Stat 跟随 symlink 但不暴露解析后路径，必须显式 EvalSymlinks；解析失败按"已知不安全"拒绝（fail-closed）。
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		if isProhibited(resolvedParent) {
			return false, fmt.Sprintf("父目录指向禁止路径：%s", resolvedParent)
		}
	} else {
		return false, fmt.Sprintf("父目录解析失败 %q：%v", parent, err)
	}
	if mkErr := os.MkdirAll(fp, 0755); mkErr != nil {
		return false, fmt.Sprintf("创建目录失败 %q：%v", fp, mkErr)
	}
	return true, ""
}

// handleDeletePath DELETE /api/paths/{sid}?id={id} — 删除用户目录（幂等：不存在的 id 静默返回）。
// 删 home 行即解除 project home 授权（回到空窗期）；注入的固定条目（/root、会话历史、uploads）不可删。
func handleDeletePath(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	id := arg.Get[int64](a, "id")
	// 注入的固定条目（哨兵 id）不可删
	if id == uploadsDirPid || id == rootDirPid || id == histDirPid {
		return hap.Reply(http.StatusBadRequest).WithHelp("不能删除系统固定条目")
	}
	// 删行前先取 path：写权限集合变化后运行态需据此热更新；行不存在时保持幂等
	rec := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE id=? AND session_id=?`, id, sid)
	if rec == nil {
		return hap.Reply(http.StatusOK)
	}
	// WHERE 同时带 session_id，防止 id 指向另一 session（越权）
	dbop.Exec(cf.DB(), `DELETE FROM session_paths WHERE id=? AND session_id=?`, id, sid)
	applySessionPathPerms(sid)
	return hap.Reply(http.StatusOK)
}

// handleSetPathWritable POST /api/paths/{sid}/writable — 开关某抽屉条目的写权限。
//
// 拒绝规则：系统固定条目不可改；项目目录（is_home=1）不可关闭；
// 开启时经 writableRejected 拒绕系统目录与 fs_root 之外的路径。
// 返回更新后的抽屉条目（含 effective_writable 归一化结果）。
func handleSetPathWritable(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	id := arg.Get[int64](a, "id")
	writable := arg.Get[bool](a, "writable")
	if id == uploadsDirPid || id == rootDirPid || id == histDirPid {
		return hap.Reply(http.StatusBadRequest).WithHelp("系统固定条目的写权限不可更改")
	}
	rec := dbop.QueryRow(cf.DB(), `SELECT path,is_home FROM session_paths WHERE id=? AND session_id=?`, id, sid)
	if rec == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("路径ID=%d不存在或不属于当前会话", id)
	}
	if !writable && rec.Int("is_home") != 0 {
		return hap.Reply(http.StatusBadRequest).WithHelp("项目目录必须可写")
	}
	if writable {
		if reason := writableRejected(uid, sid, rec.Str("path")); reason != "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("%s", reason)
		}
	}
	wv := 0
	if writable {
		wv = 1
	}
	dbop.Exec(cf.DB(), `UPDATE session_paths SET writable=? WHERE id=? AND session_id=?`, wv, id, sid)
	applySessionPathPerms(sid)
	for _, e := range listDrawerEntries(uid, sid) {
		if e.ID == id {
			return hap.Reply(http.StatusOK).WithData(e)
		}
	}
	return hap.Reply(http.StatusNotFound).WithHelp("路径ID=%d不存在或不属于当前会话", id)
}

func registerPaths() {
	hap.Register(api.New("/api/paths/{sid}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("pid").WithHelp("抽屉条目ID；不传=列抽屉，0=浏览文件系统根，>0=浏览条目内部"),
			param.New[string]("dir").WithHelp("pid/root 所代表目录下的子路径"),
			param.New[int64]("hidden").WithHelp("是否包含点开头的条目（默认 0=隐藏）"),
			param.New[string]("base").WithHelp("picker 自定义根路径（绝对路径）；pid=0 时生效，pid>0 时忽略"),
		).WithActions(requireLogin, handleGetPaths).WithHelp(
			"会话路径资源：默认列抽屉条目；带 pid 参数时浏览文件系统（pid=0=根，pid>0=条目内部）"),

		handler.POST().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[string]("path").IsRequired().WithHelp("要加入抽屉的目录绝对路径"),
			param.New[bool]("create").WithHelp("path 不存在时自动创建（仅限最末一段；父目录必须存在）"),
			param.New[bool]("home").WithHelp("设为/更换项目根目录（原子换绑）；无 project home 时首个添加目录自动成为 home"),
		).WithActions(requireLogin, handleAddPath).WithHelp("向会话文件抽屉加入一条路径（create=true 允许自动 mkdir；home=1 设为项目根目录）"),

		handler.DELETE().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("id").IsRequired().WithHelp("抽屉条目 ID（query 参数）"),
		).WithActions(requireLogin, handleDeletePath).WithHelp("从会话文件抽屉移除一条路径"),
	))

	hap.Register(api.New("/api/paths/{sid}/writable").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[int64]("id").IsRequired().WithHelp("抽屉条目 ID"),
			param.New[bool]("writable").IsRequired().WithHelp("是否允许写入（true=可写，false=只读）"),
		).WithActions(requireLogin, handleSetPathWritable).WithHelp("开关会话文件抽屉某条路径的写权限"),
	))
}

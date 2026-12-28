package serve

import (
	"os"
	"path/filepath"
	"strings"

	"bty/task"

	"go.xrfang.cn/act"
	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
	"go.xrfang.cn/sandbox"
)

const envPrefix = "SANDBOX_"

// sessionPaths 是会话的授权路径集合。
type sessionPaths struct {
	Home    string   // 项目目录（is_home=1），授予 RWX；决定沙箱 pwd 与 fs 相对路径根
	Sandbox string   // 用户的持久沙箱 /root，跨 session 共享（<root>/<login>/sandbox）
	RW      []string // 可写目录集合（含 Home 与 Sandbox）
	RO      []string // 只读目录集合（已剔除落在可写目录之下的条目）
}

// sandboxPathSets 汇总沙箱 cfg 的 RwxPaths/RoPaths 全量集合：
// 建配置与权限热更新共用同一份计算，保证两侧判定一致。
func sandboxPathSets(paths sessionPaths, extraRO ...string) (rwx, rox, ro []string) {
	rwx = append(rwx, paths.Sandbox, paths.Home)
	rwx = append(rwx, "/dev/null", "/dev/zero", "/dev/random", "/dev/urandom")
	rwx = append(rwx, paths.RW...)
	// 系统二进制目录只读但必须可执行，否则 Landlock 会拒绝 exec shell。
	rox = append(rox, "/usr", "/bin", "/lib", "/lib64")
	// 纯数据目录只读不可执行。
	ro = append(ro, paths.RO...)
	ro = append(ro, extraRO...)
	// 全局 skill 附件可读不可执行：脚本由沙箱内的系统解释器启动。
	ro = append(ro, skillsRoot())
	// 默认只读开放宿主 environment.d 目录：环境变量本体经 SANDBOX_ 前缀白名单注入，
	// 此处允许沙箱内直接查看原始定义（目录不存在时 landlock 规则自动忽略）。
	if hd, err := os.UserHomeDir(); err == nil {
		ro = append(ro, filepath.Join(hd, ".config", "environment.d"))
	}
	return dedupPaths(rwx), dedupPaths(rox), dedupPaths(ro)
}

// dedupPaths 去重并保序（顺序影响 prompt 前缀稳定性）。
func dedupPaths(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// sandboxHostMounts 是沙箱从宿主 bind 进来的只读文件清单（来源→目的地同路径）。
// 抽成包级变量供 newSandboxConfig 与 prepare 自检共用，避免两处各写一份。
var sandboxHostMounts = []sandbox.Mount{
	{Src: "/etc/group", Dst: "/etc/group"},
	{Src: "/etc/hostname", Dst: "/etc/hostname"},
	{Src: "/etc/hosts", Dst: "/etc/hosts"},
	{Src: "/etc/inputrc", Dst: "/etc/inputrc"},
	{Src: "/etc/localtime", Dst: "/etc/localtime"},
	{Src: "/etc/login.defs", Dst: "/etc/login.defs"},
	{Src: "/etc/nsswitch.conf", Dst: "/etc/nsswitch.conf"},
	{Src: "/etc/passwd", Dst: "/etc/passwd"},
	{Src: "/etc/resolv.conf", Dst: "/etc/resolv.conf"},
	{Src: "/etc/shells", Dst: "/etc/shells"},
	{Src: "/etc/ssl/certs", Dst: "/etc/ssl/certs"},
	{Src: "/etc/ssl/openssl.cnf", Dst: "/etc/ssl/openssl.cnf"},
}

// newSandboxConfig 按生产一致的语义构造沙箱配置：持久化 Home + per-session WorkDir。
// 抽出供测试断言用（chat 包内部可见）。
func newSandboxConfig(paths sessionPaths, extraRO ...string) *sandbox.Config {
	// WorkDir 是当前 session 的 workdir（仍是 per-session）；无项目目录时回退到 /root，
	// 避免空 WorkDir 让沙箱进程落回服务进程的 cwd。
	wd := paths.Home
	if wd == "" {
		wd = paths.Sandbox
	}
	c := &sandbox.Config{
		// 持久化的用户 /root：跨 session 共享（go 缓存、bash 历史等会留在这里）
		HomeDir: paths.Sandbox,
		WorkDir: wd,
		// /tmp 走持久路径 paths.Sandbox/tmp，与 /root 同源、同生命周期：
		//   - 用户间隔离（同 paths.Sandbox 的 per-user 沙箱天然不串）
		//   - 跨 session 共享：apt/pip/go 缓存、解压中间产物等可累积复用
		//   - 沙箱内仍 bind 到 /tmp，不暴露宿主 /tmp（无 symlink/TOCTOU）
		TempDir: filepath.Join(paths.Sandbox, "tmp"),
	}
	rwx, rox, ro := sandboxPathSets(paths, extraRO...)
	c.RwxPaths.Set(rwx...)
	c.RoxPaths.Set(rox...)
	c.RoPaths.Set(ro...)

	// 沙箱环境变量白名单：仅透传父进程（systemd user 服务）中带 SANDBOX_ 前缀的变量，
	// 其余一律不进入沙箱，避免启动者 shell 中的敏感变量泄漏给所有沙箱用户。
	c.Environ = []string{
		"PATH=/root/bin:/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin",
		"GOPROXY=https://goproxy.cn,direct",
		"NPM_CONFIG_REGISTRY=https://registry.npmmirror.com",
		"PIP_INDEX_URL=https://pypi.tuna.tsinghua.edu.cn/simple",
	}
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, envPrefix) {
			c.Environ = append(c.Environ, e[len(envPrefix):])
		}
	}
	c.Mounts = sandboxHostMounts
	c.Network.Bypass = true
	return c
}

// dirHasContent 判断目录是否有内容：只有确定「不存在」才返回 false，其余一切不确定
// 情况（Stat 因权限/临时 I/O 错误失败、路径不是目录、ReadDir 失败）都按有内容返回
// true——保守保留，避免把用户的隐式 workdir 授权记录误删。
func dirHasContent(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	if !fi.IsDir() {
		return true
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return true
	}
	return len(entries) > 0
}

// switchSessionHome 永久切换会话 project home 到 newWorkdir：旧 is_home 行降级为
// 只读条目（隐式 workdir 为空则删除、有内容则降级为只读条目保留），再写入新 home 行；并在会话 guard 实例上
// 「删旧 home 写权限 + 加新 home 写权限」（修复旧全局态只加不删导致的跨会话写权限
// 泄漏），并重建项目分区 skill 索引。供 task.SessionCtx 回调。
// 成功后删除 hist 目录下 prompt.ctx，使下一回合 loadStaticPrompt 以新 home 重建。
//
// rebuildSkillIndex 必须在事务提交之后调用：事务持有 botany.db 写锁，而该函数
// 内部经 cf.DB() 连接池另取连接写 skill 表，嵌套调用会写-写自等待直至
// SQLITE_BUSY panic（skill 索引是 FS 派生缓存，无原子性要求，事务外执行安全）。
func switchSessionHome(login, sid, newWorkdir string, g *tools.Guard) error {
	if err := os.MkdirAll(newWorkdir, 0o755); err != nil {
		return err
	}
	// 事务只覆盖 session_paths 的替换；rebuildSkillIndex 必须在提交后调用
	// （见上方 doc comment：事务持写锁 + 函数内部走连接池会自死锁）
	var oldHome string
	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	func() {
		tx, done := dbop.Begin(cf.DB())
		defer done(nil)
		if rec := dbop.QueryRow(tx, `SELECT path FROM session_paths WHERE session_id=? AND is_home=1`, sid); rec != nil {
			oldHome = rec.Str("path")
		}
		switch {
		case oldHome == newWorkdir:
			// 已是目标目录：只归一化写权限，避免同路径 UNIQUE 冲突
			dbop.Exec(tx, `UPDATE session_paths SET is_home=1, writable=1 WHERE session_id=? AND path=?`, sid, newWorkdir)
		case oldHome == implicitHome:
			// 隐式 workdir 为空则直接删除；有内容则降级为只读条目保留
			if dirHasContent(oldHome) {
				dbop.Exec(tx, `UPDATE session_paths SET is_home=0, writable=0 WHERE session_id=? AND is_home=1`, sid)
			} else {
				dbop.Exec(tx, `DELETE FROM session_paths WHERE session_id=? AND is_home=1`, sid)
			}
		default:
			// 被换下的原项目目录降级为只读
			dbop.Exec(tx, `UPDATE session_paths SET is_home=0, writable=0 WHERE session_id=? AND is_home=1`, sid)
		}
		if oldHome != newWorkdir {
			dbop.Exec(tx, `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, newWorkdir)
		}
	}()
	// guard 更新在事务提交后执行：删旧加新均落本会话 guard 实例，不污染其他会话
	if oldHome != "" && oldHome != newWorkdir {
		g.Del(oldHome)
	}
	act.Assert(g.AddRW(newWorkdir))
	// home 已永久切换，刷新 meta 让 proj 随 jsonl 归档走（事务已提交，cf.DB() 可读到新值）。
	if err := setSessionMeta(sessionOwner(sid), sid); err != nil {
		return err
	}
	rebuildSkillIndex(newWorkdir)
	// 广播 workdir-switched：前端同步侧栏 proj 与抽屉 workdir（隐式自动切换场景）
	getOrCreate(sid).EmitMeta(metaEvent{Type: "workdir-switched", Proj: newWorkdir})
	// 删除缓存的系统提示词：其中项目结构/skill 分区指向旧 home，需以新 home 重建
	_ = os.Remove(filepath.Join(userDataDir(login), sid, "prompt.ctx"))
	// 沙箱 cfg 与 guard 同源重算：旧 home 的写权限也要从 landlock 集合里摸除
	applySessionPathPerms(sid)
	return nil
}

// setupToolbox 返回 agent 工具集（filesystem / http / time / browser / sqlite / sandbox）。
//
// paths 是会话的授权路径集合：
//   - Home 是项目目录（is_home=1），授予 RWX，并作 fs 工具的相对路径根
//   - Sandbox 是该用户跨 session 共享的沙箱 /root，授予 RWX 并 bind-mount 到
//     沙箱内的 /root；类比单用户多 terminal 的 HOME——go 模块缓存、bash 历史、
//     ~/.cache 等落在这里，下次 session 直接复用。
//   - RW / RO 是抽屉里各普通目录各自的写权限归一化后的两个集合
//
// Home = 用户在 picker 中选定的项目目录（外置于 botany）；对话容器未 picker 时，
// 由 ensureImplicitHome 惰性派生 <root>/<login>/<sid>/workdir（botany 内部隐式 workdir）。
//
// 沙箱内 /root = Sandbox（持久化，跨 session 共享）；
// 当前工作目录（WorkDir）会设为 Home，因此沙箱进程默认就在项目中工作。
func setupToolbox(paths sessionPaths, acc task.TaskAccum, login, sid string) (toolbox []*tool.Tool, err error) {
	defer act.Catch(&err)
	act.Assert(paths.Sandbox != "", "sandbox home not set")
	// fs 工具相对路径根：项目目录；无项目目录时回退到 /root，root 必须非空——
	// 空 root 会让相对路径解析落到服务进程的 cwd。
	root := paths.Home
	if root == "" {
		root = paths.Sandbox
	}
	act.Assert(root != "", "toolbox root not set")
	// 会话级 guard 实例：本会话所有 fs/sqlite/browser/image 工具的路径校验都落到
	// 这个实例上，会话结束（toolbox 重建/替换）即随之回收，写权限不再跨会话泄漏。
	// RW/RO 已含项目目录、沙箱、会话历史目录与 uploads；Sandbox 恒可写，
	// 保证 guard 不会退化成空守卫。
	rw := dedupPaths(append([]string{paths.Sandbox}, paths.RW...))
	g := tools.NewGuard()
	act.Assert(g.AddRW(rw...))
	act.Assert(g.AddRO(paths.RO...))
	tempPath := filepath.Join(paths.Sandbox, "tmp")
	// 虚拟路径映射：fs 与 browser 工具共用同一套（pathguard.Deref 解引用）
	pathMap := map[string]string{"/root": paths.Sandbox, "/tmp": tempPath}
	toolbox = tools.FileSystem(root, pathMap, g)
	toolbox = append(toolbox, tools.NewHTTPClient().Tools()...)
	toolbox = append(toolbox, tools.Time()...)
	cacheDir := filepath.Join(tempPath, "browser_cache")
	toolbox = append(toolbox, tools.Browser(cacheDir, pathMap, g, login+"/"+sid)...)
	toolbox = append(toolbox, tools.ImageRead(g))
	toolbox = append(toolbox, tools.SQLite(g)...)
	// 隐式临时 workdir（未绑定项目目录）下 skill_manage 的项目分区拒绝；
	// 空 home（空窗期理论可达）同样视为未绑定：否则 workdir="" 会被 resolveToolScope
	// 当成 global 分区，admin 的"项目"保存会静默落全局。
	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	implicit := paths.Home == "" || paths.Home == implicitHome
	// 任务拆解机制：task_* 工具集（tasks.db 物理隔离于沙箱之外，LLM 只能经工具读写）
	// SessionCtx 携带会话 workdir：task_get 异目录告警、task_next_step 隐式自动切换
	// 沙箱 cfg 在下方创建；闭包延迟到回合内才执行，届时非 nil。
	// 隐式 workdir 切换时同步改写共享 cfg：landlock 规则每次沙箱调用现算，
	// 同回合内下一次调用即生效，消除「切换当回合沙箱仍绑旧目录」的失败窗口。
	var sbxCfg *sandbox.Config
	sc := &task.SessionCtx{
		Workdir:  paths.Home,
		Implicit: implicit,
		// 自动换绑会把目标设为可写 home：边界只含可写目录（RW ∪ Home），RO 不得提权
		AuthorizedDirs: dedupPaths(append(append([]string{}, paths.RW...), paths.Home)),
		ResolvePath:    filepath.EvalSymlinks,
		SwitchWorkdir: func(newWorkdir string) error {
			if err := switchSessionHome(login, sid, newWorkdir, g); err != nil {
				return err
			}
			if sbxCfg != nil {
				sbxCfg.WorkDir = newWorkdir
				sbxCfg.RwxPaths.Add(newWorkdir)
			}
			return nil
		},
		WorkdirValidator: validateTaskWorkdir,
		// 系统任务（升级迁移）workdir 指向数据目录：进入前在本会话 guard 上重新授权，
		// 幂等；授权随会话 guard 生命周期回收，不再污染其他会话
		EnsureSystemTaskAuth: func() error { return g.AddRW(cf.Path()) },
	}
	toolbox = append(toolbox, task.Tools(tasksStore, acc, sc)...)
	// skill 正文按需取回：skill_load 按项目目录分区查找；pref 正文由 pref_load 按会话用户查找
	// 写侧同理：skill 工具由构造期闭包绑定 paths.Home，LLM 无法表达写全局分区的意图；
	// pref 工具绑定 login，以 login 作为 DB 键天然隔离，无需额外权限判断。
	// skill 写侧另需 admin（与设置页 requireAdmin 同权，非 admin 一律拒绝）；
	// pref 写侧无需——设置页本就是 requireSelfOrAdmin，绑定 login 即同权。
	toolbox = append(toolbox, newLoadSkillTool(login, paths.Home, sid), newLoadPrefTool(login, sid),
		newManageSkillTool(paths.Home, login, implicit), newManagePrefTool(login), newSendNotificationTool(sid))
	// 可配置工具（搜索等）：按 config 表用户填值挂载，未配置者跳过，避免 LLM
	// 看到永远失败的工具。
	toolbox = append(toolbox, providerTools()...)

	cfg := newSandboxConfig(paths, sandboxRoPaths(cf.DB())...)
	cfg.AbiVer = sandboxAbiVer(cf.DB())
	sbxCfg = cfg
	toolbox = append(toolbox, tools.NewSandbox(cfg))
	// 登记本回合的运行态句柄：写权限开关由此对 guard 与 cfg 就地热更新
	registerSessionPerms(sid, &sessionPermHandle{g: g, cfg: cfg, grw: rw, gro: paths.RO})
	return toolbox, nil
}

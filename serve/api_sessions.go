package serve

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/dbop/v2/sqlite"

	"uuid"

	"go.xrfang.cn/act"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	"go.xrfang.cn/openai"
)

// historyMsg 是返回给前端的单条历史消息（简化格式）。
//
// Images 字段：仅对 user role 有意义。jsonl 自包含 base64 dataURL（由 buildUserMessage
// 写入），前端用 <img src="data:..."> 直接渲染，0 HTTP 请求。
// 当前只把 image_url 透出；未来扩展到 pdf 等时按 cp.Type 分发即可。
type historyMsg struct {
	ID        string        `json:"id"`
	Role      string        `json:"role"`
	Content   string        `json:"content"`
	Reasoning string        `json:"reasoning,omitempty"`
	Model     string        `json:"model,omitempty"`
	Vendor    string        `json:"vendor,omitempty"`
	Time      int64         `json:"time"`
	Images    []string      `json:"images,omitempty"`
	ToolCalls []historyTool `json:"tool_calls,omitempty"`
	Active    uint64        `json:"active,omitempty"`
	Seq       int           `json:"seq,omitempty"` // raw jsonl 序号（0-based），消息导航定位用
	// Params 是本轮实际发送给模型的生成参数，取自消息自带 Params（随 jsonl 落盘，
	// 与 msg-committed 事件同源）。仅 user 消息可能有；没发参数的老会话省略。
	Params *paramsWire `json:"params,omitempty"`
	// Error 是本条 assistant 消息承载的终止错误（jsonl 中 role:"meta" 的记录）。
	// 本轮有 assistant 输出时并入该消息；无输出时由 buildHistory 合成独立错误消息承载。
	Error *chatError `json:"error,omitempty"`
}

// historyTool 是 historyMsg 里承载的单条 tool call 元数据。
// Arguments / Result 不在此返回（避免 fs_write.content / sandbox 大输出进前端 JS heap），
// 前端展开折叠时按需通过 GET /api/sessions/{id}/tool-detail/{tool_id} 拉取。
type historyTool struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Summary   string `json:"summary,omitempty"`    // 后端算好的 header 内嵌摘要（替代前端 summarizeTool）
	Status    string `json:"status"`               // "success" | "warn" | "failed"（按工具返回信封判定）
	ArgsLen   int    `json:"args_len,omitempty"`   // 折叠区"参数"提示长度用
	ResultLen int    `json:"result_len,omitempty"` // 折叠区"返回"提示长度用
	Error     string `json:"error,omitempty"`      // 体积小直接给，便于失败时 UI 渲染
}

// handleListSessions 返回当前用户的 session 列表（不含消息）。
// 列表中含 streaming 字段（0/1）：后端 in-memory 的 cancels 注册表反映
// 当前是否有 runChat 在跑。重载前端用它恢复 sidebar 红边条 + send 停止按钮。
func handleListSessions(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	// proj 子查询：取 is_home=1 行（project home）；无则空串（空窗期）。
	// origin='' 过滤定时任务执行会话：它们只承载无人值守回合，不进入侧栏。
	cutoff := time.Now().Unix() - 30*24*3600
	rows := dbop.Query(cf.DB(), `SELECT s.id,s.title,s.unread,s.pinned,s.created,s.updated,
	    (SELECT COALESCE(p.path, '') FROM session_paths p WHERE p.session_id=s.id AND p.is_home=1 LIMIT 1) AS proj
	    FROM sessions s WHERE s.user_id=? AND s.origin='' AND s.updated>=?
	    ORDER BY s.pinned DESC, s.updated DESC`, uid, cutoff)
	sessions := dbop.FetchRows(rows)
	// 锁态以实态为准（钥匙按用户唯一，不随会话走）：一次实态校准供整列表共用
	escape := escapeStateField(uid)
	// 上下文容量按用户可见的 vendor/model 查一次，循环内逐会话算占用率
	sizes := modelContextSizes(cf.DB(), uid)
	// in-memory 检查（cancels map 是单进程）；循环 O(1) 查可接受
	for _, s := range sessions {
		s["created"] = s.Int("created")
		s["updated"] = s.Int("updated")
		sid, _ := s["id"].(string)
		if IsActive(sid) {
			s["streaming"] = "1"
		} else {
			s["streaming"] = "0"
		}
		// 会话最后使用模型（发送即权威，in-memory）：命中才加 key，前端可选字段兼容
		if v, ok := SessionModel(sid); ok {
			s["last_vendor"] = v.Vendor
			s["last_model"] = v.Name
		}
		// 上下文占用率：命中才加 key，前端可选字段兼容
		if pct := sessionCtxPct(cf.DB(), sid, sizes); pct >= 0 {
			s["ctx_pct"] = pct
		}
		s["escape"] = escape
	}
	return hap.Reply(http.StatusOK).WithData(sessions)
}

// handleSessionMeta GET /api/sessions/{id}/meta
//
// 单会话元信息（字段与列表一致）。与 handleListSessions 不同，本接口不按 origin 过滤：
// 定时任务的执行会话不在侧栏显示，但 task 详情页需要拿它的标题等
// 元信息才能切入查看。归属校验用 user_id 同查，非本人会话一律 404。
func handleSessionMeta(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	rec := dbop.QueryRow(cf.DB(), `SELECT s.id,s.title,s.unread,s.pinned,s.created,s.updated,
	    (SELECT COALESCE(p.path, '') FROM session_paths p WHERE p.session_id=s.id AND p.is_home=1 LIMIT 1) AS proj
	    FROM sessions s WHERE s.id=? AND s.user_id=?`, sid, uid)
	if rec["id"] == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	rec["created"] = rec.Int("created")
	rec["updated"] = rec.Int("updated")
	if IsActive(sid) {
		rec["streaming"] = "1"
	} else {
		rec["streaming"] = "0"
	}
	// 会话最后使用模型（发送即权威，in-memory）：命中才加 key，前端可选字段兼容
	if v, ok := SessionModel(sid); ok {
		rec["last_vendor"] = v.Vendor
		rec["last_model"] = v.Name
	}
	// 上下文占用率：命中才加 key，前端可选字段兼容
	if pct := sessionCtxPct(cf.DB(), sid, modelContextSizes(cf.DB(), uid)); pct >= 0 {
		rec["ctx_pct"] = pct
	}
	rec["escape"] = escapeStateField(uid)
	return hap.Reply(http.StatusOK).WithData(rec)
}

// gcEmptySessions 删除本 user 除 keep 外所有空 session（有行无 jsonl），
// 返回被删除的 sid 列表，随 createSession 响应回传给前端即时更新侧栏。
// 触发点唯一：创建新会话后同步执行——用户既已新建，旧空 session 必然被抛弃。
// IsActive 防护保证正在跑 runChat 的 session 绝不删；
// 定时任务执行会话（origin='scheduled'）不参与本 GC：其生命周期由执行记录决定。
// 30 天窗口 + LIMIT 与列表查询对齐，防海量历史行阻塞本次请求。
func gcEmptySessions(uid uint64, keep string) (removed []string) {
	defer act.Catch(nil)
	login := LoginOf(uid)
	cutoff := time.Now().Unix() - 30*24*3600
	rows := dbop.Query(cf.DB(), `SELECT id FROM sessions
		WHERE user_id=? AND origin='' AND updated>?
		ORDER BY created ASC LIMIT 200`, uid, cutoff)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		sid := r.Str("id")
		if sid == keep || IsActive(sid) || !isJsonlMissing(login, sid) {
			return true
		}
		// session_paths 靠 sessions.id 的 ON DELETE CASCADE 连带清理
		dbop.Exec(cf.DB(), `DELETE FROM sessions WHERE id=?`, sid)
		DeleteSessionModel(sid)
		removed = append(removed, sid)
		// 广播给该用户所有 tab：即时从侧栏移除；持有该 sid 的 tab 回到空状态
		getOrCreate(sid).EmitMeta(metaEvent{Type: "session-deleted"})
		return true
	})
	return
}

// isJsonlMissing 判断该 session 是否还没有 jsonl 历史文件（即"空 session"）。
//
// 设计依据：消息物理存在 sessionRoot/<login>/<sid>/history.jsonl 文件里（无 DB 表）。
// runChat 入口处 history.Folder.Bind 会用 O_CREATE 创建一个（可能为空的）
// jsonl 文件——所以"文件存在"等价于"已被 chat 触过"，无论里面是否真的有内容。
// "空 session" 因此严格定义为：sessions 表有行 AND jsonl 文件不存在。
func isJsonlMissing(login string, sid string) bool {
	fp := SessionPath(login, sid)
	_, err := os.Stat(fp)
	return errors.Is(err, os.ErrNotExist)
}

// handleCreateSession 创建一个全新的空 session（不复用已有行）。
//
// 设计目标：让前端在新会话空状态就能拿到 sid 来配置抽屉（session_paths），
// 不必等用户发送首条消息才由 WS 隐式创建。
//
// 绝不复用旧 session id：空行复用会把旧行的 title/paths/updated 一并继承，
// 造成新会话串上旧会话的元数据。空行收敛职责由 gcEmptySessions 承担
// （每次创建后按需后台清理）。
//
// 创建即落 project home（ensureImplicitHome 惰性派生），随响应回传给前端；
// 用户仍可通过 picker 添加/更换目录。
func handleCreateSession(a *arg.Args, w http.ResponseWriter, r *http.Request) (res any) {
	uid := arg.GetContext[uint64](a, "uid")
	tx, done := dbop.Begin(cf.DB())
	var afterCommit func()
	var removed []string
	// 建全新 session，不复用任何已有行；标题留空（随后由异步标题生成替换）
	u := uuid.NewV7()
	sid := u.String()
	dbop.Exec(tx, `INSERT INTO sessions (id,user_id,title) VALUES (?,?,?)`,
		sid, uid, "")

	// afterCommit 里同步跑 GC 填充 removed；defer 在 done 之后重写 res，
	// 让被删 sid 列表随本响应返回（res 先行赋值是为提交失败路径兜底）
	defer func() {
		done(afterCommit)
		// 创建即落 project home：欢迎页直发首条消息走 REST 建会话（不走 WS
		// session 事件），前端靠本响应同步渲染侧栏 proj 与抽屉 workdir。
		home := ensureImplicitHome(uid, sid)
		res = hap.Reply(http.StatusOK).WithData(map[string]any{
			"id":      sid,
			"title":   "",
			"home":    home,
			"removed": removed,
		})
	}()

	afterCommit = func() {
		// 建 per-session 目录：history.jsonl / future 文件落在这里。
		// project home 由 defer 里的 ensureImplicitHome 落库。
		sdir := SessionDir(LoginOf(uid), sid)
		act.Assert(os.MkdirAll(sdir, 0755))
		removed = gcEmptySessions(uid, sid)
	}

	res = hap.Reply(http.StatusOK).WithData(map[string]any{
		"id":    sid,
		"title": "",
	})
	return
}

// 近期项目返回上限（前端单行展示，超出由前端截断）
const recentProjectLimit = 16

// handleListRecentProjects 返回当前用户最近使用过的项目目录（欢迎页"近期项目"）。
//
// 数据源：session_paths 中 is_home=1 的行，按所属 session 的 updated 倒序。
//   - 排除派生 workdir：ensureImplicitHome 会给 chat/ask 会话惰性写入
//     <userDataDir>/<sid>/workdir 作为 home，这些不是真实项目，按前缀排除。
//   - GROUP BY path 去重：同一项目的多个 session 只保留最近的一个 sid（clone 参照）。
//   - 磁盘过滤：目录已被删除的条目直接剔除，避免死 chip。
//   - fs_root 过滤：sys.fs_root 非空时剔除物理路径不在其内的项目（fail-closed）。
func handleListRecentProjects(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	login := LoginOf(uid)
	// sys.fs_root 非空时只显示落在其物理路径内的项目；fs_root 配置了但解析失败
	// 按 fail-closed 返回空列表。与 clone/browsePath 的解析方式保持一致。
	fsRootSet := false
	var fsRootPhys string
	if v := sysFsRoot(cf.DB()); v != "" {
		fsRootSet = true
		if p, err := filepath.EvalSymlinks(v); err == nil {
			fsRootPhys = p
		}
	}
	if fsRootSet && fsRootPhys == "" {
		return hap.Reply(http.StatusOK).WithData(nil)
	}
	rows := dbop.Query(cf.DB(), `
	    SELECT sp.session_id, sp.path, MAX(s.updated)
	    FROM session_paths sp JOIN sessions s ON s.id = sp.session_id
	    WHERE s.user_id=? AND sp.is_home=1 AND sp.path NOT LIKE ?
	    GROUP BY sp.path ORDER BY MAX(s.updated) DESC LIMIT ?`,
		uid, userDataDir(login)+"/%", recentProjectLimit)
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var sid, path string
		var lastUsed int64
		if rows.Scan(&sid, &path, &lastUsed) != nil {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if fsRootSet {
			if p, err := filepath.EvalSymlinks(path); err != nil ||
				(p != fsRootPhys && !strings.HasPrefix(p, fsRootPhys+string(filepath.Separator))) {
				continue
			}
		}
		items = append(items, map[string]any{"sid": sid, "path": path, "last_used": lastUsed})
	}
	return hap.Reply(http.StatusOK).WithData(items)
}

// handleCloneSession 克隆一个已有 session 的路径授权配置到新 session。
//
// 复制源 session 的全部 session_paths 行（project home + 额外授权目录），
// 消息历史不复制——新 session 从空白对话开始。其余行为（uuid v7、默认标题、
// per-session 目录、GC）与 handleCreateSession 一致。
func handleCloneSession(a *arg.Args, w http.ResponseWriter, r *http.Request) (res any) {
	uid := arg.GetContext[uint64](a, "uid")
	src := arg.Get[string](a, "id")
	// 校验源 session 归属
	row := cf.DB().QueryRow(`SELECT user_id FROM sessions WHERE id=?`, src)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	login := LoginOf(uid)
	// sys.fs_root 非空时只复制落在其物理路径内的授权；源路径解析失败或越界
	// 一律丢弃（fail-closed），任一行被丢弃则响应带 demoted 提示前端降级。
	// home 被剔除时新会话无 home，由 ensureImplicitHome 回退到 fs_root 本身。
	fsRootPhys := ""
	if v := sysFsRoot(cf.DB()); v != "" {
		if p, err := filepath.EvalSymlinks(v); err == nil {
			fsRootPhys = p
		}
	}
	demoted := false
	var kept [][3]any
	if rows := dbop.Query(cf.DB(), `SELECT path, is_home, writable FROM session_paths
	    WHERE session_id=? AND path NOT IN (?,?)`, src, userDataDir(login), userHomePath(login)); rows != nil {
		defer rows.Close()
		for rows.Next() {
			var path string
			var isHome, writable int
			if rows.Scan(&path, &isHome, &writable) != nil {
				continue
			}
			if fsRootPhys != "" {
				p, err := filepath.EvalSymlinks(path)
				if err != nil || (p != fsRootPhys && !strings.HasPrefix(p, fsRootPhys+string(filepath.Separator))) {
					demoted = true
					continue
				}
			}
			kept = append(kept, [3]any{path, isHome, writable})
		}
	}
	tx, done := dbop.Begin(cf.DB())
	var afterCommit func()
	var removed []string
	// 建全新 session 并复制路径授权（home + extras），排除系统固定条目路径；新 sid 不会撞 UNIQUE(session_id,path)
	sid := uuid.NewV7().String()
	dbop.Exec(tx, `INSERT INTO sessions (id,user_id,title) VALUES (?,?,?)`,
		sid, uid, "")
	hasHome := false
	for _, kv := range kept {
		dbop.Exec(tx, `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,?,?)`,
			sid, kv[0], kv[2], kv[1])
		hasHome = hasHome || kv[1] == 1
	}
	// home 被剔除（或源会话本就无 home）且 fs_root 生效时，直接以 fs_root 为 home，
	// 保证进入会话即有 workdir，而不是等首条消息触发 ensureImplicitHome。
	if fsRootPhys != "" && !hasHome {
		dbop.Exec(tx, `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`,
			sid, fsRootPhys)
	}
	defer func() {
		done(afterCommit)
		if removed != nil {
			res = hap.Reply(http.StatusOK).WithData(map[string]any{
				"id":      sid,
				"title":   "",
				"removed": removed,
				"demoted": demoted,
			})
		}
	}()
	afterCommit = func() {
		sdir := SessionDir(LoginOf(uid), sid)
		act.Assert(os.MkdirAll(sdir, 0755))
		// 克隆会话复制了 session_paths（含 is_home=1），刷新 meta 让 proj 随 jsonl 归档走。
		act.Assert(setSessionMeta(uid, sid))
		removed = gcEmptySessions(uid, sid)
	}
	res = hap.Reply(http.StatusOK).WithData(map[string]any{
		"id":      sid,
		"title":   "",
		"removed": removed,
		"demoted": demoted,
	})
	return
}

// 分页页大小：首屏 tail 与后续 before 请求都按此批量返回可见消息
const historyPageSize = 20

// handleGetSession 加载指定 session 的消息历史（游标分页）。
//
// 查询参数：
//   - tail=N   取末尾 N 条可见消息（首次加载）
//   - before=C 取 raw offset < C 的末尾 N 条可见消息（加载更早）
//
// 分页响应：{ messages, cursor, has_more }。
//   - cursor：本页最老可见消息的 raw offset，作为下次 before 参数
//   - has_more：是否还有更早未返回的可见消息
//
// 游标用 raw 行号（= idx 数组下标）而非 time：同秒消息无边界歧义，
// cursor 严格单调递减，前端 prepend 无需按 id 去重。
func handleGetSession(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	// 校验归属
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	// 读取 history.jsonl 历史
	hs, err := newHistorySession(uid, sid)
	if err != nil {
		return historyError(err)
	}

	// title 为空时静默兜底生成一次：不 toast、不重试、出错静默；失败后下次点击再触发。
	// 与后台重试共用 in-flight 去重（silentGenerateTitle 内 tryAcquire）。
	if sessionTitle(sid) == "" {
		go silentGenerateTitle(uid, sid, firstUserText(hs))
	}

	// 读分页 query 参数。
	// hap v2 的 arg.Has/Get 只读 handler 注册的参数，未注册的 query 值会落到 xtra。
	// tail/before 是后置参数（首次加载才传），走 param 注册需要类型转换失败时静默回退，
	// 不如直接用 Extra() 读字符串再解析。
	rawTail := a.Extra("tail")
	rawBefore := a.Extra("before")

	want := historyPageSize
	if rawTail != "" {
		if n, err := strconv.Atoi(rawTail); err == nil && n > 0 {
			want = n
		}
	}
	maxRounds := 25
	var p chatParam
	p.Load(cf.DB())
	if p.MaxRounds > 0 {
		maxRounds = p.MaxRounds
	}
	var hms []historyMsg
	var offsets []int
	cursor, hasMore := 0, false
	// tail 模式的 raw 窗口与起始 offset
	var msgs []openai.Message
	var lo int
	if rawBefore != "" {
		// before 模式：读 raw [0, before)，返回其中末尾 want 条可见。
		// has_more = 过滤后可见数 > want（更老可见被丢弃，尚未返回给前端）
		before := 0
		if n, err := strconv.Atoi(rawBefore); err == nil && n > 0 {
			before = n
		}
		if before > 0 {
			msgs, err := hs.Range(0, before)
			if err != nil {
				return historyError(err)
			}
			hms, offsets = buildHistory(sid, msgs, 0, maxRounds)
			hasMore = len(hms) > want
		}
	} else {
		// tail 模式：从末尾 over-fetch（want*2），过滤后不足 want 则扩大，最多 2 轮；
		// 读到最老（lo==0）或可见已够则停。has_more = 丢弃了更老可见 || 更老侧还有 raw
		total, err := hs.Count()
		if err != nil {
			return historyError(err)
		}
		over := want * 2
		for round := 0; ; round++ {
			msgs, err = hs.Range(-over, 0)
			if err != nil {
				return historyError(err)
			}
			lo = max(total-len(msgs), 0)
			hms, offsets = buildHistory(sid, msgs, lo, maxRounds)
			hasMore = len(hms) > want || lo > 0
			if len(hms) >= want || lo == 0 || round >= 2 {
				break
			}
			over *= 2
		}
	}
	if len(hms) > want {
		hms = hms[len(hms)-want:]
		offsets = offsets[len(offsets)-want:]
	}
	if len(hms) > 0 {
		cursor = offsets[0]
	}
	// tail 模式：若 session 正在生成，追加 active 消息（半条消息，带 active=seq）
	if rawBefore == "" && IsActive(sid) {
		if am, ok := getOrCreate(sid).ActiveMsg(); ok {
			hms = append(hms, historyMsg{
				ID:        "active-" + sid + "-" + strconv.FormatUint(am.Seq, 10),
				Role:      "assistant",
				Content:   am.Content,
				Reasoning: am.Reasoning,
				Model:     am.Model,
				Vendor:    am.Vendor,
				Time:      am.Time,
				Active:    am.Seq,
			})
		}
	}
	resp := map[string]any{
		"messages": hms,
		"cursor":   cursor,
		"has_more": hasMore,
		// 锁态以实态为准：进会话页时校准，实态失真自动回收并显示为关
		"escape": escapeStateField(uid),
	}
	return hap.Reply(http.StatusOK).WithData(resp)
}

// buildHistory 把 raw 消息转成可见 historyMsg 列表，并返回每条对应的 raw offset。
// 过滤 system/tool；meta（终止错误）本轮有 assistant 输出时并入该消息，否则合成独立错误消息。
// 遍历顺序即 raw 顺序，offsets[i] 与 hms[i] 一一对应且单调递增。
func buildHistory(sid string, msgs []openai.Message, startOffset, maxRounds int) (hms []historyMsg, offsets []int) {
	// 收集 tool_call_id -> content（用作 result 或 error）。OpenAI jsonl 把工具结果
	// 存在独立的 role:"tool" 消息里（content 是结果文本，"ERROR: " 前缀表示出错），
	// 必须先全量收集，再传给 historyMsgFromInternal 关联到对应 tool_call。
	toolContents := make(map[string]string, len(msgs))
	for _, m := range msgs {
		if m.Role != "tool" || m.ToolCallID == "" {
			continue
		}
		var content string
		for _, cp := range m.Content {
			if cp.Type != "text" || cp.Text == "" {
				continue
			}
			if content != "" {
				content += "\n"
			}
			content += cp.Text
		}
		toolContents[m.ToolCallID] = content
	}
	hms = make([]historyMsg, 0, len(msgs))
	offsets = make([]int, 0, len(msgs))
	for i, m := range msgs {
		// historyMsgFromInternal 通过返回值填 Content/Images（命名返回值），
		// 必须接住——否则 append 的 hm.Content 永远为空，前端气泡只剩 time/model。
		hm := historyMsgFromInternal(m, toolContents)
		if hm.Role != "user" && hm.Role != "assistant" {
			// meta 终止错误：SDK 把原始 err 的第一行作为 FinishReason（如 "529 Service Unavailable"），
			// 剩余（JSON body + stack trace）放 Content。拼回完整串再分类，与实时 error 路径一致。
			if m.Role == "meta" && m.FinishReason != "" {
				var sb strings.Builder
				for _, cp := range m.Content {
					if cp.Type == "text" {
						fmt.Fprintln(&sb, strings.TrimSpace(cp.Text))
					}
				}
				full := strings.TrimSpace(m.FinishReason + "\n" + sb.String())
				t, title, msg := errCategory(full, maxRounds)
				// 有插嘴排队时用户意图是继续对话，取消属预期行为，不重放错误卡片
				if t == "cancel" && HasPending(sid) {
					continue
				}
				_, reqID := parseErrorBody(full)
				ce := chatError{Type: t, Title: title, Message: msg, ReqID: reqID, Detail: full}
				// 取 hms 末尾这条可见消息判定：是 assistant（本轮已有输出）则并入其 segments；
				// 否则（前一条是 user，本轮无输出即报错；或已合成错误气泡后再来一条 meta）
				// 另起独立错误气泡，与实时 error 路径为本轮新建 assistant 气泡一致。
				if n := len(hms); n > 0 && hms[n-1].Role == "assistant" {
					hms[n-1].Error = &ce
				} else {
					hms = append(hms, historyMsg{
						ID:    fmt.Sprintf("err-%d", startOffset+i),
						Role:  "assistant",
						Time:  m.UnixSecs,
						Error: &ce,
					})
					offsets = append(offsets, startOffset+i)
				}
			}
			continue
		}
		// SDK 合成消息不进前端展示（jsonl 落盘保留，分析可用）
		if m.Origin != "" {
			continue
		}
		// hm.Seq 记录该可见消息在 jsonl 中的 raw 序号（0-based），与 offsets 一致，
		// 前端导航据此把导航索引 positions 映射回已加载的 messages。
		hm.Seq = startOffset + i
		hms = append(hms, hm)
		offsets = append(offsets, startOffset+i)
	}
	return hms, offsets
}

// navEntry 是消息导航列表的单个条目：raw 序号 + 正文 snippet。
type navEntry struct {
	Seq     int    `json:"seq"`
	Snippet string `json:"snippet"`
}

// snippetMaxRunes 是 nav snippet 的最大 rune 数，超出截断加省略号。
const snippetMaxRunes = 60

// makeSnippet 从 user 消息正文生成单行预览：只拼 text 段、压连续空白、按 rune 截断。
// 不做 markdown strip——snippet 是提示作用，原样显示也能看懂。
func makeSnippet(m openai.Message) string {
	var b strings.Builder
	for _, cp := range m.Content {
		if cp.Type == "text" && cp.Text != "" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(cp.Text)
		}
	}
	// 剥离 <system-context> 标签（仅供 LLM，不应出现在 UI snippet）
	s := stripSystemContext(b.String())
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > snippetMaxRunes {
		return string(r[:snippetMaxRunes]) + "…"
	}
	return s
}

// handleSessionNav 返回 session 中所有 user 消息的 raw jsonl 序号 + 正文 snippet（消息导航索引）。
// entries[i] 与 positions[i] 一一对应：seq 是 raw 序号（0-based），与 getSessionHistory 的
// seq 字段 / Range(off, n) 的 off 语义一致，前端据此在 user 消息间跳转。
func handleSessionNav(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	// 校验归属（同 handleGetSession）
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	hs, err := newHistorySession(uid, sid)
	if err != nil {
		return historyError(err)
	}

	positions := []int{}
	entriesOut := []navEntry{}
	// idx 侧车只存 offset+role，无法区分 SDK 合成消息（如 length-feedback），
	// 须逐条加载消息体按 Origin 过滤，避免合成文案混入导航索引。
	for _, e := range hs.List("user") {
		msgs, err := hs.Range(e.Index, 1)
		if err != nil || len(msgs) == 0 || msgs[0].Origin != "" {
			continue
		}
		positions = append(positions, e.Index)
		entriesOut = append(entriesOut, navEntry{
			Seq:     e.Index,
			Snippet: makeSnippet(msgs[0]),
		})
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"total":     len(positions),
		"positions": positions,
		"entries":   entriesOut,
	})
}

// handleDeleteSession 删除 session（DB 行 + 磁盘目录）。
//
// 删除语义：rm -rf <sid>/（连同 history.jsonl）。
// session_paths 行的清理由 sessions.id ON DELETE CASCADE 自动完成。
// 若 session 绑定过外部项目目录（project home），删行即解除授权——
// botany 不在磁盘上接触项目目录，等于"放权"。
func handleDeleteSession(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	// 校验归属
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	sdir := SessionDir(LoginOf(uid), sid)
	os.RemoveAll(sdir)
	// 删 DB 行（session_paths 由 CASCADE 自动清）
	sqlite.DeleteRows(cf.DB(), "sessions", dbop.Records{{"id": sid}}, []string{"id"})
	return hap.Reply(http.StatusOK)
}

// handleRenameSession 更新 session 标题（手动重命名）。
func handleRenameSession(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	title := strings.TrimSpace(arg.Get[string](a, "title"))
	if title == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("标题不能为空")
	}
	// 校验归属
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	if utf8.RuneCountInString(title) > 100 {
		title = string([]rune(title)[:100])
	}
	if _, err := updateSession(0, sid, title); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("重命名失败")
	}
	// title 随 history.jsonl 归档走；meta 写失败只记日志，不影响改名主流程
	if err := setSessionMeta(uid, sid); err != nil {
		chatlog("rename title meta fail", "sid", sid, "err", err.Error())
	}
	getOrCreate(sid).EmitMeta(metaEvent{Type: "title-changed", Title: title})
	return hap.Reply(http.StatusOK)
}

// handleTogglePinSession 切换 session 置顶状态。
//
// 校验归属 → UPDATE pinned=1-pinned → 返回新值供前端刷新。
// 置顶项在 listSessions SQL 中按 pinned DESC 排序时排到最前。
func handleTogglePinSession(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	// 校验归属
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	dbop.Exec(cf.DB(), `UPDATE sessions SET pinned=1-pinned WHERE id=?`, sid)
	var pinned int
	row = cf.DB().QueryRow(`SELECT pinned FROM sessions WHERE id=?`, sid)
	if !dbop.Scan(row, &pinned) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"pinned": pinned})
}

func registerSessions() {

	hap.Register(api.New("/api/sessions").WithHandlers(
		handler.GET().WithActions(requireLogin, handleListSessions).WithHelp("获取会话列表"),

		handler.POST().WithActions(requireLogin, handleCreateSession).WithHelp("创建（或复用）空会话"),
	))

	// 搜索路由是字面量路径，Go 1.22 ServeMux 下优先于 /api/sessions/{id}（不会被当成会话 ID）。
	hap.Register(api.New("/api/sessions/search").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("q").WithHelp("搜索关键字（≥2 字符，大小写不敏感，匹配标题与正文）"),
		).WithActions(requireLogin, handleSearchSessions).WithHelp("搜索会话（标题+正文）"),
	))
	hap.Register(api.New("/api/sessions/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleGetSession).WithHelp("加载会话历史"),
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
			param.New[string]("title").IsRequired().WithHelp("新标题"),
		).WithActions(requireLogin, handleRenameSession).WithHelp("重命名会话"),
		handler.DELETE().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleDeleteSession).WithHelp("删除会话"),
	))
	hap.Register(api.New("/api/sessions/{id}/tool-detail/{tool_id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
			param.New[string]("tool_id").IsRequired().WithHelp("tool_call ID"),
		).WithActions(requireLogin, handleToolDetail).WithHelp("tool call 详情（折叠展开时按需装载 arguments / result）"),
	))
	hap.Register(api.New("/api/sessions/{id}/meta").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleSessionMeta).WithHelp("单会话元信息（不按 origin 过滤，供 task 详情页切入执行会话）"),
	))
	hap.Register(api.New("/api/sessions/{id}/nav").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleSessionNav).WithHelp("消息导航索引"),
	))
	hap.Register(api.New("/api/sessions/{id}/pin").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleTogglePinSession).WithHelp("切换会话置顶状态"),
	))
	hap.Register(api.New("/api/sessions/{id}/clone").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("源会话 ID"),
		).WithActions(requireLogin, handleCloneSession).WithHelp("克隆会话：新会话继承源会话全部路径授权"),
	))
	hap.Register(api.New("/api/projects/recent").WithHandlers(
		handler.GET().WithActions(requireLogin, handleListRecentProjects).WithHelp("获取近期项目列表（欢迎页）"),
	))
}

// handleToolDetail 返回单个 tool call 的完整 arguments / result（前端折叠展开时按需调用）。
//
// 实现方式：读全量 history.jsonl，按 tool_call_id 找匹配的 assistant message 和关联的 tool role message。
// session jsonl 通常几十 KB～几 MB，全量 Load 几十 ms，可接受——用户极少展开不缓存

// 鉴权：与 handleGetSession 同链路（SELECT user_id 校验），防止 sid+tool_id 组合被枚举读到他人 tool 数据。
func handleToolDetail(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	toolID := arg.Get[string](a, "tool_id")
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	hs, err := newHistorySession(uid, sid)
	if err != nil {
		return historyError(err)
	}
	msgs, err := hs.Load()
	if err != nil {
		return historyError(err)
	}
	// 与 buildHistory 同款收集方式：role:"tool" 的 content 视为 result（"ERROR: " 前缀为 error）。
	toolContents := make(map[string]string, len(msgs))
	for _, m := range msgs {
		if m.Role != "tool" || m.ToolCallID == "" {
			continue
		}
		var content string
		for _, cp := range m.Content {
			if cp.Type != "text" || cp.Text == "" {
				continue
			}
			if content != "" {
				content += "\n"
			}
			content += cp.Text
		}
		toolContents[m.ToolCallID] = content
	}
	for _, m := range msgs {
		for _, tc := range m.ToolCalls {
			if tc.ID != toolID {
				continue
			}
			result, errMsg := "", ""
			if c, ok := toolContents[toolID]; ok {
				if strings.HasPrefix(c, "ERROR: ") {
					errMsg = c
				} else {
					result = c
				}
			}
			return hap.Reply(http.StatusOK).WithData(map[string]any{
				"arguments": tc.Function.Arguments,
				"result":    result,
				"error":     errMsg,
			})
		}
	}
	return hap.Reply(http.StatusNotFound).WithHelp("tool call 不存在")
}

// historyMsgFromInternal 把单条 openai.Message 转成 historyMsg。
// 提取文本 + 图片 dataURL + tool calls；当前只透出 text/image_url，
// 未来扩展到 pdf 等时按 cp.Type 分发即可。
func historyMsgFromInternal(m openai.Message, toolContents map[string]string) (hm historyMsg) {
	hm.ID = m.ID
	hm.Role = m.Role
	hm.Reasoning = m.Reasoning
	hm.Model = m.Model
	hm.Vendor = m.Vendor
	// 参数快照直接取消息自带的 Params（SDK 在消息落盘前写入，仅 user 消息有）。
	hm.Params = toParamsWire(m.Params)
	hm.Time = m.UnixSecs
	for _, cp := range m.Content {
		switch cp.Type {
		case "text":
			if cp.Text != "" {
				if hm.Content != "" {
					hm.Content += "\n"
				}
				hm.Content += cp.Text
			}
		case "image_url":
			if cp.Image.URL != "" {
				hm.Images = append(hm.Images, cp.Image.URL)
			}
		}
	}
	// 转换 tool calls：从 m.ToolCalls 拿 id/name/arguments，按 id 查 toolContents 拿 result / error
	// （OpenAI jsonl 里 "ERROR: " 前缀表示出错，与运行时一致）。arguments / result 不直接返回——
	// 折叠展开时前端按 tool id 走 /api/sessions/{id}/tool-detail/{tool_id} 拉取。
	for _, tc := range m.ToolCalls {
		// 必须传原始 content（含 "ERROR: " 前缀）给 toolStatus，由其统一判定状态；
		// 若先过滤前缀再传入，错误 tool call 会被误判为 success。
		var content string
		if c, ok := toolContents[tc.ID]; ok {
			content = c
		}
		// toolContents 是从 Message.Content 抽取 text part 拼成的字符串，没有 image_url 字段。
		// 包成单 text part 喂给 toolStatus，行为等价：ERROR 前缀走 failed，信封 ok:false 走 warn。
		status, errMsg, textLen := toolStatus(tc.Function.Name, []openai.ContentPart{{Type: "text", Text: content}})
		ht := historyTool{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Summary:   toolSummary(tc.Function.Name, tc.Function.Arguments),
			Status:    status,
			ArgsLen:   len(tc.Function.Arguments),
			ResultLen: textLen,
			Error:     errMsg,
		}
		hm.ToolCalls = append(hm.ToolCalls, ht)
	}
	return
}

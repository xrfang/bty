package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// loadQuota usage 计数上限（读侧 bump 时到达上限即报 quota）。
const loadQuota = 100

// loadSeen 进程级会话去重注册表：键 sid\0kind\0name，不落盘、不主动清理。
var loadSeen sync.Map

// loadPrefArgs 是 pref_load 工具的入参。
type loadPrefArgs struct {
	Name string `json:"name"`
}

// loadCtxMu 防御 pref_skill.ctx 并发追加（同会话工具调用串行，此锁仅为兜底）。
var loadCtxMu sync.Mutex

// loadCtxPath 返回会话级已装载正文持久层路径：<userDataDir(login)>/<sid>/pref_skill.ctx。
// pref_load 与 skill_load 只把 kind:name 写入同目录的 pref_skill.idx；本文件由切换点
// （Redirect 后的下一轮请求组装、终态 Finalize 落盘）调 rebuildLoadCtx 依据 idx 重建，
// 正文按装载时间序排列（不分区、不排序，按 kind+name 去重保首次），runChat 每回合经
// sysAug 读取注入系统提示词末尾「已装载 skill / pref 正文」区。
func loadCtxPath(login, sid string) string {
	return filepath.Join(userDataDir(login), sid, "pref_skill.ctx")
}

// loadCtxEntry 是 pref_skill.ctx 的单行记录（JSONL）：kind 为 pref 或 skill。
type loadCtxEntry struct {
	Kind  string   `json:"kind"`
	Name  string   `json:"name"`
	Body  string   `json:"body"`
	Files []string `json:"files,omitempty"`
}

// loadIdxPath 返回会话级装载索引路径：<userDataDir(login)>/<sid>/pref_skill.idx，
// 与 loadCtxPath 同目录。只记 kind:name，正文仍由 ctx 层承载。
func loadIdxPath(login, sid string) string {
	return filepath.Join(userDataDir(login), sid, "pref_skill.idx")
}

// appendIdxEntry 把一次装载的 kind:name 按时间序追加到 pref_skill.idx（纯文本，
// 一行一条：pref:<name> / skill:<name>）；不写正文、不去重，重复行留待重建时按 name 去重。
func appendIdxEntry(login, sid, kind, name string) (err error) {
	loadCtxMu.Lock()
	defer loadCtxMu.Unlock()
	defer act.Catch(&err)
	path := loadIdxPath(login, sid)
	_, err = os.Stat(path)
	if !os.IsNotExist(err) {
		// 只容忍「文件不存在」（首次装载，随后的写入会创建它），其余读错误直接炸
		act.Assert(err)
	}
	act.Assert(os.MkdirAll(filepath.Dir(path), 0755))
	var g *os.File
	act.Ensure(os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)).Scan(&g)
	defer func() { act.Assert(g.Close()) }()
	act.Ensure(fmt.Fprintf(g, "%s:%s\n", kind, name))
	return nil
}

// rebuildLoadCtx 依据会话级 pref_skill.idx 重建 pref_skill.ctx：逐行解析 kind:name，
// 按出现顺序重新从 DB/FS 取正文（不信任 idx 中的旧正文），按 kind+name 去重保留首次，
// 以 JSONL 覆盖写 pref_skill.ctx。取不到正文的条目（装载后被删的竞态）跳过并记 chatlog。
// login 隔离 pref 数据，workdir 为 skill 项目分区（"" 表示仅全局）。
func rebuildLoadCtx(login, workdir, sid string) (err error) {
	loadCtxMu.Lock()
	defer loadCtxMu.Unlock()
	defer act.Catch(&err)
	data, err := os.ReadFile(loadIdxPath(login, sid))
	if err != nil && !os.IsNotExist(err) {
		// 非 NotExist 的读错误直接炸：重建失败必须可见，不静默降级
		act.Assert(err)
	}
	seen := map[string]bool{}
	var lines []string
	for ln := range strings.SplitSeq(string(data), "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		kind, name, ok := strings.Cut(ln, ":")
		if !ok || name == "" || (kind != "pref" && kind != "skill") {
			chatlog("pref_skill.idx bad line", "sid", sid, "line", ln)
			continue
		}
		key := kind + "\x00" + name
		if seen[key] {
			continue // 按 kind+name 去重，保留首次出现顺序
		}
		seen[key] = true
		var body string
		var files []string
		switch kind {
		case "pref":
			// 仿 newLoadPrefTool：admin 归一化到全局行，私有优先、缺省回落共享池
			if it, _ := getPrefMerged(prefScope(login), name); it != nil {
				body = it.Body
			}
		case "skill":
			// 仿 newLoadSkillTool：项目分区优先，再回落全局；正文以 FS 为准
			for _, scope := range []string{workdir, ""} {
				if it := getSkillIn(scope, name); it != nil && it.Body != "" {
					var err error
					files, err = listSkillAttachmentsChecked(skillBodyDir(scope, name))
					if err != nil {
						// 单 skill 附件清单读取失败（含超过 maxAttachments）：该 skill 不装载
						// （跳过，交给下方 body=="" 分支记 chatlog），其余 skill/pref 照常重建，整体不中断
						chatlog("skill attachments list failed", "sid", sid, "skill", name, "err", err.Error())
						break
					}
					body = it.Body
					break
				}
			}
		}
		if body == "" {
			chatlog("pref_skill.idx entry body missing", "sid", sid, "kind", kind, "name", name)
			continue
		}
		line, e := json.Marshal(loadCtxEntry{Kind: kind, Name: name, Body: body, Files: files})
		act.Assert(e)
		lines = append(lines, string(line))
	}
	path := loadCtxPath(login, sid)
	act.Assert(os.MkdirAll(filepath.Dir(path), 0755))
	var buf strings.Builder
	for _, line := range lines {
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	act.Assert(os.WriteFile(path, []byte(buf.String()), 0644))
	return nil
}

// newLoadPrefTool 构造 pref_load 工具：装载单个 pref 正文。
// login 是会话用户（pref 数据按 login 隔离）；sid 用于 usage 会话去重。
// 成功时正文随工具返回，kind:name 追加到 pref_skill.idx，正文将在下次切换后进入系统提示词；
// 写 idx 失败时返回 internal 错误（fail fast，不回落）。
func newLoadPrefTool(login, sid string) *tool.Tool {
	return tool.New("pref_load", "装载 pref 正文：正文随本次工具返回提供，将在下次切换后进入系统提示词。精确匹配 pref 名，不做模糊搜索。").
		Params(
			tool.String("name").Desc("pref 名称").Required(),
		).Func(func(a loadPrefArgs) ([]openai.ContentPart, error) {
		if a.Name == "" {
			return loadErr("invalid", "name 不能为空"), nil
		}
		// admin 即全局：admin 读 login='' 的全局记录；私有优先，缺省回落 admin 共享池；bump 实际读到的行
		it, owner := getPrefMerged(prefScope(login), a.Name)
		// 与 skill 一致：正文为空视为不存在（空正文无可装载，重建时也会被跳过）
		if it == nil || it.Body == "" {
			return loadNotFound("pref", a.Name, skillExistsAnywhere(a.Name)), nil
		}
		if q := bumpOnce(sid, "pref", a.Name, it.Usage, func() { bumpPrefUsage(owner, a.Name) }); q {
			return loadQuotaErr(), nil
		}
		if err := appendIdxEntry(login, sid, "pref", a.Name); err != nil {
			chatlog("pref_skill.idx append failed", "sid", sid, "pref", a.Name, "err", err.Error())
			return loadInternalErr("pref", a.Name), nil
		}
		return loadLoadedResp("pref", a.Name, it.Body), nil
	})
}

// bumpOnce 会话内去重后执行 usage+1；当前计数已达上限时返回 true（quota）。
// 键为 sid\0kind\0name（同名 pref 与 skill 互不影响去重）。
func bumpOnce(sid, kind, name string, cur int64, bump func()) bool {
	key := sid + "\x00" + kind + "\x00" + name
	if _, dup := loadSeen.LoadOrStore(key, true); dup {
		return false
	}
	if cur >= loadQuota {
		return true
	}
	bump()
	return false
}

// loadLoadedResp 装载成功响应：正文随工具返回，kind:name 已记入 idx，将在下次切换后进入系统提示词。
func loadLoadedResp(kind, name, body string) []openai.ContentPart {
	noun := "偏好"
	if kind == "skill" {
		noun = "skill"
	}
	return loadJSON(map[string]any{
		"ok":      true,
		"loaded":  true,
		"message": noun + " " + name + " 的正文已随本次工具返回提供，将在下次切换后进入系统提示词。",
		"body":    body,
	})
}

// loadInternalErr 装载记录写盘失败等系统内部错误的响应（fail fast，不回落返回正文）。
func loadInternalErr(kind, name string) []openai.ContentPart {
	return loadErr("internal", "系统内部错误：装载记录写入失败，"+kind+" "+name+" 未能装载，请把此故障告知用户（细节见服务端日志）。")
}

// loadQuotaErr quota 错误响应（读侧保留语义，正常不会触发）。
func loadQuotaErr() []openai.ContentPart {
	return loadErr("quota", "usage 计数已达上限")
}

// loadJSON 响应序列化为单条文本 ContentPart。
func loadJSON(v any) []openai.ContentPart {
	buf, err := json.Marshal(v)
	if err != nil {
		buf = []byte(`{"ok":false,"error":"invalid"}`)
	}
	return openai.TextContent(string(buf))
}

// loadOK 成功响应：不含 usage。
func loadOK(v map[string]any) []openai.ContentPart {
	v["ok"] = true
	return loadJSON(v)
}

// loadErr 错误响应：not_found / invalid / quota / forbidden / internal。
func loadErr(err, reason string) []openai.ContentPart {
	return loadJSON(map[string]any{"ok": false, "error": err, "reason": reason})
}

// loadNotFound not_found；hint=true 表示另一类下存在同名条目，提示改用对应工具。
func loadNotFound(kind, name string, hint bool) []openai.ContentPart {
	if hint {
		other := "pref_load"
		if kind == "pref" {
			other = "skill_load"
		}
		return loadErr("not_found", kind+" \""+name+"\" 不存在；另一类下存在同名条目，请改用 "+other)
	}
	return loadErr("not_found", kind+" \""+name+"\" 不存在")
}

// prefExists 判断任意 login 下是否存在同名 pref（墓碑不算，用于 not_found 提示）。
func prefExists(name string) bool {
	return dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref WHERE name = ? AND title <> '' LIMIT 1`, name) != nil
}

// writeNotFound 写侧 not_found 响应。where 非空时附注目标实际所在范围——
// 写侧工具只能操作构造期绑定的分区/用户，跨范围需人工处理。
func writeNotFound(kind, name, where string) []openai.ContentPart {
	if where != "" {
		return loadErr("not_found", kind+" \""+name+"\" 不存在；"+where)
	}
	return loadErr("not_found", kind+" \""+name+"\" 不存在")
}

// skillExistsAnywhere 判断任意分区是否存在同名 skill（用于 not_found 提示）。
func skillExistsAnywhere(name string) bool {
	return dbop.QueryRow(cf.DB(), `SELECT 1 FROM skill WHERE name = ? LIMIT 1`, name) != nil
}

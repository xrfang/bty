package serve

import (
	"strings"

	"github.com/google/uuid"
)

// expandHeader 按 vars 替换 tpl 中的 {name} 占位符。
//
// 实现选择：用 strings.NewReplacer 自实现；不用 os.Expand。
//   - 避免 shell 语义包袱（${var:-default} / ${#var} 等边界推断、escape 复杂度）
//   - 严格按 {name} 形式匹配；已定义的 name（含空值）替换为对应值，未定义的 name 保留字面
//     （变量拼错时花括号残留可见，配置错误第一时间暴露）
//
// 调用约定：每次构造 openai.Client 时构造 vars := map[string]string{"session": sid}，
// 对每个 extra header value 走 expandHeader。sid 为空（探测/ListModels 等无会话上下文
// 的路径）时 {session} 默认替换为一个随机 UUID——保证占位符永不展开为空串，避免
// 对 session header 有非空要求的 vendor（如 opencode.ai）直接拒绝请求。
func expandHeader(tpl string, vars map[string]string) string {
	if !strings.ContainsAny(tpl, "{}") {
		return tpl
	}
	if len(vars) == 0 {
		return tpl
	}
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		if k == "session" && v == "" && strings.Contains(tpl, "{session}") {
			v = uuid.NewString()
		}
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tpl)
}

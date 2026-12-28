package serve

import "strings"

// parseMultilineLines 按行拆分多行配置值，返回过滤后的非空、非注释行列表。
//
// 处理规则（按顺序）：
//  1. 按 '\n' 拆分；
//  2. 每行 strings.TrimSpace 去掉首尾空白（不剥离行内空白——避免路径里偶发的
//     内嵌空格被静默改写）；
//  3. 跳过 TrimSpace 后的空行；
//  4. 首字符为 '#' 的行视为注释并跳过。该规则隐含允许两种合法写法：
//     - '#' 直接出现在行首（如 `# 这是一条注释`）；
//     - '#' 仅前导空白之后出现（如 `   # 缩进注释`）；
//     其他位置的 '#' 一律视为值的一部分（如 `path#frag`、`foo #bar`）。
//
// 空字符串返回 nil（与"无配置"语义一致），调用方可以与 append 链式拼接。
//
// 该函数是 config 表 is_multi=1 行的通用解析器；当前唯一消费者是
// sandboxRoPaths，但接口刻意保持通用，避免后续多行配置项各自重复实现
// 解析/注释/空行处理逻辑。
func parseMultilineLines(val string) []string {
	if val == "" {
		return nil
	}
	var out []string
	for line := range strings.SplitSeq(val, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		out = append(out, line)
	}
	return out
}

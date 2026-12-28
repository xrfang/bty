package serve

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"go.xrfang.cn/openai"
)

// orderedJSONArgs 按 JSON 出现顺序解析 arguments 字符串，返回 (keys, parsed)。
// 替代 frontend/lib/toolSummary.ts 中 Object.values() 的稳定顺序行为。
// Go map 遍历随机，故 genericSummary 不能直接用 map——必须按 keys 顺序选字段。
func orderedJSONArgs(arguments string) ([]string, map[string]any) {
	out := map[string]any{}
	if arguments == "" {
		return nil, out
	}
	dec := json.NewDecoder(strings.NewReader(arguments))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, out
	}
	var keys []string
	for dec.More() {
		keyTok, _ := dec.Token()
		key, ok := keyTok.(string)
		if !ok {
			break
		}
		keys = append(keys, key)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			break
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			v = string(raw)
		}
		out[key] = v
	}
	return keys, out
}

func argStrField(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

// basename 取路径最后一段（同时处理 / 和 \），去掉末尾斜杠。
func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if p == "" {
		return ""
	}
	i := strings.LastIndexAny(p, `/\`)
	if i < 0 {
		return p
	}
	return p[i+1:]
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + "…"
}

// shortID 剥离 ID 的类型前缀后取头部 8 字符，用于摘要展示；完整 ID 保留在 tooltip/展开区
func shortID(s string) string {
	for _, p := range []string{"task-", "step-", "doc-"} {
		s = strings.TrimPrefix(s, p)
	}
	runes := []rune(s)
	if len(runes) <= 8 {
		return s
	}
	return string(runes[:8])
}

// shortSessionID 把浏览器会话 ID（十六进制串）截到头部 8 位，用于摘要展示；
// 完整 ID 仍保留在展开区的参数里。
func shortSessionID(s string) string {
	runes := []rune(s)
	if len(runes) <= 8 {
		return s
	}
	return string(runes[:8])
}

// sessionTag 把 session_id 渲染成 "(session xxxxxxxx)"；session_id 缺失时返回空串。
func sessionTag(args map[string]any) string {
	if s := shortSessionID(argStrField(args, "session_id")); s != "" {
		return "(session " + s + ")"
	}
	return ""
}

// toolSummary 返回 header 一行内嵌摘要。空字符串表示无摘要，回退到只显示 tool.name。
//
// 各工具按「最有辨识度的参数」定制摘要：
//   - fs_read: (basename(path), [start_line])
//   - fs_write/fs_append/image_read: (basename(path))
//   - sandbox: $ truncate(command, 80)
//   - http_request: (METHOD truncate(url))
//   - browser_open/fetch/screenshot: (url)；会话类工具显示 ref/key/selector/js 等动作参数
//   - search_*: (query)；sqlite_*: (basename, sql / 条数)
//   - task_*/pref_*/skill_*/send_notification 等：分别定制
//   - 兜底 genericSummary: 第一个 ≤ 200 rune 的 string 字段
//
// 仅依赖 arguments（且只读小字段），可放心在后端离线算。
func toolSummary(name, arguments string) string {
	keys, args := orderedJSONArgs(arguments)
	switch name {
	case "fs_read":
		file := baseName(argStrField(args, "path"))
		if file == "" {
			return ""
		}
		if sl, ok := args["start_line"].(float64); ok {
			return fmt.Sprintf("(%s, %d)", file, int(sl))
		}
		return "(" + file + ")"
	case "sandbox":
		cmd := argStrField(args, "command")
		if cmd == "" {
			return ""
		}
		return "$ " + truncateRunes(cmd, 80)
	case "http_request":
		url := argStrField(args, "url")
		if url == "" {
			return ""
		}
		method := strings.ToUpper(argStrField(args, "method"))
		if method == "" {
			method = "GET"
		}
		return fmt.Sprintf("(%s %s)", method, truncateRunes(url, 200))
	case "browser_open", "browser_fetch":
		// URL 类：摘要显示访问的 URL（而非 genericSummary 撞上的 format 等非关键字段）
		url := argStrField(args, "url")
		if url == "" {
			return ""
		}
		return "(" + truncateRunes(url, 200) + ")"
	case "browser_screenshot":
		// 有 url 显示 url，否则（截当前页面）回退到会话 ID
		if url := argStrField(args, "url"); url != "" {
			return "(" + truncateRunes(url, 200) + ")"
		}
		return sessionTag(args)
	case "browser_snapshot", "browser_close":
		return sessionTag(args)
	case "browser_click":
		if ref := argStrField(args, "ref"); ref != "" {
			return "(" + ref + ")"
		}
		return ""
	case "browser_type":
		ref := argStrField(args, "ref")
		text := truncateRunes(argStrField(args, "text"), 40)
		switch {
		case ref != "" && text != "":
			return "(" + ref + ", \"" + text + "\")"
		case ref != "":
			return "(" + ref + ")"
		case text != "":
			return "(\"" + text + "\")"
		}
		return ""
	case "browser_press":
		if key := argStrField(args, "key"); key != "" {
			return "(" + key + ")"
		}
		return ""
	case "browser_scroll":
		if dir := argStrField(args, "direction"); dir != "" {
			return "(" + dir + ")"
		}
		return ""
	case "browser_wait":
		if sel := argStrField(args, "selector"); sel != "" {
			return "(" + truncateRunes(sel, 60) + ")"
		}
		if sec, ok := args["seconds"].(float64); ok {
			return fmt.Sprintf("(%d 秒)", int(sec))
		}
		return ""
	case "browser_eval":
		if js := argStrField(args, "js"); js != "" {
			return "(" + truncateRunes(strings.TrimSpace(js), 60) + ")"
		}
		return ""
	case "browser_drag":
		start := argStrField(args, "ref")
		if start == "" {
			start = argStrField(args, "selector")
		}
		if start == "" {
			return ""
		}
		end := argStrField(args, "to_ref")
		if end == "" {
			if dx, ok := args["dx"].(float64); ok {
				end = fmt.Sprintf("dx=%d", int(dx))
				if dy, ok := args["dy"].(float64); ok && dy != 0 {
					end += fmt.Sprintf(",dy=%d", int(dy))
				}
			}
		}
		if end == "" {
			return "(" + truncateRunes(start, 40) + ")"
		}
		return "(" + truncateRunes(start, 40) + " → " + truncateRunes(end, 40) + ")"
	case "fs_line_edit":
		file := baseName(argStrField(args, "path"))
		if file == "" {
			return ""
		}
		// 字段缺失时不渲染对应项，避免把「缺失」误显示成 0
		parts := []string{file}
		if v, ok := args["line_no"].(float64); ok {
			parts = append(parts, fmt.Sprintf("line=%d", int(v)))
		}
		if v, ok := args["del_count"].(float64); ok {
			parts = append(parts, fmt.Sprintf("del=%d", int(v)))
		}
		newLines := argStrField(args, "new_lines")
		if newLines != "" {
			parts = append(parts, fmt.Sprintf("new=%d", strings.Count(newLines, "\n")+1))
		}
		return "(" + strings.Join(parts, ", ") + ")"
	case "fs_text_edit":
		file := baseName(argStrField(args, "path"))
		if file == "" {
			return ""
		}
		edits, _ := args["edits"].([]any)
		return fmt.Sprintf("(%s, %d 处替换)", file, len(edits))
	case "task_new":
		title := truncateRunes(argStrField(args, "title"), 60)
		if title == "" {
			return ""
		}
		return "（" + title + "）"
	case "task_plan":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		loc := "顶层"
		if parent := argStrField(args, "parent_step"); parent != "" {
			loc = shortID(parent)
		}
		steps, _ := args["steps"].([]any)
		return fmt.Sprintf("(%s, %s, +%d 步)", id, loc, len(steps))
	case "task_next_step":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		ps, ok := args["prev_status"].(float64)
		if !ok {
			return fmt.Sprintf("(%s, 定位)", id)
		}
		status := "成功"
		if int(ps) == 3 {
			status = "失败"
		}
		return fmt.Sprintf("(%s, %s: %s)", id, status, truncateRunes(argStrField(args, "prev_result"), 60))
	case "task_update":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		if status := argStrField(args, "status"); status != "" {
			s := fmt.Sprintf("(%s, status=%s)", id, status)
			if reason := argStrField(args, "reason"); reason != "" {
				s = fmt.Sprintf("(%s, status=%s: %s)", id, status, truncateRunes(reason, 60))
			}
			return s
		}
		var fields []string
		for _, f := range []string{"title", "description", "constraints"} {
			if _, ok := args[f]; ok {
				fields = append(fields, f)
			}
		}
		return fmt.Sprintf("(%s, 改 %s)", id, strings.Join(fields, ","))
	case "task_pin":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		pinned, ok := args["pinned"].(bool)
		if !ok {
			return fmt.Sprintf("(%s)", id)
		}
		action := "取消订住"
		if pinned {
			action = "订住"
		}
		return fmt.Sprintf("(%s, %s)", id, action)
	case "task_doc":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		kind := "新建"
		if docID := argStrField(args, "doc_id"); docID != "" {
			kind = "覆盖"
		}
		return fmt.Sprintf("(%s, 「%s」, %s)", id, truncateRunes(argStrField(args, "title"), 60), kind)
	case "task_list":
		workdir := baseName(argStrField(args, "workdir"))
		if workdir == "" {
			return ""
		}
		since := argStrField(args, "since")
		if since == "" {
			return "(" + workdir + ")"
		}
		return fmt.Sprintf("(%s, %s)", workdir, since)
	case "task_get":
		id := shortID(argStrField(args, "task_id"))
		if id == "" {
			return ""
		}
		if docID := argStrField(args, "doc_id"); docID != "" {
			return fmt.Sprintf("(%s, doc=%s)", id, shortID(docID))
		}
		return "(" + id + ")"
	case "pref_manage", "skill_manage":
		// pref/skill 管理系列摘要：按操作显示关键参数，避免 genericSummary 兜底
		// 撞上 body/path 长文本或只显示 action
		action := argStrField(args, "action")
		switch action {
		case "import":
			// path 是 import 的必填参数，显示源目录名
			if src := baseName(argStrField(args, "path")); src != "" {
				return "(import, " + src + ")"
			}
			return "(import)"
		case "list":
			if scope := argStrField(args, "scope"); scope != "" {
				return "(list, " + scope + ")"
			}
			return "(list)"
		}
		name := argStrField(args, "name")
		if action == "" && name == "" {
			return ""
		}
		if name == "" {
			return "(" + action + ")"
		}
		s := "(" + action + ", " + name
		if scope := argStrField(args, "scope"); scope != "" {
			s += ", " + scope
		}
		return s + ")"
	case "pref_load", "skill_load":
		name := argStrField(args, "name")
		if name == "" {
			return ""
		}
		return "(" + name + ")"
	case "fs_write", "fs_append", "image_read":
		// 与 fs_read 一致：只显示 basename，避免长路径吃满整行
		file := baseName(argStrField(args, "path"))
		if file == "" {
			return ""
		}
		return "(" + file + ")"
	case "search_bocha", "search_deepseek", "search_serper":
		// 摘要显示搜索词（而非 query 过长时 genericSummary 误撞 time_range 等）
		q := argStrField(args, "query")
		if q == "" {
			return ""
		}
		return "(" + truncateRunes(q, 60) + ")"
	case "sqlite_query":
		// 显示 db 名 + SQL 首句（折叠空白），而非 genericSummary 撞上的完整路径
		file := baseName(argStrField(args, "path"))
		sql := strings.Join(strings.Fields(argStrField(args, "sql")), " ")
		if file == "" {
			return ""
		}
		if sql == "" {
			return "(" + file + ")"
		}
		return "(" + file + ", " + truncateRunes(sql, 60) + ")"
	case "sqlite_exec":
		// sql 是数组，genericSummary 会跳过而撞上 path；这里按条数概括
		file := baseName(argStrField(args, "path"))
		if file == "" {
			return ""
		}
		stmts, _ := args["sql"].([]any)
		if len(stmts) == 0 {
			return "(" + file + ")"
		}
		return fmt.Sprintf("(%s, %d 条语句)", file, len(stmts))
	case "send_notification":
		// 显示结果色 + 一句话结论（head）
		head := truncateRunes(argStrField(args, "head"), 60)
		if head == "" {
			return ""
		}
		class := strings.TrimPrefix(argStrField(args, "class"), "sched-")
		if class == "" {
			return "(" + head + ")"
		}
		return "(" + class + ", " + head + ")"
	}
	return genericSummary(keys, args)
}

// genericSummary 按 JSON 出现顺序挑第一个短 string 字段。
// 跳过数组、数字字段，跳过 > 200 rune 的字符串（典型如 fs_write.content / http_request.body）。
func genericSummary(keys []string, args map[string]any) string {
	const maxInline = 200
	for _, k := range keys {
		s, ok := args[k].(string)
		if !ok || len(s) == 0 {
			continue
		}
		if utf8.RuneCountInString(s) <= maxInline {
			return "(" + truncateRunes(s, maxInline) + ")"
		}
	}
	return ""
}

// toolStatus 决定 history tool 的状态字段，依据 agentic 工具返回值三色契约：
//   - 红色：Go error 经 SDK 注入 "ERROR: " 前缀的纯文本 part → "failed"
//   - 橙色：信封 {"ok":false,"reason":...} → "warn"
//   - 绿色：信封 {"ok":true,...} → "success"（warning 只作提示，不参与判定）
//   - 无信封（纯文本 / 旧版返回）→ "success"
//
// pending 状态不在此处产生（仅 WS before 事件前端自行设）。
//
// 返回值：
//   - status   ：前端展示用三态
//   - errorMsg ：从首个 "ERROR: " text part 剥掉前缀，供 tc.Error 透传给前端
//   - textLen  ：所有 text part 文本字节数之和（image_url 部分不计入，避免 dataURI 撑爆 result_len）
func toolStatus(name string, results []openai.ContentPart) (status, errorMsg string, textLen int) {
	for _, p := range results {
		if p.Type != "text" {
			continue
		}
		textLen += len(p.Text)
		if errorMsg == "" && strings.HasPrefix(p.Text, "ERROR: ") {
			errorMsg = strings.TrimPrefix(p.Text, "ERROR: ")
			status = "failed"
		}
	}
	if status == "failed" {
		return
	}
	// ok 用指针区分「字段缺失」与「ok:false」：缺失即该 part 不是信封。
	var r struct {
		Ok      *bool  `json:"ok"`
		Warning string `json:"warning"`
		Reason  string `json:"reason"`
	}
	for _, p := range results {
		if p.Type != "text" {
			continue
		}
		if json.Unmarshal([]byte(p.Text), &r) != nil {
			continue
		}
		if r.Ok == nil {
			continue
		}
		if !*r.Ok {
			// 不设 errorMsg：reason 已在 result JSON 内，前端展开「返回」可见，
			// 设了会让 ToolCallCard 的 tool.error 边框变红。
			return "warn", "", textLen
		}
		return "success", "", textLen
	}
	return "success", "", textLen
}

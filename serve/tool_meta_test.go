package serve

import (
	"testing"

	"go.xrfang.cn/openai"
)

func TestToolStatus(t *testing.T) {
	text := func(s string) openai.ContentPart {
		return openai.ContentPart{Type: "text", Text: s}
	}
	image := func(url string) openai.ContentPart {
		p := openai.ContentPart{Type: "image_url"}
		p.Image.URL = url
		return p
	}

	cases := []struct {
		name       string
		results    []openai.ContentPart
		wantStatus string
		wantErr    string
		wantLen    int
	}{
		{
			name:       "ERROR 前缀判红",
			results:    []openai.ContentPart{text("ERROR: boom")},
			wantStatus: "failed",
			wantErr:    "boom",
			wantLen:    len("ERROR: boom"),
		},
		{
			name:       "ok:false 判橙且不带 errorMsg",
			results:    []openai.ContentPart{text(`{"ok":false,"reason":"exit 1","exit_code":1}`)},
			wantStatus: "warn",
			wantErr:    "",
			wantLen:    len(`{"ok":false,"reason":"exit 1","exit_code":1}`),
		},
		{
			name:       "ok:true 判绿",
			results:    []openai.ContentPart{text(`{"ok":true,"stdout":"hi"}`)},
			wantStatus: "success",
			wantLen:    len(`{"ok":true,"stdout":"hi"}`),
		},
		{
			name:       "绿色带 warning 仍是成功",
			results:    []openai.ContentPart{text(`{"ok":true,"warning":"truncated"}`)},
			wantStatus: "success",
			wantLen:    len(`{"ok":true,"warning":"truncated"}`),
		},
		{
			name:       "无 ok 字段的 JSON 视为非信封",
			results:    []openai.ContentPart{text(`{"exit_code":1}`), text(`{"rows":[]}`)},
			wantStatus: "success",
			wantLen:    len(`{"exit_code":1}`) + len(`{"rows":[]}`),
		},
		{
			name:       "纯文本视为非信封",
			results:    []openai.ContentPart{text("plain output")},
			wantStatus: "success",
			wantLen:    len("plain output"),
		},
		{
			name:       "红色优先于橙色",
			results:    []openai.ContentPart{text(`{"ok":false,"reason":"exit 1"}`), text("ERROR: boom")},
			wantStatus: "failed",
			wantErr:    "boom",
			wantLen:    len(`{"ok":false,"reason":"exit 1"}`) + len("ERROR: boom"),
		},
		{
			name:       "image_url 不计入 textLen",
			results:    []openai.ContentPart{image("data:image/png;base64,AAAA"), text(`{"ok":true}`)},
			wantStatus: "success",
			wantLen:    len(`{"ok":true}`),
		},
		{
			name:       "全部 part 均非信封",
			results:    []openai.ContentPart{text("a"), image("data:image/png;base64,AAAA"), text("b")},
			wantStatus: "success",
			wantLen:    2,
		},
		{
			name:       "首个可判定信封决定状态",
			results:    []openai.ContentPart{text(`{"ok":true}`), text(`{"ok":false,"reason":"later"}`)},
			wantStatus: "success",
			wantLen:    len(`{"ok":true}`) + len(`{"ok":false,"reason":"later"}`),
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, errMsg, textLen := toolStatus("sandbox", c.results)
			if status != c.wantStatus {
				t.Errorf("status = %q, want %q", status, c.wantStatus)
			}
			if errMsg != c.wantErr {
				t.Errorf("errorMsg = %q, want %q", errMsg, c.wantErr)
			}
			if textLen != c.wantLen {
				t.Errorf("textLen = %d, want %d", textLen, c.wantLen)
			}
		})
	}
}

func TestToolSummaryBrowserFetch(t *testing.T) {
	// 回归：browser_fetch 的参数顺序是 format(timeout)url，genericSummary 会撞上 format，
	// 摘要必须是访问的 URL，而不是 "(markdown)"。
	args := `{"format":"markdown","timeout":30,"url":"https://edgeone.ai/zh/document/importing-a-git-repository"}`
	got := toolSummary("browser_fetch", args)
	want := "(https://edgeone.ai/zh/document/importing-a-git-repository)"
	if got != want {
		t.Errorf("toolSummary(browser_fetch) = %q, want %q", got, want)
	}

	// 无 url 时返回空（回退只显示 tool.name）
	if got := toolSummary("browser_fetch", `{"format":"text"}`); got != "" {
		t.Errorf("toolSummary(browser_fetch, no url) = %q, want empty", got)
	}
}

func TestToolSummaryTable(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		want string
	}{
		// 浏览器 URL 类
		{"browser_open url", "browser_open", `{"url":"https://example.com","timeout":30}`, "(https://example.com)"},
		{"browser_open 空白页", "browser_open", `{}`, ""},
		{"browser_fetch 忽略 format", "browser_fetch", `{"format":"markdown","timeout":30,"url":"https://x.y/z"}`, "(https://x.y/z)"},
		{"browser_screenshot url", "browser_screenshot", `{"url":"https://example.com","full_page":true}`, "(https://example.com)"},
		{"browser_screenshot 会话", "browser_screenshot", `{"session_id":"0123456789abcdef0123456789abcdef","full_page":false}`, "(session 01234567)"},
		// 浏览器会话交互类：显示动作参数而非 session_id
		{"browser_snapshot", "browser_snapshot", `{"session_id":"abcdef0123456789"}`, "(session abcdef01)"},
		{"browser_close", "browser_close", `{"session_id":"abcdef0123456789"}`, "(session abcdef01)"},
		{"browser_click", "browser_click", `{"session_id":"x","ref":"@12"}`, "(@12)"},
		{"browser_type", "browser_type", `{"session_id":"x","ref":"@3","text":"hello world"}`, `(@3, "hello world")`},
		{"browser_press", "browser_press", `{"session_id":"x","key":"Enter"}`, "(Enter)"},
		{"browser_scroll", "browser_scroll", `{"session_id":"x","direction":"down"}`, "(down)"},
		{"browser_wait selector", "browser_wait", `{"session_id":"x","selector":"#main"}`, "(#main)"},
		{"browser_wait seconds", "browser_wait", `{"session_id":"x","seconds":5}`, "(5 秒)"},
		{"browser_eval", "browser_eval", `{"session_id":"x","js":"() => document.title"}`, "(() => document.title)"},
		{"browser_drag to_ref", "browser_drag", `{"session_id":"x","ref":"@1","to_ref":"@2"}`, "(@1 → @2)"},
		{"browser_drag dx", "browser_drag", `{"session_id":"x","selector":".a","dx":10}`, "(.a → dx=10)"},
		// fs / image：只显示 basename
		{"fs_write", "fs_write", `{"path":"/a/b/c.txt","content":"xx"}`, "(c.txt)"},
		{"fs_append", "fs_append", `{"path":"/a/b/d.txt","content":"xx"}`, "(d.txt)"},
		{"image_read", "image_read", `{"path":"/a/b/img.png"}`, "(img.png)"},
		// search
		{"search_deepseek", "search_deepseek", `{"query":"golang tool","max_results":10}`, "(golang tool)"},
		// sqlite
		{"sqlite_query 折叠空白", "sqlite_query", `{"path":"/data/app.db","sql":"SELECT  *\nFROM t"}`, "(app.db, SELECT * FROM t)"},
		{"sqlite_exec 条数", "sqlite_exec", `{"path":"/data/app.db","sql":["INSERT 1","INSERT 2"]}`, "(app.db, 2 条语句)"},
		// send_notification
		{"send_notification", "send_notification", `{"head":"任务完成","body":"b","class":"sched-green"}`, "(green, 任务完成)"},
		// 无参数工具 → 空摘要
		{"time_now", "time_now", `{}`, ""},
		{"task_projects", "task_projects", `{}`, ""},
		// 未知工具 → genericSummary 兜底
		{"generic fallback", "unknown_tool", `{"foo":"bar"}`, "(bar)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := toolSummary(c.tool, c.args); got != c.want {
				t.Errorf("toolSummary(%s) = %q, want %q", c.tool, got, c.want)
			}
		})
	}
}

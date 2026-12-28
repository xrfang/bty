// Package sec 提供 HTTP 安全响应头中间件，被 gateway 与 serve 两侧共用。
//
// 设计要点：
//   - 头集合对两端一致：均暴露静态资源 + 同源 JS/CSS，策略可统一。
//   - 不在 CSP 中加入 upgrade-insecure-requests：与"必须可退回 HTTP"的
//     部署约束冲突
//   - 不下发 HSTS：种下后 max-age 内浏览器会强制同 host 走 HTTPS，
//     剥夺退化 HTTP 的灵活性（同上任务）。
//   - 不下发 Permissions-Policy：当前前端未用到摄像头/麦克风/地理等，
//     按需再加。
package sec

import (
	"net/http"
	"strings"
)

// 中间件下发的 CSP 策略。
//
// 各指令来源说明：
//   - default-src 'self'           前端所有资源同源
//   - script-src 'self' 'unsafe-inline'
//     项目代码无 dangerouslySetInnerHTML / eval；React 19 production 不注入
//     inline script；第三方依赖（react / react-dom / katex / react-markdown
//     / remark-* / rehype-katex / react-syntax-highlighter）已验证均无
//     script 注入。接受 inline script 的代价：被入侵时攻击者可执行任意
//     inline script（同源外站仍被 'self' 拦）；收益：消除浏览器扩展
//     （password manager / 翻译 / devtools 等）通过 content script eval
//     注入的内联脚本导致的控制台警告。
//   - style-src 'self' 'unsafe-inline'
//     KaTeX 在 rehype 渲染时往 style 元素里
//     写内联属性，关掉会丢上标
//   - img-src 'self' blob: data:  blob: 用于 composer 本地预览（URL.createObjectURL）
//     data: 留给未来 inline 图片
//   - font-src 'self'             KaTeX woff2 字体随 css 同源
//     KaTeX_Size3 等内联字体由 vite 的 extractInlineFonts 插件在 build
//     时抽取为同源 /assets/inline-font-*.woff2，无需放 data:
//   - connect-src 'self'          fetch + WebSocket 都走同源
//   - object-src 'none'           防 Flash / Java applets
//   - base-uri 'self'             防 <base> 标签劫持相对路径
//   - form-action 'self'          仅允许同源表单 POST
//   - frame-ancestors 'none'      与 X-Frame-Options: DENY 等价，老浏览器兜底
const csp = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' blob: data:; " +
	"font-src 'self'; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// Middleware 返回带安全响应头的中间件，并拦截 /debug/pprof 前缀：
// hap 的 api 包 blank import net/http/pprof 会向 DefaultServeMux 隐式注册
// 调试路由，未授权暴露属安全漏洞，此处统一封堵（404）。
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/debug/pprof") {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

package gateway

import (
	"bytes"
	"io/fs"
	"net/http"
	"strings"

	"bty/assets"
	"bty/internal"

	"go.xrfang.cn/act"
)

// versionPlaceholder 是前端 HTML 中用于注入版本号的占位符（与 serve/cmd_serve.go 一致）。
const versionPlaceholder = "{{VERSION}}"

// displayVersionPlaceholder 仅用于页签标题，注入省略 0 段的精简版本。
const displayVersionPlaceholder = "{{DISPLAY_VERSION}}"

// namePlaceholder 是前端 HTML 中用于注入 gateway 名称的占位符。
const namePlaceholder = "{{NAME}}"

// registerGatewayPage 服务 gateway 前端页面。前端构建产物与 serve 共用
// assets/frontend（同一二进制，embed 零成本），gateway 只使用其中的 gw/
// 页面（React 登录 + agent 列表单页）及其静态资源。
//
// 用原生 http.HandleFunc 注册（与 serve/cmd_serve.go 一致），不经 hap：
// ServeMux 最长 pattern 优先，/api/*、/conn 等已注册的具体路径不受影响，
// 其余路径（/、/assets/*、/theme-init.js、/favicon.svg）都落到这里。
func registerGatewayPage() {
	sub, err := fs.Sub(assets.Frontend, "frontend")
	act.Assert(err)
	fsrv := http.FileServer(http.FS(sub))
	ver := internal.Version()
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.Trim(r.URL.Path, "/")
		if p == "" || p == "admin" || p == "gw" || p == "chatroom" {
			page := "gw/index.html"
			switch p {
			case "admin":
				page = "admin/index.html"
			case "chatroom":
				page = "gw/chatroom/index.html"
			}
			data, err := fs.ReadFile(sub, page)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			// 注入版本号占位符（与 serve/cmd_serve.go 同一模式）
			rendered := bytes.ReplaceAll(data, []byte(versionPlaceholder), []byte(ver))
			rendered = bytes.ReplaceAll(rendered, []byte(displayVersionPlaceholder), []byte(internal.DisplayVersion()))
			rendered = bytes.ReplaceAll(rendered, []byte(namePlaceholder), []byte(gwName))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(rendered)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		// 直接访问页面文件会绕过上面的注入逻辑，泄漏原始占位符，统一重定向
		switch path {
		case "gw/index.html":
			http.Redirect(w, r, "/gw/", http.StatusFound)
			return
		case "admin/index.html":
			http.Redirect(w, r, "/admin/", http.StatusFound)
			return
		case "gw/chatroom/index.html":
			http.Redirect(w, r, "/chatroom/", http.StatusFound)
			return
		}
		// 屏蔽 agent-only 顶层页面：vite 把所有页面的 index.html 都构建到
		if path == "chat" || strings.HasPrefix(path, "chat/") ||
			path == "login" || strings.HasPrefix(path, "login/") ||
			path == "setup" || strings.HasPrefix(path, "setup/") ||
			path == "settings" || strings.HasPrefix(path, "settings/") {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		fsrv.ServeHTTP(w, r)
	})
}

package serve

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"bty/assets"
	"bty/internal"
	"bty/internal/sec"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/act"
)

var workDir string

// versionPlaceholder 是前端 HTML 中用于注入版本号的占位符。
// 后端在响应 HTML 时会将其替换为 verinfo() 的输出（如 "2612.0.1"）。
// 选择该字符串是为了与业务内容几乎不会冲突，且在 dev 模式（无后端注入）下
// 前端可一眼识别并降级清理。
const versionPlaceholder = "{{VERSION}}"

// displayVersionPlaceholder 仅用于页签标题，注入省略 0 段的精简版本。
const displayVersionPlaceholder = "{{DISPLAY_VERSION}}"

func Handler(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	port := cmd.Int("port")
	if workDir = cmd.String("workdir"); workDir == "" {
		u, err := user.Current()
		if err != nil {
			return fmt.Errorf("无法获取当前用户信息（%v）", err)
		}
		workDir = filepath.Join(u.HomeDir, ".local", "share", "botany")
	}
	loadConfig(port, workDir)
	initTasksDB()

	act.Assert(assertTasksSchema())
	// 两库结构自检都通过才算这次替换健康，此时才把 .old 归档到升级备份目录；
	// 真发生了升级则按是否动库发对应的通知
	if upgraded, dbChanged := internal.FinishUpgrade(workDir, "serve"); upgraded {
		act.Assert(PublishUpgradeNotice(internal.UpgradeBackupPath(workDir), dbChanged))
	}
	runDearmor(port, workDir) // 探测/修复沙箱限制；dearmor 返回 1 时原地重启使 profile 生效
	LoadLoginCache()
	register() // 依赖 workDir/cf.Path()，必须在 loadConfig 之后
	chatlog("server started", "port", port, "workdir", workDir)
	selfAgentName = loadAgentConfig(cf.DB(), "agent.name")
	startGatewayClient(cf.DB())
	startChatRoleSync(cf.DB())
	startSelfUpdateCheck(cf.DB())
	// 归档索引库是纯缓存：装载并校验内置结构，不符会被删库重建；重建后立刻后台对账回填。
	if rebuilt := initArchiveIndex(); rebuilt {
		go reconcileArchiveIndex()
	}
	startSessionGC()
	// 遗留清扫：历史上按会话签发旧钥匙（comment 不带 uid）与多会话并存产生的重复钥匙，
	// 启动时一次性按用户归并清理；失败不阻断启动（下一次启动重试）。
	if n, err := escapeSweepLegacy(workDir); err != nil {
		chatlog("escape legacy sweep failed", "err", err.Error())
	} else if n > 0 {
		chatlog("escape legacy swept", "count", n)
	}
	StartScheduler(ctx) // 定时任务调度：依赖 cf.DB 与 tasksStore，必须在其初始化之后
	files, err := fs.Sub(assets.Frontend, "frontend")
	act.Assert(err)
	fsrv := http.FileServer(http.FS(files))
	ver := internal.Version()
	// 首页处理：device cookie 能在 device 表查到身份则直接进 chat，否则进 login。
	// 经 gateway 路径同样以本 agent 的 device 表为准（cookie 里是 agent 签发的 uuid）。
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			if c, err := r.Cookie(deviceCookieName()); err == nil && c.Value != "" {
				if _, ok := deviceLookup(c.Value); ok {
					http.Redirect(w, r, "/chat", http.StatusFound)
					return
				}
			}
			// 数据面会话无效：直接弹回 gateway 登录页，不在本 agent 展示登录页。
			if bounceToGateway(w, r) {
				return
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		// 数据面上 chat/login 页对本 agent 无意义：会话无效时弹回 gateway。
		if (path == "chat" || path == "login") && uidFromRequest(r) == 0 && bounceToGateway(w, r) {
			return
		}
		// 实时查 dist，dev 改前端即时生效
		candidate := filepath.Join(path, "index.html")
		if _, err := fs.Stat(files, candidate); err == nil {
			pageFile := candidate
			data, err := fs.ReadFile(files, pageFile)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			// 注入版本号占位符：前端 HTML 中写 {{VERSION}} 即可
			rendered := bytes.ReplaceAll(data, []byte(versionPlaceholder), []byte(ver))
			rendered = bytes.ReplaceAll(rendered, []byte(displayVersionPlaceholder), []byte(internal.DisplayVersion()))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			w.Write(rendered)
			return
		}
		fsrv.ServeHTTP(w, r)
	})
	fmt.Printf("Bot.any %s agent started (port=%v); workdir=%s\n", ver, cf.Port(), workDir)
	// HTTP 安全头（防 MIME sniffing、点击劫持、referrer 泄露、CSP）。
	// 直连路径与 gateway 数据面路径用同一套 device 中间件：cookie 里是 agent
	// 自己签发的 uuid，查本 agent 的 device 表定身份。
	secured := sec.Middleware(deviceMiddleware(http.DefaultServeMux))
	// gateway 数据面路径：多一层 viaGateway 标记，仅用于协议差异（禁止直接登录）。
	gwSecured := sec.Middleware(gatewayPathMiddleware(deviceMiddleware(http.DefaultServeMux)))
	svr := http.Server{
		Addr:         fmt.Sprintf(":%d", cf.Port()),
		Handler:      secured,
		ReadTimeout:  90 * time.Second,
		WriteTimeout: 90 * time.Second,
	}
	// loginLimiter 后台清理：每 5 分钟扫一遍 idle key，兜底懒清理漏掉的纯增不减路径。
	// 不需要显式停（serve 重启即结束 goroutine）。
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			loginLimiter.Sweep(time.Now())
		}
	}()
	// gateway 入口：open_data_conn 触发的 dial 连接通过 gatewayListener 喂进来。
	// 同一 listener 只能 Serve 一次：两个 goroutine 竞争 Accept 会让转发请求随机
	// 落到直连路径的中间件上（device cookie 里是 agent 侧 uid，查不到 device 行 → 401）。
	go func() { panic(http.Serve(gwLn, gwSecured)) }()
	panic(svr.ListenAndServe())
}

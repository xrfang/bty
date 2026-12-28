# 沙箱里做"手工验证"（起真服务 + curl）的可行套路与坑

要验证一个 HTTP 接口在真服务上的行为，沙箱有几条硬限制：

- **进程不跨 sandbox 调用存活**：每次 sandbox 调用结束时后台进程（含 `setsid nohup`）全被清理。
  → 起服务、curl、kill 必须写在**同一次** sandbox 调用里（一个脚本内 `serve &` + `sleep 3` + curl + `kill $!`）。
  → browser_* 工具在宿主，喂不到沙箱里的临时服务（宿主已在跑的服务通常是旧构建，别再花时间试）。
- **沙箱 uid=0**：bty 的 `main.go` 有 `if os.Getuid()==0 { setup() }`，走 root 分支后 `serve`/`init` 子命令直接不可见（"No help topic for 'init'"）。
  切用户也不行：`setpriv --reuid=... / chown` 被拒（setresuid/setgroups EPERM）；`systemd-run` 连不上 bus。
- **绕法**（临时入口，用完删）：在模块内建一个临时 `tmpverify/main.go`，自己造 `cli.Command` 直接调 `serve.Handler`：
  - 子命令 `dearmor` 返回 nil——`runDearmor` 会以 `dearmor --port N` 自我探测，退出码 1 会触发 `reexecSelf()` 死循环；
  - 子命令 `init` 用 `internal.OpenDB(filepath.Join(wd,"botany.db"),"serve")` 建库后 `INSERT INTO users(login,passwd,admin,name)`，密码用 `internal.GenPassword/HashPassword`；
  - `go build -o /tmp/btyv-bin ./tmpverify`，用 `--workdir /tmp/btyv --port 18800`。
  验证完 `rm -rf tmpverify`，`git status` 必须回到只有业务改动。
- **登录**：`POST /api/login` JSON `{"login","passwd"}` + `curl -c/-b` 存 device cookie；未带 cookie 调接口是 401（`/api/<任何不存在路径>` 也是 401，因为 device 中间件先于路由——别用 401/404 判断某个路由是否存在）。
- **造会话数据**：`<workdir>/users/<login>/<sid>/history.jsonl` 每行一条 Message JSON，同目录 `history.idx` 每行 `offset,role`（offset 是该行起始字节偏移，按 utf-8 字节算）；`sessions` 表行用 sqlite3 插（id/user_id/title/origin/created/updated，updated 用 `datetime('now','-N hours')`）。
  - 消息 JSON 的 `content` 只能是字符串或 part 数组：写成对象会让 `history.Folder.Load()` 报 `json: cannot unmarshal object into Go value of type string`（日志 `<workdir>/logs/log` 有堆栈），该会话在搜索里被静默跳过。
  - 现成的 loader 真调用了 `newHistorySession(...).Load()`，数据格式错只影响那一个会话，不会让整个接口 500。
- 服务启动日志：`<workdir>/logs/chat`（事件流）与 `<workdir>/logs/log`（异常/堆栈，Errorf 带完整调用栈）。

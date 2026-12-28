# 前端：构建产物 embed 与资源架构

---

## 前端构建产物路径与 embed（易混淆，勿再踩）

- vite outDir = `../assets/frontend`（相对 frontend/），即仓库根 `assets/frontend/`。
  该目录被 `.gitignore` 忽略 → **`git status` 永远看不到前端构建产物的变化**，
  改了 frontend 源码后不能靠 git 判断产物是否已重建。
- Makefile 的 clean 会 `rm -rf assets/frontend` → 之后必须 `npm run build` 重新生成 → 再 `go build` 才能 embed 进去。
  只 `go build` 不重新 build 前端，embed 的是旧 bundle。
- 判断"当前源码对应的产物"只看 `assets/frontend/`。
  （`frontend/dist/` 是 gitignored 的本地残留，勿参考，产物只看 `assets/frontend/`。）
- 服务默认端口 28900（见 internal/config.go）。

## gwtest.sh：gateway 本地测试启动脚本

- 项目根目录 `gwtest.sh`：构建临时二进制到 /tmp/bty-gwtest-bin，用独立 workdir /tmp/bty-gwtest 和端口 18769 跑 gateway；`./gwtest.sh stop` 停止。
- 构建顺序必须是**先前端后 Go**：gateway 页面来自 embed 的 `assets/frontend/` 构建产物，只 `go build` 不会更新页面。脚本已改为 `npm run build` + `go build` 两步。
- 改动 frontend/ 下任何页面后，验证必须重新跑 gwtest.sh（或至少 npm run build + 重编译重启），否则浏览器看到的仍是旧 embed 页面。

---

## bty 前端资源与 gateway 页面架构

## 单二进制共享 embed 资源

`bty` 是单一二进制，`serve`/`gateway`/`register` 等都是子命令（main.go）。`assets.Frontend` embed 的前端构建产物对整个二进制生效，gateway 服务静态页面直接 `fs.Sub(assets.Frontend, "frontend")` 即可，零体积成本。不要为 gateway 单独建前端项目或单独 embed。

## 前端构建链

- React 19 + TS + Vite 8 + Tailwind 4，MPA 模式，页面在 `frontend/pages/<name>/`（index.html + index.tsx + component.tsx 三件套）
- vite outDir 直接是 `../assets/frontend`（emptyOutDir），构建产物不入 git（gitignore），clone 后需先 `npm run build` 才能 `go build`（embed 需要文件存在）
- 新增页面要改两处 vite.config.ts：`mpaRewrite()` 的 pages 数组 + `build.rollupOptions.input`
- 组件库：`components/ui/*`（shadcn 风格，neutral 灰阶 + dark mode），主题色 `--color-primary: #4caf50`；toast 用 `ui/toast.tsx` 的 `ToastProvider` 包裹 + 全局 `showToast()`（toastBus 模式）
- API 封装 `lib/api`（get/post），hap 响应 `{code, mesg, data}`，code 200/0 为成功；401 会自动清 cookie 跳 /login

## gateway 静态页面服务模式

`gateway/api_login_page.go` 的 `registerGatewayPage()` 用**原生 http.HandleFunc("/")** 注册（与 serve/cmd_serve.go 一致），不经 hap。ServeMux 最长 pattern 优先，hap 注册的 /api/*、/conn 不受影响，其余路径（/、/assets/*、/theme-init.js、/favicon.svg）落到该 handler：path 为空返回 `gw/index.html`，否则 FileServer。

hap 的 `api.New("/")` 会以 pattern "/" 注册 DefaultServeMux（register.go: `x.Handle(ep, a)`），若 hap 与原生同时注册 "/" 会 panic——同一 pattern 只能注册一次。

## root 模式陷阱（调试时）

main.go 里 `os.Getuid() == 0` 会走 `setup()`（setup.go），它**完全替换**命令列表为 serve/install/uninstall 并在结束后 os.Exit(1)。root 下 `bty gateway` 报 "No help topic for 'gateway'" 不是 bug，是设计（gateway 禁止 root 运行）。沙箱默认 root，冒烟测试 gateway 需包内 httptest（registerGatewayPage 可包内调用）或非 root 环境；su/setpriv 在沙箱内均不可用。

## /admin 管理页结构（gateway 管理界面）

- `frontend/pages/gateway/admin/index.html`：单文件纯 HTML+CSS+JS（非 React 组件），三视图：`v-login`（OTP 登录，6 格输满自动提交、无提交按钮）、`v-otp`（Gateway OTP 设置：扫码授权 / 同步已有 Gateway）、`v-main`（agents 列表 + 制品上传）。视图切换靠 `show('login'|'otp'|'main')`。
- 配套 API：`/api/admin/status`（探测登录态）、`/api/admin/logout`（gateway/api_admin_login.go）；OTP 设置背后是 `/api/otp/{uuid}`（二维码页）与 `/api/otp-sync`（GET=导出、POST=导入，gateway/api_otp.go、gateway/api_otp_sync.go）。
- gw 页（GatewayPage）已收敛为只做节点列表，底部"系统管理"是 `<a href="/admin">`；原内嵌的 OtpSetupPanel / AdminLoginPanel 已迁出。

---

## 前端 chat state 架构（chatMessages / handler / segments）

## 不变量

`chatMessages` 是 `useState` 数组，**任意时刻只装当前 sid 的消息**。handler 是 `useRef`，不会触发渲染，必须投影到 `useState` 才能驱动 React。

- `flushNow` / `scheduleFlush` 用 `aId` 找自己 → 不跨 sid 干扰
- append 路径（`doSend`、replay 占位、chunk）只往当前 sid 追加
- `loadHistory` 切 session 时**整批替换** `chatMessages`，不是 merge
- `component.tsx` 末尾 `visibleMessages = chat.chatMessages.filter(...)` 作兜底，拦截未来意外混入的其他 sid 消息

## Session 切换时序（`component.tsx` handleSessionSelect）

串行三步，必须保序：

```
getSessionHistory(sid).then(page => {
  chat.loadHistory(sid, page.messages, page.activeSeq);  // 1. 创建 handler, lastSeq=activeSeq
  wsSend({type:'watch', sid, from_seq: chat.getLastSeq(sid)});  // 2. 续传订阅
});
```

旧实现是 `getSessionHistory` 异步发起 + `wsSend watch` 同步执行，导致 handler 不存在时 `getLastSeq=0` 全量回放，与已累积 segments 重复 append（此问题已修复）。

切回正在流式的 session：HTTP history 含 `active=seq` 半条消息 → 前端创建 handler(lastSeq=seq) → watch{from_seq=seq} 通常补发为空 → 无重复。

## Handler / segments / flushNow

- `StreamHandler` 字段：`segments[]`、`lastSeq?`、`gotFinish`、`replaying`
- chunk 到达：`handler.lastSeq = data.seq`（`omitempty`，旧后端不更新不影响）
- finish 到达：`handler.gotFinish = true`
- `flushNow` 把 `handler.segments` 推到 `m.segments`（**全量覆盖**，不是 append）

## 错误段 / cancel 处理

空气泡机制、error 双信号链路不在本文件范围。本文件仅记录架构层面 `flushNow` 时机控制（删 session 时 `flushTimer` 排队改 `flushNow(h)`；`loadHistory` 遇现存 handler 先 `flushNow(h)`）。

## ToolCall 懒加载约定

- `ToolCall` 字段：`id / name / summary / status / argsLen / resultLen / error / sessionId`
- **不带** `arguments` / `result`（历史 HTTP + WS 实时都不传）
- `error` 保留（体积小，避免 round trip）
- `sessionId` 加到类型本身，避免 `SegmentView → ToolCallCard` 的 prop drilling
- 折叠展开：`ToolCallCard` 内部 `useState(detail/loading/error)`，unmount 即 GC
- 懒加载触发：`useEffect` guard `if (!open || detail || loading || loadError) return` —— **必须含 `loadError`**，否则失败死循环 + 重试按钮无效（已踩过此坑）
- 实时 tool summary 路径：WS `before` 分支构造 tool 段时**必须** `summary: data.summary`，否则 ToolCallCard 折叠区 summary 不渲染（已踩过此坑，历史回放路径无影响因为 historyTool 算好 Summary）

## 关键代码位置

- `frontend/pages/agent/chat/use-chat-stream.ts`
  - `loadHistory` / `prependHistory`（去 `sid` 参数，因为只装当前 sid）
  - `case 'chunk'` / `case 'error'` / `flushNow` / `scheduleFlush` / `unregisterHandler`
  - `StreamHandler` 类型 + `getLastSeq`
- `frontend/pages/agent/chat/component.tsx`
  - `handleSessionSelect`（HTTP → loadHistory → watch 串行）
  - `visibleMessages` 兜底 filter
- `frontend/pages/agent/chat/ToolCallCard.tsx`
  - 懒加载 useEffect（guard 含 loadError）+ retry `setLoadError(null)`
  - 删 `parseSandboxExitCode` / `summarizeTool`（后移到 `chat/tool_meta.go`）
---

## 前端对话框：ConfirmProvider + useConfirm（禁用浏览器默认弹窗）

- 前端源码**禁止** `alert/confirm/prompt`；需要弹框一律走自研对话框，不得回退。
- 展示层 `frontend/pages/agent/chat/confirm-dialog.tsx` → `ConfirmDialog`：**纯展示、无内部状态**，props = `open/title/message/confirmText/cancelText/destructive/onConfirm/onCancel`。
  - `cancelText={null}` 时只渲染「确定」按钮（提示模式）。
  - `destructive` 时确定按钮走 `variant="destructive"`（与 `account-tab`/`model-view`/`vendor-view` 的删除按钮同一套红）。**禁止**再写裸 `bg-red-600 ...` className —— 那是收口前的旧写法，深色模式缺变体。
- 服务层 `frontend/components/ui/confirm.tsx`：
  - `ConfirmProvider`：`createPortal` 到 body，必须挂在页面入口最内层（`pages/agent/chat/index.tsx`、`pages/agent/settings/index.tsx`）。
  - `useConfirm()` → `{ confirm, alert }`，都返回 Promise（`confirm`→boolean，`alert`→void）。多请求**串行排队**，一次只渲染队首。无 Provider 抛错，**不回退**。
- 脏表单「放弃修改」确认 → `frontend/hooks/use-dirty-close.ts`：`useDirtyClose(current, initial, onClose, confirm, title?, message?)`。
  - 内部已 `useEscape(safeClose)`，并以 `{confirmText:'放弃', destructive:true}` 调 `confirm`；`confirm` 由调用方注入 `useConfirm().confirm`。
  - **坑**：调用点**不要**再自行 `useEscape(safeClose)`。历史上 `EditModelModal` 注册了 2 次、`AddModelModal`/`CreateVendorModal` 各 1 次，ESC 会连锁触发多次 safeClose → 队列里连排多个确认框。
- 收敛后的消费点：
  - `model-view.tsx` 的 `AddModelModal`/`EditModelModal`、`vendor-view.tsx` 的 `CreateVendorModal`：`useConfirm` + `useDirtyClose`。
  - `vendor-view.tsx` 的 `EditVendorModal`：**特例**，不走 `useDirtyClose`（脏判定还要看 `apiKeyTouched`，语义≠字段对比），手写 async `safeClose` + 单次 `useEscape(safeClose)`。
  - `pages/agent/chat/composer.tsx`：`const { alert: showAlert } = useConfirm()`。
  - `prompt-tab.tsx`：头部「重置」按钮 → `useConfirm({ title:'重置系统提示词', ... })`。该位置原先是配置项 `usage` 文案的展示位，现改成了按钮。
- **未收敛**：`pages/agent/chat/component.tsx` 删除会话仍由 state（`pendingDelete`）直接渲染 `<ConfirmDialog>`，与 `useConfirm` 是两套消费风格，但复用同一展示组件。
- **残留坑（ESC 双监听）**：`ConfirmDialog` 自己 open 时也 `useEscape(onCancel)`；脏表单另有 window 监听 `safeClose`。按 ESC 时两者都跑（按注册顺序）：先 modal 的 `safeClose`（dirty → 再 `confirm()` 入队一个），再 dialog 的 `onCancel`（settle 掉队首）→ 净效果是 ESC 关不掉确认框、还多排一个，连按会累积。彻底解法有两条：dialog 的 ESC 监听走 capture + `stopImmediatePropagation`（capture 在 window 上先于 bubble 触达），或给脏表单侧的 `useEscape` 加 enabled 门控（对话框打开时禁用）。`useEscape(handler, enabled)` 本身就支持门控开关。

---

## 目录 picker 的 sid 门槛与欢迎页项目入口

## 后端约束

`GET /api/paths/{sid}?pid=0`（FS 浏览）与 `POST /api/paths/{sid}` 都要求 `sessionOwned(uid, sid)`
（serve/api_paths.go handleGetPaths / handleAddPath）——**没有 session 就无法浏览文件系统**。
因此欢迎页（无 currentSession）任何"选目录"入口都必须先 `createSession()` 拿 sid 再开 picker。

## 现成流程（勿重造）

`component.tsx` 的 `handleAddDirWithSession`：无 session 时 createSession → setCurrentSession →
打开 DirPickerDialog（browse 模式）。选中后 `addPath`：

- 首个目录自动成为 home（proj），无需显式 setSessionHome；
- `shouldUpgradeToGitRoot`：session_paths 为空时首次添加自动升级到 git 根。

## composer 项目入口按钮（欢迎页）

composer 右上角 FolderIcon 按钮：prop `onPickProjectDir`，仅欢迎页
（component.tsx 传 `currentSession ? undefined : handleAddDirWithSession`）渲染。
链路：component.tsx → message-area.tsx → composer.tsx 三层穿参。

## 已知坑

- 用户取消 picker 时会留在新建的空 session（标题"新会话"），不回欢迎页——与抽屉加目录入口行为一致，可接受。
- fs_line_edit 连续编辑同一文件时行号漂移极易产生重复行/丢行，改完必须 typecheck + 读回核实。

---

## ThinkTagSplitter 流式契约与 flush 时机

## 结构要点
- `frontend/lib/thinkParser.ts` 的 `ThinkTagSplitter` 用于把 content 中的 `<think>...</think>` 拆成 reasoning/text 段。
- 内部三个缓冲：`buf`（标签前缀候选，≤7 字符，**实例字段、跨 push 保留**，这是跨 chunk 标签匹配能工作的关键）、`textBuf`/`reasonBuf`（已确定安全的内容）。
- 契约：`push()` 必须在每次调用结束时 flush textBuf/reasonBuf 进返回值，否则内容会积压到 `end()`（流被 finish 才调用）——曾因此导致正文整块出现的 bug：reasoning 走 `data.reasoning` 字段不经过 splitter 所以流式正常，content 必须经过 splitter 所以全部积压，表现为"thinking 流式正常、正文等很久一块出来"。

## 陷阱
- 该组件曾有测试把积压行为固化为预期（测试名"push 返回空段时无输出（text 累积待 end）"），修改此类行为时先核对测试断言的是契约还是 bug。
- buf 失配时是**整个 buf 回填**进 textBuf/reasonBuf（不是只回填新字符），因此跨 chunk 的疑似前缀会作为整段返回（如 'a<' + 'b>' → 'a' + '<b>'），分组与 chunk 边界不一致，但下游 `appendSeg` 会合并同类型段，不影响最终文本。
- splitter 对 markdown 零感知：行内代码/围栏里的字面 `<think>` 会被当真标签（如模型在总结里写 `` `<think>` `` 标签模型）。未闭合时 end() 把剩余正文全归 reasoning，表现为"正文整块变 thinking"。历史回放（types.ts splitThinkTags）与流式路径同样中招。

## 关联
- 消费方：`frontend/pages/agent/chat/use-chat-stream.ts` chunk 处理（content 路径）。
- `message-area.tsx` SegmentView 的 key 含 text.length 导致流式 remount、击穿 StreamingMarkdown 完整块缓存，是另一个独立的性能缺陷（正文长时可感知）。

---

## Agent 视觉身份

## 白金定律：名字后端权威、入口前端判断

**agent 名字来源后端权威；访问入口（直连还是经 gateway）由前端按 hostname 判断。**

- agent 名字：前端只调 `frontend/lib/agent-identity.ts:fetchCurrentAgentName()` 读
  `GET /api/whoami`，不再读 `document.cookie`、不做"我是谁"的本地推断。
- 后端 `name` 字段 = `selfAgentName`（启动时一次性从 SQLite `config` 表
  `agent.name` 行加载，运行中不变），与请求来源无关；未注册到 gateway 时返回空串。
- 访问入口：前端 `isViaGateway()`（`frontend/lib/agent-identity.ts`）按
  `window.location.hostname` 判断——127.0.0.1 / localhost / [::1] 视为直连本机，
  其余视为经 gateway 转发。hostname 是浏览器地址栏的本地信息，不受 RemoteAddr /
  NAT 污染影响（宿主机 iptables MASQUERADE 会改写 RemoteAddr，后端无法可靠判断）。
- 依据：agent 只监听 127.0.0.1（serve/cmd_serve.go），非 loopback 访问必经 gateway 转发。
- 显示分组：`viaGateway && name != ""` 显示彩色名字区（态 A）；否则显示
  Bot.any（态 B）。前端由 `viaGateway = isViaGateway()` 与 `agentName` 联合决定。

### 当前 agent 名字来源

- 前端：`GET /api/whoami`（serve 侧 `serve/api_whoami.go`，匿名、不要求 token），返回 `{name: string}`。
- 后端：`selfAgentName`（`serve/auth.go`），写入见 `bty register <gateway> <name>` 一次性写
  `config.agent.name`，读入见 `serve/cmd_serve.go` 启动时 `loadAgentConfig(cf.DB(), "agent.name")`。
- 空字符串来源：`selfAgentName` 为空（未注册到 gateway）。直连本机时即使非空，前端也因 `isViaGateway()` 为 false 而显示 Bot.any。
- 旧的 cookie 扫描方案（遍历 `bty_*` cookie 取名）已退役——浏览器同时持有多个 agent 的
  `bty_*` cookie 时遍历顺序不定，会取错名字。

## 视觉身份生成规则

- 颜色由 agent 名字哈希决定，稳定可复现，不随列表顺序变化。
- 使用 Tailwind 颜色类，自动适配亮/暗主题。
- `AgentVisual` 同时提供 `hex` / `darkHex`，供品牌 Logo 小苗按当前主题着色。
- `AgentVisual` 提供首字母、颜色、背景、hex 与暗色 hex；Gateway 列表使用指定的 16px 对话气泡 SVG，Chat sidebar 继续使用品牌 Logo。
- `getAgentVisual(name)` 是纯函数（同步、无 IO），调用方拿到 `name` 后直接本地算，免额外一次往返。

## 接入位置

- `/gw` 选择页：
  - `enter` 状态 agent：指定的 16px 对话气泡 + agent 名字，颜色与文字一致。
  - `login` 状态 agent：同一对话气泡 + agent 名字。
  - 卡片左侧保留彩色竖条。
- `/chat` 侧边栏顶部：`agentName` 非空时显示「品牌 Logo 小苗（按 agent 视觉色着色）+ agent 名字」；为空时显示 `Bot.any` + 可选 GatewayIcon。


---

## 前端默认模型来源（统一为"最后使用的模型"）

- 唯一来源：localStorage `LAST_MODEL_KEY`（`{vendor, name}`），读写封装在 `frontend/pages/agent/chat/use-chat-stream.ts` 的 `readLastModel()` / `writeLastModel()`。
- `resolveDefaultModel(active)` = "记录值仍可用则用它，否则回退可用模型列表第一个"。**所有设置 `currentModel` 的路径都必须走它**，否则新对话页与 session 页会各兜底成不同模型（曾出现首页用 `active[0]`、进 session 变 localStorage 值）。
- 记录的时机有两处：用户手动选择模型（`selectModel`）、真实发起发送（`doSend`，记录实际发送的 `explicitOverride ?? currentModel`）。`doSend` 是所有发送出口（新建 session 的首问最终也经 `watch`→`session`→`doSend`），所以只在这里写就够。
- 切 session 时回到"最后使用的模型"，**不再按会话历史里最后一条 assistant 消息覆盖**（历史消息自己的模型仍由气泡脚注展示）。
- `suppressDefaultModelRef`：新建 session 首次发送引起的 sid 翻转不算"进入会话"，跳过重置以保住用户当下选中的模型。


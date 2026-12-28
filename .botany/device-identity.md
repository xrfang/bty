# device-identity.md

---

## device 双 cookie 身份体系（定稿协议，2026-10）

依据 device-cookie.txt《最终协议结论（Q1–Q8 合并定稿）》。取代旧的 token cookie 体系与 uuid 轮换体系。

## 模型

- 授权事实 = device 表本身。gateway 与 agent 各自独立持有一张，结构相同（`uuid TEXT PK / identity TEXT NOT NULL / issued INTEGER NOT NULL / used INTEGER NOT NULL`），互不同步、代码各写各的、不做公共抽象。
- 浏览器持两类**不透明** uuid cookie：`gw_device`（gateway 侧）与 per-agent 的 `device_<agent名>`（agent 侧，值为 agent 签发的 uuid）。
- cookie 值不承载任何授权或过期语义；uuid 不轮换。过期判定 100% 以服务端 `used` 滑动窗口为准（5 天，携带即刷新，无独立续期接口）。
- identity 解释各自不同：agent 存 uid 十进制串；gateway 存 JSON `{"admin_until": <unix秒>, "agents": {<agent名>: <uid>}}`（管理区授权 + 各 agent 登录态显示用）。
- 登录 = 就地改写该行 identity（`bindDevice`），旧身份立即失效；登出 = 删行 + 清本侧对应 cookie（硬登出）。
- cookie 属性：Host-only（不设 Domain）、`Path=/`、HttpOnly、SameSite=Lax；Secure 按各自部署条件（gateway 用 useTLS，agent 用 behindHTTPS/转发头）。Max-Age 两侧不一致：agent 侧 30 天持久（防浏览器崩溃丢会话），gateway 侧为会话 cookie。

## per-agent cookie 名（解决多 agent 同 host 互踢）

- 背景：cookie 只按 host 隔离、**不区分端口**。经 gateway 访问各 agent 是同一 host + 各 agent 的 data_port，所以固定名 `device` 会让后登录的 agent 覆盖前一个的 uuid，两个 tab 交替 401 互踢。
- 定稿：agent 侧 cookie 名 = `device_<agent名>`；gateway 侧 `gw_device` 保持单名（gateway 实例自身身份，与 agent 数量无关）。
- agent 名字符集定稿 `[\w.-]{3,32}`（Go RE2 的 `\w` 为 ASCII `[0-9A-Za-z_]`），三种字符都是合法 cookie-name 字符，**不需要任何编码**。校验点：`gateway/api_register.go`（`agentNameRe` 定义）、`gateway/regcode.go`（注册码解析）、`gateway/api_admin_agents.go`（管理端改名，help 文案同常量）。不要再往 `\w` 收紧：历史上已放行含 `.`/`-` 的 agent 名，收紧只会徒增拒名而无安全收益。
- 该字符集同时满足另外两条 wire 通道：`X-Bty-Agent` 响应头（HTTP header 值只能 ASCII/latin-1）与 `/?agent=` URL 参数（前端已 encodeURIComponent）。
- 归属：gateway 种 cookie 时知道 agent 名（`/api/select`），agent 侧用自己的 `selfAgentName`（`serve/auth.go`，启动时从 config 表 `agent.name` 读取），故两侧都能独立推导 cookie 名。

## agent 名与显示名（未来计划，尚未实现）

- agent 名是**标识**，必须 ASCII：非 ASCII 会同时撞上 cookie-name、`X-Bty-Agent` 头两条非 ASCII 硬约束，还引入 NFC/NFD 归一化差异（同名不同字节 → 派生不同 cookie 名 → "登录了还被踢"，极难排查）。
- 中文/人类可读名字是**已确认的潜在需求**。届时新增独立的 `display_name` 字段只用于展示（注册表单、登录页列表、日志补充），wire 通道继续只用 ASCII 的 agent 名。**不要**走"给非 ASCII 名派生 ASCII wire name（hex/hash）"的双名字路线：处处要转换、心智负担大，不如 display_name 干净。

## 否决方案：per-agent 子域

- 曾评估 `a1.gw.example.com` 形式的 per-agent 子域：cookie 按域天然隔离，可一并解决互踢与"跨 agent 凭据互见"。
- **不采纳**：泛域名解析 + 每 data_port 证书/通配符证书 + `buildDataRedirect` 与前端 `gateway_url` 生成逻辑都要改，复杂度不成比例。
- 安全前提（重要，勿再重复讨论）：**同一 gateway 下的多个 agent 被视为互相信任**；不互信的 agent 不应部署在同一个 gateway（信任域划分见 `gateway-security.md`）。因此"任意 agent 的进程能在请求头里看到其他 agent 的 `device_*` 值、理论上可冒充"**视为可接受**，不是待修问题。

## 登录与签发

- gw_device：首次访问 gateway 登录页时签发（无鉴权）。
- device_<agent名>：用户在 gateway 页选 agent 登录 → gateway `/api/select` 发 `auth_verify`（信封带 GWDevice，agent 不理会）→ agent 校验凭据后在**自己的 device 表**签发 uuid（`serve/gwcli.go` `verifyAgentCredentials`），经 `AuthReplyData.DeviceUUID` 返回 → gateway 用它 Set-Cookie 种下 `device_<agent名>`，并把 uid 写入自己行的 `identity.Agents[agentName]`（仅用于登录页显示登录态；agent 登出时 gateway 侧不清理，残留只影响显示，下次 401 重登自然修正）。
- `/api/check` 预检同理：按请求参数 `agent_name` 取 `device_<agent名>` 的值发 session_check。

## 鉴权

- **gateway 数据面纯转发**（`gateway/data_forwarding.go`）：不查表、不改写 Cookie 头、gw_device 不参与判定；保留全局活跃连接上限与超时闸门。
- agent 侧统一鉴权：直连端口与 gwLn 两条 listener 用**同一个** `deviceMiddleware`，都查本 agent 的 device 表（读自己名下的 cookie）。`gatewayIdentityMiddleware` 已删除；`gatewayPathMiddleware` 仅打 viaGateway 标记，用于"经 gateway 不允许直接登录"（`serve/api_login.go` 仍 403，登录统一走 gateway `/api/select`）。
- agent 401 原样透传（body 不变）。gateway 数据面是纯字节转发无法加头，故由 agent 自行在 401 响应上标注 `X-Bty-Agent: <agent名>`（`serve/auth.go` `unauthorized`，仅 viaGateway 路径加）；前端据此跳 gateway 登录页（`/?agent=<name>`）。
- gateway 管理区两级授权不变：长授权 = device 表 AdminUntil（1h 固定），短授权 = `bty_admin_short` cookie（HMAC 到期戳，10min 滑动），otpSec 未配置时两者均不可用。

## 登出（Q6）

- agent 登出：删本 agent 表中当前 uuid 行 + 清 `device_<selfAgentName>` cookie（Set-Cookie 经数据面纯转发原样到浏览器），直连/经 gateway 同义，且**不影响其他 agent 的登录态**。
- gateway 登出（`/api/logout`）：删自己 gw_device 行 + 清 gw_device cookie；管理区登出（`/api/admin/logout`）仅置 AdminUntil=0，不影响 agent 登录态。

## 关键文件

- `serve/device.go`：deviceLookup（查表+过期判定+刷 used）/ bindDevice / setDeviceCookie / clearDeviceCookie / gatewayPathMiddleware / deviceMiddleware。
- `gateway/device.go`：deviceIdentity JSON / bindDevice / setGwDeviceCookie / agentDeviceCookieName(按名生成) + setDeviceCookie（种 agent uuid）。
- `gateway/api_select.go`：auth_verify + 种双 cookie + 写 agents 映射。
- `gateway/api_check.go`：/api/check 预检（按 agent_name 取对应 cookie）。
- `serve/auth.go`：unauthorized（X-Bty-Agent）、selfAgentName。
- 前端：`frontend/lib/api/core.ts`（401 → X-Bty-Agent 判定跳转）、`frontend/pages/gateway/component.tsx`（?agent= 预展开登录表单）。前端**不读写** device cookie（HttpOnly），故 cookie 名变更不需要前端配合。

## 已知边界

- 同一 host 上跑**多个 gateway 实例**（不同端口，如生产/测试并存）：`gw_device` 与 `bty_admin_short` 仍会互踢，这是 cookie 不按端口隔离的另一面。要隔离只能给 gateway 也用不同 host。未处理。
- 部署形态变化（如 cookie 名调整）不做数据/协议兼容：老 cookie 由浏览器过期，服务端行由 GC（`used < now-5d`）清理，用户重登一次即可。
- 运维：device 表结构变更由运维直接 DROP/CREATE（一次性），不写迁移代码。

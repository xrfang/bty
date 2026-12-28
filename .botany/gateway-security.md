# gateway-security.md

---

## gateway 信任边界、部署形态与威胁模型

## 部署形态

- gateway 独立公网机器、agent 独立机器，均非 root；同机部署（远程运维 gateway）是例外，**同机必须分用户**（否则同文件 botany.db，gateway 攻破 = agent 全沦陷）。全架构禁止 root 跑服务。
- serve 与 gateway 默认 workdir 均为 `~/.local/share/botany`、DB 均为 `workdir/botany.db`。**两进程各自独立 DB，只在"同机同用户"时才是同一文件**。`internal.OpenDB` 按文件名排序执行 `assets/schema/**` 全部 .sql。
- 分离部署下 gateway 机器 DB 内容：`agents`（name、key_hash=SHA-256(api_key)、data_port）、`config`（OTP secret、log 配置）、`gateway_info`（instanceID）、`device`（设备身份表）。无明文 apikey（key_hash 单向，握手响应后明文消失）。

## 关键机制事实

- **身份体系：device 双 cookie + 各自独立的 device 表**（定稿协议，详见 `.botany/device-identity.md`）。
  - gateway 与 agent 各自建结构完全相同的 `device` 表（`assets/schema/{gateway,serve}/device.sql`）：`uuid TEXT PRIMARY KEY / identity TEXT NOT NULL / issued INTEGER NOT NULL / used INTEGER NOT NULL`。
  - 浏览器持两个不透明 uuid cookie：`gw_device`（gateway 侧）与 `device`（agent 侧，agent 签发）。cookie 不承载授权/过期语义；过期判定 100% 以服务端 used 滑动窗口（5 天，携带即刷新）为准；uuid 不轮换。
  - identity 解释两边不同：agent 存 uid 十进制串；gateway 存 JSON（`admin_until` + `agents` 映射，仅管理区与登录页显示用）。
  - **gateway 数据面纯转发**：不查表、不改写 Cookie 头；agent 侧直连与 gwLn 两条 listener 用同一个 deviceMiddleware 查本 agent 自己的表。agent 401 原样透传，agent 自行加 `X-Bty-Agent: <agent名>` 响应头，前端据此跳 gateway 登录页。

---

## gateway 同端口 HTTP/HTTPS 嗅探模式

（本节原稿在记录时被截断，内容不完整；如需了解 gateway 端口与 TLS 装配，见 `gateway/https.go` 与 `internal/certmgr/`。）

---

## workdir 目录准备归属（install 无文件系统副作用）

## 结论

- workdir（默认 `/var/lib/botany`，常量 `internal.DefaultGatewayWorkdir`）的创建与属主校验统一收敛在 `internal.EnsureDataDir(dir, group, uid, gid)`，单一实现点。
- 调用点两处：`setup.go gatewayCertifyCmd`（root 侧 fork 子进程前建好并 chown 到目标用户）与 `gateway/cmd_gateway.go Handler`（workDir 确定后、cf.Load 前，传自身 uid/gid）。
- `install`（cmd_install.go）不建 workdir、不 chown workdir，只保留二进制放置本职（~/.local、binDir 的 MkdirAll/chown，且 chown 前一律先 Stat 校验属主）。
- 守卫规则：目录已存在时校验 IsDir + 属主，并用 `checkForeignGroupTables`（internal/schema_probe.go）检测另一形态（gateway/serve）的库文件——同一 workdir 禁止被两形态共用；属主不符时报错而不自动 chown。
- 陷阱：fork gateway 子进程时必须透传 `--workdir`（http 模式同样要算 workdir），否则子进程回落 `~/.local/share/botany`，与 root 侧建好的目录脱节。
- DSN 构造一律走 `url.URL`（含 `_busy_timeout`），不要字符串拼接。

# agent 工具箱：注册机制与 MCP 整合

---

## botany 工具注册机制（tool.Tool + setupToolbox）

## 工具抽象

- 工具类型是 `go.xrfang.cn/openai/tool.Tool`，构造链：`tool.New(name, desc).Params(fields...).Func(fn)`
- 执行函数签名固定为 `func(context.Context, T) ([]openai.ContentPart, error)`，T 必须是 struct，参数 JSON 自动反序列化
- 参数 schema 用 `tool.String/Int/Bool/Array/Object` 等 Field 构造，含 required / Mapper 校验
- `tool.New(...)` 返回的 `*tool.Tool` 实现 `MarshalJSON`，直接作为 LLM 工具定义序列化
- 写类工具可调 `.Serial()` 标记整批降级串行

## 挂载点

- 所有工具在 `serve/agent.go:setupToolbox(paths, acc)` 静态组装：filesystem / http / time / browser / image_read / sqlite / task_* / bocha（按 key 配置决定挂不挂）/ sandbox
- 每次 session 创建时组装，`[]*tool.Tool` 传给 chat 流程

## MCP 整合相关

- `go.xrfang.cn/agentic` 无任何 MCP 支持，项目也未引入 MCP 库（grep 确认）
- 动态工具（MCP 工具参数运行时才确定）映射到 tool.Tool 有坑：tool.Func 要求编译期 struct 类型，需 `reflect.StructOf` 按 schema 动态构造，或等价手段
- 集成点：setupToolbox 处把 MCP 发现的工具并入 toolbox

---

## tool call 卡死的根因模式与排查路径

## 根因模式

sandbox tool call 卡死 = 命令不退出 × 无超时兜底。两层要分开：

- 触发者常是 LLM 写的脚本（如裸 `wait` 等到了后台常驻进程）；
- 放大器是 bty 未给 sandbox.Config 设 Timeout，RunContext 无 deadline，唯一出口是用户按停止（ctx cancel → SIGKILL → exit_code -1）。

## 排查路径

1. 会话历史在 `<botany-root>/users/<login>/<sid>/history.jsonl`，看 tool 消息的 unix_secs 差值即可判断 tool call 挂了多久；`exit_code: -1` = 被信号杀死。
2. 紧随 tool 结果的 meta 错误 `Post .../chat/completions: context canceled`（serve/aux_chat.go runChat）是用户取消的果，不是卡死原因。
3. runChat 的 ctx 来自 context.WithCancel(Background) + Register(sid, cancel)，前端"停止"即触发。

## 代码坐标

- bty 沙箱配置：serve/agent.go `newSandboxConfig`（未设 Timeout）
- sandbox 库：go.xrfang.cn/sandbox run.go（cfg.Timeout>0 才建 deadline）；init.go 用 syscall.Exec 把沙箱 init 换成 shell，bash 是 PID 1
- sandbox 工具：go.xrfang.cn/agentic internal/sandbox/sandbox.go（NonInteractive 用 bytes.Buffer 收输出，ParseExecResult 把信号杀死解析为 exit_code -1）

## 权限陷阱

agentic/sandbox 等模块缓存目录属 root 且 0500，沙箱内 ls/cat 报 Permission denied；用 `cd bty && go doc go.xrfang.cn/agentic/tools...` 可读到源码签名；沙箱内 /root/go/pkg/mod 只有部分文件（interface.go、internal/sandbox 等）可读。


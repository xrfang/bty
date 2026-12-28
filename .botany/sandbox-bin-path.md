# 沙箱 PATH 含 `/root/bin`

沙箱内的 `/root/bin` 被无条件前置到 sandbox PATH（`serve/agent.go`）。`/root/bin` 是 bind mount 出来的虚拟路径，对应宿主 `<root>/<login>/sandbox/bin/`。

**约定**：
- 用户在 sandbox 内 `/root/bin/` 放可执行脚本即可覆盖系统命令
- 目录是否存在由 LLM 自主处理（LLM `mkdir` 后再放脚本），bty 不 MkdirAll
- bty 不做 wrapper 文件 chmod/owner 等 sanity check
- 不动 `sandbox` 包；改动只在 bty `serve/agent.go` 的 `c.Environ`

**为什么选 `~/bin` 而不是 bty 自有命名空间**：
- 社区标准 `~/bin` 约定，LLM 训练语料普遍存在，无需 prompt 提示
- 对齐普通 Linux 桌面行为（大多数发行版在 `/etc/profile.d/` 加 `PATH=$PATH:$HOME/bin`）
- 改动量最小（1 行 PATH 字符串）

**隔离性**：sandbox 内 `/root` 是 bind mount 出来的虚拟 namespace，与宿主真实 `/root` 完全独立。用户笔记本本地的 `~/bin` 和 sandbox 的 `/root/bin` 不共享、不串。
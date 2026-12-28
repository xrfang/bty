# 沙箱扩展只读路径（已落地）

## 背景

`pandoc + xelatex` 转 PDF 时，沙箱 `Permission denied`。bty 默认白名单覆盖 `/usr` 全树，仍缺 `/etc/texmf`、`/var/lib/texmf`、`/etc/dpkg` 等系统路径。

最初在 `serve/agent.go` 直接硬编码 TeX Live 路径（quick&dirty），属于污染通用沙箱的特殊路径。原讨论见姊妹任务 `task-01a0aaa7` 留下的硬编码块。

## 已落地方案

### 核心思路

bty 通用配置表 `config` 已有"数据驱动 UI"机制：每行一项配置项，编辑 modal 自动生成。新增 `is_multi` 列支持 textarea。本任务把"沙箱额外只读路径"作为一项 config 行注册，自动出现在 KeysTab，UI 零定制。

（具体改动落点属实现细节，看代码 serve/sandbox_ro_paths.go、serve/multiline.go 即知，略。）

## 设计选择

### 为什么是 config 行而不是独立表 / 启动参数

复用既有数据驱动 UI 机制，KeysTab 自动出现，零前端定制；与 bocha_key 等"工具配置"项并列，认知一致。

### 为什么只暴露 RoPaths

按原讨论，常见需求（TeX `.fmt`/`.cnf`、imagemagick policy、Java 字体等）都是纯只读，不需要执行权限。`RoxPaths`/`RwPaths`/`Mounts`/`Environ` 留待真出现场景再开。

### 为什么 val 留空（不预填 TeX 路径）

旧版本在 `serve/agent.go` 硬编码的 quick&dirty 块是"债务"，本任务的目的就是把"通用沙箱不应该为某个工具栈站台"这件事做干净。预填会把这个债转嫁给 config 表（首次启动悄悄塞三个路径），等于换种姿势继续站台。正确做法是**完全显式**：用户自己需要时自己加，与沙箱"白名单最小化"原则一致。

## RoPaths vs RoxPaths 速记

- `RoPaths` 纯只读：配置文件、二进制数据文件（`.fmt`、`.cnf`）
- `RoxPaths` 只读 + 可执行：可执行文件目录

TeX Live 的 `.fmt` 用 `mmap` 读，纯 RO 足够；`.cnf` 是文本配置，纯 RO 足够。

## 给未来重构者的提醒

若后续要开放 `RoxPaths`/`RwPaths`/`Mounts`/`Environ`：

1. 复用 `is_multi` 字段思路，按 config 行注册
2. `serve/sandbox_ro_paths.go` 扩展读取函数，`newSandboxConfig` 加对应 variadic 参数
3. 前端 modal 仅需新增分支判断，无需新组件
4. 不要把硬编码重新塞回 `serve/agent.go` — 那是本任务被消灭的债

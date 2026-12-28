# 前端 Node/npm 版本约束（项目未声明，靠 engines 推导）

仓库里**没有任何 Node 版本声明**：`frontend/package.json` 无 `engines`、无 `packageManager`，也没有
`.nvmrc` / `.node-version` / `.tool-versions` / Dockerfile / CI（`.github/workflows` 不存在）。
所以版本下限只能从依赖自带的 `engines`（读 `frontend/package-lock.json` 的 `packages[*].engines`）反推：

- `vite` 8.x、`@vitejs/plugin-react-swc` 4.x：`^20.19.0 || >=22.12.0`
- `vitest` 4.x：`^20.0.0 || ^22.0.0 || >=24.0.0`
- 其余（typescript `>=14.17`、biome `>=14.21.3`、react-syntax-highlighter `>=16.20.2`）无约束力

交集 = **Node 20.19+ / 22.12+ / 24+**；21.x（odd）与 23.x 被排除。实践取值：22.12+ 或 24 LTS；20.x 必须 ≥20.19。
npm 只受 `lockfileVersion: 3` 约束（npm ≥7），Node 20/22/24 自带的 npm 10/11 均满足，无需单独指定。
线索：`@types/node` 已是 `^26.2.0`，说明开发机实际跑在 Node 26 档（远高于下限，不影响运行）。

本地 sandbox（`sandbox` 工具，`/root` = `users/<login>/sandbox`）**没有 node/npm**，也没有 `/root/bin` 目录；
可用的是 python3(3.13) / go / gcc / make / git / curl / wget / tar / sqlite3（无 jq）。
因此**前端 `npm install / build / typecheck` 无法在沙箱内验证**，必须在宿主执行；sandbox 里只能读源码和锁文件做静态分析。

# 系统状态面板（设置页 health tab + /api/system/health）

## 后端

- `serve/api_system_health.go`：
  - `GET /api/system/health`（requireLogin）→ `cachedPrepReport(ctx, refresh)`；`?refresh=1` 强制重探。
  - `POST /api/system/health/fix`（requireAdmin）：body `{key}` → `fixPrepStep(ctx,key)`；未知 key / 不可自动修复 → 400，其它错误 500 WithHelp；成功返回修复后的最新报告。
  - 报告结构与 `bty prepare --json` 的 prepReport 完全一致：`items[{key,status,detail,fix_hint,fixable}] + summary{total,ok,needs_action}`，类型定义在 `serve/prepare.go`。
- 缓存 `prepCache`（`serve/prepare.go`）：进程内一次探测 + 手动刷新，无 TTL；探测**不持锁**（browser 冒烟可达数分钟，HTTP 客户端不得设短超时）；修复不论成败都强制全量重探刷新缓存。
- 新增 prep 步骤无需改 HTTP 层：`knownPrepStep` 与 `probePrepStep(ctx,key).fix` 决定该项是否可修（fix 为 nil 即不可自动修复）。
- 自检修复项多为「写文件/装依赖」类，下一轮对话生效，不需要重启 serve。

## 前端

- `frontend/lib/api/health.ts`：`getHealth(refresh)` / `fixHealth(key)`，返回 PrepReport。
- `frontend/pages/agent/settings/health-tab.tsx`：`HealthTab({ isAdmin })`，状态 pill 按 status 查表（ok/missing/blocked/degraded/skipped，未知值兜底 skipped）。
- 设置页新增 tab 的三处改动（都在 `frontend/pages/agent/settings/component.tsx`）：`TAB_GROUPS` 对应分组 items + 渲染分支 + import。不给 tab 标 adminOnly 则所有登录用户可见；权限差异靠前端禁用 + 后端 requireAdmin 兜底。

## 坑

- `npm run lint`（biome check）全仓存在 1 处 pre-existing 格式报错：`frontend/pages/agent/chat/file-drawer.tsx`（HEAD 即存在）。判断自己改动是否干净，只看本次改动文件的 `npx biome check <files>` 输出。

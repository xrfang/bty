---
name: frontend-ui-rules
description: 新增或修改前端界面（tsx）时使用；纯后端改动不用
---


# 前端界面规则

## 控件高度

- 一律用 `frontend/components/ui/control.ts` 的 `CONTROL_H` / `CONTROL_ICON`：**36px，手机与 PC 一致**。
- **禁止**在调用点写 `h-*` / `min-h-*`，也**禁止**给手机端单独放大——44px（`h-11`）在手机工具条里显得臃肿，已被用户多次否决。
- 动手前先读 `control.ts` 的当前值，不要凭印象写高度。

## 交付前自查

- 手机宽度（<640px，即 Tailwind `sm` 断点以下）是必查项：控件高度、行距、是否溢出。
- 沙箱里的 dev server 通常无法用浏览器工具访问，此时按 Tailwind 换算自查实际像素（`h-8`=32px、`h-9`=36px、`h-10`=40px、`h-11`=44px），或明确请用户截图确认。

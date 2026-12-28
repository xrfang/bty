# browser_screenshot 的限制与 mock 预览替代路径

## 限制

- `browser_screenshot` 只接受 http/https URL，**不支持 file://**。
- 浏览器工具与沙箱**网络不通**：在沙箱里起 `python3 -m http.server`，浏览器访问
  `http://127.0.0.1:port` 会 `ERR_CONNECTION_REFUSED`（浏览器跑在沙箱外的网络命名空间）。
- 沙箱内 `python3 -m http.server` 还会因读 `/etc/mime.types` PermissionError 崩请求
  （mimetypes.init()），要自建 handler 覆盖 `guess_type` 才能服务。

## 可行的 mock 预览路径（给手机端用户看 UI 方案）

1. 手写 SVG mock（布局坐标全手工，但可控）→ `rsvg-convert`（沙箱有，另有 `convert`）
   转 PNG → 存到项目目录（如 `.botany/tmp/`）→ 用户在**文件抽屉的图片预览**里打开。
2. 沙箱有 Noto Sans CJK 字体，SVG 中文渲染正常。

## 结论

想给用户展示本地 UI mock：直接走 SVG→PNG→抽屉预览，不要尝试 browser_screenshot。


## 2025 复测补充（settings-service-config mock）

- `browser_screenshot` 依旧只接受 http/https（file:// 直接报错）。
- 沙箱内起 `python3 -m http.server`（含自建 handler），浏览器访问 `http://127.0.0.1:port` 依旧 `ERR_CONNECTION_REFUSED`（网络命名空间隔离依旧）。
- 沙箱内 `google-chrome` / `google-chrome-stable` / `/opt/google/chrome/chrome` 均 `Permission denied`（exec 被沙箱拒绝，与 nobody 属主无关）；`firefox --headless` 崩溃（`/proc/self/uid_map: EACCES`，content sandbox 无法降级）。
- 沙箱内无 `weasyprint` 模块；有 `pdftoppm` 但缺 HTML→PDF 引擎；有 `rsvg-convert` / `convert`（仅 SVG 路线）。
- 结论维持：**本地 mock 无法在沙箱内截图**。交付 mock 靠用户浏览器直接打开 HTML 预览 + 文字设计说明。

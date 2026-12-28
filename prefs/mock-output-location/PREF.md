---
name: mock-output-location
description: 制作 UI mock 时使用；不制作 mock 时不用
---

# Mock 产物的存放位置

为用户制作 UI mock（SVG/HTML/图片等预览产物）时：

1. **禁止写入 `.botany/`**。`.botany` 只放经验笔记，不放工作产物。此错误已反复发生，以此为戒。
2. mock 一律放到**项目工作目录**下的 `mock/` 子目录（不存在则创建），如 `<PROJECT_HOME>/mock/xxx.html`。
3. **不得将 mock 提交到 git**，除非用户明确要求。可以考虑将`mock/` 目录加入 `.gitignore`，但不强制。
4. 交付方式：UI mock必须以**HTML配合CSS/JS**来实现，不得使用SVG！告知用户文件路径，由用户用浏览器直接打开预览

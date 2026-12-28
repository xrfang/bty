# Markdown 渲染栈备忘

LLM 输出 markdown 渲染出错时的快速定位清单（不收录具体 case）。

## 渲染器栈

- `Markdown.tsx`：`<ReactMarkdown remarkPlugins={[remarkMath, remarkGfm]} rehypePlugins={[rehypeKatex, rehypeStyleObject]}>`
- `StreamingMarkdown`：流式状态下先用自实现 `parseUnits` 切分 **codeblock / table / block** 三类 unit，分别交给 `<Markdown>` 渲染
- 流式 vs 非流式：流式走 `StreamingMarkdown`，非流式（最终态）走 `Markdown`

## 关键定位

- 渲染入口：`frontend/components/Markdown.tsx`
- 流式切分：`frontend/lib/streaming-markdown.tsx`（`parseUnits`）
- LLM 输出原样 → 渲染报错时，对照下方"协议层已知约束"（CommonMark / GFM 规范行为）判断是渲染器还是 LLM 输出的问题

## 协议层已知约束

- 渲染器**严格遵循 CommonMark / GFM** —— 已实测两个 case 验证符合规范，问题在 LLM 输出违反规范（如行末 ``` 不闭合围栏、ATX 标题与表头同行）
- markdown 无反引号转义机制，LLM 想在文本里展示含 ``` 的代码示例只能换手段（4 空格缩进、HTML 实体、零宽字符），LLM 通常不知道 → 已上线 agent 自踩此坑
- active 消息（HTTP `tail` 模式返回的半条消息）`content/reasoning` 是 buffer chunk 简单拼接，**无 think-tag 解析**，由前端 `toMessage` 处理

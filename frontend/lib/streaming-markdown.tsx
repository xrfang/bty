/**
 * 流式 Markdown 渲染器（v2）
 *
 * 核心思路：
 *   1. 单遍扫描 content，按 markdown 语法结构切分成"unit"（codeblock / table / block）
 *   2. 完整 unit 入缓存，每个独立 <Markdown> 渲染，key 用 startLine 天然稳定
 *   3. 尾部不完整 unit 单独渲染：
 *      - block  -> <Markdown> 解析最后一段（开销小）
 *      - table  -> <Markdown> 解析（未闭合时当段落）
 *      - codeblock -> <PendingCodeBlock> 纯文本 <pre>，不走 Prism
 *   4. 代码块闭合瞬间：unit 入缓存，从 <pre> 切换为 <Markdown>(Prism)，
 *      外层 wrapper className 一致，避免闪烁。
 *
 * 与 v1 的关键差异：
 *   - 不再"按空行"切；改按语法结构切，闭合代码块不会被肢解。
 *   - 代码块 streaming 阶段走纯文本，主线程不再被 Prism 反复阻塞。
 *
 * 不动文件：
 *   - components/Markdown.tsx
 *   - pages/chat/message-area.tsx
 *   - hooks/use-chat-stream.ts
 */

import { useMemo, useRef } from 'react';
import { Markdown } from '@/components/Markdown';

/**
 * 单元类型：闭合的 markdown 块（按语法结构切分，不按空行）
 * @internal Unit 和 parseUnits 仅供测试导出。组件对外契约见 {@link StreamingMarkdown}。
 */
export type Unit =
  | { kind: 'codeblock'; startLine: number; endLine: number }
  | { kind: 'table'; startLine: number; endLine: number }
  | { kind: 'block'; startLine: number; endLine: number };

const SEPARATOR_RE = /^\|?[\s-:|]+\|[\s-:|]*$/;

/**
 * 单遍扫描 content，识别 codeblock / table / block 三类单元。
 *
 * 边界规则：
 *   - codeblock ``` 到下一个 ``` 闭合（trim 后以 ``` 开头）
 *   - table   header 行（含|）且下一行是 separator 行 |---|---|
 *   - block   其他一切，按空行 / 代码块 / 表格 边界切
 *
 * 未闭合的代码块/表格：作为 pending 返回，类型分别 codeblock / block（表格未到
 * separator 时按普通段落处理，pending 直接走 Markdown）。
 *
 * @internal 仅供测试导出。
 */
export function parseUnits(
  content: string,
  streaming?: boolean,
): { complete: Unit[]; pending: Unit | null } {
  if (!content) return { complete: [], pending: null };

  const lines = content.split('\n');
  const complete: Unit[] = [];

  let i = 0;
  while (i < lines.length) {
    const trimmed = lines[i].trim();

    // 代码块
    if (trimmed.startsWith('```')) {
      const startLine = i;
      i++;
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        i++;
      }
      if (i < lines.length) {
        // 闭合
        complete.push({ kind: 'codeblock', startLine, endLine: i + 1 });
        i++;
      } else {
        // 未闭合 -> pending
        return {
          complete,
          pending: { kind: 'codeblock', startLine, endLine: lines.length },
        };
      }
      continue;
    }

    // 空行：跳过（连续空行只算一个边界）
    if (trimmed === '') {
      i++;
      continue;
    }

    // 表格：header（|...|）+ separator（|---|---|） + data 行
    if (lines[i].includes('|') && i + 1 < lines.length && SEPARATOR_RE.test(lines[i + 1].trim())) {
      const startLine = i;
      i += 2; // 跳 header + separator
      while (i < lines.length && lines[i].includes('|') && lines[i].trim() !== '') {
        i++;
      }
      complete.push({ kind: 'table', startLine, endLine: i });
      continue;
    }

    // 普通 block：到空行 / 代码块 / 表格起始 / 文件末尾
    const startLine = i;
    i++;
    while (i < lines.length) {
      const t = lines[i].trim();
      if (t === '' || t.startsWith('```')) break;
      if (
        lines[i].includes('|') &&
        i + 1 < lines.length &&
        SEPARATOR_RE.test(lines[i + 1].trim())
      ) {
        break;
      }
      i++;
    }
    complete.push({ kind: 'block', startLine, endLine: i });
  }

  // streaming 期间，末尾 unit 文本可能还在增长，作为 pending 单独渲染，
  // 避免整个 unit 重渲染。codeblock 豁免：闭合代码块内容稳定，
  // 且进 pending 会脱离 Prism 渲染路径（围栏文本暴露给用户）。
  if (streaming) {
    const last = complete[complete.length - 1];
    if (last && last.endLine === lines.length && last.kind !== 'codeblock') {
      complete.pop();
      return { complete, pending: last };
    }
  }

  return { complete, pending: null };
}

/** 从 lines 切片出 unit 文本（保留尾部换行结构，便于 Markdown 渲染） */
function unitText(lines: string[], unit: Unit): string {
  return lines.slice(unit.startLine, unit.endLine).join('\n');
}

/**
 * 代码块 pending 专用：纯文本 <pre>，**不走 Prism**。
 *
 * 设计目标：
 *   - 每个 token 进来时 React 只更新 textContent，开销极小，不阻塞主线程。
 *   - 闭合瞬间外层被 <Markdown> 替换为 Prism 高亮组件——外层 className 保持
 *     `code-block` 不变，wrapper 位置/尺寸稳定，仅内部颜色"亮"起来。
 */
function PendingCodeBlock({ text }: { text: string }) {
  // 与 Markdown.tsx 中的 CodeBlock 一致：去掉尾部换行
  const display = text.replace(/\n$/, '');
  return (
    <pre className="code-block">
      <code>{display}</code>
    </pre>
  );
}

interface StreamingMarkdownProps {
  content: string;
  /** 是否正在流式。true 时末尾不稳定 unit 走 pending，false 时全量完整渲染 */
  streaming?: boolean;
}

/**
 * StreamingMarkdown
 *
 * 已渲染 unit **不会重渲染**：React key（unit.startLine）稳定 + 触发条件是
 * content 变化重新计算 units 列表，但 cached 容器只追加不修改。
 */
export function StreamingMarkdown({ content, streaming }: StreamingMarkdownProps) {
  const lines = useMemo(() => content.split('\n'), [content]);

  const { complete, pending } = useMemo(() => parseUnits(content, streaming), [content, streaming]);

  // 已渲染的 complete unit（追加式缓存）
  const renderedRef = useRef<Unit[]>([]);
  // 同步：把新出现的 unit 追加进去；减少则重置（极端情况）
  if (renderedRef.current.length < complete.length) {
    for (let i = renderedRef.current.length; i < complete.length; i++) {
      renderedRef.current.push(complete[i]);
    }
  } else if (renderedRef.current.length > complete.length) {
    renderedRef.current = complete.slice();
  }

  return (
    <div className="text-base leading-relaxed">
      {renderedRef.current.map((unit) => (
        <Markdown key={unit.startLine} content={unitText(lines, unit)} />
      ))}
      {pending &&
        (pending.kind === 'codeblock' ? (
          <PendingCodeBlock text={unitText(lines, pending)} />
        ) : (
          <Markdown content={unitText(lines, pending)} />
        ))}
    </div>
  );
}

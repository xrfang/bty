import { useMemo } from 'react';
import { PrismLight as SyntaxHighlighter } from 'react-syntax-highlighter';
import bash from 'react-syntax-highlighter/dist/esm/languages/prism/bash';
import c from 'react-syntax-highlighter/dist/esm/languages/prism/c';
import cpp from 'react-syntax-highlighter/dist/esm/languages/prism/cpp';
import css from 'react-syntax-highlighter/dist/esm/languages/prism/css';
import diff from 'react-syntax-highlighter/dist/esm/languages/prism/diff';
import go from 'react-syntax-highlighter/dist/esm/languages/prism/go';
// @ts-expect-error - 该子路径无 .d.ts，且连字符触发 TS bundler 模块解析
import goModule from 'react-syntax-highlighter/dist/esm/languages/prism/go-module';
import java from 'react-syntax-highlighter/dist/esm/languages/prism/java';
import javascript from 'react-syntax-highlighter/dist/esm/languages/prism/javascript';
import json from 'react-syntax-highlighter/dist/esm/languages/prism/json';
import jsx from 'react-syntax-highlighter/dist/esm/languages/prism/jsx';
import kotlin from 'react-syntax-highlighter/dist/esm/languages/prism/kotlin';
import lua from 'react-syntax-highlighter/dist/esm/languages/prism/lua';
import makefile from 'react-syntax-highlighter/dist/esm/languages/prism/makefile';
import markup from 'react-syntax-highlighter/dist/esm/languages/prism/markup';
import pascal from 'react-syntax-highlighter/dist/esm/languages/prism/pascal';
import python from 'react-syntax-highlighter/dist/esm/languages/prism/python';
import sql from 'react-syntax-highlighter/dist/esm/languages/prism/sql';
import tsx from 'react-syntax-highlighter/dist/esm/languages/prism/tsx';
import typescript from 'react-syntax-highlighter/dist/esm/languages/prism/typescript';
import yaml from 'react-syntax-highlighter/dist/esm/languages/prism/yaml';
import { oneLight, vscDarkPlus } from 'react-syntax-highlighter/dist/esm/styles/prism';
import { Markdown } from '@/components/Markdown';
import { useTheme } from '@/hooks/useTheme';

// 集中注册语言定义；后续 alias 完全在下方 ALIASES 表里维护。
// 这样避免「同一个扩展名既在 registerLanguage 又在 alias」双入口分叉的问题。
const LANGS: Record<string, unknown> = {
  bash,
  c,
  cpp,
  css,
  diff,
  go,
  'go-module': goModule,
  java,
  javascript,
  jsx,
  json,
  kotlin,
  lua,
  makefile,
  markup,
  pascal,
  python,
  sql,
  tsx,
  typescript,
  yaml,
};
for (const [name, def] of Object.entries(LANGS)) {
  SyntaxHighlighter.registerLanguage(name, def);
}

// 别名（含扩展名 / 基名），与上方 LANGS 表的语言一一对应。
// 唯一例外：php 强制走 c（Prism php 包与小项目不匹配；C 语法对 PHP 片段凑合够用，省一个语言包）。
const ALIASES: Record<string, string[]> = {
  cpp: ['c++'],
  javascript: ['js'],
  python: ['py'],
  typescript: ['ts'],
  yaml: ['yml', 'procfile'],
  makefile: ['mk', 'gnumakefile'],
  markup: ['html', 'htm', 'xml', 'vue', 'svelte'],
  'go-module': ['go.mod', 'go.sum'],
  c: ['php'],
};
for (const [lang, aliases] of Object.entries(ALIASES)) {
  SyntaxHighlighter.alias(lang, aliases);
}

/**
 * 文件预览主组件。按 info.kind/text_type 分发到具体渲染器。
 *
 *   - text/source: PrismLight + 行号（仅多行文件）；主题随 light/dark 切换
 *   - text/markdown: 复用 components/Markdown.tsx（已有完整 rehype/remark 管线）
 *   - text/plain: <pre> 简单渲染
 *   - unsupported: 上层渲染信息卡（不在此处处理）
 *
 * Theme 集成方式：
 *   - 用 Tailwind `dark:` variant 而不是 JS 条件判断。理由：
 *     1. 跟 chat-header / sidebar / message-area 等其它组件保持一致；
 *     2. 不依赖 React 重渲染，CSS 直接由 `<html class="dark">` 驱动；
 *     3. 避免 useTheme hook 在 hydration 后状态切换的瞬间闪烁。
 *   - Prism 的 SyntaxHighlighter 必须额外把 style prop 切到 vscDarkPlus / oneLight，
 *     否则 token 颜色还是单套配色（亮底深字 / 暗底浅字）。
 *   - Prism 主题会内联 background 到 <pre>/<code>，外层 wrapper 的 bg-* 透不过来，
 *     所以 index.css 里用 `!important` 强制两层透明，由 wrapper 控制可见色。
 */
type FilePreviewKind =
  | { kind: 'image'; src: string; size: number }
  | {
      kind: 'text';
      textType: 'source' | 'markdown' | 'plain' | 'csv';
      language: string;
      content: string;
    }
  | { kind: 'unsupported' };

interface FilePreviewProps {
  info: FilePreviewKind;
  /** 行号开关；undefined 时按内容自动判定 */
  showLineNumbers?: boolean;
}

export function FilePreview({ info, showLineNumbers }: FilePreviewProps) {
  switch (info.kind) {
    case 'image':
      return <ImagePreview src={info.src} />;
    case 'text':
      switch (info.textType) {
        case 'source':
          return (
            <SourcePreview
              content={info.content}
              language={info.language}
              showLineNumbers={showLineNumbers}
            />
          );
        case 'markdown':
          return <MarkdownPreview content={info.content} />;
        case 'plain':
          return <PlainPreview content={info.content} />;
        case 'csv':
          return <CsvPreview content={info.content} language={info.language} />;
      }
  }
}

function ImagePreview({ src }: { src: string }) {
  // 浏览器流式加载（cookie 自动带鉴权）；base64 内联方案已弃用。
  return (
    <div className="flex items-center justify-center bg-neutral-100 dark:bg-neutral-800/50 rounded-lg p-4">
      <img
        src={src}
        alt=""
        className="max-w-full max-h-[70vh] object-contain rounded"
        loading="lazy"
      />
    </div>
  );
}

function SourcePreview({
  content,
  language,
  showLineNumbers,
}: {
  content: string;
  language: string;
  showLineNumbers?: boolean;
}) {
  const showLines = useMemo(() => {
    if (showLineNumbers !== undefined) return showLineNumbers;
    return content.includes('\n'); // 单行文件隐藏行号（与 loom 一致）
  }, [content, showLineNumbers]);

  // 主题感知：
  //   - Prism style prop 必须随 theme 切（vscDarkPlus vs oneLight），token 颜色才匹配
  //   - 行号颜色随 theme 切
  //   - wrapper 背景 / 边框用 `dark:` variant，跟 <html class="dark"> 直接绑定
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';
  const syntaxStyle = isDark ? vscDarkPlus : oneLight;
  const gutterColor = isDark ? '#6e7681' : '#a0a1a7';

  // 内联 style 直接控制背景色，绕过 Tailwind dark: 变体在某些 bundle 下的失效问题。
  // inline style 优先级仅次于 !important，且不受 CSS layer / cascade 影响，100% 可靠。
  const wrapperStyle = isDark
    ? {
        backgroundColor: 'var(--color-neutral-900)',
        borderColor: 'var(--color-neutral-700)',
        color: 'var(--color-neutral-100)',
      }
    : {
        backgroundColor: 'var(--color-neutral-50)',
        borderColor: 'var(--color-neutral-200)',
        color: 'var(--color-neutral-800)',
      };

  return (
    <div
      className="fp-source-preview rounded-lg overflow-hidden border text-xs"
      style={wrapperStyle}
    >
      <SyntaxHighlighter
        language={language || 'text'}
        style={syntaxStyle}
        showLineNumbers={showLines}
        lineNumberStyle={{ minWidth: '2.5em', paddingRight: '1em', color: gutterColor }}
        customStyle={{ margin: 0, borderRadius: 0, fontSize: '12px', background: 'transparent' }}
        wrapLongLines
      >
        {content}
      </SyntaxHighlighter>
    </div>
  );
}

function MarkdownPreview({ content }: { content: string }) {
  // Markdown.tsx 已经走完整的 rehype 管线（KaTeX、GFM、raw HTML、XSS strip）
  // 这里直接复用，避免重新实现一遍。
  return <Markdown content={content} />;
}

function PlainPreview({ content }: { content: string }) {
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';
  const preStyle = isDark
    ? {
        backgroundColor: 'var(--color-neutral-900)',
        borderColor: 'var(--color-neutral-700)',
        color: 'var(--color-neutral-100)',
      }
    : {
        backgroundColor: 'var(--color-neutral-50)',
        borderColor: 'var(--color-neutral-200)',
        color: 'var(--color-neutral-800)',
      };
  return (
    <pre
      className="text-xs font-mono whitespace-pre-wrap break-all border rounded-lg p-3"
      style={preStyle}
    >
      {content}
    </pre>
  );
}

/** 手写 RFC 4180 CSV 解析器。覆盖：
 *  - 双引号包围（含跨行字段 `"a\nb"`）
 *  - 引号内 `""` 表示字面量 `"`
 *  - 分隔符（CSV / TSV 同一算法，仅替换分隔符）
 *  - CRLF / LF / 单字段无换行 / 空文件
 *  - UTF-8 BOM 去除
 * 大文件性能：O(n) 单遍扫描；>MAX_ROWS 时调用方负责截断。 */
function parseDelimited(text: string, delim: string): string[][] {
  if (text.charCodeAt(0) === 0xfeff) text = text.slice(1);
  const rows: string[][] = [];
  let row: string[] = [];
  let field = '';
  let inQuotes = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (inQuotes) {
      if (c === '"') {
        if (text[i + 1] === '"') {
          field += '"';
          i++;
          continue;
        }
        inQuotes = false;
        continue;
      }
      field += c;
      continue;
    }
    if (c === '"') {
      inQuotes = true;
      continue;
    }
    if (c === delim) {
      row.push(field);
      field = '';
      continue;
    }
    if (c === '\r') continue; // \r\n: 跳过 \r，靠 \n 收尾
    if (c === '\n') {
      row.push(field);
      // 跳过多余空行（连续空行）
      if (row.length > 1 || row[0] !== '') {
        rows.push(row);
      }
      row = [];
      field = '';
      continue;
    }
    field += c;
  }
  // 末尾没换行的情况：把残留字段推上去
  if (field !== '' || row.length > 0) {
    row.push(field);
    if (!(row.length === 1 && row[0] === '')) rows.push(row);
  }
  return rows;
}

// 行数上限：超过则只渲染前 N 行 + 提示，避免大文件卡死。
const CSV_MAX_ROWS = 5000;

function CsvPreview({ content, language }: { content: string; language: string }) {
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';

  const delim = language === 'tsv' ? '\t' : ',';

  const parsed = useMemo(() => {
    const rows = parseDelimited(content, delim);
    const truncated = rows.length > CSV_MAX_ROWS;
    return {
      rows: truncated ? rows.slice(0, CSV_MAX_ROWS) : rows,
      truncated,
      totalRows: rows.length,
    };
  }, [content, delim]);

  const wrapperStyle = isDark
    ? { backgroundColor: 'var(--color-neutral-900)', color: 'var(--color-neutral-100)' }
    : { backgroundColor: 'var(--color-neutral-50)', color: 'var(--color-neutral-800)' };

  // 字号 text-xs 与 SourcePreview / PlainPreview 保持一致；边框每行底部一条极淡分割线，
  // 暗 / 亮用 currentColor + opacity 控制，避开 hardcoded 颜色变量。
  const stripeA = isDark ? 'rgba(255,255,255,0.025)' : 'rgba(0,0,0,0.02)';
  const stripeB = isDark ? 'rgba(255,255,255,0.05)' : 'rgba(0,0,0,0.035)';
  const cellPad = 'px-3 py-3';

  // 空内容
  if (parsed.totalRows === 0) {
    return (
      <div className="rounded-lg border text-xs p-4 text-neutral-500" style={wrapperStyle}>
        Empty CSV
      </div>
    );
  }

  return (
    <div className="fp-csv-preview rounded-lg overflow-auto border text-xs" style={wrapperStyle}>
      <table className="w-full border-collapse font-mono">
        <tbody>
          {parsed.rows.map((row, ri) => (
            <tr
              // biome-ignore lint/suspicious/noArrayIndexKey: 静态 CSV 行，顺序不变
              key={ri}
              style={{
                backgroundColor: ri % 2 === 0 ? stripeA : stripeB,
                borderBottom: isDark
                  ? '1px solid rgba(255,255,255,0.04)'
                  : '1px solid rgba(0,0,0,0.03)',
              }}
            >
              {row.map((cell, ci) => (
                <td
                  // biome-ignore lint/suspicious/noArrayIndexKey: 静态 CSV 单元格
                  key={ci}
                  className={`${cellPad} whitespace-nowrap`}
                >
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {parsed.truncated && (
        <div
          className="px-3 py-2 text-neutral-500 text-center border-t"
          style={{ borderColor: 'currentColor', opacity: 0.3 }}
        >
          Showing first {CSV_MAX_ROWS} of {parsed.totalRows} rows. Download to view all.
        </div>
      )}
    </div>
  );
}

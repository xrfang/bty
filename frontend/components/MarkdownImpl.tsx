import type { ReactNode } from 'react';
import ReactMarkdown from 'react-markdown';
import { PrismLight as SyntaxHighlighter } from 'react-syntax-highlighter';
import bash from 'react-syntax-highlighter/dist/esm/languages/prism/bash';
import css from 'react-syntax-highlighter/dist/esm/languages/prism/css';
import docker from 'react-syntax-highlighter/dist/esm/languages/prism/docker';
import go from 'react-syntax-highlighter/dist/esm/languages/prism/go';
import javascript from 'react-syntax-highlighter/dist/esm/languages/prism/javascript';
import json from 'react-syntax-highlighter/dist/esm/languages/prism/json';
import jsx from 'react-syntax-highlighter/dist/esm/languages/prism/jsx';
import makefile from 'react-syntax-highlighter/dist/esm/languages/prism/makefile';
import markdown from 'react-syntax-highlighter/dist/esm/languages/prism/markdown';
import markup from 'react-syntax-highlighter/dist/esm/languages/prism/markup';
import python from 'react-syntax-highlighter/dist/esm/languages/prism/python';
import toml from 'react-syntax-highlighter/dist/esm/languages/prism/toml';
import tsx from 'react-syntax-highlighter/dist/esm/languages/prism/tsx';
import typescript from 'react-syntax-highlighter/dist/esm/languages/prism/typescript';
import yaml from 'react-syntax-highlighter/dist/esm/languages/prism/yaml';
import { oneLight, vscDarkPlus } from 'react-syntax-highlighter/dist/esm/styles/prism';
import rehypeKatex from 'rehype-katex';
import remarkCjkFriendly from 'remark-cjk-friendly';
import remarkGfmStrikethroughCjkFriendly from 'remark-cjk-friendly-gfm-strikethrough';
import remarkGfm from 'remark-gfm';
import remarkMath from 'remark-math';
import type { PluggableList } from 'unified';

// 极小 remark 插件：把 GFM 表格单元格等场景中单独成节点的 <br> / <br /> / <br/>
// 转换为 mdast break（换行）。GFM 表格单元格内不允许真实换行，只能用 <br>。
// 仅匹配 type==='html' 的独立节点，code/inlineCode 中的字面 <br> 不受影响。
function remarkBreak() {
  return (tree: any) => {
    const visit = (node: any) => {
      if (node.children) {
        node.children = node.children.flatMap((child: any) =>
          child.type === 'html' && /^<br\s*\/?\s*>$/i.test(child.value ?? '')
            ? [{ type: 'break' }]
            : [child],
        );
        node.children.forEach(visit);
      }
    };
    visit(tree);
  };
}

import { useTheme } from '@/hooks/useTheme';

SyntaxHighlighter.registerLanguage('bash', bash);
SyntaxHighlighter.registerLanguage('css', css);
SyntaxHighlighter.registerLanguage('docker', docker);
SyntaxHighlighter.registerLanguage('go', go);
SyntaxHighlighter.registerLanguage('html', markup);
SyntaxHighlighter.registerLanguage('javascript', javascript);
SyntaxHighlighter.registerLanguage('js', javascript);
SyntaxHighlighter.registerLanguage('jsx', jsx);
SyntaxHighlighter.registerLanguage('json', json);
SyntaxHighlighter.registerLanguage('makefile', makefile);
SyntaxHighlighter.registerLanguage('mk', makefile);
SyntaxHighlighter.registerLanguage('markdown', markdown);
SyntaxHighlighter.registerLanguage('python', python);
SyntaxHighlighter.registerLanguage('py', python);
SyntaxHighlighter.registerLanguage('tsx', tsx);
SyntaxHighlighter.registerLanguage('typescript', typescript);
SyntaxHighlighter.registerLanguage('ts', typescript);
SyntaxHighlighter.registerLanguage('toml', toml);
SyntaxHighlighter.registerLanguage('xml', markup);
SyntaxHighlighter.registerLanguage('yaml', yaml);
SyntaxHighlighter.registerLanguage('yml', yaml);

// 将 CSS 属性名从 kebab-case 转为 React 要求的 camelCase。
// 例: vertical-align -> verticalAlign, -webkit-transform -> WebkitTransform,
// CSS 自定义属性 (--my-var) 保持原样以便浏览器识别。
function toCamelCase(key: string): string {
  if (key.startsWith('--')) return key;
  if (key.startsWith('-')) {
    // 厂商前缀: -webkit-transform -> WebkitTransform
    // 注意首段（去掉前导 "-" 后剩下的）首字母也要大写
    return key
      .replace(/^-+/, '')
      .split('-')
      .map((s) => (s ? s.charAt(0).toUpperCase() + s.slice(1) : s))
      .join('');
  }
  return key.replace(/-([a-z])/g, (_, c: string) => c.toUpperCase());
}

// 将 HAST 中的 style 字符串转换为对象，绕过 react-markdown / toJsxRuntime
// 解析失败时静默丢弃 inline style 的问题（会导致 KaTeX 上标丢失）。
// 同时将 kebab-case 的 CSS 属性转为 camelCase，避免 React 警告：
// "Unsupported style property xxx. Did you mean xxxCamelCase?"
function rehypeStyleObject() {
  return (tree: any) => {
    const walk = (node: any) => {
      if (node.type === 'element' && typeof node.properties?.style === 'string') {
        const style: Record<string, string> = {};
        node.properties.style.split(';').forEach((declaration: string) => {
          const colon = declaration.indexOf(':');
          if (colon === -1) return;
          const key = toCamelCase(declaration.slice(0, colon).trim());
          const value = declaration.slice(colon + 1).trim();
          if (key && value) style[key] = value;
        });
        node.properties.style = style;
      }
      if (node.children) node.children.forEach(walk);
    };
    walk(tree);
  };
}

function CodeBlock({ children, className }: { children: ReactNode; className?: string }) {
  const text = String(children ?? '').replace(/\n$/, '');
  const rawLang = className?.replace('language-', '') ?? '';
  // 主题感知：跟随 useTheme 切换 vscDarkPlus / oneLight
  const { resolvedTheme } = useTheme();
  const isDark = resolvedTheme === 'dark';
  const syntaxStyle = isDark ? vscDarkPlus : oneLight;
  const gutterColor = isDark ? '#6e7681' : '#a0a1a7';

  return (
    <SyntaxHighlighter
      language={rawLang || 'text'}
      style={syntaxStyle}
      className="code-block"
      showLineNumbers={text.includes('\n')}
      lineNumberStyle={{ minWidth: '2.5em', paddingRight: '1em', color: gutterColor }}
      customStyle={{ background: 'transparent' }}
    >
      {text}
    </SyntaxHighlighter>
  );
}

/**
 * math=false 时不走 remarkMath/rehypeKatex 管线。
 * 场景：reasoning（思考块）等非正文内容——其中常见的 `$(...)`、`$.ajax` 之类
 * 两个 `$` 会被 remarkMath 误判为行内数学定界符，整段交给 KaTeX 后斜体+吞空格。
 */
export function Markdown({ content, math = true }: { content: string; math?: boolean }) {
  const remarkPlugins: PluggableList = math
    ? [
        remarkBreak,
        remarkMath,
        [remarkGfm, { singleTilde: false }],
        remarkCjkFriendly,
        // 与上方 remarkGfm 的 singleTilde:false 保持一致：该插件会以自己的 micromark
        // 扩展重新解析删除线，不传参时默认 singleTilde=true，会把 LLM 输出中的
        // 单个波浪号（如 x~660 ... x~520）误判为删除线。
        [remarkGfmStrikethroughCjkFriendly, { singleTilde: false }],
      ]
    : [
        remarkBreak,
        [remarkGfm, { singleTilde: false }],
        remarkCjkFriendly,
        [remarkGfmStrikethroughCjkFriendly, { singleTilde: false }],
      ];
  const rehypePlugins: PluggableList = math
    ? [rehypeKatex, rehypeStyleObject]
    : [rehypeStyleObject];
  return (
    <div className="markdown">
      <ReactMarkdown
        remarkPlugins={remarkPlugins}
        rehypePlugins={rehypePlugins}
        components={{
          code: ({ children, className, node, ...props }) => {
            // Inline code vs block code
            const isInline = !className && !String(children).includes('\n');
            if (isInline) {
              return (
                <code className="inline-code" {...props}>
                  {children}
                </code>
              );
            }
            return <CodeBlock className={className}>{children}</CodeBlock>;
          },
          // Allow img tags including SVG data URIs
          img: ({ src, alt }) => (
            <img
              src={src}
              alt={alt ?? ''}
              style={{ maxWidth: '100%', borderRadius: '8px', margin: '8px 0' }}
            />
          ),
          a: ({ href, children }) => (
            <a href={href} target="_blank" rel="noopener noreferrer">
              {children}
            </a>
          ),
          table: ({ children }) => <table className="md-table">{children}</table>,
        }}
      >
        {content}
      </ReactMarkdown>
    </div>
  );
}

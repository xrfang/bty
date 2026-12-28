import { lazy, Suspense } from 'react';

// 重依赖（katex / syntax-highlighter）拆为异步 chunk，首屏不加载，首次渲染 markdown 时按需拉取。
const MarkdownLazy = lazy(() => import('./MarkdownImpl').then((m) => ({ default: m.Markdown })));

export function Markdown({ content, math = true }: { content: string; math?: boolean }) {
  return (
    <Suspense fallback={null}>
      <MarkdownLazy content={content} math={math} />
    </Suspense>
  );
}

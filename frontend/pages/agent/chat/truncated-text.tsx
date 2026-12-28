import { type ReactNode, useEffect, useRef, useState } from 'react';

interface TruncatedTextProps {
  text: string;
  title?: string;
  children?: ReactNode;
  className?: string;
}

/**
 * 当子元素/文本实际被截断（出现 ...）时，才显示原生 title tooltip。
 * 与顶部 tab 的 title 行为保持一致：浏览器默认样式 + 自带延迟。
 */
export function TruncatedText({ text, title, children, className }: TruncatedTextProps) {
  const ref = useRef<HTMLDivElement>(null);
  const [isTruncated, setIsTruncated] = useState(false);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;

    const check = () => setIsTruncated(el.scrollWidth > el.clientWidth);
    check();

    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(check);
      observer.observe(el);
    }

    return () => observer?.disconnect();
  }, [text, className]);

  return (
    <div ref={ref} className={className} title={isTruncated ? (title ?? text) : undefined}>
      {children ?? text}
    </div>
  );
}

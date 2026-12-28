import type { ReactNode } from 'react';

interface TooltipProps {
  content: ReactNode;
  children: ReactNode;
  className?: string;
}

/**
 * 轻量 tooltip：纯 CSS，鼠标悬停时在子元素下方显示 content。
 * 不依赖 portal，便于后续统一调整风格（位置、配色、最大宽度等都在这里改）。
 */
export function Tooltip({ content, children, className }: TooltipProps) {
  return (
    <span className={`group relative inline-flex ${className ?? ''}`}>
      {children}
      <span
        role="tooltip"
        className="pointer-events-none absolute left-1/2 -translate-x-1/2 top-full mt-1 z-50 hidden group-hover:block min-w-[12rem] max-w-md whitespace-normal break-all rounded bg-neutral-900 dark:bg-neutral-100 text-white dark:text-neutral-900 text-xs px-2 py-1 shadow-lg"
      >
        {content}
      </span>
    </span>
  );
}

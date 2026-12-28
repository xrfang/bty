import * as React from 'react';
import { cn } from '@/lib/utils';
import { CONTROL_H } from './control';

export interface InputProps extends React.InputHTMLAttributes<HTMLInputElement> {}

const Input = React.forwardRef<HTMLInputElement, InputProps>(
  ({ className, type, autoComplete = 'off', ...props }, ref) => {
    // 默认屏蔽浏览器表单历史下拉（autofill 弹窗自带时钟图标，站点无法定制）；
    // 需要候选项时走 datalist，或显式传 autoComplete（如登录页的 current-password）
    return (
      <input
        type={type}
        autoComplete={autoComplete}
        className={cn(
          `flex ${CONTROL_H} w-full rounded-md border border-neutral-200 bg-transparent px-3 text-base shadow-sm transition-colors file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-neutral-950 placeholder:text-neutral-500 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 disabled:cursor-not-allowed disabled:opacity-50 md:text-sm dark:border-neutral-800 dark:file:text-neutral-50 dark:placeholder:text-neutral-400 dark:focus-visible:ring-neutral-300`,
          className,
        )}
        ref={ref}
        {...props}
      />
    );
  },
);
Input.displayName = 'Input';

export { Input };

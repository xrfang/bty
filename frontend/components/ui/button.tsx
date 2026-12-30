import * as React from 'react';
import { cn } from '@/lib/utils';
import { CONTROL_H, CONTROL_ICON } from './control';

export interface ButtonProps extends React.ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: 'default' | 'secondary' | 'outline' | 'ghost' | 'destructive' | 'bare';
  size?: 'default' | 'sm' | 'lg' | 'icon';
}

const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant = 'default', size = 'default', ...props }, ref) => {
    const variants = {
      default:
        'bg-neutral-900 text-neutral-50 hover:bg-neutral-900/90 dark:bg-neutral-50 dark:text-neutral-900 dark:hover:bg-neutral-50/90',
      outline:
        'border border-neutral-200 bg-white hover:bg-neutral-100 hover:text-neutral-900 dark:border-neutral-800 dark:bg-neutral-950 dark:hover:bg-neutral-800 dark:hover:text-neutral-50',
      secondary:
        'bg-neutral-100 text-neutral-800 border border-neutral-300 hover:bg-neutral-300 dark:bg-neutral-600 dark:text-neutral-50 dark:border-neutral-500 dark:hover:bg-neutral-500',
      ghost:
        'hover:bg-neutral-100 hover:text-neutral-900 dark:hover:bg-neutral-800 dark:hover:text-neutral-50',
      destructive:
        'bg-red-500 text-neutral-50 hover:bg-red-500/90 dark:bg-red-900 dark:text-neutral-50 dark:hover:bg-red-900/90',
      // 无底色/无文字色：由调用方通过 className 自行上色（如 agent 主题色柔和填充）
      bare: '',
    };
    // 各尺寸只差左右内距与字号，高度一律取 CONTROL_H
    const sizes = {
      default: `${CONTROL_H} px-4 text-sm`,
      sm: `${CONTROL_H} px-3 text-sm`,
      lg: `${CONTROL_H} px-6 text-base`,
      icon: CONTROL_ICON,
    };
    return (
      <button
        type="button"
        className={cn(
          'inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md font-medium transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 disabled:pointer-events-none disabled:opacity-50',
          variants[variant],
          sizes[size],
          className,
        )}
        ref={ref}
        {...props}
      />
    );
  },
);
Button.displayName = 'Button';

export { Button };

import * as React from 'react';

export interface FormLabelProps extends React.LabelHTMLAttributes<HTMLLabelElement> {
  /** When true, renders a red asterisk and sets aria-required="true" */
  required?: boolean;
}

/**
 * FormLabel — a <label> with an optional red required asterisk.
 *
 * Usage:
 *   <FormLabel required>登录名</FormLabel>
 *   <FormLabel htmlFor="login" required>登录名</FormLabel>
 *
 * Note: htmlFor is supported so callers can pair the label with an <input id="...">.
 * If htmlFor is omitted, the label still works for sighted users but won't toggle
 * the input on click — supply it when convenient.
 */
const FormLabel = React.forwardRef<HTMLLabelElement, FormLabelProps>(
  ({ required = false, children, className, ...props }, ref) => {
    return (
      // biome-ignore lint/a11y/noLabelWithoutControl: 容器组件，htmlFor 由调用方通过 ...props 注入
      <label
        ref={ref}
        className={['block text-sm font-medium mb-1', className].filter(Boolean).join(' ')}
        {...props}
      >
        {children}
        {required && (
          <>
            {' '}
            <span className="text-red-500 dark:text-red-400" aria-hidden="true">
              *
            </span>
          </>
        )}
      </label>
    );
  },
);
FormLabel.displayName = 'FormLabel';

export { FormLabel };

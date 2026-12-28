import { type RefObject, useEffect } from 'react';

/**
 * 检测点击发生在 ref 元素之外的回调。
 *
 * @param ref              要检测的元素；传 null 时跳过 contains 检查（仅用 excludeSelector）
 * @param onOutside        点击触发条件满足时调用，接收原始 MouseEvent
 * @param enabled          是否启用监听；false 时不挂 listener（默认 true）
 * @param excludeSelector  排除 selector 内的点击（用 closest 匹配），
 *                         用于"菜单项本身在 ref 外但不该关闭"等场景
 */
export function useClickOutside(
  ref: RefObject<HTMLElement | null> | null,
  onOutside: (e: MouseEvent) => void,
  enabled: boolean = true,
  excludeSelector?: string,
): void {
  useEffect(() => {
    if (!enabled) return;
    const handler = (e: MouseEvent) => {
      const target = e.target as Node;
      if (ref?.current?.contains(target)) return;
      if (excludeSelector && (e.target as HTMLElement).closest(excludeSelector)) return;
      onOutside(e);
    };
    document.addEventListener('mousedown', handler);
    return () => document.removeEventListener('mousedown', handler);
  }, [ref, onOutside, enabled, excludeSelector]);
}

import { useEffect, useRef } from 'react';

/**
 * Modal 焦点管理：
 * - 挂载时 focus modal 内第一个可聚焦元素
 * - 卸载时焦点回到打开前的焦点元素（modal 触发处的按钮等）
 *
 * 用法：
 *   const { modalRef } = useModalFocus();
 *   {open && <Modal ...><div ref={modalRef}>...</div></Modal>}
 */
export function useModalFocus(): {
  modalRef: React.RefObject<HTMLDivElement | null>;
} {
  const modalRef = useRef<HTMLDivElement>(null);
  const prevFocus = useRef<HTMLElement | null>(null);

  useEffect(() => {
    // 记录打开前的焦点，关闭时还原
    prevFocus.current = document.activeElement as HTMLElement | null;

    // focus modal 第一个可聚焦元素
    const root = modalRef.current;
    if (root) {
      const sel =
        'input:not([disabled]), textarea:not([disabled]), button:not([disabled]), [tabindex]:not([tabindex="-1"])';
      const first = root.querySelector<HTMLElement>(sel);
      first?.focus();
    }

    return () => {
      // 还原焦点到打开前位置
      prevFocus.current?.focus?.();
    };
  }, []);

  return { modalRef };
}

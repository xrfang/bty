import { useCallback, useMemo } from 'react';
import type { ConfirmOptions } from '@/components/ui/confirm';
import { useEscape } from './use-escape';

/**
 * 检测表单是否被修改过，返回的 safeClose 会拦截：
 * - ESC（通过 useEscape）
 * - 调用方手动调用 safeClose()（用于 overlay / 取消按钮）
 *
 * 如有未保存改动，调用 confirm（异步，返回 boolean）询问用户；用户取消则不关闭。
 * confirm 由调用方注入，传 useConfirm() 的 confirm（弹自研 ConfirmDialog，不要用浏览器原生 confirm）。
 *
 * 注意：input 字段的"清空"如果回到与 initial 相同的值，isDirty 会变 false。
 * 对"留空表示不修改"语义（如 API Key）应把 initial 设为 null 而非 '' 来规避。
 */
export function useDirtyClose<T extends Record<string, any>>(
  current: T,
  initial: T,
  onClose: () => void,
  confirm: (opts: ConfirmOptions) => Promise<boolean>,
  title = '放弃修改',
  message = '有未保存的修改，确定放弃吗？',
): { isDirty: boolean; safeClose: () => void } {
  // 同步算 isDirty（避免 useEffect 异步导致晚一帧的 stale state bug）
  const isDirty = useMemo(
    () => Object.keys(initial).some((k) => current[k] !== initial[k]),
    [initial, current],
  );

  const safeClose = useCallback(() => {
    void (async () => {
      const opts: ConfirmOptions = { title, message, confirmText: '放弃', destructive: true };
      if (isDirty && !(await confirm(opts))) return;
      onClose();
    })();
  }, [isDirty, onClose, title, message, confirm]);

  useEscape(safeClose);
  return { isDirty, safeClose };
}

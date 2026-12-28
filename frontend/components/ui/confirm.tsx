import { createContext, type ReactNode, useCallback, useContext, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';
import { ConfirmDialog } from '@/pages/agent/chat/confirm-dialog';

export interface ConfirmOptions {
  /** 标题由调用方传入，不使用浏览器默认标题 */
  title: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  destructive?: boolean;
}

interface ConfirmCtx {
  /** 确认框：点「确定」返回 true；点「取消」/ESC/遮罩返回 false */
  confirm: (opts: ConfirmOptions) => Promise<boolean>;
  /** 提示框：只有「确定」一个按钮 */
  alert: (opts: ConfirmOptions) => Promise<void>;
}

interface Pending extends ConfirmOptions {
  alertOnly: boolean;
  resolve: (ok: boolean) => void;
}

const ConfirmContext = createContext<ConfirmCtx | null>(null);

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [queue, setQueue] = useState<Pending[]>([]);
  const pending = queue.length > 0 ? queue[0] : null;

  const enqueue = useCallback((req: Pending) => setQueue((q) => [...q, req]), []);

  const confirm = useCallback(
    (opts: ConfirmOptions) =>
      new Promise<boolean>((resolve) => enqueue({ ...opts, alertOnly: false, resolve })),
    [enqueue],
  );

  const alert = useCallback(
    (opts: ConfirmOptions) =>
      new Promise<void>((resolve) =>
        enqueue({ ...opts, alertOnly: true, resolve: () => resolve() }),
      ),
    [enqueue],
  );

  // 串行显示：一次只渲染队首请求，结束后再弹下一个
  const settle = useCallback(
    (ok: boolean) => {
      pending?.resolve(ok);
      setQueue((q) => q.slice(1));
    },
    [pending],
  );

  const value = useMemo(() => ({ confirm, alert }), [confirm, alert]);

  if (typeof document === 'undefined') {
    return <ConfirmContext.Provider value={value}>{children}</ConfirmContext.Provider>;
  }

  return (
    <ConfirmContext.Provider value={value}>
      {children}
      {pending &&
        createPortal(
          <ConfirmDialog
            open
            title={pending.title}
            message={pending.message}
            confirmText={pending.confirmText}
            cancelText={pending.alertOnly ? null : pending.cancelText}
            destructive={pending.destructive}
            onConfirm={() => settle(true)}
            onCancel={() => settle(false)}
          />,
          document.body,
        )}
    </ConfirmContext.Provider>
  );
}

export function useConfirm(): ConfirmCtx {
  const ctx = useContext(ConfirmContext);
  if (!ctx) throw new Error('useConfirm must be used inside ConfirmProvider');
  return ctx;
}

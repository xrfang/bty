import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { createPortal } from 'react-dom';
import { isStale } from '@/lib/stale-build';

type ToastType = 'success' | 'error' | 'info';

interface Toast {
  id: number;
  msg: string;
  type: ToastType;
}

interface ToastCtx {
  showToast: (msg: string, type?: ToastType, durationMs?: number) => number;
  dismiss: (id: number) => void;
}

const ToastContext = createContext<ToastCtx | null>(null);

let nextId = 0;
const toastBus: { fn: ((msg: string, type?: ToastType, durationMs?: number) => number) | null } = {
  fn: null,
};

export function showToast(msg: string, type: ToastType = 'info', durationMs = 3000): number {
  if (type === 'error' && isStale()) return -1;
  return toastBus.fn?.(msg, type, durationMs) ?? -1;
}

// Bootstrap Alerts 风格配色：浅色背景 + 深色文字 + 同色系边框
const COLORS: Record<ToastType, string> = {
  success: 'bg-green-50 text-green-800 border-green-300',
  error: 'bg-red-50 text-red-800 border-red-300',
  info: 'bg-blue-50 text-blue-800 border-blue-300',
};

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const timers = useRef<Map<number, number>>(new Map());

  const show = useCallback((msg: string, type: ToastType = 'info', durationMs = 3000): number => {
    if (type === 'error' && isStale()) return -1;
    const id = ++nextId;
    setToasts((ts) => [...ts, { id, msg, type }]);
    // error 不自动消失，需用户手动关闭
    if (type === 'error') return id;
    const timer = window.setTimeout(() => {
      setToasts((ts) => ts.filter((t) => t.id !== id));
      timers.current.delete(id);
    }, durationMs);
    timers.current.set(id, timer);
    return id;
  }, []);

  const dismiss = useCallback((id: number) => {
    setToasts((ts) => ts.filter((t) => t.id !== id));
    const timer = timers.current.get(id);
    if (timer !== undefined) {
      clearTimeout(timer);
      timers.current.delete(id);
    }
  }, []);

  useEffect(() => {
    toastBus.fn = show;
    return () => {
      toastBus.fn = null;
      timers.current.forEach((t) => {
        clearTimeout(t);
      });
      timers.current.clear();
    };
  }, [show]);

  // 把 value 用 useMemo 稳定化：show/dismiss 是 useCallback 稳定的，包装后的对象引用也稳定，
  // 避免 useEffect([showToast]) 这类依赖陷入"value 是字面量对象→每次渲染新引用→effect 重跑"的死循环。
  const value = useMemo(() => ({ showToast: show, dismiss }), [show, dismiss]);

  if (typeof document === 'undefined')
    return <ToastContext.Provider value={value}>{children}</ToastContext.Provider>;

  return (
    <ToastContext.Provider value={value}>
      {children}
      {createPortal(
        <div className="fixed top-6 left-1/2 -translate-x-1/2 z-50 flex flex-col gap-2 pointer-events-none">
          {toasts.map((t) => (
            <div
              key={t.id}
              className={`flex items-center gap-3 px-5 py-3 rounded-lg shadow-xl border-2 max-w-[480px] pointer-events-auto animate-[fadeIn_0.15s_ease-out] ${COLORS[t.type]}`}
            >
              <span className="text-base">{t.msg}</span>
              {t.type === 'error' && (
                <button
                  type="button"
                  onClick={() => dismiss(t.id)}
                  className="w-7 h-7 flex items-center justify-center rounded hover:bg-black/10 transition-colors text-lg leading-none"
                  aria-label="关闭"
                >
                  ✕
                </button>
              )}
            </div>
          ))}
        </div>,
        document.body,
      )}
    </ToastContext.Provider>
  );
}

export function useToast(): ToastCtx {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error('useToast must be used inside ToastProvider');
  return ctx;
}

import { useEffect, useRef } from 'react';

/**
 * Calls `handler` when the user presses Escape.
 *
 * Listens on `window` so the handler fires regardless of which element has focus.
 * The handler reference is kept fresh via a ref, so passing a non-memoized
 * callback does not re-bind the listener on every render.
 *
 * Usage:
 *   useEscape(onClose);                       // always active
 *   useEscape(onClose, isOpen);               // gated on mount/unmount
 */
export function useEscape(handler: () => void, enabled = true): void {
  const ref = useRef(handler);
  ref.current = handler;
  useEffect(() => {
    if (!enabled) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') ref.current();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [enabled]);
}

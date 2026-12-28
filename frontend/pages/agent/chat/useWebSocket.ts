import { useCallback, useEffect, useRef, useState } from 'react';

/**
 * WebSocket 连接 hook（StrictMode 安全 + 指数退避重连）
 *
 * 设计要点：
 * - React.StrictMode dev 下 effect 会被执行两次（mount → cleanup → mount），
 *   旧实现里第一次 mount 的 ws 还没握手就被 cleanup 关掉，浏览器侧会报
 *   "连接中断"。本 hook 用 instanceIdRef 守门：第二次 mount 时如果第一次的
 *   连接还活着，直接复用；只有真正卸载才关闭。
 * - 指数退避：1s → 2s → 4s → ... → 30s 上限
 * - 切换 URL 时平滑迁移（旧连接 close，新连接 open）
 *
 * 用法：
 *   const { status, send } = useWebSocket(url, { onMessage });
 */
const RECONNECT_BASE_MS = 1000;
const RECONNECT_MAX_MS = 30_000;

type WSStatus = 'connecting' | 'connected' | 'disconnected' | 'closed';

interface UseWebSocketOptions<T = unknown> {
  onMessage?: (data: T) => void;
  onOpen?: () => void;
  onClose?: (event: CloseEvent) => void;
  /** 是否启用自动重连，默认 true */
  autoReconnect?: boolean;
}

interface UseWebSocketReturn {
  status: WSStatus;
  send: (data: string | object) => boolean;
}

export function useWebSocket<T = unknown>(
  url: string | null,
  options: UseWebSocketOptions<T> = {},
): UseWebSocketReturn {
  const { onMessage, onOpen, onClose, autoReconnect = true } = options;

  const [status, setStatus] = useState<WSStatus>('disconnected');

  // 用 ref 持有所有可变状态，避免 effect 重跑导致闭包陷阱
  const wsRef = useRef<WebSocket | null>(null);
  // 实例 ID：每次 effect 重跑 +1；close handler 比较 ID 决定是否重连
  const instanceIdRef = useRef(0);
  const reconnectAttemptsRef = useRef(0);
  const reconnectTimerRef = useRef<number | null>(null);
  // 是否还在组件生命周期内（最终 unmount 时置 false）
  const aliveRef = useRef(true);
  // 是否主动 close（区分主动 close 和意外断开，决定是否重连）
  const intentionalCloseRef = useRef(false);
  // 把外部回调装进 ref，避免把它们列进 effect deps 导致 effect 重跑
  const onMessageRef = useRef(onMessage);
  const onOpenRef = useRef(onOpen);
  const onCloseRef = useRef(onClose);
  onMessageRef.current = onMessage;
  onOpenRef.current = onOpen;
  onCloseRef.current = onClose;

  const cleanupTimer = useCallback(() => {
    if (reconnectTimerRef.current !== null) {
      clearTimeout(reconnectTimerRef.current);
      reconnectTimerRef.current = null;
    }
  }, []);

  const closeCurrent = useCallback(() => {
    const ws = wsRef.current;
    if (ws && ws.readyState !== WebSocket.CLOSED) {
      intentionalCloseRef.current = true;
      try {
        ws.close();
      } catch {
        // ignore
      }
    }
    wsRef.current = null;
  }, []);

  const connect = useCallback(() => {
    if (!url) return;
    cleanupTimer();
    // 先关掉残留的（zombie）
    closeCurrent();
    intentionalCloseRef.current = false;

    setStatus('connecting');
    const myId = ++instanceIdRef.current;
    const ws = new WebSocket(url);
    wsRef.current = ws;

    ws.addEventListener('open', () => {
      // 如果已经不是当前实例（StrictMode 双 mount 场景），丢弃这次 open
      if (instanceIdRef.current !== myId) {
        try {
          ws.close();
        } catch {
          // ignore
        }
        return;
      }
      reconnectAttemptsRef.current = 0;
      setStatus('connected');
      onOpenRef.current?.();
    });

    ws.addEventListener('close', (event) => {
      // 不是当前实例的 close，丢弃
      if (instanceIdRef.current !== myId) return;
      wsRef.current = null;
      onCloseRef.current?.(event);
      // 主动 close / 卸载 → "closed"（不是 "disconnected"），避免 sidebar 红点闪一下。
      // 真正的 "断线重连中" 才会走 disconnected 分支，下面会按指数退避重连。
      if (intentionalCloseRef.current || !aliveRef.current) {
        setStatus('closed');
        return;
      }
      setStatus('disconnected');
      if (!autoReconnect) return;
      // 指数退避
      const attempt = reconnectAttemptsRef.current++;
      const delay = Math.min(RECONNECT_BASE_MS * 2 ** attempt, RECONNECT_MAX_MS);
      reconnectTimerRef.current = window.setTimeout(() => {
        if (!aliveRef.current || instanceIdRef.current !== myId) return;
        connect();
      }, delay);
    });

    ws.addEventListener('error', () => {
      // 浏览器几乎不带可读信息；error 后通常跟 close，交给 close 处理重连
    });

    ws.addEventListener('message', (event) => {
      if (instanceIdRef.current !== myId) return;
      let parsed: T;
      try {
        parsed = JSON.parse(event.data) as T;
      } catch {
        parsed = event.data as unknown as T;
      }
      onMessageRef.current?.(parsed);
    });
  }, [url, autoReconnect, cleanupTimer, closeCurrent]);

  // 初始挂载 / url 变化时重连
  useEffect(() => {
    aliveRef.current = true;
    if (url) connect();
    return () => {
      aliveRef.current = false;
      cleanupTimer();
      closeCurrent();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [url, connect, closeCurrent, cleanupTimer]);

  const send = useCallback((data: string | object): boolean => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return false;
    try {
      ws.send(typeof data === 'string' ? data : JSON.stringify(data));
      return true;
    } catch {
      return false;
    }
  }, []);

  return { status, send };
}

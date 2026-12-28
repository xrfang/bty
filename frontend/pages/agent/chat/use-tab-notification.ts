import { useCallback, useEffect, useRef } from 'react';

const BLINK_INTERVAL_MS = 800;
const RED_FILL = '#F44336';

interface UseTabNotificationReturn {
  /** 通知用户：后台 tab 闪烁 favicon + 桌面通知（若已授权） */
  notify: (body?: string) => void;
  /** 停止闪烁，恢复原 favicon */
  clear: () => void;
  /** 请求桌面通知授权（需在用户手势中调用） */
  requestPermission: () => void;
}

/**
 * 浏览器后台 Tab 完成提醒。
 *
 * - Page Visibility API 守门：只在 tab 处于 hidden 时才启动 favicon 闪烁；
 *   tab 切回可见时自动停止。
 * - favicon 切换：fetch 原 SVG，替换 fill 颜色生成红色版 data URI，
 *   与原 favicon 轮询切换实现闪烁。Safari 需 remove + append link 元素。
 * - Notification API 优雅降级：支持且已授权才弹桌面通知，不阻塞。
 *   需在用户手势中调用 requestPermission 请求授权。
 *
 * 用法：
 *   notify('session 标题');
 *   notify('回复完成');
 */
export function useTabNotification(): UseTabNotificationReturn {
  const blinkTimerRef = useRef<number | null>(null);
  const originalHrefRef = useRef<string>('');
  const redHrefRef = useRef<string | null>(null);
  const showingRedRef = useRef(false);

  // 生成红色版 favicon data URI：fetch 原 SVG 文本，替换 fill 颜色
  const createRedFavicon = useCallback(async (): Promise<string> => {
    const original = originalHrefRef.current;
    try {
      const resp = await fetch(original);
      const svgText = await resp.text();
      const redSvg = svgText.replace(/fill="[^"]*"/g, `fill="${RED_FILL}"`);
      return `data:image/svg+xml,${encodeURIComponent(redSvg)}`;
    } catch {
      // fetch 失败 -> 回退到原图标
      return original;
    }
  }, []);

  // 设置 favicon（兼容 Safari：remove 旧 link + append 新 link）
  const setFavicon = useCallback((href: string) => {
    const old = document.querySelector<HTMLLinkElement>('link[rel~="icon"]');
    if (old) old.remove();
    const link = document.createElement('link');
    link.rel = 'icon';
    link.href = href;
    document.head.appendChild(link);
  }, []);

  const clearBlink = useCallback(() => {
    if (blinkTimerRef.current !== null) {
      clearInterval(blinkTimerRef.current);
      blinkTimerRef.current = null;
    }
    if (showingRedRef.current && originalHrefRef.current) {
      setFavicon(originalHrefRef.current);
      showingRedRef.current = false;
    }
  }, [setFavicon]);

  const notify = useCallback(
    (body?: string) => {
      // tab 在前台时不闪烁、不弹通知
      if (document.visibilityState === 'visible') return;

      // 桌面通知（若已授权）
      if ('Notification' in window && Notification.permission === 'granted') {
        try {
          new Notification('Bot.any: 有新回复', { body, tag: 'tab-notification' });
        } catch {
          // 忽略
        }
      }

      // 已在闪烁，不重复启动
      if (blinkTimerRef.current !== null) return;

      const startBlink = (redHref: string) => {
        redHrefRef.current = redHref;
        blinkTimerRef.current = window.setInterval(() => {
          showingRedRef.current = !showingRedRef.current;
          setFavicon(showingRedRef.current ? redHrefRef.current! : originalHrefRef.current);
        }, BLINK_INTERVAL_MS);
      };

      if (redHrefRef.current) {
        startBlink(redHrefRef.current);
      } else {
        createRedFavicon().then(startBlink);
      }
    },
    [createRedFavicon, setFavicon],
  );

  // 初始化：捕获原 favicon href + 注册 visibilitychange 监听
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>('link[rel~="icon"]');
    if (link) originalHrefRef.current = link.href;

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') clearBlink();
    };
    document.addEventListener('visibilitychange', onVisibilityChange);

    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange);
      clearBlink();
    };
  }, [clearBlink]);

  // 请求桌面通知授权（必须在用户手势中调用）
  const requestPermission = useCallback(() => {
    if ('Notification' in window && Notification.permission === 'default') {
      Notification.requestPermission().catch(() => {});
    }
  }, []);

  return { notify, clear: clearBlink, requestPermission };
}

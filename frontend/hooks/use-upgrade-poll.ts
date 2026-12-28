// 升级重启后的版本轮询：settings 升级区与 chat 页升级收尾共用。
import { useCallback, useEffect, useRef, useState } from 'react';
import { getUpdateState } from '@/lib/api/updates';

/** 轮询间隔：服务重启只需几秒，2s 足够及时发现新版本。 */
const POLL_INTERVAL = 2000;

/**
 * 轮询 /api/updates/state，请求成功即视为服务已重启完成，调用 onDone。
 * 服务重启瞬间的请求失败不中断轮询；active 为 false 时不轮询；超过 timeoutMs 置 failed。
 * retry 供超时后继续等待。
 */
export function useUpgradePoll(active: boolean, onDone: (self: string) => void, timeoutMs = 30000) {
  const [failed, setFailed] = useState(false);
  // 变更时重启轮询
  const [nonce, setNonce] = useState(0);
  // onDone 由调用方内联传入，用 ref 承接避免每次渲染重启轮询
  const doneRef = useRef(onDone);
  doneRef.current = onDone;

  useEffect(() => {
    if (!active) return;
    const started = Date.now();
    const timer = setInterval(async () => {
      try {
        const s = await getUpdateState();
        clearInterval(timer);
        doneRef.current(s.self);
        return;
      } catch {
        // 服务重启瞬间请求失败属正常，继续下一轮
      }
      if (Date.now() - started > timeoutMs) {
        clearInterval(timer);
        setFailed(true);
      }
    }, POLL_INTERVAL);
    return () => clearInterval(timer);
  }, [active, timeoutMs, nonce]);

  // 身份稳定：调用方会把它放进 effect 依赖
  const retry = useCallback(() => {
    setFailed(false);
    setNonce((n) => n + 1);
  }, []);

  return { failed, retry };
}

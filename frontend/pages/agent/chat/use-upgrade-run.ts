// 升级任务在 chat 页的执行：
//  - 挂载时解析 settings 跳转带来的 ?upgrade=<task_id>&ver=<版本>，连接就绪后自动发送执行指令
import { useCallback, useEffect, useRef } from 'react';

/** 待安装的升级：库结构有差异，迁移任务完成后才安装。 */
export interface PendingUpgrade {
  taskId: string;
  version: string;
}

/** 读取 URL 上的升级参数（settings 跳转携带）；无参数返回 null。 */
function readParams(): PendingUpgrade | null {
  const q = new URLSearchParams(window.location.search);
  const taskId = q.get('upgrade') ?? '';
  return taskId ? { taskId, version: q.get('ver') ?? '' } : null;
}

/**
 * 升级流程状态机。onSend 用于把消息发给 LLM（内部用 ref 承接，允许内联传入）。
 */
export function useUpgradeRun({
  wsStatus,
  modelsReady,
  onSend,
}: {
  wsStatus: string;
  /** 模型列表是否已加载：未就绪时自动发送会缺 vendor/model，被服务端拒绝 */
  modelsReady: boolean;
  onSend: (text: string) => void;
}) {
  const sendRef = useRef(onSend);
  sendRef.current = onSend;
  // 挂载时读一次 URL 参数，之后清掉——刷新页面不得重复发送
  const autoRef = useRef<PendingUpgrade | null>(readParams());

  const startTask = useCallback((taskId: string) => {
    if (!taskId) return;
    sendRef.current(`请执行${taskId}`);
  }, []);

  // 连接与模型列表都就绪后再自动发送：缺一会导致 send 不带 vendor/model 被服务端拒绝
  useEffect(() => {
    const auto = autoRef.current;
    if (!auto || wsStatus !== 'connected' || !modelsReady) return;
    autoRef.current = null;
    window.history.replaceState(null, '', window.location.pathname);
    startTask(auto.taskId);
  }, [wsStatus, modelsReady, startTask]);

  return { startTask };
}

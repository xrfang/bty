import { useEffect, useState } from 'react';
import { getToolDetail } from '@/lib/api';
import type { ToolCall } from '@/pages/agent/chat/types';

interface ToolCallCardProps {
  tool: ToolCall;
}
// 失败时（断网/后端报错）显示错误 + 重试按钮。
export function ToolCallCard({ tool }: ToolCallCardProps) {
  const [open, setOpen] = useState(false);
  const [detail, setDetail] = useState<{ arguments: string; result: string; error: string } | null>(
    null,
  );
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    if (!open || detail || loading || loadError) return;
    setLoading(true);
    setLoadError(null);
    getToolDetail(tool.sessionId, tool.id)
      .then((d) => {
        setDetail(d);
        setLoading(false);
      })
      .catch((e) => {
        setLoadError(e instanceof Error ? e.message : String(e));
        setLoading(false);
      });
  }, [open, detail, loading, loadError, tool.sessionId, tool.id]);

  // status 徽章：后端已算好（按工具返回信封判定），前端不再解析 result。
  let statusClass = 'text-neutral-500';
  let statusText = '调用中…';
  let statusEmoji = '';
  if (tool.status === 'success') {
    statusClass = 'text-green-600';
    statusText = '成功';
    statusEmoji = '✅';
  } else if (tool.status === 'warn') {
    statusClass = 'text-orange-600 dark:text-orange-400';
    // 橙色与红色文案同为“失败”，靠颜色与图标区分：橙=已执行但返回失败，红=未执行/通道故障
    statusText = '失败';
    statusEmoji = '⚠️';
  } else if (tool.status === 'failed') {
    statusClass = 'text-red-600';
    statusText = '失败';
    statusEmoji = '❌';
  }
  const border = tool.error ? 'border-red-500' : 'border-neutral-300 dark:border-neutral-700';

  return (
    <div className={`border ${border} rounded-lg p-3 my-2 bg-neutral-50/50 dark:bg-neutral-900/50`}>
      <button
        type="button"
        onClick={() => setOpen(!open)}
        className="w-full flex items-center gap-2 text-left font-mono text-sm text-neutral-700 dark:text-neutral-300"
        title={tool.summary ?? undefined}
      >
        <span className="shrink-0 text-neutral-400">{open ? '▾' : '▸'}</span>
        <span className="shrink-0">🔧 {tool.name}</span>
        {tool.summary && (
          <span className="min-w-0 flex-1 truncate text-neutral-500 dark:text-neutral-400">
            {tool.summary}
          </span>
        )}
        <span className={`shrink-0 ml-auto text-xs ${statusClass}`}>
          {statusEmoji && `${statusEmoji} `}
          {statusText}
        </span>
      </button>
      {open && (
        <div className="mt-2 space-y-2 text-xs">
          <details open>
            <summary className="cursor-pointer text-neutral-500 select-none">参数</summary>
            {loading && !detail && <div className="mt-1 text-neutral-400">加载中…</div>}
            {loadError && (
              <div className="mt-1 text-red-600 dark:text-red-400">
                加载失败：{loadError}{' '}
                <button
                  type="button"
                  className="underline"
                  onClick={() => {
                    setLoadError(null);
                  }}
                >
                  重试
                </button>
              </div>
            )}
            {detail && (
              <pre className="mt-1 p-2 bg-neutral-100 dark:bg-neutral-800 rounded overflow-x-auto whitespace-pre-wrap break-all">
                {detail.arguments}
              </pre>
            )}
          </details>
          {detail && tool.status !== 'failed' && (
            <details>
              <summary className="cursor-pointer text-neutral-500 select-none">返回</summary>
              <pre className="mt-1 p-2 bg-neutral-100 dark:bg-neutral-800 rounded overflow-x-auto whitespace-pre-wrap break-all max-h-96 overflow-y-auto">
                {detail.result}
              </pre>
            </details>
          )}
          {tool.status === 'failed' && tool.error && (
            <div className="text-red-600 dark:text-red-400">❌ {tool.error}</div>
          )}
        </div>
      )}
    </div>
  );
}

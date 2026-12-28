import { useState } from 'react';
import type { ChatErrorType } from '@/pages/agent/chat/types';

interface ErrorCardProps {
  type?: ChatErrorType;
  title?: string;
  message: string;
  requestId?: string;
  detail?: string;
  onRevoke?: () => void;
  /** 所有错误都走"继续"路径：发一条 "继续" user 消息，让 LLM 从 history 续跑 */
  onContinue?: () => void;
  retryAttempt?: number;
  retryDelay?: number;
  onRetryNow?: () => void;
}

// 错误类型到（图标、颜色类名）的映射
const ERROR_CONFIG: Record<
  ChatErrorType,
  { icon: string; border: string; bg: string; text: string; iconColor: string }
> = {
  retry: {
    icon: '⚠️',
    border: 'border-yellow-500/50',
    bg: 'bg-yellow-50/40 dark:bg-yellow-900/10',
    text: 'text-yellow-700 dark:text-yellow-400',
    iconColor: 'text-yellow-600 dark:text-yellow-400',
  },
  cancel: {
    icon: '🛑',
    border: 'border-neutral-400/50',
    bg: 'bg-neutral-100/30 dark:bg-neutral-800/30',
    text: 'text-neutral-600 dark:text-neutral-400',
    iconColor: 'text-neutral-500',
  },
  auth: {
    icon: '🔑',
    border: 'border-amber-500/50',
    bg: 'bg-amber-50/30 dark:bg-amber-900/10',
    text: 'text-amber-700 dark:text-amber-400',
    iconColor: 'text-amber-600 dark:text-amber-400',
  },
  rate_limit: {
    icon: '⏱️',
    border: 'border-orange-500/50',
    bg: 'bg-orange-50/30 dark:bg-orange-900/10',
    text: 'text-orange-700 dark:text-orange-400',
    iconColor: 'text-orange-600 dark:text-orange-400',
  },
  server: {
    icon: '🔧',
    border: 'border-red-500/50',
    bg: 'bg-red-50/30 dark:bg-red-900/10',
    text: 'text-red-700 dark:text-red-400',
    iconColor: 'text-red-600 dark:text-red-400',
  },
  max_calls: {
    icon: '🔄',
    border: 'border-purple-500/50',
    bg: 'bg-purple-50/30 dark:bg-purple-900/10',
    text: 'text-purple-700 dark:text-purple-400',
    iconColor: 'text-purple-600 dark:text-purple-400',
  },
  truncated: {
    icon: '✂️',
    border: 'border-amber-500/50',
    bg: 'bg-amber-50/30 dark:bg-amber-900/10',
    text: 'text-amber-700 dark:text-amber-400',
    iconColor: 'text-amber-600 dark:text-amber-400',
  },
  unknown: {
    icon: '⚠️',
    border: 'border-red-500/50',
    bg: 'bg-red-50/30 dark:bg-red-900/10',
    text: 'text-red-700 dark:text-red-400',
    iconColor: 'text-red-600 dark:text-red-400',
  },
};

export function ErrorCard({
  type = 'unknown',
  title,
  message,
  requestId,
  detail,
  onRevoke,
  onContinue,
  retryAttempt,
  retryDelay,
  onRetryNow,
}: ErrorCardProps) {
  const [open, setOpen] = useState(false);

  const config = ERROR_CONFIG[type] || ERROR_CONFIG.unknown;
  const displayTitle = title || '请求失败';
  const retrying = type === ('retry' as ChatErrorType);
  // 所有错误都发"继续"：让 LLM 从 history 续跑（已含完整 tool results），
  // 比"原样重发 user"更合理——后者会让 LLM 从同一条 user 重跑整个 loop，
  // 几乎必然再次失败。history 末尾的 assistant(tool_calls) + 自动注入的
  // "tool: ERROR ... please retry" 是让 LLM 自然收敛的关键上下文。
  const showContinue = !!onContinue;
  const borderBtn = `${config.border.replace('/50', '/30 dark:/30')} ${config.text}`;
  return (
    <div className={`border ${config.border} ${config.bg} rounded-lg p-3 my-2`}>
      <div className="flex items-center gap-2">
        <button
          type="button"
          onClick={() => setOpen(!open)}
          className={`shrink-0 ${config.iconColor} hover:opacity-80 transition-opacity cursor-pointer`}
          title={open ? '收起详情' : '查看详情'}
          aria-expanded={open}
        >
          {config.icon}
        </button>
        <span className={`text-sm font-medium ${config.text} truncate flex-1`}>{displayTitle}</span>
        {retrying && onRetryNow && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onRetryNow();
            }}
            className={`shrink-0 px-2 py-1 text-xs rounded border ${borderBtn} hover:opacity-80 transition-opacity`}
          >
            立即重试
          </button>
        )}
        {showContinue && !retrying && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onContinue();
            }}
            className={`shrink-0 px-2 py-1 text-xs rounded border ${borderBtn} hover:opacity-80 transition-opacity`}
            title="让 LLM 从上次中断处继续输出（不会重复已执行的步骤）"
          >
            继续
          </button>
        )}
        {/* 仅 cancel 提供撤回：被动错误撤回重发不解决根因 */}
        {type === 'cancel' && onRevoke && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onRevoke();
            }}
            className={`shrink-0 px-2 py-1 text-xs rounded border ${borderBtn} hover:opacity-80 transition-opacity`}
            title="撤回最后消息并重新编辑"
          >
            撤回编辑
          </button>
        )}
      </div>
      {retrying && (
        <div className={`mt-2 text-xs ${config.text}`}>
          第 {retryAttempt ?? 1} 次重试失败，{retryDelay ?? 1} 秒后自动重试
        </div>
      )}
      {open && (
        <div className="mt-2 space-y-1">
          <div
            className={`text-xs ${config.text} whitespace-pre-wrap break-all max-h-48 overflow-y-auto`}
          >
            {message}
          </div>
          {requestId && (
            <div className={`text-xs ${config.text} break-all`}>request_id: {requestId}</div>
          )}
          {detail && detail !== message && (
            <pre
              className={`text-xs p-2 bg-neutral-100 dark:bg-neutral-800 rounded overflow-x-auto whitespace-pre-wrap break-all ${config.text} max-h-48 overflow-y-auto`}
            >
              {detail}
            </pre>
          )}
        </div>
      )}
    </div>
  );
}

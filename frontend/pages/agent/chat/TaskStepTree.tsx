import { useState } from 'react';

import type { StepNode } from '@/lib/api';

export interface TaskStepTreeProps {
  steps: StepNode[];
}

/** 步骤状态 → 展示名。 */
const STEP_STATUS_NAME = ['未执行', '执行中', '成功', '失败', '废弃'] as const;

/** 步骤状态小图标：绿勾=成功，红叉=失败，红点=执行中，空心圆=未执行，灰叉=废弃。 */
function StepStatusIcon({ status, size = 14 }: { status: number; size?: number }) {
  const cls = 'shrink-0';
  if (status === 2) {
    return (
      <svg
        className={`${cls} text-green-500`}
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={3}
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-label="成功"
      >
        <path d="M5 13l4 4L19 7" />
      </svg>
    );
  }
  if (status === 3) {
    return (
      <svg
        className={`${cls} text-red-500`}
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={3}
        strokeLinecap="round"
        aria-label="失败"
      >
        <path d="M6 6l12 12M18 6L6 18" />
      </svg>
    );
  }
  if (status === 4) {
    return (
      <svg
        className={`${cls} text-neutral-400`}
        width={size}
        height={size}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={2.5}
        strokeLinecap="round"
        aria-label="废弃"
      >
        <path d="M6 18L18 6M6 6l12 12" />
      </svg>
    );
  }
  if (status === 1) {
    return (
      <span
        className={`${cls} inline-block rounded-full bg-red-500`}
        style={{ width: Math.max(6, size - 4), height: Math.max(6, size - 4) }}
      />
    );
  }
  return (
    <span
      className={`${cls} inline-block rounded-full border-[1.5px] border-red-500`}
      style={{ width: Math.max(6, size - 4), height: Math.max(6, size - 4) }}
    />
  );
}

/** 单个步骤行（递归）：折叠图标 + 状态图标 + title + 状态徽章，紧凑风格，result 走 title tooltip。
 * 折叠图标按有无子步骤区分：有子步骤用可旋转三角，自身即最细步骤用短横线（避免暗示可展开）。 */
function StepRow({
  node,
  depth,
  expandedIds,
  onToggle,
}: {
  node: StepNode;
  depth: number;
  expandedIds: Set<string>;
  onToggle: (id: string) => void;
}) {
  const running = node.status === 1;
  const hasChildren = node.children.length > 0;
  const expanded = expandedIds.has(node.step_id);
  const chevronSize = Math.max(10, 14 - depth * 2);
  const iconSize = Math.max(10, 14 - depth * 2);
  return (
    <div className="relative">
      <button
        type="button"
        onClick={() => onToggle(node.step_id)}
        className={`flex items-center gap-2 cursor-pointer select-none w-full text-left px-2 py-1.5 hover:bg-neutral-50 dark:hover:bg-neutral-700/60 ${
          running ? 'bg-red-50/60 dark:bg-red-950/20' : ''
        }`}
      >
        {hasChildren ? (
          <svg
            className={`shrink-0 text-neutral-400 transition-transform duration-150 ${
              expanded ? 'rotate-90' : ''
            }`}
            width={chevronSize}
            height={chevronSize}
            viewBox="0 0 24 24"
            fill="currentColor"
            aria-hidden
          >
            <path d="M8 5l8 7-8 7z" />
          </svg>
        ) : (
          <svg
            className="shrink-0 text-neutral-300 dark:text-neutral-600"
            width={chevronSize}
            height={chevronSize}
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth={2.5}
            strokeLinecap="round"
            aria-hidden
          >
            <path d="M5 12h11" />
          </svg>
        )}
        <StepStatusIcon status={node.status} size={iconSize} />
        <span
          className={`flex-1 min-w-0 truncate text-sm ${
            depth === 0
              ? 'text-neutral-700 dark:text-neutral-300'
              : 'text-neutral-600 dark:text-neutral-400'
          }`}
        >
          {node.title}
        </span>
        <span
          className={`text-[11px] shrink-0 ${
            running ? 'text-red-500' : 'text-neutral-400 dark:text-neutral-500'
          }`}
        >
          {STEP_STATUS_NAME[node.status]}
        </span>
      </button>
      {hasChildren && expanded && (
        <div className="pl-4">
          {node.children.map((c) => (
            <StepRow
              key={c.step_id}
              node={c}
              depth={depth + 1}
              expandedIds={expandedIds}
              onToggle={onToggle}
            />
          ))}
        </div>
      )}
    </div>
  );
}

/** 侧边栏菜单用的步骤树渲染（紧凑折叠样式）。 */
export function TaskStepTree({ steps }: TaskStepTreeProps) {
  const [expandedIds, setExpandedIds] = useState<Set<string>>(() => new Set());
  const toggle = (id: string) => {
    setExpandedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };
  return (
    <div>
      {steps.map((s) => (
        <StepRow key={s.step_id} node={s} depth={0} expandedIds={expandedIds} onToggle={toggle} />
      ))}
    </div>
  );
}

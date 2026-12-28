import { type CSSProperties, type MouseEvent, type TouchEvent, useRef, useState } from 'react';
import { EyeIcon, PinFillIcon, PinIcon } from '@/components/icons';
import { showToast } from '@/components/ui/toast';
import { type StepNode, type TaskSummary, taskStatusName } from '@/lib/api';
import { copyToClipboard } from '@/lib/clipboard';
import { schedResult } from '@/lib/sched-result';
import { shortId } from '@/lib/utils';
import { TaskStepTree } from '@/pages/agent/chat/TaskStepTree';

/** 底层操作区宽度：两个 44px 触摸目标。 */
const ACTION_W = 88;

export interface TaskListRowProps {
  task: TaskSummary;
  /** 步骤树是否展开。 */
  isOpen: boolean;
  /** 已缓存的步骤树；undefined 表示尚未加载成功。 */
  steps?: StepNode[];
  stepsLoading: boolean;
  /** 触摸设备上操作区是否已横向滑出（同一时刻只允许一行）。 */
  revealed: boolean;
  onToggleSteps: () => void;
  onTogglePin: () => void;
  onOpenDetail: () => void;
  onRevealChange: (revealed: boolean) => void;
}

/** 复制 task_id 到剪贴板并 toast 通知。 */
async function copyTaskIdWithToast(taskId: string) {
  const ok = await copyToClipboard(taskId);
  if (ok) {
    showToast('已复制 task_id', 'success');
  } else {
    showToast('复制失败，请手动复制', 'error');
  }
}

/** "YYYY-MM-DD" 形式的本地日期（ts 为 unix 秒，UTC）。 */
function formatDate(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

/** 任务级徽章配色，与 task-detail-tab 一致。 */
const TASK_STATUS_BADGE: Record<string, string> = {
  planning: 'bg-neutral-100 text-neutral-600 dark:bg-neutral-700 dark:text-neutral-300',
  running: 'bg-red-100 text-red-700 dark:bg-red-950/60 dark:text-red-400',
  onhold: 'bg-amber-100 text-amber-700 dark:bg-amber-950/60 dark:text-amber-400',
  done: 'bg-green-100 text-green-700 dark:bg-green-700 dark:text-green-300',
  abandoned: 'bg-neutral-200 text-neutral-500 dark:bg-neutral-700 dark:text-neutral-400',
};

interface RowActionsProps {
  pinned: boolean;
  /** true=hover 浮出的紧凑版；false=触摸设备的 44px 底层版。 */
  compact: boolean;
  onTogglePin: () => void;
  onOpenDetail: () => void;
}

/** 订住切换 + 查看详情按钮组。 */
function RowActions({ pinned, compact, onTogglePin, onOpenDetail }: RowActionsProps) {
  const size = compact ? 'w-5 h-5 rounded' : 'w-11 h-full';
  const iconSize = compact ? 12 : 16;
  return (
    <>
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          onTogglePin();
        }}
        className={`${size} flex items-center justify-center hover:bg-neutral-200 dark:hover:bg-neutral-600 text-neutral-500 dark:text-neutral-400 cursor-pointer`}
        aria-label={pinned ? '取消订住' : '订住'}
        title={pinned ? '取消订住' : '订住'}
      >
        {pinned ? <PinFillIcon size={iconSize} /> : <PinIcon size={iconSize} />}
      </button>
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation();
          onOpenDetail();
        }}
        className={`${size} flex items-center justify-center hover:bg-neutral-200 dark:hover:bg-neutral-600 text-neutral-400 cursor-pointer`}
        aria-label="查看任务详情"
        title="查看任务详情"
      >
        <EyeIcon size={iconSize} />
      </button>
    </>
  );
}

/** 上层内容随手指横向位移（仅左滑露出底层操作区）。 */
interface SwipeState {
  x: number;
  y: number;
  /** 手势开始时的位移基准。 */
  base: number;
  /** 方向锁：首次 move 判定横向后不再理会纵向抖动。 */
  lock: '' | 'x' | 'y';
  lastX: number;
  lastT: number;
  /** 最近一次 move 的横向速度（px/ms），用于轻扫判定。 */
  vx: number;
}

/**
 * 触摸设备上的横向滑动露出手势。
 * 纵向滚动交给浏览器（配合 touch-pan-y），仅当首次位移以横向为主时才跟手。
 */
function useSwipeReveal(revealed: boolean, onRevealChange: (open: boolean) => void) {
  const [offset, setOffset] = useState(0);
  const [dragging, setDragging] = useState(false);
  const swipeRef = useRef<SwipeState | null>(null);
  // 发生过横向滑动时，吞掉随后的一次 click，避免误触发「展开步骤」。
  const swipedRef = useRef(false);

  const onTouchStart = (e: TouchEvent) => {
    const t = e.touches[0];
    swipeRef.current = {
      x: t.clientX,
      y: t.clientY,
      base: revealed ? -ACTION_W : 0,
      lock: '',
      lastX: t.clientX,
      lastT: e.timeStamp,
      vx: 0,
    };
    swipedRef.current = false;
    setDragging(true);
  };

  const onTouchMove = (e: TouchEvent) => {
    const s = swipeRef.current;
    if (!s) return;
    const t = e.touches[0];
    const dx = t.clientX - s.x;
    const dy = t.clientY - s.y;
    if (!s.lock) {
      if (Math.abs(dx) < 6 && Math.abs(dy) < 6) return;
      s.lock = Math.abs(dx) > Math.abs(dy) ? 'x' : 'y';
    }
    if (s.lock !== 'x') return;
    const dt = e.timeStamp - s.lastT;
    if (dt > 0) {
      s.vx = (t.clientX - s.lastX) / dt;
      s.lastX = t.clientX;
      s.lastT = e.timeStamp;
    }
    if (Math.abs(dx) > 8) swipedRef.current = true;
    setOffset(Math.max(-ACTION_W, Math.min(0, s.base + dx)));
  };

  const onTouchEnd = () => {
    const s = swipeRef.current;
    swipeRef.current = null;
    setDragging(false);
    if (s?.lock !== 'x') {
      setOffset(revealed ? -ACTION_W : 0);
      return;
    }
    // 已收起时按左滑位移/速度判定打开；已露出时按右滑位移/速度判定收起。
    const open =
      s.base === 0
        ? offset < -ACTION_W * 0.4 || s.vx < -0.5
        : !(offset > -ACTION_W * 0.6 || s.vx > 0.5);
    setOffset(open ? -ACTION_W : 0);
    onRevealChange(open);
  };

  const shown = dragging ? offset : revealed ? -ACTION_W : 0;
  return {
    swipedRef,
    handlers: { onTouchStart, onTouchMove, onTouchEnd, onTouchCancel: onTouchEnd },
    style: {
      transform: `translateX(${shown}px)`,
      transition: dragging ? 'none' : 'transform 180ms ease-out',
    } satisfies CSSProperties,
  };
}

/** 任务列表单行：状态点、标题、订住角标、状态徽章、操作按钮、进度/日期与展开的步骤树。 */
export function TaskListRow({
  task: t,
  isOpen,
  steps,
  stepsLoading,
  revealed,
  onToggleSteps,
  onTogglePin,
  onOpenDetail,
  onRevealChange,
}: TaskListRowProps) {
  const { swipedRef, handlers, style } = useSwipeReveal(revealed, onRevealChange);

  const handleClickCapture = (e: MouseEvent) => {
    // 滑动结束后浏览器仍会补一次 click，直接吞掉。
    if (swipedRef.current) {
      swipedRef.current = false;
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    // 操作区已露出时，点击行内容只收起操作区，不触发展开步骤。
    if (revealed) {
      e.preventDefault();
      e.stopPropagation();
      onRevealChange(false);
    }
  };

  return (
    <li className="border-b border-neutral-100 last:border-b-0 dark:border-neutral-700/60">
      <div className="relative overflow-hidden">
        {/* 底层操作区：触摸设备左滑露出；有精确指针的设备改由 hover 浮出，此处不渲染展示。 */}
        <div className="absolute inset-y-0 right-0 flex [@media(hover:hover)]:hidden">
          <RowActions
            pinned={!!t.pinned}
            compact={false}
            onTogglePin={onTogglePin}
            onOpenDetail={onOpenDetail}
          />
        </div>
        {/* 上层内容：不透明底色遮住底层操作区，左滑跟手位移。 */}
        <div
          {...handlers}
          onClickCapture={handleClickCapture}
          style={style}
          className="relative group bg-white dark:bg-neutral-800 touch-pan-y"
        >
          <div className="px-3 py-2 hover:bg-neutral-50 dark:hover:bg-neutral-700/60">
            <div className="flex items-center gap-2">
              {/* 状态图标：点击独立复制 task_id，不触发 row */}
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  if (t.task_id) copyTaskIdWithToast(t.task_id);
                }}
                className="w-6 h-6 -ml-1 flex items-center justify-center rounded hover:bg-neutral-200 dark:hover:bg-neutral-600 flex-shrink-0 cursor-pointer"
                aria-label={`复制 task_id：${t.title}`}
                title="复制 task_id"
              >
                <StatusDot
                  status={t.status}
                  idTail={shortId(t.task_id)}
                  autoAdvance={!!t.auto_advance}
                  schedId={t.sched_id}
                  resultClass={t.result_class}
                />
              </button>
              <button
                type="button"
                onClick={onToggleSteps}
                className={`text-sm text-neutral-700 dark:text-neutral-200 truncate flex-1 min-w-0 text-left cursor-pointer ${t.pinned ? 'font-semibold' : ''}`}
                title={isOpen ? '折叠步骤' : '展开步骤'}
                aria-label={isOpen ? '折叠步骤' : '展开步骤'}
              >
                {t.title}
              </button>
              {/* 已订住角标 */}
              {!!t.pinned && (
                <span className="shrink-0 text-amber-600 dark:text-amber-400" title="已订住">
                  <PinFillIcon size={10} />
                </span>
              )}
              <span
                className={`px-1.5 py-0.5 rounded text-[10px] font-medium shrink-0 ${
                  TASK_STATUS_BADGE[t.status] ?? TASK_STATUS_BADGE.planning
                }`}
              >
                {taskStatusName[t.status] ?? t.status}
              </span>
              {/* hover 浮出工具条：订住切换 + 查看详情 */}
              <div className="hidden group-hover:flex items-center gap-0.5 shrink-0">
                <RowActions
                  pinned={!!t.pinned}
                  compact
                  onTogglePin={onTogglePin}
                  onOpenDetail={onOpenDetail}
                />
              </div>
            </div>
            <div className="mt-1 ml-7 text-[13px] text-neutral-400 dark:text-neutral-500 font-mono">
              {t.progress_total > 0
                ? `${t.progress_done}/${t.progress_total} · ${formatDate(t.updated)}`
                : formatDate(t.updated)}
            </div>
          </div>
        </div>
      </div>
      {isOpen && (
        <div className="px-2 pb-2 ml-3 border-l border-neutral-200 dark:border-neutral-700">
          {stepsLoading ? (
            <div className="px-2 py-2 text-xs text-neutral-400">加载步骤…</div>
          ) : steps ? (
            <TaskStepTree steps={steps} />
          ) : (
            <div className="px-2 py-2 text-xs text-red-500">加载失败</div>
          )}
        </div>
      )}
    </li>
  );
}

/**
 * 任务级状态点：planning=空心红边、running=实心红、onhold=琥珀、done=绿、abandoned=灰；tooltip 附带 task_id 头部短引用。
 * 形状表示推进方式：圆形=auto_advance 自动推进到底，方形=每步请示用户；颜色/填充仍表状态。
 */
function StatusDot({
  status,
  idTail,
  autoAdvance,
  schedId,
  resultClass,
}: {
  status: TaskSummary['status'];
  idTail: string;
  autoAdvance: boolean;
  /** 非空表示任务由定时任务创建，形状改用菱形（A=方块、B=圆点、定时=菱形）。 */
  schedId: string;
  /** 定时任务执行结果色（''=未走到通知步骤，按实心红），仅 status=done 时参与着色。 */
  resultClass: string;
}) {
  const title = `${taskStatusName[status] ?? status} · ${idTail}… · ${autoAdvance ? '自动推进' : '逐步请示'}`;
  const shape = autoAdvance ? 'rounded-full' : 'rounded-[2px]';
  // 定时任务：菱形。颜色取任务状态/结果色：等待调度=空心红，执行中=实心红，
  // 完成按 result_class（绿/黄/红），''（未走到通知步骤）与 sched-red 同为实心红。
  if (schedId) {
    const diamond = 'rounded-[2px] rotate-45';
    const schedTitle = `定时任务 · ${taskStatusName[status] ?? status} · ${idTail}…`;
    if (status === 'planning') {
      return (
        <span
          className={`inline-block h-3 w-3 ${diamond} border-[1.5px] border-red-500 dark:border-red-400`}
          title={`${schedTitle} · 等待调度`}
        />
      );
    }
    if (status === 'running') {
      return (
        <span
          className={`inline-block h-3 w-3 ${diamond} bg-red-500 dark:bg-red-400`}
          title={`${schedTitle} · 执行中`}
        />
      );
    }
    if (status === 'done') {
      const view = schedResult(resultClass);
      return (
        <span
          className={`inline-block h-3 w-3 ${diamond} ${view.fill}`}
          title={`${schedTitle} · ${view.text}`}
        />
      );
    }
    const fallback =
      status === 'onhold' ? 'bg-amber-500 dark:bg-amber-400' : 'bg-neutral-400 dark:bg-neutral-500';
    return <span className={`inline-block h-3 w-3 ${diamond} ${fallback}`} title={schedTitle} />;
  }
  if (status === 'planning') {
    return (
      <span
        className={`inline-block w-3 h-3 ${shape} border-[1.5px] border-red-500 dark:border-red-400`}
        title={title}
      />
    );
  }
  if (status === 'running') {
    return (
      <span className={`inline-block w-3 h-3 ${shape} bg-red-500 dark:bg-red-400`} title={title} />
    );
  }
  if (status === 'onhold') {
    return (
      <span
        className={`inline-block w-3 h-3 ${shape} bg-amber-500 dark:text-amber-400`}
        title={title}
      />
    );
  }
  if (status === 'done') {
    return (
      <span
        className={`inline-block w-3 h-3 ${shape} bg-green-500 dark:bg-green-400`}
        title={title}
      />
    );
  }
  return (
    <span
      className={`inline-block w-3 h-3 ${shape} bg-neutral-400 dark:bg-neutral-500`}
      title={title}
    />
  );
}

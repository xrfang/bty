import { useCallback, useEffect, useRef, useState } from 'react';
import { InboxIcon, TaskListIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { showToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import {
  getTaskDetail,
  listSessionTasks,
  pinTask,
  type StepNode,
  type TaskSummary,
} from '@/lib/api';
import { NotificationBell } from '@/pages/agent/chat/notifications';
import { TaskListRow } from '@/pages/agent/chat/task-list-row';
import { TruncatedText } from '@/pages/agent/chat/truncated-text';
import type { Tab } from './types';

interface ChatHeaderProps {
  tabs: Tab[];
  activeTabId: string;
  drawerOpen: boolean;
  hasDrawerEntries: boolean;
  onToggleSidebar: () => void;
  onSelectTab: (id: string) => void;
  onCloseTab: (id: string) => void;
  onToggleDrawer: () => void;
  /** 当前会话 ID，任务下拉菜单据此从 tasks.db 拉取项目归属任务。 */
  sessionId?: string;
  /** 点击任务条目时调用，打开任务详情 tab。 */
  onOpenTask?: (t: TaskSummary) => void;
  /** 是否为移动端视图，用于控制点击任务后是否自动关闭菜单及菜单宽度。 */
  isMobile?: boolean;
  /** 新会话（无 currentSession）时隐藏右上角"文件抽屉"按钮 */
  hideDrawerButton?: boolean;
}

export function ChatHeader({
  tabs,
  activeTabId,
  drawerOpen,
  hasDrawerEntries,
  onToggleSidebar,
  onSelectTab,
  onCloseTab,
  onToggleDrawer,
  sessionId,
  onOpenTask,
  isMobile,
  hideDrawerButton,
}: ChatHeaderProps) {
  const [taskMenuOpen, setTaskMenuOpen] = useState(false);
  const taskMenuRef = useRef<HTMLDivElement>(null);
  useClickOutside(taskMenuRef, () => setTaskMenuOpen(false), taskMenuOpen);

  const [tasks, setTasks] = useState<TaskSummary[]>([]);
  const [tasksLoading, setTasksLoading] = useState(false);
  const [tasksError, setTasksError] = useState<string | null>(null);

  const openTaskIdRef = useRef<string | null>(null);
  // 各任务最近一次步骤树拉取时的 updated，用于轮询判断是否需要刷新。
  const stepsSyncRef = useRef<Record<string, number>>({});
  const stepFetchRef = useRef<Set<string>>(new Set());

  // 拉取任务步骤树并更新缓存；进行中去重。
  const fetchSteps = useCallback(async (taskId: string) => {
    if (stepFetchRef.current.has(taskId)) return;
    stepFetchRef.current.add(taskId);
    setStepsLoading((s) => ({ ...s, [taskId]: true }));
    try {
      const r = await getTaskDetail(taskId);
      stepsSyncRef.current[taskId] = r.task.updated;
      if (openTaskIdRef.current === taskId) {
        setStepsByTask((s) => ({ ...s, [taskId]: r.steps }));
      }
    } catch {
      showToast('加载步骤失败', 'error');
    } finally {
      stepFetchRef.current.delete(taskId);
      setStepsLoading((s) => ({ ...s, [taskId]: false }));
    }
  }, []);

  // 拉取任务列表：silent=false 用于打开菜单/初次发现（带 loading 与错误提示），silent=true 用于菜单内轮询（静默，失败保留旧数据）。
  const loadTasks = useCallback(
    async (silent: boolean) => {
      if (!sessionId) return;
      if (!silent) {
        setTasksLoading(true);
        setTasksError(null);
      }
      try {
        const tasks = await listSessionTasks(sessionId);
        setTasks(tasks);
        // 轮询发现已展开任务的 updated 变化时，静默刷新其步骤树。
        const oid = openTaskIdRef.current;
        if (oid) {
          const t = tasks.find((x) => x.task_id === oid);
          if (t && stepsSyncRef.current[oid] !== t.updated) {
            void fetchSteps(oid);
          }
        }
      } catch (err) {
        if (!silent) setTasksError((err as { mesg?: string }).mesg || '加载失败');
      } finally {
        if (!silent) setTasksLoading(false);
      }
    },
    [sessionId, fetchSteps],
  );

  // 进入 session 时一次性发现任务（决定任务按钮是否显示）。
  useEffect(() => {
    if (!sessionId) {
      setTasks([]);
      return;
    }
    loadTasks(false);
  }, [sessionId, loadTasks]);

  // 打开菜单时强制拉取最新数据，确保状态与进度不超过 5s 滞后。
  useEffect(() => {
    if (!taskMenuOpen) return;
    loadTasks(false);
  }, [taskMenuOpen, loadTasks]);

  // 菜单保持打开期间每 5s 静默轮询，跟上任务状态变化；关闭时清掉定时器。
  useEffect(() => {
    if (!taskMenuOpen) return;
    const timer = setInterval(() => {
      loadTasks(true);
    }, 5000);
    return () => clearInterval(timer);
  }, [taskMenuOpen, loadTasks]);

  // 任务级手风琴：一次只展开一个任务，存其 task_id；展开时拉取并缓存步骤树。
  const [openTaskId, setOpenTaskId] = useState<string | null>(null);
  const [stepsByTask, setStepsByTask] = useState<Record<string, StepNode[]>>({});
  const [stepsLoading, setStepsLoading] = useState<Record<string, boolean>>({});
  // 触摸设备上已滑出操作区的任务行；同一时刻只允许一行露出。
  const [revealedId, setRevealedId] = useState<string | null>(null);
  const toggleTask = useCallback(
    async (taskId: string) => {
      setOpenTaskId((prev) => {
        const next = prev === taskId ? null : taskId;
        openTaskIdRef.current = next;
        if (next && !stepsByTask[taskId]) {
          void fetchSteps(taskId);
        }
        return next;
      });
    },
    [stepsByTask],
  );

  // 菜单关闭时重置手风琴与缓存，避免下次打开看到陈旧展开状态。
  useEffect(() => {
    if (!taskMenuOpen) {
      setOpenTaskId(null);
      setRevealedId(null);
      openTaskIdRef.current = null;
      setStepsByTask({});
      setStepsLoading({});
    }
  }, [taskMenuOpen]);

  // row 点击：开详情 tab + 关菜单。虚拟占位行（task_id 为空，S22 合成的「下一条」）无真实任务，只关菜单。
  const openTaskAndClose = useCallback(
    (t: TaskSummary) => {
      if (t.task_id) onOpenTask?.(t);
      setTaskMenuOpen(false);
    },
    [onOpenTask],
  );
  // 订住/取消订住：本地即时更新避免轮询闪烁，失败回滚。虚拟占位行无 task_id，不可订住。
  const togglePin = useCallback(async (t: TaskSummary) => {
    if (!t.task_id) return;
    const next = t.pinned ? 0 : 1;
    setTasks((ts) => ts.map((x) => (x.task_id === t.task_id ? { ...x, pinned: next } : x)));
    try {
      await pinTask(t.task_id, next === 1);
    } catch {
      setTasks((ts) => ts.map((x) => (x.task_id === t.task_id ? { ...x, pinned: t.pinned } : x)));
      showToast('订住状态更新失败', 'error');
    }
  }, []);

  // 任务由后端按订住、状态优先级与 updated 排序，前端直接展示。
  // 任务由后端按状态优先级与 updated 排序，前端直接展示。
  const displayTasks = tasks;

  return (
    <div className="h-12 flex items-center px-2 sm:px-4 border-b border-neutral-200 select-none dark:border-neutral-700 flex-shrink-0 bg-white dark:bg-neutral-900 gap-1">
      <Button
        variant="ghost"
        size="sm"
        onClick={onToggleSidebar}
        aria-label="切换侧栏"
        className="-ml-1 sm:-ml-2"
      >
        ☰
      </Button>
      <div className="flex-1 flex items-end overflow-x-auto gap-0 min-w-0 h-full">
        {tabs.map((tab) => {
          const isActive = activeTabId === tab.id;
          return (
            <button
              type="button"
              key={tab.id}
              onClick={() => onSelectTab(tab.id)}
              className={`flex items-center gap-1.5 px-4 h-full max-w-[200px] min-w-0 text-sm border-t-2 transition-colors whitespace-nowrap ${
                isActive
                  ? 'bg-white dark:bg-neutral-900 text-neutral-900 dark:text-neutral-100 border-t-primary'
                  : 'bg-transparent text-neutral-500 border-t-transparent hover:text-neutral-700 dark:hover:text-neutral-300 hover:bg-neutral-50 dark:hover:bg-neutral-800'
              }`}
            >
              <TruncatedText
                text={tab.title}
                title={tab.type === 'file' ? tab.relpath : undefined}
                className="truncate min-w-0 flex-1"
              />
              {tab.type !== 'chat' && (
                <button
                  type="button"
                  aria-label={`关闭标签 ${tab.title}`}
                  onClick={(e) => {
                    e.stopPropagation();
                    onCloseTab(tab.id);
                  }}
                  className="w-4 h-4 flex-shrink-0 rounded-full hover:bg-neutral-200 dark:hover:bg-neutral-700 flex items-center justify-center text-xs cursor-pointer"
                >
                  ×
                </button>
              )}
            </button>
          );
        })}
      </div>
      {/* 通知中心：位于任务图标左侧 */}
      <NotificationBell isMobile={isMobile} />
      {/* 任务下拉菜单：已进入的会话显示，新会话页隐藏。 */}
      {sessionId && (
        <div ref={taskMenuRef} className="relative flex-shrink-0">
          <button
            type="button"
            onClick={() => setTaskMenuOpen((o) => !o)}
            aria-label="项目任务"
            aria-expanded={taskMenuOpen}
            title="项目任务"
            className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded transition-colors ${
              taskMenuOpen
                ? 'bg-neutral-200 text-neutral-700 dark:bg-neutral-700 dark:text-neutral-200'
                : 'text-red-500 hover:bg-neutral-200 dark:text-red-400 dark:hover:bg-neutral-700'
            }`}
          >
            <TaskListIcon size={18} />
          </button>
          {taskMenuOpen && (
            <div
              onScroll={() => setRevealedId(null)}
              className={`${isMobile ? 'fixed left-2 right-2 top-12' : 'absolute right-0 top-full mt-1 w-[24rem]'} bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-20 max-h-[80vh] overflow-y-auto`}
            >
              <div className="px-3 py-2 text-xs text-neutral-500 dark:text-neutral-400 border-b border-neutral-100 dark:border-neutral-700 flex items-center justify-between">
                <span>任务 · {displayTasks.length}</span>
                <span className="font-mono text-[10px] text-neutral-400">tasks.db</span>
              </div>
              {tasksLoading ? (
                <div className="px-3 py-4 text-sm text-neutral-400 text-center">加载中…</div>
              ) : tasksError ? (
                <div className="px-3 py-2 text-sm text-red-500">{tasksError}</div>
              ) : displayTasks.length === 0 ? (
                <div className="px-3 py-4 text-sm text-neutral-400 text-center">暂无任务</div>
              ) : (
                <ul className="py-1">
                  {displayTasks.map((t) => (
                    <TaskListRow
                      key={t.task_id || `sched-${t.sched_id}`}
                      task={t}
                      isOpen={openTaskId === t.task_id}
                      steps={stepsByTask[t.task_id]}
                      stepsLoading={!!stepsLoading[t.task_id]}
                      revealed={revealedId === t.task_id}
                      onRevealChange={(open) => setRevealedId(open ? t.task_id : null)}
                      onToggleSteps={() => {
                        if (!t.task_id) return;
                        setRevealedId(null);
                        void toggleTask(t.task_id);
                      }}
                      onTogglePin={() => {
                        void togglePin(t);
                      }}
                      onOpenDetail={() => openTaskAndClose(t)}
                    />
                  ))}
                </ul>
              )}
            </div>
          )}
        </div>
      )}
      {!hideDrawerButton && (
        <button
          type="button"
          onClick={onToggleDrawer}
          aria-label="文件抽屉"
          title="文件抽屉"
          className={`inline-flex ${CONTROL_ICON} flex-shrink-0 items-center justify-center rounded transition-colors ${
            drawerOpen
              ? 'bg-neutral-200 text-neutral-500 dark:bg-neutral-700 dark:text-neutral-400'
              : hasDrawerEntries
                ? 'text-primary hover:bg-primary/10'
                : 'text-neutral-300 hover:bg-neutral-200 dark:text-neutral-600 dark:hover:bg-neutral-700'
          }`}
        >
          <InboxIcon size={18} />
        </button>
      )}
    </div>
  );
}

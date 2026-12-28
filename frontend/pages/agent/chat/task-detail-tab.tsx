import { useEffect, useState } from 'react';

import { Markdown } from '@/components/Markdown';
import { Button } from '@/components/ui/button';
import {
  getTaskDetail,
  getTaskDoc,
  type SchedExecInfo,
  type StepNode,
  type TaskDetail,
  type TaskDocSummary,
  taskStatusName,
} from '@/lib/api';
import { schedResult } from '@/lib/sched-result';

/** 状态徽章配色（药丸形）。 */
const STATUS_BADGE: Record<string, string> = {
  planning: 'bg-neutral-100 text-neutral-600 dark:bg-neutral-700 dark:text-neutral-300',
  running: 'bg-red-100 text-red-700 dark:bg-red-950/60 dark:text-red-400',
  onhold: 'bg-amber-100 text-amber-700 dark:bg-amber-950/60 dark:text-amber-400',
  done: 'bg-green-100 text-green-700 dark:bg-green-950/60 dark:text-green-400',
  abandoned: 'bg-neutral-200 text-neutral-500 dark:bg-neutral-700 dark:text-neutral-400',
};

/** 执行记录状态的展示名（schedule_exec.status）。 */
const EXEC_STATUS: Record<string, string> = {
  pending: '待执行',
  running: '执行中',
  done: '已结束',
};

/** "YYYY-MM-DD HH:MM" 形式的本地时间（ts 为 unix 秒，UTC）。 */
function formatTs(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** 序号圆点配色：执行中红 / 成功绿 / 其余灰。 */
function stepDotCls(status: number): string {
  if (status === 1) return 'bg-red-100 text-red-700 dark:bg-red-950/60 dark:text-red-400';
  if (status === 2) return 'bg-green-100 text-green-700 dark:bg-green-950/60 dark:text-green-400';
  return 'bg-neutral-100 text-neutral-500 dark:bg-neutral-700 dark:text-neutral-400';
}

/** 执行中/成功标题旁的文字徽章；其余状态不着色不显示。 */
function stepPill(status: number): { text: string; cls: string } | null {
  if (status === 1)
    return { text: '执行中', cls: 'bg-red-100 text-red-700 dark:bg-red-950/60 dark:text-red-400' };
  if (status === 2)
    return {
      text: '完成',
      cls: 'bg-green-100 text-green-700 dark:bg-green-950/60 dark:text-green-400',
    };
  return null;
}

/** 平铺文档式的单个步骤行（递归）：序号圆点 + 标题 + markdown 缩进正文。 */
function StepFlat({
  node,
  serial,
  depth,
}: {
  node: StepNode;
  serial: number | null;
  depth: number;
}) {
  const topLevel = depth === 0;
  const pill = stepPill(node.status);
  return (
    <div>
      <div className={`relative pt-3 pb-3 ${topLevel ? 'pl-9' : ''}`}>
        {topLevel && serial !== null && (
          <span
            className={`absolute left-0 top-[18px] flex h-[22px] w-[22px] items-center justify-center rounded-full text-[11.5px] font-semibold ${stepDotCls(node.status)}`}
          >
            {serial}
          </span>
        )}
        <h3
          className={`leading-relaxed font-semibold ${
            topLevel
              ? 'text-[15px] text-neutral-900 dark:text-neutral-100'
              : 'text-sm font-medium text-neutral-800 dark:text-neutral-200'
          }`}
        >
          {!topLevel && (
            <span className="mr-2 font-normal text-neutral-300 dark:text-neutral-600">◦</span>
          )}
          {node.title}
        </h3>
        {pill && (
          <span
            className={`ml-2 inline-block rounded-full px-2 py-px align-[2px] text-[11px] font-medium ${pill.cls}`}
          >
            {pill.text}
          </span>
        )}
        {node.description && (
          <div className="mt-1 text-[13.5px] text-neutral-500 dark:text-neutral-400 [&_.markdown]:text-inherit">
            <Markdown content={node.description} />
          </div>
        )}
        {node.result && (
          <div className="mt-1 text-[13.5px] text-neutral-500 dark:text-neutral-400 [&_.markdown]:text-inherit">
            <Markdown content={node.result} />
          </div>
        )}
      </div>
      {node.children.length > 0 && (
        <div
          className={`mb-1 border-l-2 border-neutral-200 dark:border-neutral-700/60 ${topLevel ? 'ml-3 pl-6' : 'ml-4 pl-4'}`}
        >
          {node.children.map((c) => (
            <StepFlat key={c.step_id} node={c} serial={null} depth={depth + 1} />
          ))}
        </div>
      )}
    </div>
  );
}

/** 附加文档区：标签栏 + 按需拉取的单篇正文；docs 为空时不渲染。 */
function TaskDocsSection({ taskId, docs }: { taskId: string; docs: TaskDocSummary[] }) {
  const [active, setActive] = useState<string | null>(docs[0]?.doc_id ?? null);
  const [cache, setCache] = useState<Record<string, string>>({});
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    const docId = active;
    if (!docId || cache[docId] !== undefined) return;
    let cancelled = false;
    setErr(null);
    getTaskDoc(taskId, docId)
      .then((d) => {
        if (!cancelled) setCache((c) => ({ ...c, [docId]: d.content }));
      })
      .catch(() => {
        if (!cancelled) setErr('附加文档加载失败');
      });
    return () => {
      cancelled = true;
    };
  }, [active, cache, taskId]);

  const activeSummary = docs.find((d) => d.doc_id === active);
  return (
    <section className="mt-7">
      <div className="mb-3 flex items-end justify-between gap-4">
        <div className="flex gap-4 overflow-x-auto">
          {docs.map((d) => (
            <button
              type="button"
              key={d.doc_id}
              onClick={() => setActive(d.doc_id)}
              className={`shrink-0 border-b-2 pb-1 text-sm transition-colors ${
                d.doc_id === active
                  ? 'border-neutral-800 font-medium text-neutral-900 dark:border-neutral-200 dark:text-neutral-100'
                  : 'border-transparent text-neutral-500 hover:text-neutral-800 dark:text-neutral-400 dark:hover:text-neutral-200'
              }`}
            >
              {d.title}
            </button>
          ))}
        </div>
        <span className="shrink-0 text-xs text-neutral-400 dark:text-neutral-500">
          附加文档 · {docs.length} 篇
        </span>
      </div>
      {err ? (
        <div className="text-sm text-red-500">{err}</div>
      ) : active && cache[active] !== undefined ? (
        <div className="border-t border-neutral-200 pt-3 dark:border-neutral-700/60">
          <div className="text-xs text-neutral-400 dark:text-neutral-500">
            {activeSummary?.title} · 更新于 {activeSummary ? formatTs(activeSummary.updated) : ''}
          </div>
          <div className="mt-2">
            <Markdown content={cache[active]} />
          </div>
        </div>
      ) : (
        <div className="text-sm text-neutral-400">加载中…</div>
      )}
    </section>
  );
}

/** 任务详情 tab：文档式排版（平铺标题 + markdown 渲染 + 序号圆点步骤树）。 */
export function TaskDetailTab({
  taskId,
  onOpenSession,
}: {
  taskId: string;
  /** 切入指定会话（定时任务执行会话不在侧栏，仅由此入口进入）；缺失时不显示按钮 */
  onOpenSession?: (sid: string) => void;
}) {
  const [task, setTask] = useState<TaskDetail | null>(null);
  const [docs, setDocs] = useState<TaskDocSummary[]>([]);
  const [steps, setSteps] = useState<StepNode[]>([]);
  const [schedExec, setSchedExec] = useState<SchedExecInfo | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    // 切 taskId 时先整片清场（task/steps/docs/schedExec/error），再取新数据，
    // 避免上一个任务的残留内容（尤其执行会话入口）挂到新任务名下。
    setTask(null);
    setSteps([]);
    setDocs([]);
    setSchedExec(null);
    setError(null);
    getTaskDetail(taskId)
      .then((r) => {
        if (cancelled) return;
        setTask(r.task);
        setSteps(r.steps);
        setDocs(r.docs ?? []);
        setSchedExec(r.sched_exec ?? null);
      })
      .catch((err: { mesg?: string }) => {
        if (!cancelled) setError(err.mesg || '加载任务详情失败');
      });
    return () => {
      cancelled = true;
    };
  }, [taskId]);

  if (error) {
    return <div className="p-6 text-sm text-red-500">{error}</div>;
  }
  if (!task) {
    return <div className="p-6 text-sm text-neutral-400">加载中…</div>;
  }

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-4xl px-4 pb-20 pt-6 sm:px-6 sm:pt-8">
        {/* 任务头：平铺标题 + 状态徽章 + meta 行 */}
        <h1 className="text-2xl font-semibold leading-snug text-neutral-900 dark:text-neutral-100">
          {task.title}
        </h1>
        <div className="mt-2 flex flex-wrap items-center gap-2.5 text-xs text-neutral-400 dark:text-neutral-500">
          <span
            className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${
              STATUS_BADGE[task.status] ?? STATUS_BADGE.planning
            }`}
          >
            {taskStatusName[task.status]}
          </span>
          <span>推进方式：{task.auto_advance ? '自动' : '逐步'}</span>
          {task.sync_key && (
            <>
              <span>·</span>
              <span className="font-mono">{task.sync_key}</span>
            </>
          )}
          <span>·</span>
          <span>更新于 {formatTs(task.updated)}</span>
          <span>·</span>
          <span>创建于 {formatTs(task.created)}</span>
        </div>
        {task.status_reason && (
          <div className="mt-1 text-xs text-neutral-400 dark:text-neutral-500">
            原因：{task.status_reason}
          </div>
        )}
        {/* 定时任务：来源定义 + 最近一次执行 + 执行会话入口（执行会话不进侧栏，
            查看入口收敛在 task 详情页）。 */}
        {task.sched_id && (
          <div className="mt-4 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-neutral-200 bg-neutral-50 px-3 py-2 text-xs text-neutral-500 dark:border-neutral-700/60 dark:bg-neutral-800/40 dark:text-neutral-400">
            <span className="font-medium text-neutral-700 dark:text-neutral-200">定时任务</span>
            <span>
              定义 <span className="font-mono">{task.sched_id}</span>
            </span>
            {schedExec && (
              <>
                <span>计划 {formatTs(schedExec.scheduled_at)}</span>
                <span>{EXEC_STATUS[schedExec.status] ?? schedExec.status}</span>
                {schedExec.session_id && (
                  <span>
                    会话 <span className="font-mono">{schedExec.session_id.slice(0, 8)}…</span>
                  </span>
                )}
              </>
            )}
            {(task.status === 'done' ||
              task.status === 'abandoned' ||
              task.status === 'onhold') && (
              <span className={schedResult(task.result_class).textCls}>
                结果：{schedResult(task.result_class).text}
              </span>
            )}
            {schedExec?.session_id && onOpenSession && (
              <Button
                size="sm"
                variant="outline"
                className="ml-auto px-2.5! text-xs"
                onClick={() => onOpenSession(schedExec.session_id)}
              >
                打开执行会话
              </Button>
            )}
          </div>
        )}
        <hr className="mt-5 mb-7 border-neutral-200 dark:border-neutral-700/60" />

        {/* 描述 */}
        <section>
          <h2 className="mb-3 text-[13px] font-semibold tracking-wider text-neutral-400 dark:text-neutral-500">
            描述
          </h2>
          <Markdown content={task.description} />
        </section>

        {/* 约束 */}
        {task.constraints && (
          <section>
            <h2 className="mb-3 mt-7 text-[13px] font-semibold tracking-wider text-neutral-400 dark:text-neutral-500">
              约束
            </h2>
            <Markdown content={task.constraints} />
          </section>
        )}

        {/* 步骤：序号圆点 + 缩进 + 引导线的平铺排版 */}
        <section>
          <h2 className="mb-3 mt-7 text-[13px] font-semibold tracking-wider text-neutral-400 dark:text-neutral-500">
            步骤
          </h2>
          {steps.map((s, i) => (
            <StepFlat key={s.step_id} node={s} serial={i + 1} depth={0} />
          ))}
        </section>
        {/* 附加文档：标签栏 + 按需拉取正文（无文档时整区不渲染） */}
        {docs.length > 0 && <TaskDocsSection taskId={taskId} docs={docs} />}
      </div>
    </div>
  );
}

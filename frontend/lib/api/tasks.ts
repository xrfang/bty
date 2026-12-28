import { get, post } from './core';

/** 与 DB tasks.status 对齐的任务状态（5 个，阻塞等用户并入 onhold）。 */
export type TaskStatus = 'planning' | 'running' | 'onhold' | 'done' | 'abandoned';

/** 任务摘要（菜单列表用），字段镜像后端 task.TaskSummary 的 JSON tag。 */
export interface TaskSummary {
  task_id: string;
  title: string;
  status: TaskStatus;
  progress_done: number;
  progress_total: number;
  sync_key: string;
  updated: number;
  pinned: number;
  /** 推进方式：true=自动推进到底，false=每步请示。 */
  auto_advance: boolean;
  /** 来源定时任务定义 ID（''=普通任务）；非空时任务列表图标改用菱形。 */
  sched_id: string;
  /** 执行结果色：sched-green/sched-yellow/sched-red；''=未走到通知步骤（按实心红）。 */
  result_class: string;
}

/** 任务详情（详情页用），字段镜像后端 task.TaskDetail 的 JSON tag。 */
export interface TaskDetail {
  task_id: string;
  title: string;
  description: string;
  constraints: string;
  status: TaskStatus;
  auto_advance: boolean;
  status_reason?: string | null;
  sync_key: string;
  created: number;
  updated: number;
  current_step_id?: string | null;
  /** 来源定时任务定义 ID（'' = 普通任务）；非空时详情页展示执行信息与执行会话入口 */
  sched_id: string;
  /** 执行结果色：'sched-green' / 'sched-yellow' / 'sched-red'，'' = 未走到通知步骤（按异常展示） */
  result_class: string;
}

/** 步骤树节点，字段镜像后端 task.StepNode 的 JSON tag。 */
export interface StepNode {
  step_id: string;
  parent_step: string | null;
  position: number;
  title: string;
  description: string;
  constraints: string;
  status: 0 | 1 | 2 | 3 | 4;
  result: string | null;
  children: StepNode[];
}

/** 定时任务生成的 task 关联的执行记录（task 详情页「打开执行会话」入口用）。 */
export interface SchedExecInfo {
  /** 本次执行所在的会话 ID（侧栏不显示，仅详情页可切入）；空串 = 尚未开会话 */
  session_id: string;
  /** 计划触发时刻（schedule_exec.scheduled_at，unix 秒 UTC） */
  scheduled_at: number;
  status: 'pending' | 'running' | 'done';
}

/** 任务详情响应。 */
export interface TaskDetailResponse {
  task: TaskDetail;
  steps: StepNode[];
  docs: TaskDocSummary[];
  /** 定时任务生成的 task 才有；普通任务为 null */
  sched_exec?: SchedExecInfo | null;
}

/** 任务状态的中文展示名。 */
export const taskStatusName: Record<TaskStatus, string> = {
  planning: '规划中',
  running: '执行中',
  onhold: '搁置',
  done: '完成',
  abandoned: '废弃',
};

/**
 * 获取指定会话项目归属的任务摘要列表（tasks.db 数据源）。
 * @param sid 会话 ID
 */
export async function listSessionTasks(sid: string): Promise<TaskSummary[]> {
  return get<{ tasks: TaskSummary[] }>(`/api/sessions/${encodeURIComponent(sid)}/tasks`).then(
    (r) => r.data?.tasks ?? [],
  );
}

/**
 * 设置任务订住状态。
 * @param taskId 任务 ID
 * @param pinned true=订住，false=取消订住
 */
export async function pinTask(taskId: string, pinned: boolean): Promise<void> {
  await post(`/api/tasks/${encodeURIComponent(taskId)}/pin`, { pinned });
}

/**
 * 获取任务完整详情（含递归步骤树）。
 * @param taskId 任务 ID
 */
export async function getTaskDetail(taskId: string): Promise<TaskDetailResponse> {
  return get<TaskDetailResponse>(`/api/tasks/${encodeURIComponent(taskId)}`).then(
    (r) => r.data as TaskDetailResponse,
  );
}

/** 附加文档摘要（详情页标签栏用，不含正文），字段镜像后端 task.DocSummary。 */
export interface TaskDocSummary {
  doc_id: string;
  title: string;
  updated: number;
}

/** 单篇附加文档正文，字段镜像后端 task.DocContent。 */
export interface TaskDocContent {
  doc_id: string;
  title: string;
  content: string;
}

/**
 * 获取任务的单篇附加文档正文。
 * @param taskId 任务 ID
 * @param docId 文档 ID
 */
export async function getTaskDoc(taskId: string, docId: string): Promise<TaskDocContent> {
  return get<TaskDocContent>(
    `/api/tasks/${encodeURIComponent(taskId)}/docs/${encodeURIComponent(docId)}`,
  ).then((r) => r.data as TaskDocContent);
}

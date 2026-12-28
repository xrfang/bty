// 定时任务定义 CRUD 与运行历史（只读）API。
// 字段镜像后端 serve/api_scheduled_tasks.go 的输出（scheduled_tasks 表 + schedule_exec 表）。
import { del, get, post } from './core';

/** 重复规则类型，与后端 repeat_type 取值一致。 */
export type RepeatType = 'once' | 'hourly' | 'daily' | 'weekly' | 'monthly';

/** 定时任务定义，字段镜像 scheduled_tasks 表列。 */
export interface ScheduledTask {
  id: string;
  user_id: string;
  enabled: number; // 1 启用 / 0 停用
  name: string;
  prompt: string;
  /** 创建时固化的模型 ID（models.id，隐含供应商）；0 = 未配置（异常/历史态） */
  model_id: number;
  /** 模型展示名（vendor / name，后端按 model_id 只读回填）；模型已删时为空串 */
  model_vendor: string;
  model_name: string;
  /** 与 composer 参数区一致的 JSON（{"temperature":0.7,"reasoning":"medium"}）；'' 表示按默认参数 */
  model_params: string;
  timeout_minutes: number;
  repeat_type: RepeatType;
  /** hourly: 'N'；weekly: 星期几 CSV（1=周一..7=周日）；monthly: 几号 CSV；其余为空 */
  repeat_every: string;
  /** 'HH:MM'，daily/weekly/monthly 用 */
  time_of_day: string;
  /** 一次性触发时刻（unix 秒 UTC，非 once 为 null） */
  once_at: number | null;
  /** 下一次计划触发时刻（unix 秒 UTC）：待执行执行记录的时刻；0 = 无待执行记录（已跑完/已停用） */
  next_at: number;
  /** 上一次执行（最近一条已触发的执行记录）的计划时刻（unix 秒 UTC）；0 = 从未执行过 */
  last_at: number;
  /** 上一次执行记录的状态：running/done；从未执行过为空串 */
  last_status: string;
  /** 上一次执行推进的 task_id；触发前就失败时为空串 */
  last_task_id: string;
  /** 上一次执行任务的终态（planning/running/done/onhold/abandoned）；任务已被清理时为空串 */
  last_task_status: string;
  /**
   * 上一次执行的结果色：sched-green/sched-yellow/sched-red；
   * 空串 = 未走到通知步骤，UI 按实心红展示（与 tasks.result_class 单一来源）
   */
  last_result_class: string;
  /** 公共任务：所有人可见、完成通知发全体；0 = 私有仅创建者可见（管理员只读） */
  is_public: number;
  /** 当前用户是否为创建者（列表接口回填）；非创建者只能只读查看 */
  is_owner?: boolean;
  created: number;
  updated: number;
}

/** 运行历史条目，字段镜像 schedule_exec 表列（schedule_name 来自 LEFT JOIN，定义已删除时为空串）。 */
export interface ScheduleExec {
  id: number;
  schedule_id: string;
  schedule_name: string;
  scheduled_at: number;
  task_id: string;
  session_id: string;
  status: string; // pending/running/done
  created: number;
  updated: number;
}

/** 新建/编辑表单字段（once_at 为本地时区输入，后端转 UTC 落库）。 */
export interface ScheduledTaskInput {
  name: string;
  prompt: string;
  /** 创建时固化的模型 ID（models.id，隐含供应商）；必填且必须可用 */
  model_id: number;
  /** 与 composer 参数区一致的 JSON；'' 表示按默认参数 */
  model_params: string;
  timeout_minutes: number;
  repeat_type: RepeatType;
  repeat_every: string;
  time_of_day: string;
  once_at?: string;
  /** 公共任务：所有人可见，完成通知发全体；默认私有仅创建者可见 */
  is_public?: boolean;
  /** 保存后立即执行一次：一次性标志，不落库，仅对本次保存生效 */
  run_immediately?: boolean;
}

export interface ListScheduledTasksOptions {
  search?: string;
  enabled?: '1' | '0';
  repeat_type?: RepeatType;
}

/** 列出当前用户的定时任务定义（支持搜索与筛选）。 */
export async function listScheduledTasks(
  options: ListScheduledTasksOptions = {},
): Promise<ScheduledTask[]> {
  const params = new URLSearchParams();
  if (options.search) params.set('search', options.search);
  if (options.enabled) params.set('enabled', options.enabled);
  if (options.repeat_type) params.set('repeat_type', options.repeat_type);
  const query = params.toString() ? `?${params}` : '';
  return get<{ scheduled_tasks: ScheduledTask[] }>(`/api/scheduled-tasks${query}`).then(
    (r) => r.data?.scheduled_tasks ?? [],
  );
}

/** 定时任务详情。 */
export async function getScheduledTask(id: string): Promise<ScheduledTask> {
  return get<{ scheduled_task: ScheduledTask }>(
    `/api/scheduled-tasks/${encodeURIComponent(id)}`,
  ).then((r) => r.data.scheduled_task);
}

/** 新建定时任务，返回创建后的完整定义。 */
export async function createScheduledTask(input: ScheduledTaskInput): Promise<ScheduledTask> {
  return post<{ scheduled_task: ScheduledTask }>('/api/scheduled-tasks', input).then(
    (r) => r.data.scheduled_task,
  );
}

/** 全量更新定时任务定义。 */
export async function updateScheduledTask(
  id: string,
  input: ScheduledTaskInput,
): Promise<ScheduledTask> {
  return post<{ scheduled_task: ScheduledTask }>(
    `/api/scheduled-tasks/${encodeURIComponent(id)}/update`,
    input,
  ).then((r) => r.data.scheduled_task);
}

/** 启用/停用定时任务。 */
export async function setScheduledTaskEnabled(
  id: string,
  enabled: boolean,
): Promise<ScheduledTask> {
  return post<{ scheduled_task: ScheduledTask }>(
    `/api/scheduled-tasks/${encodeURIComponent(id)}/enabled`,
    { enabled },
  ).then((r) => r.data.scheduled_task);
}

/** 删除定时任务定义（不级联删除运行历史）。 */
export async function deleteScheduledTask(id: string): Promise<void> {
  await del(`/api/scheduled-tasks/${encodeURIComponent(id)}`);
}

/** 运行历史（只读，倒序，最多 500 条）。 */
export async function listScheduleExecs(
  options: { schedule_id?: string; status?: string } = {},
): Promise<ScheduleExec[]> {
  const params = new URLSearchParams();
  if (options.schedule_id) params.set('schedule_id', options.schedule_id);
  if (options.status) params.set('status', options.status);
  const query = params.toString() ? `?${params}` : '';
  return get<{ schedule_execs: ScheduleExec[] }>(`/api/scheduled-tasks/execs${query}`).then(
    (r) => r.data?.schedule_execs ?? [],
  );
}

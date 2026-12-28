import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { SearchIcon, ThreeDotsIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { ChatModelPicker } from '@/components/ui/chat-model-picker';
import { useConfirm } from '@/components/ui/confirm';
import { CONTROL_H, CONTROL_ICON } from '@/components/ui/control';
import type { ReasoningValue } from '@/components/ui/model-params-panel';
import type { PickerModel } from '@/components/ui/model-picker';
import { Select } from '@/components/ui/select';
import { showToast } from '@/components/ui/toast';
import {
  createScheduledTask,
  deleteScheduledTask,
  listModels,
  listScheduledTasks,
  listScheduleExecs,
  listVendors,
  type RepeatType,
  type ScheduledTask,
  setScheduledTaskEnabled,
  taskStatusName,
  updateScheduledTask,
} from '@/lib/api';
import { getChatParams } from '@/lib/api/admin';
import { schedResult } from '@/lib/sched-result';

const fieldClass = `w-full ${CONTROL_H} rounded-lg border border-neutral-200 bg-white px-3 text-base text-neutral-900 outline-none focus:border-primary dark:border-neutral-700 dark:bg-neutral-950 dark:text-neutral-100`;
const labelClass = 'mb-2 block text-sm font-medium text-neutral-800 dark:text-neutral-200';
// 校验失败时在原样式上叠加红色边框
const fieldCls = (err?: string) =>
  err ? `${fieldClass} border-red-500 focus:border-red-500 dark:border-red-500` : fieldClass;

// 表头与任务行共用同一套列模板，保证各列纵向对齐；改列宽只改这里。
// 注意：末列必须是固定宽度而非 auto——表头与行是独立 grid，auto 列按各自内容
// 计宽（表头为空、行为按钮簇），会导致弹性列分配不一致而错位。
// 列：任务 / 计划 / 下一次 / 上一次（结果）/ 操作——详细信息点行查关联 task。
const TASK_GRID_COLS =
  'md:grid-cols-[minmax(0,1fr)_9.5rem_9.5rem_minmax(0,12rem)_10.5rem] md:items-center md:gap-4';

const MONTH_DAYS = Array.from({ length: 31 }, (_, i) => i + 1);
const WEEKDAY_LABELS = ['一', '二', '三', '四', '五', '六', '日'];

// 重复规则 → 列表「计划」列的中文描述
function describeRule(task: ScheduledTask): string {
  switch (task.repeat_type) {
    case 'hourly':
      return `每 ${task.repeat_every} 小时`;
    case 'daily':
      return `每天 ${task.time_of_day}`;
    case 'weekly': {
      const days = (task.repeat_every || '')
        .split(',')
        .filter(Boolean)
        .map((n) => `周${WEEKDAY_LABELS[Number(n) - 1] ?? n}`);
      return `${days.join('、')} ${task.time_of_day}`;
    }
    case 'monthly': {
      const days = (task.repeat_every || '').split(',').filter(Boolean).join('、');
      return `每月 ${days} 日 ${task.time_of_day}`;
    }
    case 'once':
      return `仅一次 · ${formatSchedTime(task.once_at ?? 0)}`;
    default:
      return task.repeat_type;
  }
}
const pad2 = (n: number) => String(n).padStart(2, '0');

// 执行记录时刻（unix 秒，UTC）→ 本地 'YYYY-MM-DD HH:MM'。
function formatSchedTime(ts: number): string {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

// unix 秒（UTC）→ datetime-local 输入值（本地 'YYYY-MM-DDTHH:MM'）。
function unixToLocalInput(sec: number | null): string {
  if (!sec) return '';
  const d = new Date(sec * 1000);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

// 执行结果色（tasks.result_class）的文案与配色统一取自 @/lib/sched-result（全仓唯一来源）。
// 空串表示执行会话没走到 send_notification 步骤，schedResult 兜底为「未通知」+ 红（不引入第四种颜色）。

// 定时任务形状图标：菱形（普通任务在会话任务列表里是方块/圆点）。
// 空心=等待调度，实心=已执行；颜色取状态/结果色语义。
function Diamond({ solid, color, title }: { solid: boolean; color: string; title: string }) {
  return (
    <span
      title={title}
      className={`inline-block h-2.5 w-2.5 shrink-0 rotate-45 ${color} ${solid ? 'bg-current' : 'border-[1.5px] border-current'}`}
    />
  );
}

// 上一次执行的结果视图：执行中先不判色（结果未定），其余按 result_class 着色。
function lastResultView(task: ScheduledTask): {
  text: string;
  color: string;
  solid: boolean;
  tip: string;
} {
  if (task.last_status === 'running' || task.last_task_status === 'running') {
    return {
      text: '执行中',
      color: 'text-amber-500 dark:text-amber-400',
      solid: false,
      tip: '执行中',
    };
  }
  const view = schedResult(task.last_result_class);
  return { text: view.text, color: view.textCls, solid: true, tip: `结果：${view.text}` };
}

// once 定义一旦触发过就没有「下一次」可改，只影响历史——编辑入口必须拦住（后端同样拒绝）。
const isOnceFired = (task: ScheduledTask): boolean => task.repeat_type === 'once' && !!task.last_at;

// datetime-local 值（'YYYY-MM-DDTHH:MM'）→ 后端可解析的本地时区字符串
function localDateTimeToInput(value: string): string {
  return value ? value.replace('T', ' ') : '';
}

interface EditorForm {
  name: string;
  prompt: string;
  /** 创建时固化的模型 ID（models.id，隐含供应商）；0 = 尚未选择 */
  modelId: number;
  /** 与 composer 参数区一致的生成参数 */
  temperature: number;
  reasoning: ReasoningValue;
  timeout: string;
  rule: RepeatType;
  hourlyEvery: string;
  weekdays: boolean[];
  monthDays: boolean[];
  timeOfDay: string;
  onceAt: string;
  /** 公共任务：所有人可见，完成通知发全体；默认私有仅创建者可见 */
  isPublic: boolean;
}

// 新建定义时预填的无人值守约束默认模板（与后端 schedDefaultConstraints 文字一致）

const emptyForm: EditorForm = {
  name: '',
  prompt: '',
  modelId: 0,
  temperature: 0.7,
  reasoning: 'medium',
  timeout: '5',
  rule: 'hourly',
  hourlyEvery: '2',
  weekdays: [true, true, true, true, true, false, false],
  monthDays: Array.from({ length: 31 }, (_, i) => i === 0),
  timeOfDay: '09:00',
  onceAt: '',
  isPublic: false,
};

// 只收集偏离全局默认的参数字段；全部未改则返回 ''（= 跟随全局默认）
function buildModelParams(
  form: EditorForm,
  paramDefaults: { temperature: number; reasoning: ReasoningValue },
): string {
  const patch: { temperature?: number; reasoning?: ReasoningValue } = {};
  if (form.temperature !== paramDefaults.temperature) patch.temperature = form.temperature;
  if (form.reasoning !== paramDefaults.reasoning) patch.reasoning = form.reasoning;
  return Object.keys(patch).length > 0 ? JSON.stringify(patch) : '';
}

// 表单 → 后端 ScheduledTaskInput；非法数值在此兜底（后端仍会校验）。
// 参数只发用户改过的字段（与全局默认 paramDefaults 比较）：未改动的字段不写入，
// 存量语义 = 跟随全局默认的后续变更；全部未改则存 ''（后端语义同）。
function formToInput(
  form: EditorForm,
  paramDefaults: { temperature: number; reasoning: ReasoningValue },
  runNow: boolean,
): Parameters<typeof createScheduledTask>[0] {
  const repeatEvery =
    form.rule === 'hourly'
      ? form.hourlyEvery
      : form.rule === 'weekly'
        ? form.weekdays
            .map((on, i) => (on ? i + 1 : 0))
            .filter(Boolean)
            .join(',')
        : form.rule === 'monthly'
          ? form.monthDays
              .map((on, i) => (on ? i + 1 : 0))
              .filter(Boolean)
              .join(',')
          : '';
  return {
    name: form.name,
    prompt: form.prompt,
    model_id: form.modelId,
    // 只发偏离全局默认的参数；后端原样落库，'' = 全跟随默认
    model_params: buildModelParams(form, paramDefaults),
    timeout_minutes: Number(form.timeout) || 0,
    repeat_type: form.rule,
    repeat_every: repeatEvery,
    time_of_day:
      form.rule === 'daily' || form.rule === 'weekly' || form.rule === 'monthly'
        ? form.timeOfDay
        : '',
    once_at: form.rule === 'once' ? localDateTimeToInput(form.onceAt) : undefined,
    is_public: form.isPublic,
    // 一次性标志：仅勾选时附加，不进表单初始值与回填
    ...(runNow ? { run_immediately: true } : {}),
  };
}

// 定义 → 表单（编辑回显）
function taskToForm(task: ScheduledTask): EditorForm {
  // model_params 回显：非法/空 JSON 时回退默认参数
  let temperature = emptyForm.temperature;
  let reasoning = emptyForm.reasoning;
  try {
    const p = JSON.parse(task.model_params || '{}') as {
      temperature?: number;
      reasoning?: string;
    };
    if (typeof p.temperature === 'number') temperature = p.temperature;
    if (p.reasoning) reasoning = p.reasoning as ReasoningValue;
  } catch {
    /* 旧数据无 model_params 或 JSON 非法：保持默认 */
  }
  return {
    name: task.name,
    prompt: task.prompt,
    modelId: task.model_id,
    temperature,
    reasoning,
    timeout: String(task.timeout_minutes),
    rule: task.repeat_type,
    hourlyEvery: task.repeat_type === 'hourly' ? task.repeat_every || '2' : '2',
    weekdays:
      task.repeat_type === 'weekly'
        ? Array.from({ length: 7 }, (_, i) =>
            (task.repeat_every || '').split(',').includes(String(i + 1)),
          )
        : [...emptyForm.weekdays],
    monthDays:
      task.repeat_type === 'monthly'
        ? Array.from({ length: 31 }, (_, i) =>
            (task.repeat_every || '').split(',').includes(String(i + 1)),
          )
        : [...emptyForm.monthDays],
    timeOfDay: task.time_of_day || '09:00',
    onceAt: task.repeat_type === 'once' ? unixToLocalInput(task.once_at) : '',
    isPublic: task.is_public === 1,
  };
}

// 与 chat 页一致的默认模型解析：localStorage 记录的“最后使用的模型”（key：chat.lastModel），
// 仍可用则用之，否则回退可用列表第一个。
function resolveDefaultPickerModel(models: PickerModel[]): PickerModel | null {
  let saved: { vendor: string; name: string } | null = null;
  try {
    const raw = localStorage.getItem('chat.lastModel');
    if (raw) {
      const m = JSON.parse(raw) as { vendor?: unknown; name?: unknown };
      if (typeof m.vendor === 'string' && typeof m.name === 'string') {
        saved = { vendor: m.vendor, name: m.name };
      }
    }
  } catch {
    // localStorage 数据损坏或不可用时忽略
  }
  if (saved && models.some((m) => m.vendor === saved.vendor && m.name === saved.name)) {
    return models.find((m) => m.vendor === saved.vendor && m.name === saved.name) ?? null;
  }
  return models[0] ?? null;
}

export function ScheduledTasksTab() {
  const queryClient = useQueryClient();
  const { confirm } = useConfirm();
  const [tab, setTab] = useState<'tasks' | 'history'>('tasks');
  const [editorOpen, setEditorOpen] = useState(false);
  const [editorMounted, setEditorMounted] = useState(false);
  const [editorShown, setEditorShown] = useState(false);
  const [step, setStep] = useState<1 | 2>(1);
  const [openMenu, setOpenMenu] = useState<string | null>(null);
  const [searchOpen, setSearchOpen] = useState(false);
  const [toolbarMenuOpen, setToolbarMenuOpen] = useState(false);
  const [search, setSearch] = useState('');
  const [enabledFilter, setEnabledFilter] = useState<'' | '1' | '0'>('');
  const [ruleFilter, setRuleFilter] = useState<'' | RepeatType>('');
  const [editingId, setEditingId] = useState<string | null>(null);
  const [form, setForm] = useState<EditorForm>(emptyForm);
  // 「保存后立即执行」复选框：一次性标志，不进表单初始值与回填，每次打开编辑器默认不勾选
  const [runNow, setRunNow] = useState(false);
  // 全局默认参数（GET /api/chat-params）：参数面板偏离点的基准，与 composer 同源
  const [paramDefaults, setParamDefaults] = useState<{
    temperature: number;
    reasoning: ReasoningValue;
  }>({ temperature: 0.7, reasoning: 'medium' });
  const [saving, setSaving] = useState(false);
  // 页内校验错误：按字段存放，渲染在对应字段下方的红字提示（不用全局 toast）
  const [errors, setErrors] = useState<
    Partial<
      Record<
        'name' | 'prompt' | 'timeout' | 'hourlyEvery' | 'weekdays' | 'monthDays' | 'onceAt',
        string
      >
    >
  >({});
  const clearError = (key: keyof typeof errors) =>
    setErrors((prev) => (prev[key] ? { ...prev, [key]: undefined } : prev));

  const tasksQuery = useQuery({
    queryKey: ['scheduled-tasks', search, enabledFilter, ruleFilter],
    queryFn: () =>
      listScheduledTasks({
        search: search || undefined,
        enabled: enabledFilter || undefined,
        repeat_type: ruleFilter || undefined,
      }),
  });
  const execsQuery = useQuery({
    queryKey: ['schedule-execs'],
    queryFn: () => listScheduleExecs(),
    enabled: tab === 'history',
  });
  const vendorsQuery = useQuery({
    queryKey: ['vendors', 'mine'],
    queryFn: () => listVendors({ scope: 'mine' }),
    enabled: editorOpen,
  });
  const modelsQuery = useQuery({
    queryKey: ['models', 'mine'],
    queryFn: () => listModels({ scope: 'mine' }),
    enabled: editorOpen,
  });

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['scheduled-tasks'] });
    void queryClient.invalidateQueries({ queryKey: ['schedule-execs'] });
  };

  const toggleMutation = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      setScheduledTaskEnabled(id, enabled),
    onSuccess: (_data, variables) => {
      invalidate();
      showToast(variables.enabled ? '任务已启用' : '任务已停用', 'info');
    },
    onError: (err: { mesg?: string }) => showToast(err?.mesg || '操作失败', 'error'),
  });
  const deleteMutation = useMutation({
    mutationFn: (id: string) => deleteScheduledTask(id),
    onSuccess: () => {
      invalidate();
      showToast('任务已删除', 'info');
    },
    onError: (err: { mesg?: string }) => showToast(err?.mesg || '删除失败', 'error'),
  });

  useEffect(() => {
    const closeMenu = (event: MouseEvent) => {
      if (!(event.target as Element).closest('[data-task-menu]')) setOpenMenu(null);
    };
    document.addEventListener('click', closeMenu);
    return () => document.removeEventListener('click', closeMenu);
  }, []);

  useEffect(() => {
    if (editorOpen) {
      setEditorMounted(true);
      const frame = requestAnimationFrame(() => setEditorShown(true));
      return () => cancelAnimationFrame(frame);
    }
    setEditorShown(false);
    const timer = setTimeout(() => setEditorMounted(false), 200);
    return () => clearTimeout(timer);
  }, [editorOpen]);

  useEffect(() => {
    if (!editorOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setEditorOpen(false);
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [editorOpen]);

  useEffect(() => {
    if (!editorOpen) return;
    // 拉取全局默认参数展示（与 composer 欢迎页同源）；失败保持硬编码默认
    let stale = false;
    getChatParams()
      .then((val) => {
        if (stale || !val) return;
        try {
          const p = JSON.parse(val) as { temperature?: number; reasoning?: string };
          setParamDefaults({
            temperature: p.temperature ?? 0.7,
            reasoning: (p.reasoning || 'medium') as ReasoningValue,
          });
        } catch {
          /* 全局参数 JSON 非法时保持默认 */
        }
      })
      .catch(() => {
        /* 404=未初始化，保持默认 */
      });
    return () => {
      stale = true;
    };
  }, [editorOpen]);

  // 关联任务详情在 chat 页的任务 tab 里，本页只能导航过去（深度链接 /chat?task=）。
  const openTaskDetail = (taskId: string) => {
    window.location.href = `/chat?task=${encodeURIComponent(taskId)}`;
  };

  const openEditor = (task?: ScheduledTask) => {
    // 已触发过的一次性任务没有「下一次」可改，编辑入口直接拦住（后端同样拒绝 400）。
    if (task && isOnceFired(task)) {
      showToast('一次性任务已触发过，无法再编辑；如需再次执行请新建一条', 'error');
      return;
    }
    setEditingId(task?.id ?? null);
    setForm(task ? taskToForm(task) : { ...emptyForm });
    setRunNow(false);
    setStep(1);
    setErrors({});
    setEditorOpen(true);
  };

  // 分页校验：第一步只校验任务描述字段，第二步只校验定时规则字段；返回 null 表示通过
  const validateStep1 = (): Partial<typeof errors> | null => {
    const next: typeof errors = {};
    if (!form.name.trim()) next.name = '请填写任务名称';
    if (!form.prompt.trim()) next.prompt = '请填写需求描述';
    const t = Number(form.timeout);
    if (!form.timeout.trim() || !Number.isInteger(t) || t < 1 || t > 1440) {
      next.timeout = '超时须为 1 到 1440 的整数分钟';
    }
    setErrors(next);
    return Object.keys(next).length > 0 ? next : null;
  };

  const validateStep2 = (): Partial<typeof errors> | null => {
    const next: typeof errors = {};
    if (form.rule === 'hourly') {
      const n = Number(form.hourlyEvery);
      if (!Number.isInteger(n) || n < 1 || n > 24) {
        next.hourlyEvery = '间隔小时数须为 1 到 24 的整数';
      }
    } else if (form.rule === 'weekly' && !form.weekdays.some(Boolean)) {
      next.weekdays = '请选择星期几';
    } else if (form.rule === 'monthly' && !form.monthDays.some(Boolean)) {
      next.monthDays = '请选择每月几号';
    } else if (form.rule === 'once' && !form.onceAt) {
      next.onceAt = '请选择触发时刻';
    }
    setErrors(next);
    return Object.keys(next).length > 0 ? next : null;
  };

  // 第一步 → 第二步：校验不通过则停留在第一步，错误已在对应字段下方红字提示
  const goNext = () => {
    const errs = validateStep1();
    if (!errs) {
      setStep(2);
    }
  };

  const saveTask = async () => {
    const errs = validateStep2();
    if (errs) {
      // 错误已在对应字段下方红字提示，不再弹 toast
      return;
    }
    setSaving(true);
    try {
      const input = formToInput(form, paramDefaults, runNow);
      if (editingId) {
        await updateScheduledTask(editingId, input);
        showToast('任务已保存', 'info');
      } else {
        await createScheduledTask(input);
        showToast('任务已创建', 'info');
      }
      invalidate();
      setRunNow(false);
      setEditorOpen(false);
    } catch (err) {
      showToast((err as { mesg?: string })?.mesg || '保存失败', 'error');
    } finally {
      setSaving(false);
    }
  };

  const removeTask = async (task: ScheduledTask) => {
    const ok = await confirm({
      title: '删除定时任务',
      message: `确定删除「${task.name}」吗？运行历史会保留。`,
      confirmText: '删除',
      destructive: true,
    });
    if (ok) deleteMutation.mutate(task.id);
  };

  const tasks = tasksQuery.data ?? [];
  const execs = execsQuery.data ?? [];
  const vendors = vendorsQuery.data ?? [];
  // ModelPicker 需要 vendor/name + charge_by + owner 的扁平列表；
  // charge_by 与归属继承自所属 vendor。
  const pickerModels: PickerModel[] = (modelsQuery.data ?? [])
    .filter((m) => m.is_active === '1')
    .flatMap((m) => {
      const vendor = vendors.find((v) => v.id === m.vendor_id);
      if (vendor?.is_active !== '1') return [];
      return [
        {
          id: Number(m.id),
          vendor: vendor.name,
          name: m.name,
          charge_by: vendor.charge_by,
          image: m.image,
          thinking: m.thinking,
          context_size: m.context_size,
          owner: vendor.owner_uid && vendor.owner_uid !== 0 ? 'personal' : 'global',
        },
      ];
    });

  // 模型默认值：与 chat 页一致——localStorage 的“最后使用的模型”，不可用回退列表第一个。
  // 新建（或历史数据 model_id=0）时，模型列表就绪后填充；用户已选则不覆盖。
  useEffect(() => {
    if (!editorOpen || !pickerModels.length) return;
    if (form.modelId) return;
    const def = resolveDefaultPickerModel(pickerModels);
    if (def) {
      setForm((prev) => (prev.modelId ? prev : { ...prev, modelId: def.id! }));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [editorOpen, pickerModels]);

  const toggleEnabled = (task: ScheduledTask) => {
    toggleMutation.mutate({ id: task.id, enabled: task.enabled !== 1 });
  };

  return (
    <div className="mx-auto max-w-6xl">
      <div className="mb-5 flex items-center justify-between gap-3 border-b border-neutral-200 dark:border-neutral-800">
        <div className="flex gap-6" role="tablist" aria-label="定时任务视图">
          {(['tasks', 'history'] as const).map((item) => (
            <button
              key={item}
              type="button"
              role="tab"
              aria-selected={tab === item}
              onClick={() => setTab(item)}
              className={`border-b-2 pb-3 text-sm transition-colors ${tab === item ? 'border-primary font-medium text-primary-700 dark:text-primary-400' : 'border-transparent text-neutral-500 hover:text-neutral-900 dark:text-neutral-400 dark:hover:text-neutral-100'}`}
            >
              {item === 'tasks' ? '全部任务' : '运行历史'}
            </button>
          ))}
        </div>
        <span className="pb-3 text-xs text-neutral-500 dark:text-neutral-400">
          {tab === 'tasks' ? `${tasks.length} 个任务` : `${execs.length} 条记录`}
        </span>
      </div>

      {tab === 'tasks' ? (
        <section
          className="overflow-hidden rounded-xl border border-neutral-200 bg-white shadow-sm dark:border-neutral-800 dark:bg-neutral-900"
          aria-label="任务列表"
        >
          <div className="border-b border-neutral-200 p-3 dark:border-neutral-800 sm:flex sm:flex-wrap sm:items-center sm:gap-3 sm:p-4">
            <div
              className={`${searchOpen ? 'relative mb-2' : 'hidden'} sm:relative sm:mb-0 sm:block sm:min-w-56 sm:flex-1`}
            >
              <input
                className={`${fieldClass} pr-12`}
                placeholder="搜索任务名称或提示词"
                aria-label="搜索任务"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
              />
              <button
                type="button"
                aria-label="关闭搜索"
                onClick={() => {
                  setSearchOpen(false);
                  setSearch('');
                }}
                className={`absolute right-1.5 top-1/2 inline-flex ${CONTROL_ICON} -translate-y-1/2 items-center justify-center rounded-md text-neutral-400 hover:text-neutral-900 sm:hidden dark:text-neutral-500 dark:hover:text-neutral-100`}
              >
                <SearchIcon size={18} />
              </button>
            </div>
            <div className="flex items-center gap-2 sm:gap-3">
              <Select
                className="min-w-0 flex-1 sm:w-auto sm:flex-none"
                aria-label="任务状态"
                value={enabledFilter}
                onChange={(event) => setEnabledFilter(event.target.value as '' | '1' | '0')}
              >
                <option value="">全部状态</option>
                <option value="1">已启用</option>
                <option value="0">已暂停</option>
              </Select>
              <Select
                className="min-w-0 flex-1 sm:w-auto sm:flex-none"
                aria-label="重复规则"
                value={ruleFilter}
                onChange={(event) => setRuleFilter(event.target.value as '' | RepeatType)}
              >
                <option value="">全部规则</option>
                <option value="daily">每天</option>
                <option value="weekly">每周</option>
                <option value="monthly">每月</option>
                <option value="once">仅一次</option>
                <option value="hourly">每 N 小时</option>
              </Select>
              <button
                type="button"
                className={`hidden md:ml-auto md:flex md:flex-none items-center gap-1.5 rounded-lg bg-primary px-4 text-sm font-medium text-white hover:bg-primary-600 active:bg-primary-700 dark:hover:bg-primary-500 ${CONTROL_H}`}
                onClick={() => openEditor()}
              >
                新建任务
              </button>
              <div className="relative sm:ml-auto md:hidden" data-task-menu>
                <button
                  type="button"
                  aria-label="更多操作"
                  aria-expanded={toolbarMenuOpen}
                  onClick={() => setToolbarMenuOpen(!toolbarMenuOpen)}
                  className={`flex ${CONTROL_ICON} flex-none items-center justify-center rounded-lg border border-neutral-200 bg-white text-neutral-500 hover:bg-neutral-100 hover:text-neutral-900 dark:border-neutral-700 dark:bg-neutral-950 dark:text-neutral-400 dark:hover:bg-neutral-800 dark:hover:text-neutral-100`}
                >
                  <ThreeDotsIcon size={18} />
                </button>
                {toolbarMenuOpen && (
                  <div className="absolute right-0 top-full z-10 mt-1.5 grid min-w-33 gap-0.5 rounded-lg border border-neutral-200 bg-white p-1 shadow-lg dark:border-neutral-700 dark:bg-neutral-900">
                    <button
                      type="button"
                      className="min-h-10 rounded-md px-3 py-2 text-left text-sm text-neutral-800 hover:bg-neutral-100 active:bg-neutral-100 dark:text-neutral-100 dark:hover:bg-neutral-800"
                      onClick={() => {
                        setToolbarMenuOpen(false);
                        openEditor();
                      }}
                    >
                      新建任务
                    </button>
                    <button
                      type="button"
                      className="min-h-10 rounded-md px-3 py-2 text-left text-sm text-neutral-800 hover:bg-neutral-100 active:bg-neutral-100 dark:text-neutral-100 dark:hover:bg-neutral-800"
                      onClick={() => {
                        setToolbarMenuOpen(false);
                        setSearchOpen(true);
                      }}
                    >
                      搜索
                    </button>
                  </div>
                )}
              </div>
            </div>
          </div>
          <div
            aria-hidden="true"
            className={`hidden border-b border-neutral-200 px-4 py-2 text-xs font-medium text-neutral-500 dark:border-neutral-800 dark:text-neutral-400 md:grid ${TASK_GRID_COLS}`}
          >
            <div className="md:pl-1">任务</div>
            <div>计划</div>
            <div>下一次</div>
            <div>上一次（结果）</div>
            <div className="text-right" aria-hidden="true" />
          </div>
          {tasksQuery.isLoading ? (
            <div className="p-8 text-center text-sm text-neutral-500 dark:text-neutral-400">
              加载中……
            </div>
          ) : tasks.length === 0 ? (
            <div className="p-8 text-center text-sm text-neutral-500 dark:text-neutral-400">
              {search || enabledFilter || ruleFilter
                ? '没有符合条件的任务'
                : '还没有定时任务，点击「新建任务」创建一个'}
            </div>
          ) : (
            tasks.map((task) => {
              // 上一次执行的结果视图每行只算一次（菱形形状/颜色/文案同源）。
              const last = lastResultView(task);
              // 非创建者（公共任务 / 管理员视角的他人任务）只读：隐藏编辑/删除/启停
              const canManage = task.is_owner !== false;
              return (
                <article
                  key={task.id}
                  onClick={task.last_task_id ? () => openTaskDetail(task.last_task_id) : undefined}
                  className={`grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-2 border-b border-neutral-200 p-4 last:border-b-0 dark:border-neutral-800 ${TASK_GRID_COLS} ${task.enabled ? '' : 'bg-neutral-50 dark:bg-neutral-800/40'} ${task.last_task_id ? 'cursor-pointer hover:bg-neutral-50 dark:hover:bg-neutral-800/60' : ''}`}
                >
                  <div className="col-start-1 row-start-1 min-w-0 md:pl-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <strong
                        className={`truncate text-sm ${task.enabled ? 'text-neutral-900 dark:text-neutral-50' : 'text-neutral-400 dark:text-neutral-500'}`}
                      >
                        {task.name}
                      </strong>
                      {task.is_public === 1 && (
                        <span className="rounded bg-primary-100 px-1.5 py-0.5 text-[10px] text-primary-700 dark:bg-primary-900 dark:text-primary-300">
                          公共
                        </span>
                      )}
                      {task.is_owner === false && (
                        <span className="rounded bg-neutral-100 px-1.5 py-0.5 text-[10px] text-neutral-500 dark:bg-neutral-800 dark:text-neutral-400">
                          他人任务
                        </span>
                      )}
                    </div>
                    <div
                      className={`mt-1 truncate text-xs ${task.enabled ? 'text-neutral-500 dark:text-neutral-400' : 'text-neutral-400 dark:text-neutral-500'}`}
                    >
                      {task.prompt}
                    </div>
                    <div className="mt-1 truncate text-[11px] text-neutral-400 dark:text-neutral-500">
                      {task.model_name ? `${task.model_vendor} / ${task.model_name}` : '模型已失效'}
                    </div>
                  </div>
                  <div className="col-start-1 row-start-2 flex items-center justify-between gap-2 text-xs md:contents">
                    <div className="min-w-0">
                      <div
                        className={`truncate text-xs ${task.enabled ? 'text-neutral-700 dark:text-neutral-300' : 'text-neutral-400 dark:text-neutral-500'}`}
                      >
                        {describeRule(task)}
                      </div>
                      <div
                        className={`mt-1 text-[11px] ${task.enabled ? 'text-neutral-500 dark:text-neutral-400' : 'text-neutral-400 dark:text-neutral-500'}`}
                      >
                        超时 {task.timeout_minutes} 分钟
                      </div>
                    </div>
                    <div className="min-w-0 text-xs">
                      {task.next_at ? (
                        <span className="inline-flex items-center gap-1.5">
                          <Diamond
                            solid={false}
                            color="text-red-500 dark:text-red-400"
                            title="等待调度"
                          />
                          <span
                            className={
                              task.enabled
                                ? 'text-neutral-700 dark:text-neutral-300'
                                : 'text-neutral-400 dark:text-neutral-500'
                            }
                          >
                            {formatSchedTime(task.next_at)}
                          </span>
                        </span>
                      ) : (
                        <span className="text-neutral-400 dark:text-neutral-500">
                          {isOnceFired(task) ? '已执行完' : task.enabled ? '—' : '已停用'}
                        </span>
                      )}
                    </div>
                    <div className="min-w-0 text-xs">
                      {task.last_at ? (
                        <>
                          <span className="inline-flex items-center gap-1.5">
                            <Diamond solid={last.solid} color={last.color} title={last.tip} />
                            <span className={`truncate ${last.color}`}>{last.text}</span>
                            {task.last_task_status && (
                              <span className="truncate text-neutral-400 dark:text-neutral-500">
                                {taskStatusName[
                                  task.last_task_status as keyof typeof taskStatusName
                                ] ?? task.last_task_status}
                              </span>
                            )}
                          </span>
                          <div className="mt-1 truncate font-mono text-[11px] text-neutral-400 dark:text-neutral-500">
                            {formatSchedTime(task.last_at)}
                          </div>
                        </>
                      ) : (
                        <span className="text-neutral-400 dark:text-neutral-500">从未执行</span>
                      )}
                    </div>
                  </div>
                  {/* 操作区独自消化点击：不让行级「查看关联任务」被切换开关/删除按钮误触。 */}
                  <div
                    className="col-start-2 row-start-1 flex items-center gap-2 self-start md:col-auto md:row-auto md:self-auto md:justify-self-end"
                    onClick={(event) => event.stopPropagation()}
                  >
                    {canManage ? (
                      <div className="relative md:hidden" data-task-menu>
                        <button
                          type="button"
                          className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded-lg border border-neutral-200 bg-white text-neutral-500 hover:bg-neutral-100 hover:text-neutral-900 dark:border-neutral-700 dark:bg-neutral-900 dark:text-neutral-400 dark:hover:bg-neutral-800 dark:hover:text-neutral-100`}
                          aria-label={`${task.name}更多操作`}
                          aria-expanded={openMenu === task.id}
                          onClick={() => setOpenMenu(openMenu === task.id ? null : task.id)}
                        >
                          <span
                            aria-hidden="true"
                            className="flex items-center justify-center gap-[3px]"
                          >
                            <span className="h-1 w-1 rounded-full bg-current" />
                            <span className="h-1 w-1 rounded-full bg-current" />
                            <span className="h-1 w-1 rounded-full bg-current" />
                          </span>
                        </button>
                        {openMenu === task.id && (
                          <div className="absolute right-0 top-full z-10 mt-1.5 grid min-w-33 gap-0.5 rounded-lg border border-neutral-200 bg-white p-1 shadow-lg dark:border-neutral-700 dark:bg-neutral-900">
                            <button
                              type="button"
                              disabled={isOnceFired(task)}
                              title={
                                isOnceFired(task) ? '一次性任务已触发过，不可再编辑' : undefined
                              }
                              className="min-h-10 rounded-md px-3 py-2 text-left text-sm text-neutral-800 hover:bg-neutral-100 active:bg-neutral-100 disabled:text-neutral-400 disabled:hover:bg-transparent dark:text-neutral-100 dark:hover:bg-neutral-800 dark:disabled:text-neutral-600"
                              onClick={() => {
                                setOpenMenu(null);
                                openEditor(task);
                              }}
                            >
                              编辑任务
                            </button>
                            <button
                              type="button"
                              className="min-h-10 rounded-md px-3 py-2 text-left text-sm text-neutral-800 hover:bg-neutral-100 active:bg-neutral-100 dark:text-neutral-100 dark:hover:bg-neutral-800"
                              onClick={() => {
                                setOpenMenu(null);
                                void removeTask(task);
                              }}
                            >
                              删除
                            </button>
                            <button
                              type="button"
                              disabled={isOnceFired(task)}
                              className="min-h-10 rounded-md px-3 py-2 text-left text-sm text-neutral-800 hover:bg-neutral-100 active:bg-neutral-100 disabled:text-neutral-400 disabled:hover:bg-transparent dark:text-neutral-100 dark:hover:bg-neutral-800 dark:disabled:text-neutral-600"
                              onClick={() => {
                                setOpenMenu(null);
                                toggleEnabled(task);
                              }}
                            >
                              {task.enabled ? '停用' : '启用'}
                            </button>
                          </div>
                        )}
                      </div>
                    ) : (
                      <span className="text-xs text-neutral-400 dark:text-neutral-500">只读</span>
                    )}
                    <div className="hidden items-center gap-2 md:flex">
                      {canManage ? (
                        <>
                          <button
                            type="button"
                            role="switch"
                            aria-checked={task.enabled === 1}
                            aria-label={`${task.name}${task.enabled ? '停用' : '启用'}`}
                            disabled={toggleMutation.isPending || isOnceFired(task)}
                            title={
                              isOnceFired(task)
                                ? '一次性任务已执行完，如需再跑请新建一条'
                                : undefined
                            }
                            className={`relative h-6 w-11 rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-60 ${task.enabled ? 'bg-primary' : 'bg-neutral-300 dark:bg-neutral-600'}`}
                            onClick={() => toggleEnabled(task)}
                          >
                            <span
                              className={`absolute left-0 top-0.5 h-5 w-5 rounded-full bg-white shadow transition-transform ${task.enabled ? 'translate-x-[22px]' : 'translate-x-0.5'}`}
                            />
                          </button>
                          <button
                            type="button"
                            className={`${CONTROL_H} whitespace-nowrap rounded-lg border border-neutral-200 px-3 text-sm text-neutral-700 hover:bg-neutral-100 dark:border-neutral-700 dark:text-neutral-200 dark:hover:bg-neutral-800`}
                            onClick={() => openEditor(task)}
                          >
                            编辑
                          </button>
                          <button
                            type="button"
                            className={`${CONTROL_H} whitespace-nowrap rounded-lg border border-neutral-200 px-3 text-sm text-neutral-700 hover:bg-neutral-100 dark:border-neutral-700 dark:text-neutral-200 dark:hover:bg-neutral-800`}
                            onClick={() => void removeTask(task)}
                          >
                            删除
                          </button>
                        </>
                      ) : (
                        <span className="text-xs text-neutral-400 dark:text-neutral-500">
                          他人任务 · 只读
                        </span>
                      )}
                    </div>
                  </div>
                </article>
              );
            })
          )}
        </section>
      ) : (
        <section
          className="rounded-xl border border-neutral-200 bg-white px-5 py-2 shadow-sm dark:border-neutral-800 dark:bg-neutral-900"
          aria-label="运行历史"
        >
          {execsQuery.isLoading ? (
            <div className="py-8 text-center text-sm text-neutral-500 dark:text-neutral-400">
              加载中……
            </div>
          ) : execs.length === 0 ? (
            <div className="py-8 text-center text-sm text-neutral-500 dark:text-neutral-400">
              暂无运行记录
            </div>
          ) : (
            execs.map((item) => (
              <div
                key={item.id}
                className="flex gap-3 border-b border-neutral-200 py-4 last:border-b-0 dark:border-neutral-800"
              >
                <span
                  className={`grid h-7 w-7 flex-none place-items-center rounded-full text-xs ${item.status === 'done' ? 'bg-primary-100 text-primary-700 dark:bg-primary-900 dark:text-primary-300' : item.status === 'running' ? 'bg-amber-50 text-amber-600 dark:bg-amber-950 dark:text-amber-400' : 'bg-neutral-100 text-neutral-500 dark:bg-neutral-800 dark:text-neutral-400'}`}
                >
                  {item.status === 'done' ? '✓' : item.status === 'running' ? '…' : '·'}
                </span>
                <div className="min-w-0 flex-1">
                  <div className="flex items-start justify-between gap-3">
                    <strong className="text-sm text-neutral-900 dark:text-neutral-50">
                      {item.schedule_name || '（任务已删除）'}
                    </strong>
                    <span className="flex-none rounded px-2 py-0.5 text-[11px] text-neutral-500 dark:text-neutral-400">
                      {item.status}
                    </span>
                  </div>
                  <div className="mt-1 text-xs text-neutral-500 dark:text-neutral-400">
                    {item.scheduled_at}
                  </div>
                  {(item.task_id || item.session_id) && (
                    <div className="mt-1 flex flex-wrap gap-x-3 text-xs text-neutral-400 dark:text-neutral-500">
                      {item.task_id && <span>任务 {item.task_id}</span>}
                      {item.session_id && <span>会话 {item.session_id}</span>}
                    </div>
                  )}
                </div>
              </div>
            ))
          )}
        </section>
      )}

      {editorMounted && (
        <div
          className={`fixed inset-0 z-40 flex justify-end bg-black/40 transition-opacity duration-200 motion-reduce:transition-none ${editorShown ? 'opacity-100' : 'opacity-0'}`}
          role="dialog"
          aria-modal="true"
          aria-label="任务编辑器"
          onClick={() => setEditorOpen(false)}
        >
          <div
            className={`flex h-full w-full flex-col bg-white shadow-xl transition-transform duration-200 ease-out motion-reduce:transition-none dark:bg-neutral-900 sm:max-w-2xl ${editorShown ? 'translate-x-0' : 'translate-x-full'}`}
            onClick={(event) => event.stopPropagation()}
          >
            <div className="flex items-center justify-between border-b border-neutral-200 px-5 py-4 dark:border-neutral-800">
              <h2 className="text-lg font-semibold text-neutral-900 dark:text-neutral-50">
                {editingId ? '编辑定时任务' : '新建定时任务'}
              </h2>
              <button
                type="button"
                onClick={() => setEditorOpen(false)}
                aria-label="关闭"
                className="px-2 text-2xl leading-none text-neutral-400 hover:text-neutral-900 dark:hover:text-neutral-100"
              >
                ×
              </button>
            </div>
            <div className="relative grid h-16 grid-cols-2 border-b border-neutral-200 bg-neutral-50 px-8 dark:border-neutral-800 dark:bg-neutral-950">
              <span className="absolute left-1/4 top-6 h-px w-1/2 bg-neutral-200 dark:bg-neutral-700" />
              {([1, 2] as const).map((item) => (
                <button
                  key={item}
                  type="button"
                  onClick={() => (item === 2 ? goNext() : setStep(1))}
                  aria-current={step === item ? 'step' : undefined}
                  className={`relative z-10 flex flex-col items-center gap-1 bg-neutral-50 pt-2 text-xs dark:bg-neutral-950 ${step >= item ? 'font-medium text-primary-700 dark:text-primary-400' : 'text-neutral-400'}`}
                >
                  <span
                    className={`grid h-5 w-5 place-items-center rounded-full text-[11px] ${step >= item ? 'bg-primary text-white' : 'bg-neutral-200 text-neutral-500 dark:bg-neutral-800'}`}
                  >
                    {item}
                  </span>
                  {item === 1 ? '任务描述' : '触发规则'}
                </button>
              ))}
            </div>
            <div className="flex h-full flex-col space-y-5 overflow-y-auto p-5">
              {step === 1 ? (
                <>
                  <div>
                    <label className={labelClass} htmlFor="task-name">
                      任务名称
                    </label>
                    <input
                      id="task-name"
                      className={fieldCls(errors.name)}
                      placeholder="例如：每日工作摘要"
                      maxLength={200}
                      value={form.name}
                      onChange={(event) => {
                        clearError('name');
                        setForm({ ...form, name: event.target.value });
                      }}
                    />
                    {errors.name && (
                      <p className="mt-1 text-xs text-red-600 dark:text-red-400">{errors.name}</p>
                    )}
                  </div>
                  <div
                    className={`flex min-h-56 flex-1 flex-col overflow-hidden rounded-xl border ${errors.prompt ? 'border-red-500 focus-within:border-red-500 dark:border-red-500 dark:focus-within:border-red-500' : 'border-neutral-200 focus-within:border-primary dark:border-neutral-700 dark:focus-within:border-primary'}`}
                  >
                    <div className="border-b border-neutral-200 bg-neutral-50 px-4 py-3 dark:border-neutral-700 dark:bg-neutral-950">
                      <strong className="block text-sm text-neutral-900 dark:text-neutral-50">
                        任务描述 / 提示词
                      </strong>
                      <span className="text-xs text-neutral-500 dark:text-neutral-400">
                        触发时，这段内容会作为消息发送给 Bot.any
                      </span>
                    </div>
                    <textarea
                      className="min-h-56 w-full flex-1 resize-none bg-white p-4 text-base leading-7 text-neutral-900 outline-none dark:bg-neutral-950 dark:text-neutral-100"
                      placeholder="描述希望 Bot.any 执行的任务……"
                      maxLength={10000}
                      value={form.prompt}
                      onChange={(event) => {
                        clearError('prompt');
                        setForm({ ...form, prompt: event.target.value });
                      }}
                    />
                    {errors.prompt && (
                      <p className="px-4 pb-2 text-xs text-red-600 dark:text-red-400">
                        {errors.prompt}
                      </p>
                    )}
                  </div>
                  <div className="grid gap-4 sm:grid-cols-2">
                    <div>
                      <span className={labelClass}>模型供应商 / 模型</span>
                      <ChatModelPicker
                        models={pickerModels}
                        selected={pickerModels.find((m) => m.id === form.modelId) ?? null}
                        onSelect={(m) => setForm({ ...form, modelId: m?.id ?? 0 })}
                        className="w-full"
                        triggerClassName="w-full justify-between"
                        temperature={form.temperature}
                        reasoning={form.reasoning}
                        defaults={paramDefaults}
                        onTemperatureChange={(v) => setForm({ ...form, temperature: v })}
                        onReasoningChange={(v) => setForm({ ...form, reasoning: v })}
                      />
                    </div>
                    <div>
                      <label className={labelClass} htmlFor="task-timeout">
                        任务超时（分钟）
                      </label>
                      <input
                        id="task-timeout"
                        className={fieldCls(errors.timeout)}
                        type="number"
                        min={1}
                        max={1440}
                        value={form.timeout}
                        onChange={(event) => {
                          clearError('timeout');
                          setForm({ ...form, timeout: event.target.value });
                        }}
                      />
                      {errors.timeout && (
                        <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                          {errors.timeout}
                        </p>
                      )}
                    </div>
                  </div>
                </>
              ) : (
                <>
                  <h3 className="font-medium text-neutral-900 dark:text-neutral-50">触发规则</h3>
                  <div className="rounded-xl border border-neutral-200 p-4 dark:border-neutral-700">
                    <div>
                      <Select
                        className={fieldClass}
                        aria-label="重复规则"
                        value={form.rule}
                        onChange={(event) =>
                          setForm({ ...form, rule: event.target.value as RepeatType })
                        }
                      >
                        <option value="hourly">每 N 小时</option>
                        <option value="daily">每天</option>
                        <option value="weekly">每周</option>
                        <option value="monthly">每月</option>
                        <option value="once">仅一次</option>
                      </Select>
                    </div>
                    {form.rule === 'hourly' && (
                      <div className="mt-3 flex flex-wrap items-center gap-2">
                        <span className="text-sm text-neutral-700 dark:text-neutral-300">每</span>
                        <input
                          className={`${CONTROL_H} w-20 flex-none rounded-lg border bg-white px-3 text-base text-neutral-900 outline-none focus:border-primary dark:bg-neutral-950 dark:text-neutral-100 ${errors.hourlyEvery ? 'border-red-500 dark:border-red-500' : 'border-neutral-200 dark:border-neutral-700'}`}
                          type="number"
                          min={1}
                          max={24}
                          value={form.hourlyEvery}
                          aria-label="间隔小时数"
                          onChange={(event) => {
                            clearError('hourlyEvery');
                            setForm({ ...form, hourlyEvery: event.target.value });
                          }}
                        />
                        <span className="text-sm text-neutral-700 dark:text-neutral-300">
                          小时执行。
                        </span>
                        <label className="flex min-h-10 items-center gap-2 whitespace-nowrap text-sm text-neutral-700 dark:text-neutral-300">
                          <input
                            type="checkbox"
                            className="accent-primary"
                            checked={runNow}
                            onChange={(event) => setRunNow(event.target.checked)}
                          />
                          保存后立即执行
                        </label>
                        {errors.hourlyEvery && (
                          <p className="w-full text-xs text-red-600 dark:text-red-400">
                            {errors.hourlyEvery}
                          </p>
                        )}
                      </div>
                    )}
                    {form.rule === 'monthly' && (
                      <div className="mt-3">
                        <div className="grid grid-cols-7 items-center justify-items-center gap-2">
                          {MONTH_DAYS.map((day) => (
                            <button
                              key={day}
                              type="button"
                              aria-pressed={form.monthDays[day - 1]}
                              aria-label={`${day} 号`}
                              onClick={() =>
                                setForm({
                                  ...form,
                                  monthDays: form.monthDays.map((d, i) => (i === day - 1 ? !d : d)),
                                })
                              }
                              className={`flex aspect-square w-full max-w-10 items-center justify-center rounded-full border text-sm leading-none ${form.monthDays[day - 1] ? 'border-primary bg-primary text-white' : 'border-neutral-200 bg-white text-neutral-500 dark:border-neutral-700 dark:bg-neutral-950 dark:text-neutral-400'}`}
                            >
                              {day}
                            </button>
                          ))}
                        </div>
                        {errors.monthDays && (
                          <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                            {errors.monthDays}
                          </p>
                        )}
                        <p className="mt-2 text-xs text-neutral-500 dark:text-neutral-400">
                          如果选择的日期在执行的月份没有，自动选取该月最后一天。
                        </p>
                      </div>
                    )}
                    {form.rule === 'weekly' && (
                      <>
                        <div className="mt-3 grid grid-cols-7 items-center justify-items-center gap-2">
                          {WEEKDAY_LABELS.map((day, index) => (
                            <button
                              key={day}
                              type="button"
                              aria-pressed={form.weekdays[index]}
                              aria-label={`周${day}`}
                              onClick={() =>
                                setForm({
                                  ...form,
                                  weekdays: form.weekdays.map((on, i) => (i === index ? !on : on)),
                                })
                              }
                              className={`flex aspect-square w-full max-w-10 items-center justify-center rounded-full border text-sm leading-none ${form.weekdays[index] ? 'border-primary bg-primary text-white' : 'border-neutral-200 bg-white text-neutral-500 dark:border-neutral-700 dark:bg-neutral-950 dark:text-neutral-400'}`}
                            >
                              {day}
                            </button>
                          ))}
                        </div>
                        {errors.weekdays && (
                          <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                            {errors.weekdays}
                          </p>
                        )}
                      </>
                    )}
                    {form.rule === 'once' && (
                      <div className="mt-3">
                        <input
                          className={fieldCls(errors.onceAt)}
                          type="datetime-local"
                          aria-label="执行时间"
                          value={form.onceAt}
                          onChange={(event) => {
                            clearError('onceAt');
                            setForm({ ...form, onceAt: event.target.value });
                          }}
                        />
                        {errors.onceAt && (
                          <p className="mt-1 text-xs text-red-600 dark:text-red-400">
                            {errors.onceAt}
                          </p>
                        )}
                      </div>
                    )}
                    {form.rule !== 'hourly' && form.rule !== 'once' && (
                      <div className="mt-3">
                        <input
                          className={fieldClass}
                          type="time"
                          aria-label="固定执行时间"
                          value={form.timeOfDay}
                          onChange={(event) => setForm({ ...form, timeOfDay: event.target.value })}
                        />
                      </div>
                    )}
                  </div>
                  {/* 可见性：默认私有仅创建者可见；公共任务所有人可见且通知发全体 */}
                  <label className="flex items-start gap-2 text-sm text-neutral-700 dark:text-neutral-300">
                    <input
                      type="checkbox"
                      className="mt-1 accent-primary"
                      checked={form.isPublic}
                      onChange={(event) => setForm({ ...form, isPublic: event.target.checked })}
                    />
                    <span>公共任务（所有人可见，完成通知发给所有人）</span>
                  </label>
                </>
              )}
            </div>
            <div className="flex flex-none justify-end gap-2 border-t border-neutral-200 p-4 dark:border-neutral-800">
              <Button
                variant="outline"
                className="flex-1 sm:flex-none"
                onClick={() => setEditorOpen(false)}
              >
                取消
              </Button>
              {step === 2 && (
                <Button
                  variant="outline"
                  className="flex-1 sm:flex-none"
                  onClick={() => setStep(1)}
                >
                  上一步
                </Button>
              )}
              <Button
                className="flex-1 bg-primary text-white hover:bg-primary-600 sm:flex-none"
                disabled={saving}
                onClick={() => (step === 1 ? goNext() : void saveTask())}
              >
                {step === 1 ? '下一步' : saving ? '保存中……' : '保存任务'}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

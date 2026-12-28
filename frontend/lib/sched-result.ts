/**
 * 定时任务结果色（tasks.result_class）的文案与配色——全仓唯一来源。
 * 四处消费方（任务列表菱形、任务详情、定时任务设置页、通知中心）只 import 本表，禁止各自再写映射。
 * 色系基准 = 任务系统菜单指示色：绿=green 家族（green-500 填充 / green-600 文本）、
 * 红=red 家族（red-500 / red-600）、黄统一 amber 家族（amber-500 / amber-600）；禁止 emerald。
 * 空串 = 未走到通知步骤（漏报信号），统一文案「未通知」+ 红色；sched-red 与空串同色，仅文案不同。
 */
export const SCHED_RESULT = {
  'sched-green': {
    text: '正常',
    fill: 'bg-green-500 dark:bg-green-400',
    textCls: 'text-green-600 dark:text-green-400',
  },
  'sched-yellow': {
    text: '需关注',
    fill: 'bg-amber-500 dark:bg-amber-400',
    textCls: 'text-amber-600 dark:text-amber-400',
  },
  'sched-red': {
    text: '异常',
    fill: 'bg-red-500 dark:bg-red-400',
    textCls: 'text-red-600 dark:text-red-400',
  },
} as const;

export type SchedResultView = {
  text: string;
  /** 实心填充类（菱形/圆点用）。 */
  fill: string;
  /** 文字色类。 */
  textCls: string;
};

/** 空串兜底：文案「未通知」，颜色与 sched-red 相同。 */
export const SCHED_RESULT_EMPTY: SchedResultView = {
  text: '未通知',
  fill: SCHED_RESULT['sched-red'].fill,
  textCls: SCHED_RESULT['sched-red'].textCls,
};

/** result_class → 结果视图；未知值与空串一律按「未通知」红处理。 */
export const schedResult = (cls: string): SchedResultView =>
  (SCHED_RESULT as Record<string, SchedResultView>)[cls] ?? SCHED_RESULT_EMPTY;

// 推理档位的中文文案：会话参数面板、设置页与消息气泡共用同一张表，
// 避免同一档位在不同位置出现不同叫法。键与模型方言配置里的 reasoning 取值一致。
export type ReasoningKey = 'none' | 'low' | 'medium' | 'high' | 'xhigh';

export const REASONING_LABELS: Record<ReasoningKey, string> = {
  none: '无',
  low: '低',
  medium: '中',
  high: '高',
  xhigh: '超高',
};

/** 面板控件的档位选项，顺序即展示顺序。 */
export const REASONING_OPTIONS: { value: ReasoningKey; label: string }[] = (
  Object.keys(REASONING_LABELS) as ReasoningKey[]
).map((value) => ({ value, label: REASONING_LABELS[value] }));

/** 档位中文名；表外取值原样显示，不吞掉方言将来可能新增的档位。 */
export function reasoningLabel(v: string): string {
  const label = (REASONING_LABELS as Record<string, string | undefined>)[v];
  return label ?? v;
}

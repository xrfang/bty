// 模型参数面板：温度滑条 + 推理强度按钮组 + 折叠头。
// 从 chat composer 的 ModelPicker footer 抽出，供 composer 与定时任务弹窗共用，
// 保证两处参数区 100% 一致。受控组件：值与变更回调由调用方持有。
import { useState } from 'react';
import { REASONING_OPTIONS, type ReasoningKey } from '@/lib/reasoning-labels';

export type ReasoningValue = ReasoningKey;

interface ModelParamsPanelProps {
  temperature: number;
  reasoning: ReasoningValue;
  /** 全局默认值：偏离时显示琥珀点；缺省时不显示偏离点 */
  defaults?: { temperature: number; reasoning: ReasoningValue };
  onTemperatureChange: (v: number) => void;
  onReasoningChange: (v: ReasoningValue) => void;
}

export function ModelParamsPanel({
  temperature,
  reasoning,
  defaults,
  onTemperatureChange,
  onReasoningChange,
}: ModelParamsPanelProps) {
  const [expanded, setExpanded] = useState(false);
  const tempOverridden = defaults ? temperature !== defaults.temperature : false;
  const reasoningOverridden = defaults ? reasoning !== defaults.reasoning : false;

  return (
    <div className="border-t border-neutral-200 px-3 py-2 dark:border-neutral-700">
      <button
        type="button"
        onClick={() => setExpanded((v) => !v)}
        className="w-full flex items-center gap-1.5 text-xs font-medium text-neutral-600 hover:text-neutral-900 py-1 dark:text-neutral-300 dark:hover:text-white"
        aria-expanded={expanded}
      >
        <svg
          className={`h-3 w-3 shrink-0 text-neutral-400 transition-transform duration-150 ${expanded ? 'rotate-90' : ''}`}
          viewBox="0 0 12 12"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d="M4 2.5 L8 6 L4 9.5" />
        </svg>
        <span>参数</span>
      </button>
      {expanded && (
        <div className="mt-1 space-y-2">
          <div>
            <div className="flex items-center justify-between mb-0.5">
              <span className="text-xs text-neutral-600 dark:text-neutral-300">
                温度
                {tempOverridden && (
                  <span
                    className="ml-1 inline-block h-1.5 w-1.5 rounded-full bg-amber-500 align-middle"
                    title="已偏离全局默认"
                  />
                )}
              </span>
              <span className="text-xs font-mono text-primary-600 dark:text-primary-400">
                {temperature.toFixed(1)}
              </span>
            </div>
            <input
              type="range"
              min={0}
              max={2}
              step={0.1}
              value={temperature}
              onChange={(e) => onTemperatureChange(parseFloat(e.target.value))}
              aria-label="温度"
              className="w-full h-2 cursor-pointer accent-primary-600"
            />
          </div>
          <div>
            <div className="text-xs text-neutral-600 mb-1 dark:text-neutral-300">
              推理强度
              {reasoningOverridden && (
                <span
                  className="ml-1 inline-block h-1.5 w-1.5 rounded-full bg-amber-500 align-middle"
                  title="已偏离全局默认"
                />
              )}
            </div>
            <div className="flex overflow-hidden rounded-md border border-neutral-200 dark:border-neutral-700">
              {REASONING_OPTIONS.map(({ value: val, label }) => (
                <button
                  key={val}
                  type="button"
                  onClick={() => onReasoningChange(val)}
                  aria-pressed={reasoning === val}
                  className={`flex-1 min-h-[28px] text-xs transition-colors ${
                    reasoning === val
                      ? 'bg-primary-600 text-white'
                      : 'bg-white text-neutral-600 hover:bg-neutral-100 dark:bg-neutral-800 dark:text-neutral-300 dark:hover:bg-neutral-700'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

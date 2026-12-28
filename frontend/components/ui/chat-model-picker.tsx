// 聊天风格模型选择器（含参数区）：ModelPicker + ModelParamsPanel footer 的组合，
// chat composer 与定时任务弹窗共用，保证模型选择与参数区两处 100% 一致。

import { ModelParamsPanel, type ReasoningValue } from '@/components/ui/model-params-panel';
import { ModelPicker, type PickerModel } from '@/components/ui/model-picker';

interface ChatModelPickerProps {
  models: PickerModel[];
  selected: { vendor: string; name: string } | null;
  onSelect: (model: PickerModel | null) => void;
  disabled?: boolean;
  /** 下拉展开方向：不传 = 自动判断 */
  direction?: 'up' | 'down';
  className?: string;
  /** 挂在触发按钮上的额外 class（用于对齐表单控件高度） */
  triggerClassName?: string;
  // 参数区（受控）
  temperature: number;
  reasoning: ReasoningValue;
  /** 全局默认值：偏离时显示琥珀点；缺省时不显示偏离点 */
  defaults?: { temperature: number; reasoning: ReasoningValue };
  onTemperatureChange: (v: number) => void;
  onReasoningChange: (v: ReasoningValue) => void;
}

export function ChatModelPicker({
  models,
  selected,
  onSelect,
  disabled,
  direction,
  className,
  triggerClassName,
  temperature,
  reasoning,
  defaults,
  onTemperatureChange,
  onReasoningChange,
}: ChatModelPickerProps) {
  return (
    <ModelPicker
      models={models}
      selected={selected}
      onSelect={onSelect}
      disabled={disabled}
      placeholder="选择模型"
      direction={direction}
      className={className}
      triggerClassName={triggerClassName}
      footer={
        <ModelParamsPanel
          temperature={temperature}
          reasoning={reasoning}
          defaults={defaults}
          onTemperatureChange={onTemperatureChange}
          onReasoningChange={onReasoningChange}
        />
      }
    />
  );
}

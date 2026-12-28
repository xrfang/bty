import type { ReactNode } from 'react';
import { BrainIcon, ImageIcon } from '@/components/icons';

/**
 * 模型能力相关的颜色常量。
 *
 * 与 settings/model-view 已有的视觉规则保持一致：
 *   - 推理（reasoning / thinking）：粉色
 *   - 多模态（multimodal / image）：蓝色
 *   - 不支持：灰色（保留备用，目前 chat/composer 用 B 方案，灰色不进画面）
 *
 * 任何新增的能力徽章引用都必须用这三者之一，保持全站视觉一致。
 */
const REASONING_COLOR = 'text-pink-600 dark:text-pink-500';
const MULTIMODAL_COLOR = 'text-blue-500 dark:text-blue-400';
const UNSUPPORTED_COLOR = 'text-neutral-400 dark:text-neutral-500';

/** 能力种类。注意命名与后端字段语义对应：reasoning ↔ Model.thinking，multimodal ↔ Model.image。 */
type CapabilityKind = 'reasoning' | 'multimodal';

interface CapabilityBadgeProps {
  kind: CapabilityKind;
  /** true 表示该模型具备此能力。调用方已自行做完 `=== '1'` 之类的判定。 */
  supported: boolean;
  /** hover 提示文本（可选）。为兼容 SVG 不接 `title` 属性的限制，组件内部用 `<span title>` 包裹。 */
  title?: string;
  /** 图标尺寸（默认 14）。chat 下拉常用 12。 */
  size?: number;
  /**
   * 默认 false —— 不支持时也渲染灰色徽章（与 settings/model-view 一致）。
   * 设为 true 时，不支持直接返回 null（用于 chat/composer 下拉之类的"按能力筛选"场景）。
   */
  hideIfUnsupported?: boolean;
  /** 追加类名，会与默认配色合并。例：`'flex-shrink-0'`。 */
  className?: string;
}

/**
 * 模型能力徽章（推理 / 多模态）。
 *
 * 设计取舍：
 *   - 颜色统一走上方三个常量，禁止在调用点硬编码。
 *   - `title` 通过 `<span title>` 承载；icon 直接接 `className` 即可，调用方无需重复 span 包裹。
 *   - 两种渲染模式由 `hideIfUnsupported` 控制，对应 settings 和 chat 两种不同的视觉规则。
 */
export function CapabilityBadge({
  kind,
  supported,
  title,
  size = 14,
  hideIfUnsupported = false,
  className,
}: CapabilityBadgeProps): ReactNode {
  if (hideIfUnsupported && !supported) return null;
  const color = supported
    ? kind === 'reasoning'
      ? REASONING_COLOR
      : MULTIMODAL_COLOR
    : UNSUPPORTED_COLOR;
  const Icon = kind === 'reasoning' ? BrainIcon : ImageIcon;
  const icon = <Icon size={size} className={className ? `${color} ${className}` : color} />;
  return title ? <span title={title}>{icon}</span> : icon;
}

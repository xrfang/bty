import { type ReactNode, useRef, useState } from 'react';
import { ChevronDownIcon, ClockIcon, CoinIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { PersonalMark } from '@/components/ui/personal-mark';
import { useClickOutside } from '@/hooks/use-click-outside';
import { CapabilityBadge } from '@/lib/model-capabilities';

/**
 * 模型选择器的菜单项形状。聊天页的 ModelOption 与定时任务页由
 * Vendor/Model 映射出的对象都满足该结构，调用方负责映射。
 */
export interface PickerModel {
  /** 模型 ID（models.id）；聊天页的 ModelOption 不带 id，定时任务页映射时补上 */
  id?: number;
  vendor: string;
  name: string;
  charge_by: 'token' | 'quota';
  image: string;
  thinking: string;
  context_size: string;
  /** 归属：global = 全局配置，personal = 当前用户私有 */
  owner: 'global' | 'personal';
}

/**
 * 计费方式图标。颜色与 settings/vendor-view.tsx 已建立的规则保持一致：
 *   - token  → CoinIcon + text-amber-500
 *   - quota  → ClockIcon + text-primary-600 / dark:text-primary-400
 */
function ChargeByBadge({ charge_by, size = 12 }: { charge_by: 'token' | 'quota'; size?: number }) {
  if (charge_by === 'token') {
    return (
      <span title="按词元计费">
        <CoinIcon size={size} className="text-amber-500" />
      </span>
    );
  }
  return (
    <span title="时段固定额度">
      <ClockIcon size={size} className="text-primary-600 dark:text-primary-400" />
    </span>
  );
}

function ModelBadges({ m }: { m: PickerModel }) {
  return (
    <span
      className="inline-flex items-center gap-1 shrink-0"
      title={[
        m.thinking === '1' && '支持推理',
        m.image === '1' && '支持图片输入(多模态)',
        m.context_size !== '0' && `上下文 ${m.context_size} 词元`,
        m.charge_by === 'token' && '按词元计费',
        m.charge_by === 'quota' && '时段固定额度',
      ]
        .filter(Boolean)
        .join('、')}
    >
      {m.thinking === '1' && <CapabilityBadge kind="reasoning" supported={true} size={12} />}
      {m.image === '1' && <CapabilityBadge kind="multimodal" supported={true} size={12} />}
      <ChargeByBadge charge_by={m.charge_by} />
    </span>
  );
}

interface ModelPickerProps {
  models: PickerModel[];
  /** 当前选中；null 表示使用默认供应商/模型 */
  selected: { vendor: string; name: string } | null;
  onSelect: (model: PickerModel | null) => void;
  disabled?: boolean;
  /** selected 为 null 时触发按钮上的文案 */
  placeholder?: string;
  /** 是否提供「默认供应商 / 默认模型」选项（选中后 onSelect(null)） */
  allowDefault?: boolean;
  /** 下拉展开方向：不传 = 根据按钮在视口中的位置自动选择（下方空间不足时向上） */
  direction?: 'up' | 'down';
  /** 挂在包裹容器上的额外 class */
  className?: string;
  /** 挂在触发按钮上的额外 class */
  triggerClassName?: string;
  /** 渲染在菜单底部的附加内容（如聊天页的「参数」区） */
  footer?: ReactNode;
}

/**
 * 聊天风格的模型选择下拉：触发按钮（模型名 + 能力徽章）+ 绝对定位菜单
 * （vendor/name + PersonalMark + 能力徽章），点击外部自动关闭。
 * 聊天页与定时任务弹窗共用；聊天专属的「参数」区不在此组件内。
 */
export function ModelPicker({
  models,
  selected,
  onSelect,
  disabled,
  placeholder = '请选择模型',
  allowDefault = false,
  direction,
  className,
  triggerClassName,
  footer,
}: ModelPickerProps) {
  const [open, setOpen] = useState(false);
  // 展开方向：显式指定优先；未指定时在打开瞬间按视口剩余空间自动判断
  const [autoDir, setAutoDir] = useState<'up' | 'down'>('down');
  const wrapperRef = useRef<HTMLDivElement>(null);
  useClickOutside(wrapperRef, () => setOpen(false), open);

  const effectiveDir = direction ?? (open ? autoDir : 'down');
  const toggle = () => {
    if (!open && wrapperRef.current && direction == null) {
      const rect = wrapperRef.current.getBoundingClientRect();
      // 菜单最大高度 26rem + 上下留 8px 间距
      const need = 26 * 16 + 8;
      const below = window.innerHeight - rect.bottom;
      const above = rect.top;
      setAutoDir(below >= need ? 'down' : above > below ? 'up' : 'down');
    }
    setOpen(!open);
  };

  const selectedOption: PickerModel | null = selected
    ? (models.find((m) => m.vendor === selected.vendor && m.name === selected.name) ?? null)
    : null;

  const menuPositionClass =
    effectiveDir === 'up' ? 'absolute left-0 bottom-full mb-1' : 'absolute left-0 top-full mt-1';

  return (
    <div ref={wrapperRef} className={`relative min-w-0 ${className ?? ''}`}>
      <Button
        variant="outline"
        size="sm"
        onClick={toggle}
        disabled={disabled}
        title="选择模型"
        className={`flex items-center gap-1.5 min-w-0 max-w-[10rem] sm:max-w-[24rem] ${triggerClassName ?? ''}`}
      >
        {selectedOption?.owner === 'personal' && <PersonalMark />}
        <span
          className="truncate min-w-0"
          title={selected ? `${selected.vendor} / ${selected.name}` : undefined}
        >
          {selected ? `${selected.vendor} / ${selected.name}` : placeholder}
        </span>
        {selectedOption && <ModelBadges m={selectedOption} />}
        <ChevronDownIcon size={14} />
      </Button>
      {open && (
        <div
          className={`${menuPositionClass} w-80 max-w-[calc(100vw-2rem)] bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-50 max-h-[26rem] overflow-y-auto`}
        >
          {allowDefault && (
            <button
              type="button"
              onClick={() => {
                onSelect(null);
                setOpen(false);
              }}
              className={`w-full px-3 py-2 text-sm flex items-center gap-2 ${
                !selected
                  ? 'bg-primary/10 text-primary-600 dark:text-primary-400'
                  : 'hover:bg-neutral-100 dark:hover:bg-neutral-700'
              }`}
            >
              <span className="truncate flex-1 text-left text-neutral-500 dark:text-neutral-400">
                {placeholder}
              </span>
            </button>
          )}
          {models.map((m) => (
            <button
              type="button"
              key={`${m.vendor}/${m.name}`}
              onClick={() => {
                onSelect(m);
                setOpen(false);
              }}
              title={`${m.vendor} / ${m.name}${m.context_size !== '0' ? ` · 上下文 ${m.context_size} 词元` : ''}`}
              className={`w-full px-3 py-2 text-sm flex items-center gap-2 ${
                selected?.vendor === m.vendor && selected?.name === m.name
                  ? 'bg-primary/10 text-primary-600 dark:text-primary-400'
                  : 'hover:bg-neutral-100 dark:hover:bg-neutral-700'
              }`}
            >
              {m.owner === 'personal' && <PersonalMark />}
              <span className="truncate flex-1 text-left">
                {m.vendor} / {m.name}
              </span>
              <ModelBadges m={m} />
            </button>
          ))}
          {footer}
        </div>
      )}
    </div>
  );
}

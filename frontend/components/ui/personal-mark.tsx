import { PersonFillIcon } from '@/components/icons';

/** 个人配置标记：全局配置不加标记，只标出属于当前用户自己的供应商/模型。 */
export function PersonalMark({ size = 12 }: { size?: number }) {
  return (
    <span
      title="个人配置（仅自己可见）"
      className="shrink-0 inline-flex items-center text-emerald-600 dark:text-emerald-400"
    >
      <PersonFillIcon size={size} />
    </span>
  );
}

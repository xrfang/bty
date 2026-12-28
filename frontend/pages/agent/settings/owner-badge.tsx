import { PersonalMark } from '@/components/ui/personal-mark';

/** 归属判定：owner_uid=0 为全局配置（管理员维护），其余为创建者私有的个人配置。 */
export function isGlobalOwned(ownerUid?: number): boolean {
  return Number(ownerUid ?? 0) === 0;
}

/** 归属徽标：全局配置用中性文字徽标，个人配置用与输入框一致的绿色人像图标。 */
export function OwnerBadge({ ownerUid }: { ownerUid?: number }) {
  if (!isGlobalOwned(ownerUid)) return <PersonalMark />;
  return (
    <span
      title="全局配置（仅管理员可修改）"
      className="inline-flex items-center rounded px-1.5 text-[10px] leading-4 font-medium bg-neutral-100 text-neutral-500 dark:bg-neutral-800 dark:text-neutral-400"
    >
      全局
    </span>
  );
}

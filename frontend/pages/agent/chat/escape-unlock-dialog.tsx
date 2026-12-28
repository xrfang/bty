import { useEffect, useState } from 'react';
import { CloseIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { useEnter } from '@/hooks/use-enter';
import { useEscape } from '@/hooks/use-escape';

interface EscapeUnlockDialogProps {
  open: boolean;
  /** dontAsk：勾选了「下次不提示」，由调用方落 localStorage */
  onConfirm: (dontAsk: boolean) => void;
  onCancel: () => void;
}

/** 首次开锁前的说明弹窗：只在用户未勾选「下次不提示」时出现 */
export function EscapeUnlockDialog({ open, onConfirm, onCancel }: EscapeUnlockDialogProps) {
  const [dontAsk, setDontAsk] = useState(false);
  // 每次打开都回到未勾选，避免上一次的选择残留
  useEffect(() => {
    if (open) setDontAsk(false);
  }, [open]);
  useEscape(onCancel, open);
  useEnter(() => onConfirm(dontAsk), open);
  if (!open) return null;
  return (
    <div
      className="fixed inset-0 z-[60] bg-black/50 flex items-center justify-center p-4"
      onClick={(e) => {
        e.stopPropagation();
        onCancel();
      }}
    >
      <div
        className="bg-white dark:bg-neutral-900 rounded-2xl shadow-2xl w-full max-w-md flex flex-col"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-5 py-3 border-b border-neutral-200 dark:border-neutral-700 flex items-center justify-between">
          <h3 className="font-semibold">开启沙箱越狱锁</h3>
          <Button variant="ghost" size="sm" onClick={onCancel} aria-label="关闭">
            <CloseIcon size={16} />
          </Button>
        </div>
        <div className="p-5 text-sm text-neutral-700 dark:text-neutral-300 space-y-3">
          <p>开锁后 LLM 可通过 ssh 以宿主用户身份执行命令。</p>
          <p>关锁随时可点，钥匙立即清除。</p>
        </div>
        <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-700 flex items-center justify-between">
          <label className="flex items-center gap-2 cursor-pointer select-none text-sm text-neutral-700 dark:text-neutral-300">
            <input
              type="checkbox"
              checked={dontAsk}
              onChange={(e) => setDontAsk(e.target.checked)}
            />
            <span>下次不提示</span>
          </label>
          <div className="flex justify-end gap-2">
            <Button variant="outline" onClick={onCancel}>
              取消
            </Button>
            <Button onClick={() => onConfirm(dontAsk)}>开锁</Button>
          </div>
        </div>
      </div>
    </div>
  );
}

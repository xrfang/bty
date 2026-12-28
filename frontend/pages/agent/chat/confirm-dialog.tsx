import { CloseIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { useEnter } from '@/hooks/use-enter';
import { useEscape } from '@/hooks/use-escape';

interface ConfirmDialogProps {
  open: boolean;
  title?: string;
  message: string;
  confirmText?: string;
  /** 传 null 时只保留「确定」（提示模式） */
  cancelText?: string | null;
  destructive?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}

export function ConfirmDialog({
  open,
  title = '确认',
  message,
  confirmText = '确定',
  cancelText = '取消',
  destructive = false,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  useEscape(onCancel, open);
  useEnter(onConfirm, open);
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
          <h3 className="font-semibold">{title}</h3>
          <Button variant="ghost" size="sm" onClick={onCancel} aria-label="关闭">
            <CloseIcon size={16} />
          </Button>
        </div>
        <div className="p-5 text-sm text-neutral-700 dark:text-neutral-300 whitespace-pre-line">
          {message}
        </div>
        <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-700 flex justify-end gap-2">
          {cancelText !== null && (
            <Button variant="outline" onClick={onCancel}>
              {cancelText}
            </Button>
          )}
          <Button variant={destructive ? 'destructive' : 'default'} onClick={onConfirm}>
            {confirmText}
          </Button>
        </div>
      </div>
    </div>
  );
}

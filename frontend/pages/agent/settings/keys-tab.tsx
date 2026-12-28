import { useEffect, useState } from 'react';
import { PenIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import { useModalFocus } from '@/hooks/use-modal-focus';
import { listConfigKeys, setConfigKey, type ToolKey } from '@/lib/api';
import { FormLabel } from '@/pages/agent/settings/form-label';

// ============ 列表行 ============

function KeyRow({ item, onEdit }: { item: ToolKey; onEdit: () => void }) {
  const configured = item.configured;
  // 已配置项直接展示（redacted 项后端返回脱敏预览），未配置项显示 —
  const display = configured ? item.val : '—';

  return (
    <div
      className={`rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-4 sm:p-5 ${
        item.disabled ? 'opacity-50' : ''
      }`}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex-1 min-w-0">
          <div className="flex items-center gap-2 flex-wrap">
            <code className="font-mono text-sm font-medium">{item.key}</code>
            {item.disabled && (
              <span className="inline-flex items-center text-xs text-red-600 dark:text-red-400">
                已禁用
              </span>
            )}
            {configured ? (
              <span className="inline-flex items-center text-xs text-green-600 dark:text-green-400">
                已配置
              </span>
            ) : (
              <span className="inline-flex items-center text-xs text-neutral-400">未配置</span>
            )}
          </div>
          <p className="text-sm text-neutral-500 mt-1">{item.usage}</p>
          <div
            className="mt-2 font-mono text-sm text-neutral-700 dark:text-neutral-300 truncate"
            title={!item.redacted ? item.val : ''}
          >
            {display}
          </div>
        </div>
        <div className="flex items-center flex-shrink-0">
          <button
            type="button"
            onClick={onEdit}
            title="编辑"
            className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded text-neutral-500 hover:text-blue-600 hover:bg-blue-50 dark:hover:bg-blue-950/40 dark:hover:text-blue-400 transition-colors`}
          >
            <PenIcon size={16} />
          </button>
        </div>
      </div>
    </div>
  );
}

// ============ 编辑 modal ============

function KeyEditModal({
  item,
  onSave,
  onClose,
}: {
  item: ToolKey;
  onSave: (next: ToolKey) => void;
  onClose: () => void;
}) {
  const [val, setVal] = useState(item.redacted ? '' : item.val);
  const { modalRef } = useModalFocus();
  const [disabled, setDisabled] = useState(item.disabled);
  useEscape(onClose);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    // 脱敏项输入为空 = 不修改（后端保留原值）；明文项输入为空 = 清空/停用
    onSave({ ...item, val: val.trim(), disabled });
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        ref={modalRef}
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">编辑配置</h3>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <FormLabel>键名</FormLabel>
            <code className="block px-3 py-2 font-mono text-sm rounded border border-neutral-300 dark:border-neutral-700 bg-neutral-50 dark:bg-neutral-900 truncate">
              {item.key}
            </code>
          </div>
          <div>
            <FormLabel>用途</FormLabel>
            <p className="text-sm text-neutral-600 dark:text-neutral-400">{item.usage}</p>
          </div>
          <div>
            <FormLabel htmlFor="key-edit-val">键值</FormLabel>
            {item.is_multi ? (
              <textarea
                id="key-edit-val"
                value={val}
                onChange={(e) => setVal(e.target.value)}
                placeholder="每行一条；# 在行首或仅前导空白时为注释"
                rows={5}
                spellCheck={false}
                className="flex w-full rounded-md border border-neutral-200 bg-transparent px-3 py-2 text-base shadow-sm transition-colors placeholder:text-neutral-500 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 disabled:cursor-not-allowed disabled:opacity-50 md:text-sm dark:border-neutral-800 dark:placeholder:text-neutral-400 dark:focus-visible:ring-neutral-300 font-mono resize-none"
              />
            ) : (
              <Input
                id="key-edit-val"
                type="text"
                value={val}
                onChange={(e) => setVal(e.target.value)}
                placeholder={
                  item.redacted
                    ? item.configured
                      ? `当前：${item.val}（留空表示不修改）`
                      : '输入键值'
                    : item.val
                      ? '输入新值以替换'
                      : '输入键值'
                }
              />
            )}
            {item.redacted && (
              <p className="mt-1 text-xs text-neutral-500 dark:text-neutral-400">
                此配置为脱敏显示：仅本次输入可见，保存后不再显示
              </p>
            )}
          </div>
          <div>
            <label className="flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={disabled}
                onChange={(e) => setDisabled(e.target.checked)}
                className="h-4 w-4 accent-red-600"
              />
              <span className="text-sm">禁用此配置</span>
            </label>
            <p className="mt-1 text-xs text-neutral-500 dark:text-neutral-400">
              禁用后工具将提取不到该配置的值
            </p>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="outline" onClick={onClose}>
              取消
            </Button>
            <Button type="submit">保存</Button>
          </div>
        </form>
      </div>
    </div>
  );
}

// ============ 主组件 ============

export function KeysTab() {
  const [keys, setKeys] = useState<ToolKey[]>([]);
  const [editing, setEditing] = useState<ToolKey | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    listConfigKeys()
      .then((list) => {
        if (cancelled) return;
        setKeys(list);
      })
      .catch((err: any) => {
        if (cancelled) return;
        setLoadError(err?.mesg || '加载失败');
      })
      .finally(() => {
        if (!cancelled) setLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const handleSave = (updated: ToolKey) => {
    setConfigKey(updated.key, updated.val, updated.disabled)
      .then((saved) => {
        setKeys((prev) => prev.map((k) => (k.key === saved.key ? saved : k)));
        setEditing(null);
        showToast('已保存', 'success');
      })
      .catch((err: any) => {
        showToast(err?.mesg || '保存失败', 'error');
      });
  };

  if (!loaded) {
    return (
      <div className="max-w-3xl">
        <div className="mb-5">
          <h2 className="text-base sm:text-lg font-semibold mb-1">工具配置</h2>
          <p className="text-sm text-neutral-600 dark:text-neutral-400">
            工具仅在正确且完整配置后才会启用
          </p>
        </div>
        {loadError ? (
          <div className="py-8 text-center text-sm text-red-500 border-2 border-dashed border-red-200 dark:border-red-900 rounded-lg">
            {loadError}
          </div>
        ) : (
          <div className="py-8 text-center text-sm text-neutral-400">加载中…</div>
        )}
      </div>
    );
  }

  return (
    <div className="max-w-3xl">
      <div className="mb-5">
        <h2 className="text-base sm:text-lg font-semibold mb-1">工具配置</h2>
        <p className="text-sm text-neutral-600 dark:text-neutral-400">
          工具仅在正确且完整配置后才会启用
        </p>
      </div>

      <div className="space-y-3">
        {keys.length === 0 ? (
          <div className="py-8 text-center text-sm text-neutral-400 border-2 border-dashed border-neutral-200 dark:border-neutral-700 rounded-lg">
            暂无已注册的工具配置
          </div>
        ) : (
          keys.map((k) => <KeyRow key={k.key} item={k} onEdit={() => setEditing(k)} />)
        )}
      </div>

      {editing && (
        <KeyEditModal item={editing} onSave={handleSave} onClose={() => setEditing(null)} />
      )}
    </div>
  );
}

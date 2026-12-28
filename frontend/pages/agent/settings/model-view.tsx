import { useEffect, useRef, useState } from 'react';
import { ThreeDotsIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { useToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import { useEscape } from '@/hooks/use-escape';
import { useModalFocus } from '@/hooks/use-modal-focus';
import type { Model, RemoteModelEntry } from '@/lib/api';
import { listVendorRemoteModels } from '@/lib/api';
import { CapabilityBadge } from '@/lib/model-capabilities';
import {
  ModelFormFields,
  parseContextSize,
  useModelForm,
  useModelVerify,
  VerifyHint,
} from './model-form';
import { OwnerBadge } from './owner-badge';

// ============ useRemoteModels ============
// 挂载时拉一次供应商上游 /models 列表。
//   - 成功 → 设入 state，datalist 自然有内容
//   - 失败 → toast 一次（红色；error 类不自动消失，由用户关闭）
//   - modal 关闭 → 组件卸载 → 重新打开再拉一次（不缓存）
//
// 不做：加载状态、重试按钮、去重。失败时 datalist 是空的，input 仍可自由输入。

function useRemoteModels(vendorId: string): RemoteModelEntry[] {
  const { showToast } = useToast();
  const [models, setModels] = useState<RemoteModelEntry[]>([]);
  useEffect(() => {
    let cancelled = false;
    listVendorRemoteModels(vendorId)
      .then((rs) => {
        if (!cancelled) setModels([...rs.models].sort((a, b) => a.id.localeCompare(b.id)));
      })
      .catch((err: any) => {
        if (cancelled) return;
        // 上游不支持 /models（404）或 Plan 类端点对 /models 不鉴权（401/403）→ 静默降级为空 datalist
        if ([401, 403, 404].includes(err?.data?.status)) {
          setModels([]);
          return;
        }
        showToast(err?.mesg || '获取上游模型列表失败', 'error');
      });
    return () => {
      cancelled = true;
    };
  }, [vendorId, showToast]);
  return models;
}

// ============ ModelCard ============

interface ModelCardProps {
  model: Model;
  /** 只读卡片不传任何操作回调：三点菜单随之隐藏 */
  onEdit?: (m: Model) => void;
  onToggleActive?: (m: Model) => void;
  onDelete?: (m: Model) => void;
  /** 归属徽标：非管理员需要区分个人配置与全局只读配置 */
  showOwner?: boolean;
}

export function ModelCard({ model, onEdit, onToggleActive, onDelete, showOwner }: ModelCardProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  useClickOutside(menuRef, () => setMenuOpen(false), menuOpen);
  const canManage = Boolean(onEdit && onToggleActive && onDelete);
  return (
    <div
      className={`relative rounded-lg shadow border p-4 w-full sm:w-80 flex flex-col ${model.is_active === '1' ? 'bg-white dark:bg-neutral-900 border-neutral-200 dark:border-neutral-800' : 'bg-neutral-100 dark:bg-neutral-800 border-neutral-200 dark:border-neutral-700'}`}
    >
      {canManage && (
        <div className="absolute top-2 right-2" ref={menuRef} onClick={(e) => e.stopPropagation()}>
          <button
            type="button"
            onClick={() => setMenuOpen(!menuOpen)}
            className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 text-neutral-500`}
            aria-label="操作菜单"
          >
            <ThreeDotsIcon />
          </button>
          {menuOpen && (
            <div className="absolute right-0 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10 w-32">
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onEdit?.(model);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                编辑
              </button>
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onToggleActive?.(model);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                {model.is_active === '1' ? '停用' : '启用'}
              </button>
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onDelete?.(model);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400"
              >
                删除
              </button>
            </div>
          )}
        </div>
      )}
      <div className="flex items-start gap-3">
        <div
          className={`w-12 h-12 rounded flex items-center justify-center text-xl font-bold flex-shrink-0 ${model.is_active === '1' ? 'bg-purple-100 dark:bg-purple-900 text-purple-600 dark:text-purple-400' : 'bg-neutral-200 dark:bg-neutral-700 text-neutral-500 dark:text-neutral-400'}`}
        >
          {model.name[0]}
        </div>
        <div className="flex-1 min-w-0 pr-6">
          <div className="flex items-center gap-2">
            <span className="font-medium truncate" title={model.name}>
              {model.name}
            </span>
            {showOwner && <OwnerBadge ownerUid={model.owner_uid} />}
          </div>
          <div className="flex items-center gap-3 mt-1 text-xs">
            {model.price_input !== undefined && (
              <span
                title={`每百万词元：输入${model.price_input}元/缓存命中${model.price_cached}元/输出${model.price_output}元`}
                className="text-neutral-500 dark:text-neutral-400 font-mono"
              >
                {model.price_input}/{model.price_cached}/{model.price_output}
              </span>
            )}
            {model.context_size !== '0' && (
              <span
                title={`上下文窗口 ${model.context_size} 词元`}
                className="text-xs text-neutral-500 dark:text-neutral-400 font-mono"
              >
                ctx {model.context_size}
              </span>
            )}
            <CapabilityBadge
              kind="reasoning"
              supported={model.thinking === '1'}
              size={14}
              title={model.thinking === '1' ? '支持推理' : '不支持推理'}
            />
            <CapabilityBadge
              kind="multimodal"
              supported={model.image === '1'}
              size={14}
              title={model.image === '1' ? '支持图片输入' : '不支持图片输入'}
            />
          </div>
        </div>
      </div>
    </div>
  );
}

// ============ AddModelModal ============

interface AddModelModalProps {
  vendorId: string;
  onAdd: (data: Omit<Model, 'id' | 'created' | 'updated'>) => void;
  onClose: () => void;
}

export function AddModelModal({ vendorId, onAdd, onClose }: AddModelModalProps) {
  const remoteModels = useRemoteModels(vendorId);
  const verify = useModelVerify(vendorId);
  const form = useModelForm(
    {
      name: '',
      image: false,
      thinking: false,
      priceInput: '',
      priceCached: '',
      priceOutput: '',
      contextSize: '',
      contextUnit: '千词元',
      dialect: {},
    },
    onClose,
  );
  const { modalRef } = useModalFocus();
  const verifyFail =
    !verify.verifyOk && verify.verifyMsg
      ? { msg: verify.verifyMsg, detail: verify.verifyDetail }
      : undefined;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!form.canSubmit) return;
    const { pi, pc, po, cs } = form.toPayload();
    form.setLoading(true);
    form.setError('');
    // 勾选「保存时验证」时先做 chat 探测，失败则阻断保存（可取消勾选强制保存）
    const verifyOk = await verify.runVerify(form.name.trim());
    if (!verifyOk) {
      form.setLoading(false);
      return;
    }
    try {
      onAdd({
        vendor_id: String(vendorId),
        name: form.name.trim(),
        image: form.image ? '1' : '0',
        thinking: form.thinking ? '1' : '0',
        is_active: '1',
        price_input: String(pi),
        price_cached: String(pc),
        price_output: String(po),
        context_size: String(cs),
        dialect: form.dialect,
      });
      onClose();
    } catch (err: any) {
      form.setError(err.mesg || '添加失败');
    } finally {
      form.setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={form.safeClose}
    >
      <div
        ref={modalRef}
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">添加模型</h3>
        <form onSubmit={handleSubmit} className="space-y-4">
          <ModelFormFields
            form={form}
            remoteModels={remoteModels}
            listId="add-model-remote-list"
            priceHint="留空或填 0 表示免费"
            verifyFail={verifyFail}
          />
          {form.error && <p className="text-sm text-red-500">{form.error}</p>}
          <div className="flex items-center justify-between gap-2">
            {vendorId && verify && (
              <label className="flex items-center gap-2 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={verify.verifyOnSave}
                  onChange={(e) => verify.setVerifyOnSave(e.target.checked)}
                  disabled={verify.verifying || form.loading}
                  className="rounded"
                />
                验证模型可用性
                <VerifyHint ok={verify.verifyOk} msg={verify.verifyMsg} />
              </label>
            )}
            <div className="flex gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={form.safeClose}
                disabled={form.loading}
              >
                取消
              </Button>
              <Button type="submit" disabled={form.loading || !form.canSubmit}>
                {form.loading ? '添加中...' : '添加'}
              </Button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

// ============ EditModelModal ============

interface EditModelModalProps {
  model: Model;
  onSave: (id: string, data: Partial<Model>) => void;
  onClose: () => void;
}

export function EditModelModal({ model, onSave, onClose }: EditModelModalProps) {
  const remoteModels = useRemoteModels(model.vendor_id);
  const verify = useModelVerify(model.vendor_id);
  const initialCtx = parseContextSize(model.context_size);
  const form = useModelForm(
    {
      name: model.name,
      image: model.image === '1',
      thinking: model.thinking === '1',
      priceInput: String(model.price_input ?? '0'),
      priceCached: String(model.price_cached ?? '0'),
      priceOutput: String(model.price_output ?? '0'),
      contextSize: initialCtx.value,
      contextUnit: initialCtx.unit,
      dialect: model.dialect ?? {},
    },
    onClose,
  );
  const { modalRef } = useModalFocus();
  const verifyFail =
    !verify.verifyOk && verify.verifyMsg
      ? { msg: verify.verifyMsg, detail: verify.verifyDetail }
      : undefined;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!form.canSubmit) return;
    const { pi, pc, po, cs } = form.toPayload();
    form.setLoading(true);
    form.setError('');
    // 勾选「保存时验证」时先做 chat 探测，失败则阻断保存（可取消勾选强制保存）
    const verifyOk = await verify.runVerify(form.name.trim());
    if (!verifyOk) {
      form.setLoading(false);
      return;
    }
    try {
      const data: Partial<Model> = {};
      if (form.name !== model.name) data.name = form.name;
      if ((form.image ? '1' : '0') !== model.image) data.image = form.image ? '1' : '0';
      if ((form.thinking ? '1' : '0') !== model.thinking) data.thinking = form.thinking ? '1' : '0';
      if (String(pi) !== (model.price_input ?? '0')) data.price_input = String(pi);
      if (String(pc) !== (model.price_cached ?? '0')) data.price_cached = String(pc);
      if (String(po) !== (model.price_output ?? '0')) data.price_output = String(po);
      if (String(cs) !== model.context_size) data.context_size = String(cs);
      const nextDialect = Object.keys(form.dialect ?? {}).length > 0 ? form.dialect : undefined;
      if (JSON.stringify(nextDialect ?? {}) !== JSON.stringify(model.dialect ?? {})) {
        data.dialect = nextDialect ?? {};
      }
      onSave(model.id, data);
      onClose();
    } catch (err: any) {
      form.setError(err.mesg || '保存失败');
    } finally {
      form.setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={form.safeClose}
    >
      <div
        ref={modalRef}
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">编辑模型</h3>
        <form onSubmit={handleSubmit} className="space-y-4">
          <ModelFormFields
            form={form}
            remoteModels={remoteModels}
            listId="edit-model-remote-list"
            verifyFail={verifyFail}
          />
          {form.error && <p className="text-sm text-red-500">{form.error}</p>}
          <div className="flex items-center justify-between gap-2">
            {verify && (
              <label className="flex items-center gap-2 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer">
                <input
                  type="checkbox"
                  checked={verify.verifyOnSave}
                  onChange={(e) => verify.setVerifyOnSave(e.target.checked)}
                  disabled={verify.verifying || form.loading}
                  className="rounded"
                />
                验证模型可用性
                <VerifyHint ok={verify.verifyOk} msg={verify.verifyMsg} />
              </label>
            )}
            <div className="flex gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={form.safeClose}
                disabled={form.loading}
              >
                取消
              </Button>
              <Button type="submit" disabled={form.loading || !form.canSubmit}>
                {form.loading ? '保存中...' : '保存'}
              </Button>
            </div>
          </div>
        </form>
      </div>
    </div>
  );
}

// ============ DeleteModelModal ============

interface DeleteModelModalProps {
  model: Model;
  onConfirm: (m: Model) => void;
  onClose: () => void;
}

export function DeleteModelModal({ model, onConfirm, onClose }: DeleteModelModalProps) {
  useEscape(onClose);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const handleDelete = async () => {
    setLoading(true);
    setError('');
    try {
      await Promise.resolve(onConfirm(model));
      onClose();
    } catch (err: any) {
      setError(err.mesg || '删除失败');
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-2">确认删除</h3>
        <p className="text-neutral-600 dark:text-neutral-400">
          确定要删除模型 <strong>{model.name}</strong> 吗？此操作不可撤销。
        </p>
        {error && <p className="text-sm text-red-500 mt-2">{error}</p>}
        <div className="flex justify-end gap-2 mt-4">
          <Button variant="outline" onClick={onClose} disabled={loading}>
            取消
          </Button>
          <Button variant="destructive" onClick={handleDelete} disabled={loading}>
            {loading ? '删除中...' : '删除'}
          </Button>
        </div>
      </div>
    </div>
  );
}

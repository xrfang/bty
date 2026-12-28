import { useEffect, useRef, useState } from 'react';
import { BrainIcon, ClockIcon, CoinIcon, ThreeDotsIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { useToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import { useEscape } from '@/hooks/use-escape';
import { useModalFocus } from '@/hooks/use-modal-focus';
import type { Vendor } from '@/lib/api';
import {
  submitVendorForm,
  useVendorForm,
  VendorFormFields,
} from '@/pages/agent/settings/vendor-form';
import { isGlobalOwned, OwnerBadge } from './owner-badge';

function VendorCard({
  vendor,
  modelCount,
  isAdmin,
  onEdit,
  onToggleActive,
  onSelect,
  onDelete,
}: {
  vendor: Vendor;
  modelCount: number;
  isAdmin: boolean;
  onEdit: (v: Vendor) => void;
  onToggleActive: (v: Vendor) => void;
  onSelect: (v: Vendor) => void;
  onDelete: (v: Vendor) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  useClickOutside(menuRef, () => setMenuOpen(false), menuOpen);
  // 非管理员对全局配置只读：不渲染操作菜单（后端同样按归属校验，这里只是不给入口）
  const readOnly = !isAdmin && isGlobalOwned(vendor.owner_uid);

  return (
    <div
      onClick={() => onSelect(vendor)}
      className={`relative rounded-lg shadow border p-4 w-full sm:w-80 flex flex-col cursor-pointer transition-colors ${vendor.is_active === '1' ? 'bg-white dark:bg-neutral-900 border-neutral-200 dark:border-neutral-800 hover:border-blue-300 dark:hover:border-blue-700' : 'bg-neutral-100 dark:bg-neutral-800 border-neutral-200 dark:border-neutral-700'}`}
    >
      {!readOnly && (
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
                  onEdit(vendor);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                编辑
              </button>
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onToggleActive(vendor);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                {vendor.is_active === '1' ? '停用' : '启用'}
              </button>
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onDelete(vendor);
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
          className={`w-12 h-12 rounded flex items-center justify-center text-xl font-bold flex-shrink-0 ${vendor.is_active === '1' ? 'bg-blue-100 dark:bg-blue-900 text-blue-600 dark:text-blue-400' : 'bg-neutral-200 dark:bg-neutral-700 text-neutral-500 dark:text-neutral-400'}`}
        >
          {vendor.name[0]}
        </div>
        <div className="flex-1 min-w-0 pr-6">
          <div className="flex items-center gap-2 flex-wrap">
            <span className="font-medium truncate">{vendor.name}</span>
            {!isAdmin && <OwnerBadge ownerUid={vendor.owner_uid} />}
            {vendor.charge_by === 'token' ? (
              <span
                title="按词元计费"
                className={`inline-flex items-center ${vendor.is_active === '1' ? 'text-amber-500' : 'text-neutral-400 dark:text-neutral-500'}`}
              >
                <CoinIcon size={14} />
              </span>
            ) : (
              <span
                title="时段固定额度"
                className={`inline-flex items-center ${vendor.is_active === '1' ? 'text-primary-600 dark:text-primary-400' : 'text-neutral-400 dark:text-neutral-500'}`}
              >
                <ClockIcon size={14} />
              </span>
            )}
            <span
              title="模型数量"
              className={`inline-flex items-center gap-1 text-xs ${vendor.is_active === '1' ? 'text-pink-600 dark:text-pink-500' : 'text-neutral-400 dark:text-neutral-500'}`}
            >
              <BrainIcon size={14} />
              {modelCount}
            </span>
          </div>
          {vendor.base_url && (
            <div
              className="text-sm text-neutral-500 truncate text-xs mt-1 font-mono"
              title={vendor.base_url}
            >
              {vendor.base_url}
            </div>
          )}
          {vendor.api_key && (
            <div
              className="text-xs text-neutral-400 dark:text-neutral-500 truncate mt-0.5 font-mono"
              title={vendor.api_key}
            >
              {vendor.api_key}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

export { VendorCard };

interface CreateVendorModalProps {
  onCreate: (data: Omit<Vendor, 'id' | 'created' | 'updated'>) => void;
  onClose: () => void;
}

export function CreateVendorModal({ onCreate, onClose }: CreateVendorModalProps) {
  const { showToast } = useToast();
  const { modalRef } = useModalFocus();
  const form = useVendorForm(
    { name: '', baseUrl: '', apiKey: '', chargeBy: 'token', extraHeaders: {} },
    onClose,
  );
  const [testOnSave, setTestOnSave] = useState(true);
  const save = () =>
    onCreate({
      extra_hdr: form.extraHeaders,
      name: form.name.trim(),
      base_url: form.baseUrl.trim(),
      api_key: form.apiKey.trim(),
      charge_by: form.chargeBy,
      is_active: '1',
    });
  // 必填字段 trim 后空 → submit 按钮 disabled（仅 UI 反馈；后端校验业务规则）
  const canSubmit = !!(form.name.trim() && form.baseUrl.trim() && form.apiKey.trim());
  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    void submitVendorForm(form, undefined, save, showToast, testOnSave);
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
        <h3 className="text-lg font-semibold mb-4">添加供应商</h3>
        <VendorFormFields
          form={form}
          onSubmit={handleSubmit}
          canSubmit={canSubmit}
          apiKeyRequired
          apiKeyPlaceholder="sk-..."
          testOnSave={testOnSave}
          onTestOnSaveChange={setTestOnSave}
          submitLabel="添加"
          loadingLabel="添加中..."
        />
      </div>
    </div>
  );
}

interface EditVendorModalProps {
  vendor: Vendor;
  onSave: (id: string, data: Partial<Vendor>) => void;
  onClose: () => void;
}

export function EditVendorModal({ vendor, onSave, onClose }: EditVendorModalProps) {
  const { showToast } = useToast();
  const { modalRef } = useModalFocus();
  const form = useVendorForm(
    {
      name: vendor.name,
      baseUrl: vendor.base_url,
      apiKey: '',
      chargeBy: vendor.charge_by,
      extraHeaders: vendor.extra_hdr ?? {},
    },
    onClose,
  );
  // 编辑供应商也默认勾选「测试服务可用性」，与创建弹窗一致
  const [testOnSave, setTestOnSave] = useState(true);
  const userOverride = useRef(false);
  const apiKeyTouched = useRef(false);
  // baseUrl 或 apiKey 变动后自动勾选保存前测试；用户手动改过勾选则不再干预
  useEffect(() => {
    if (userOverride.current) return;
    if (form.baseUrl !== vendor.base_url || apiKeyTouched.current) setTestOnSave(true);
  }, [form.baseUrl, vendor.base_url]);
  const handleApiKeyChange = (value: string) => {
    apiKeyTouched.current = true;
    form.setApiKey(value);
  };
  const handleTestOnSaveChange = (checked: boolean) => {
    setTestOnSave(checked);
    userOverride.current = true;
  };
  const buildDiff = (): Partial<Vendor> => {
    const data: Partial<Vendor> = {};
    if (JSON.stringify(form.extraHeaders) !== JSON.stringify(vendor.extra_hdr ?? {})) {
      data.extra_hdr = form.extraHeaders;
    }
    if (form.name !== vendor.name) data.name = form.name;
    if (form.baseUrl !== vendor.base_url) data.base_url = form.baseUrl;
    if (apiKeyTouched.current && form.apiKey.trim()) data.api_key = form.apiKey.trim();
    if (form.chargeBy !== vendor.charge_by) data.charge_by = form.chargeBy;
    return data;
  };
  // name 是后端校验的必填项；trim 后空时按钮 disabled（仅 UI 反馈）
  const canSubmit = !!form.name.trim();
  const save = () => onSave(vendor.id, buildDiff());
  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    void submitVendorForm(form, vendor.id, save, showToast, testOnSave);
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
        <h3 className="text-lg font-semibold mb-4">编辑供应商</h3>
        <VendorFormFields
          form={form}
          onSubmit={handleSubmit}
          canSubmit={canSubmit}
          apiKeyPlaceholder={`当前：${vendor.api_key || '未设置'}（留空表示不修改）`}
          onApiKeyChange={handleApiKeyChange}
          testOnSave={testOnSave}
          onTestOnSaveChange={handleTestOnSaveChange}
          submitLabel="保存"
          loadingLabel="保存中..."
        />
      </div>
    </div>
  );
}

interface DeleteVendorModalProps {
  vendor: Vendor;
  onConfirm: (v: Vendor) => void;
  onClose: () => void;
}

export function DeleteVendorModal({ vendor, onConfirm, onClose }: DeleteVendorModalProps) {
  useEscape(onClose);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const handleDelete = async () => {
    setLoading(true);
    setError('');
    try {
      await Promise.resolve(onConfirm(vendor));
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
          确定要删除供应商 <strong>{vendor.name}</strong> 吗？将同时删除该供应商下的所有模型和所有
          API Key。此操作不可撤销。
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

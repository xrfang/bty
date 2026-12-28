import { useCallback, useEffect, useState } from 'react';
import { Button } from '@/components/ui/button';
import { useToast } from '@/components/ui/toast';
import {
  createModel,
  createVendor,
  deleteModel,
  deleteVendor,
  listModels,
  listVendors,
  type Model,
  toggleModel,
  toggleVendor,
  updateModel,
  updateVendor,
  type Vendor,
} from '@/lib/api';
import { CopyConfigModal } from './copy-config-modal';
import { AddModelModal, DeleteModelModal, EditModelModal, ModelCard } from './model-view';
import { CreateVendorModal, DeleteVendorModal, EditVendorModal, VendorCard } from './vendor-view';

interface LLMTabProps {
  selectedVendor: Vendor | null;
  onSelectVendor: (v: Vendor | null) => void;
  /** 管理员只看全局配置且可写；非管理员额外看到自己的个人配置（全局只读） */
  isAdmin: boolean;
}

// ============ 供应商列表视图 ============

interface VendorListProps {
  vendors: Vendor[];
  models: Model[];
  isAdmin: boolean;
  onAddVendor: (data: Omit<Vendor, 'id' | 'created' | 'updated'>) => void;
  onUpdateVendor: (id: string, data: Partial<Vendor>) => void;
  onToggleVendorActive: (v: Vendor) => void;
  onDeleteVendor: (v: Vendor) => void;
  onSelectVendor: (v: Vendor) => void;
  onRefresh: () => void;
}

function VendorList({
  vendors,
  models,
  isAdmin,
  onAddVendor,
  onUpdateVendor,
  onToggleVendorActive,
  onDeleteVendor,
  onSelectVendor,
  onRefresh,
}: VendorListProps) {
  const [showCreate, setShowCreate] = useState(false);
  const [showCopy, setShowCopy] = useState(false);
  const [editing, setEditing] = useState<Vendor | null>(null);
  const [deleting, setDeleting] = useState<Vendor | null>(null);

  return (
    <>
      <div className="mb-6">
        <div className="mb-4 min-h-8 flex items-center">
          <h2 className="text-base sm:text-lg font-semibold">供应商</h2>
        </div>
        {vendors.length === 0 ? (
          <div className="text-center py-8 text-neutral-500 text-sm">
            暂无供应商，点击下方按钮添加
          </div>
        ) : (
          <div className="flex flex-wrap gap-4">
            {vendors.map((v) =>
              v ? (
                <VendorCard
                  key={v.id}
                  vendor={v}
                  modelCount={models.filter((m) => m && m.vendor_id === v.id).length}
                  isAdmin={isAdmin}
                  onEdit={setEditing}
                  onToggleActive={onToggleVendorActive}
                  onSelect={onSelectVendor}
                  onDelete={setDeleting}
                />
              ) : null,
            )}
          </div>
        )}
        <div className="mt-4 flex justify-center sm:justify-start gap-2">
          <Button size="sm" onClick={() => setShowCreate(true)}>
            添加供应商
          </Button>
          {/* 跨 agent 配置复制是管理员专用接口，普通用户不显示入口 */}
          {isAdmin && (
            <Button variant="outline" size="sm" onClick={() => setShowCopy(true)}>
              从其他 agent 复制
            </Button>
          )}
        </div>
      </div>
      {showCreate && (
        <CreateVendorModal onCreate={onAddVendor} onClose={() => setShowCreate(false)} />
      )}
      {editing && (
        <EditVendorModal
          vendor={editing}
          onSave={onUpdateVendor}
          onClose={() => setEditing(null)}
        />
      )}
      {deleting && (
        <DeleteVendorModal
          vendor={deleting}
          onConfirm={onDeleteVendor}
          onClose={() => setDeleting(null)}
        />
      )}
      {showCopy && <CopyConfigModal onImported={onRefresh} onClose={() => setShowCopy(false)} />}
    </>
  );
}

// ============ 模型列表视图 ============

interface ModelListProps {
  vendor: Vendor;
  models: Model[];
  onBack: () => void;
  onAddModel: (data: Omit<Model, 'id' | 'created' | 'updated'>) => void;
  onUpdateModel: (id: string, data: Partial<Model>) => void;
  onToggleModelActive: (m: Model) => void;
  onDeleteModel: (m: Model) => void;
}

function ModelList({
  vendor,
  models,
  onBack,
  onAddModel,
  onUpdateModel,
  onToggleModelActive,
  onDeleteModel,
}: ModelListProps) {
  const [showAdd, setShowAdd] = useState(false);
  const [editingModel, setEditingModel] = useState<Model | null>(null);
  const [deletingModel, setDeletingModel] = useState<Model | null>(null);
  const vendorModels = models.filter((m) => m.vendor_id === vendor.id);
  const actions = {
    onEdit: setEditingModel,
    onToggleActive: onToggleModelActive,
    onDelete: setDeletingModel,
  };

  return (
    <>
      <div className="mb-6">
        <div className="mb-4 min-h-8 flex items-center">
          <h2 className="text-base sm:text-lg font-semibold">模型</h2>
        </div>
        {vendorModels.length === 0 ? (
          <div className="text-center py-8 text-neutral-500 text-sm">
            暂无模型，点击下方按钮添加
          </div>
        ) : (
          <div className="flex flex-wrap gap-4">
            {vendorModels.map((m) => (
              <ModelCard key={m.id} model={m} {...actions} />
            ))}
          </div>
        )}
        <div className="mt-4 flex justify-center sm:justify-start gap-2">
          <Button variant="secondary" size="sm" onClick={onBack}>
            返回
          </Button>
          <Button size="sm" onClick={() => setShowAdd(true)}>
            添加模型
          </Button>
        </div>
      </div>
      {showAdd && (
        <AddModelModal vendorId={vendor.id} onAdd={onAddModel} onClose={() => setShowAdd(false)} />
      )}
      {editingModel && (
        <EditModelModal
          model={editingModel}
          onSave={onUpdateModel}
          onClose={() => setEditingModel(null)}
        />
      )}
      {deletingModel && (
        <DeleteModelModal
          model={deletingModel}
          onConfirm={onDeleteModel}
          onClose={() => setDeletingModel(null)}
        />
      )}
    </>
  );
}

// ============ LLM 标签页容器 ============

export function LLMTab({ selectedVendor, onSelectVendor, isAdmin }: LLMTabProps) {
  const { showToast } = useToast();
  // 后端 mapListModelsError 把上游错误统一为 503：上游 code 在 err.data.status，错误文本在 body.mesg。
  // 这里统一提取"上游 N"信息拼到 toast 文本里，避免 fallback 到 "未知错误"。
  const mutationErrorText = (action: string, err: any): string => {
    const upstream = typeof err?.data?.status === 'number' ? err.data.status : undefined;
    if (upstream) return `上游 API 返回 ${upstream}`;
    // 过滤 lib/api.ts 的"未知错误" fallback；只剩真正携带信息的 mesg
    const rawMesg = err?.mesg && err.mesg !== '未知错误' ? err.mesg : '';
    return rawMesg || `${action}失败`;
  };
  const [vendors, setVendors] = useState<Vendor[]>([]);
  const [models, setModels] = useState<Model[]>([]);

  // reload 返回取消函数，供 useEffect 作为 cleanup（卸载后不再 setState/toast）
  const reload = useCallback(() => {
    // 非管理员设置页只管理自己的配置：显式 scope=mine，后端返回本人 vendor/model 完整视图
    const scope = isAdmin ? {} : { scope: 'mine' as const };
    let cancelled = false;
    listVendors(scope)
      .then((rs) => {
        if (!cancelled) setVendors(rs);
      })
      .catch((err: any) => {
        if (!cancelled) showToast(err.mesg || '加载供应商列表失败', 'error');
      });
    listModels(scope)
      .then((rs) => {
        if (!cancelled) setModels(rs);
      })
      .catch((err: any) => {
        if (!cancelled) showToast(err.mesg || '加载模型列表失败', 'error');
      });
    return () => {
      cancelled = true;
    };
  }, [isAdmin]);
  useEffect(() => reload(), [reload]);

  const handleAddVendor = async (data: Omit<Vendor, 'id' | 'created' | 'updated'>) => {
    try {
      const created = await createVendor(data);
      setVendors((prev) => [...prev, created]);
      showToast('已创建供应商', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('创建', err), 'error');
      throw err;
    }
  };
  const handleUpdateVendor = async (id: string, data: Partial<Vendor>) => {
    try {
      const updated = await updateVendor(id, data);
      setVendors((prev) => prev.map((v) => (v.id === id && updated ? updated : v)));
      showToast('已保存', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('保存', err), 'error');
      throw err;
    }
  };
  const handleToggleVendorActive = async (v: Vendor) => {
    try {
      const res = await toggleVendor(v.id);
      // 后端返回 {id, active}：用 active 覆盖本地 is_active（注意字段名差异）
      setVendors((prev) =>
        prev.map((x) => (x.id === v.id ? { ...x, is_active: String(res.active) } : x)),
      );
    } catch (err: any) {
      showToast(mutationErrorText('切换状态', err), 'error');
    }
  };
  const handleDeleteVendor = async (v: Vendor) => {
    try {
      await deleteVendor(v.id);
      setVendors((prev) => prev.filter((x) => x.id !== v.id));
      setModels((prev) => prev.filter((m) => m && m.vendor_id !== v.id));
      if (selectedVendor?.id === v.id) onSelectVendor(null);
      showToast('已删除供应商', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('删除', err), 'error');
    }
  };
  const handleAddModel = async (data: Omit<Model, 'id' | 'created' | 'updated'>) => {
    try {
      const created = await createModel(data);
      setModels((prev) => [...prev, created]);
      showToast('已创建模型', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('创建', err), 'error');
      throw err;
    }
  };
  const handleUpdateModel = async (id: string, data: Partial<Model>) => {
    try {
      const updated = await updateModel(id, data);
      setModels((prev) => prev.map((m) => (m.id === id && updated ? updated : m)));
      showToast('已保存', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('保存', err), 'error');
      throw err;
    }
  };
  const handleToggleModelActive = async (m: Model) => {
    try {
      const res = await toggleModel(m.id);
      setModels((prev) =>
        prev.map((x) => (x.id === m.id ? { ...x, is_active: String(res.active) } : x)),
      );
    } catch (err: any) {
      showToast(mutationErrorText('切换状态', err), 'error');
    }
  };
  const handleDeleteModel = async (m: Model) => {
    try {
      await deleteModel(m.id);
      setModels((prev) => prev.filter((x) => x.id !== m.id));
      showToast('已删除模型', 'success');
    } catch (err: any) {
      showToast(mutationErrorText('删除', err), 'error');
    }
  };

  if (selectedVendor) {
    return (
      <ModelList
        vendor={selectedVendor}
        models={models}
        onBack={() => onSelectVendor(null)}
        onAddModel={handleAddModel}
        onUpdateModel={handleUpdateModel}
        onToggleModelActive={handleToggleModelActive}
        onDeleteModel={handleDeleteModel}
      />
    );
  }
  return (
    <VendorList
      vendors={vendors}
      models={models}
      isAdmin={isAdmin}
      onAddVendor={handleAddVendor}
      onUpdateVendor={handleUpdateVendor}
      onToggleVendorActive={handleToggleVendorActive}
      onDeleteVendor={handleDeleteVendor}
      onSelectVendor={onSelectVendor}
      onRefresh={reload}
    />
  );
}

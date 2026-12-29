// pref 详情面板：名称 + 描述 + 正文，无附件概念（pref 是纯 DB 存储）。
// 与 skill 面板（skill-panel.tsx）完全独立，互不共用状态机。
// 新建态（item=null）：名称门禁（kebab-case），点「完成」才建 pref 落库。
import { useEffect, useRef, useState } from 'react';
import { HeartIcon } from '@/components/icons';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import { deletePref, savePref } from '@/lib/api';
import {
  BodyCard,
  ConfirmModal,
  type CreatedItem,
  DescField,
  NameField,
  PanelHeader,
  type PanelItem,
  PanelNoticeBar,
  PanelShell,
  usePanelNotice,
} from './panel-common';

// 名称即 pref 主键，只接受 kebab-case（后端同样校验）
const KEBAB = /^[a-z0-9]+(-[a-z0-9]+)*$/;

export function PrefPanel({
  item,
  uid,
  shown,
  onClose,
  onChanged,
}: {
  item: PanelItem | null;
  uid: number;
  shown: boolean;
  onClose: () => void;
  // 保存/删除后通知父级刷新；新建保存时回传条目数据，父级据此切到已存在态
  onChanged: (created?: CreatedItem) => void | Promise<void>;
}) {
  const isNew = !item;
  const [name, setName] = useState(item?.name ?? '');
  const [description, setDescription] = useState(item?.description ?? '');
  const [body, setBody] = useState(item?.body ?? '');
  const [baseline, setBaseline] = useState({
    name: item?.name ?? '',
    description: item?.description ?? '',
  });
  const [bodyEditing, setBodyEditing] = useState(isNew);
  const [bodyBaseline, setBodyBaseline] = useState(item?.body ?? '');
  const [saving, setSaving] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [closeConfirmOpen, setCloseConfirmOpen] = useState(false);
  // 描述失焦自动保存进行中：此期间忽略关面板请求，避免竞态误弹「放弃修改」确认框
  const descSavingRef = useRef(false);
  const { notice, setNotice, clearNotice } = usePanelNotice();
  const anyModalOpen = deleteOpen || closeConfirmOpen;
  // 名称合法才解锁正文编辑
  const nameValid = KEBAB.test(name.trim());

  // 详情异步到达后同步草稿与基线，避免列表缓存与真实内容不一致导致误判未保存
  useEffect(() => {
    if (!item) {
      setName('');
      setDescription('');
      setBody('');
      setBodyBaseline('');
      setBaseline({ name: '', description: '' });
      setBodyEditing(true);
      return;
    }
    setName(item.name);
    setDescription(item.description);
    setBody(item.body);
    setBodyBaseline(item.body);
    setBaseline({ name: item.name, description: item.description });
    setBodyEditing(false);
  }, [item?.name, item?.description, item?.body]);

  const dirty = () =>
    isNew
      ? name !== '' || description !== '' || body !== ''
      : bodyEditing || name !== baseline.name || description !== baseline.description;

  const requestClose = () => {
    if (saving || descSavingRef.current) return;
    if (dirty()) {
      setCloseConfirmOpen(true);
      return;
    }
    onClose();
  };

  const cancelBodyEdit = () => {
    setBody(bodyBaseline);
    setBodyEditing(false);
  };

  // 落盘当前草稿（不关面板）；成功后同步基线，dirty 随之归零
  const persist = async (): Promise<boolean> => {
    const trimmed = name.trim();
    if (!trimmed) {
      setNotice('error', '名称不能为空');
      return false;
    }
    if (isNew && !KEBAB.test(trimmed)) {
      setNotice('error', '名称需为 kebab-case：小写字母/数字/连字符，如 my-pref');
      return false;
    }
    // 描述是条目在列表中的标题，后端要求非空（空标题专用于删除墓碑）
    if (!description.trim()) {
      setNotice('error', '请填写一句话描述，保存后显示在列表中');
      return false;
    }
    clearNotice();
    setSaving(true);
    try {
      await savePref(trimmed, { description, content: body }, uid);
      setBaseline({ name: trimmed, description });
      setBodyBaseline(body);
      setNotice('success', '已保存');
      await onChanged(isNew ? { type: 'pref', name: trimmed, description, body } : undefined);
      return true;
    } catch (e: any) {
      setNotice('error', e.mesg || '保存失败');
      return false;
    } finally {
      setSaving(false);
    }
  };

  const save = async () => {
    if (saving) return;
    if (await persist()) {
      // 已存在条目：保存后不关面板，退回阅读态（渲染 Markdown）；新建保存后父级切到已存在态，面板靠 key 变化整体重挂载
      if (!isNew) setBodyEditing(false);
    }
  };

  // 描述内联编辑失焦即保存：仅已存在条目、描述确实变更时触发；不关面板
  const saveDescription = async () => {
    if (isNew || saving || descSavingRef.current) return;
    if (description === baseline.description) return;
    descSavingRef.current = true;
    try {
      await persist();
    } finally {
      descSavingRef.current = false;
    }
  };
  const confirmDelete = async () => {
    if (!item) return;
    try {
      await deletePref(item.name, uid);
      setDeleteOpen(false);
      await onChanged();
      showToast(`已删除 ${item.name}`);
      onClose();
    } catch (e: any) {
      setNotice('error', e.mesg || '删除失败');
    }
  };

  // Esc 逐层退出：正文编辑 → 关面板（有未保存修改时先弹确认）
  useEscape(() => {
    if (bodyEditing) cancelBodyEdit();
    else requestClose();
  }, shown && !anyModalOpen);

  return (
    <PanelShell shown={shown} onRequestClose={requestClose}>
      <PanelHeader
        icon={<HeartIcon size={14} className="text-red-500 flex-shrink-0" />}
        name={name}
        usage={item?.usage}
        // 删除对共享条目同样可用：删除后该条目对本人彻底消失
        onDelete={item ? () => setDeleteOpen(true) : requestClose}
        onClose={requestClose}
      />
      <PanelNoticeBar notice={notice} onDismiss={clearNotice} />
      <div className="flex-1 overflow-y-auto min-h-0 px-10 pt-7 pb-7">
        {/* min-h-full：内容短时正文卡可 flex-1 填满到底部，内容长时正常滚动 */}
        <div className="min-h-full flex flex-col">
          {item?.source === 'shared' && (
            <div className="mb-4 px-3 py-2 rounded-md border border-amber-300 bg-amber-50 text-sm text-amber-700 dark:border-amber-700 dark:bg-amber-900/30 dark:text-amber-400">
              此条由管理员共享；编辑并保存将创建你的私有副本（优先于共享版本生效）
            </div>
          )}
          <NameField
            value={name}
            onChange={(v) => {
              setName(v);
              clearNotice();
            }}
            autoEdit={isNew}
            locked={!isNew}
          />
          <DescField
            value={description}
            onChange={(v) => {
              setDescription(v);
              clearNotice();
            }}
            placeholder="一句话描述这条偏好的用途与生效时机…"
            onCommit={saveDescription}
          />
          <div
            className={`mt-[26px] rounded-[10px] border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-900 overflow-hidden flex flex-col ${bodyEditing || isNew ? 'flex-1 min-h-0' : ''}`}
          >
            <BodyCard
              label="正文"
              body={body}
              open
              editing={bodyEditing}
              saving={saving}
              onStartEdit={() => {
                setBodyBaseline(body);
                setBodyEditing(true);
              }}
              onCancelEdit={cancelBodyEdit}
              onSave={save}
              onChange={(v) => {
                setBody(v);
                clearNotice();
              }}
              disabled={isNew && !nameValid}
              placeholder={isNew && !nameValid ? '请先设定偏好名称' : undefined}
              fill={bodyEditing || isNew}
            />
          </div>
        </div>
      </div>

      {deleteOpen && item && (
        <ConfirmModal
          title={`删除 ${item.name}`}
          confirmText="删除"
          destructive
          onConfirm={confirmDelete}
          onClose={() => setDeleteOpen(false)}
        >
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            {`将删除偏好 <span className="text-[#b04a3a] dark:text-red-400 font-semibold">${item.name}</span>，确定？`}
          </div>
        </ConfirmModal>
      )}
      {closeConfirmOpen && (
        <ConfirmModal
          title="放弃未保存的修改？"
          confirmText="放弃修改"
          destructive
          onConfirm={() => {
            setCloseConfirmOpen(false);
            onClose();
          }}
          onClose={() => setCloseConfirmOpen(false)}
        >
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            当前有未保存的修改，关闭面板后将丢失。
          </div>
        </ConfirmModal>
      )}
    </PanelShell>
  );
}

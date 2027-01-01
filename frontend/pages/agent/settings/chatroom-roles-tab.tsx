// 聊天室角色管理界面（设置页「聊天室角色」tab）。
// 角色数据走 serve /api/chatroom-roles 接口。
import { useEffect, useMemo, useState } from 'react';
import { PlusCircleIcon, RobotIcon, SearchIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { ChatModelPicker } from '@/components/ui/chat-model-picker';
import { CONTROL_H } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import type { ReasoningValue } from '@/components/ui/model-params-panel';
import type { PickerModel } from '@/components/ui/model-picker';
import { useActiveModels } from '@/hooks/api-queries';
import { useEscape } from '@/hooks/use-escape';
import {
  type ChatRole,
  type ChatRoleInput,
  createChatRole,
  deleteChatRole,
  getChatParams,
  listChatRoles,
  setChatRoleEnabled,
  updateChatRole,
} from '@/lib/api';
import {
  ConfirmModal,
  PanelHeader,
  PanelNoticeBar,
  PanelShell,
  usePanelNotice,
} from './panel-common';

// 模型展示文案：「供应商 / 模型名」；未选时给占位。
function modelLabel(r: ChatRole): string {
  return r.model ? `${r.model.vendor} / ${r.model.name}` : '未设置';
}

// 把角色草稿转成后端表单字段（模型拆成 vendor/name）。
function toRoleInput(r: ChatRole): ChatRoleInput {
  return {
    nickname: r.nickname,
    description: r.description,
    model_vendor: r.model?.vendor ?? '',
    model_name: r.model?.name ?? '',
    temperature: r.temperature,
    reasoning: r.reasoning,
    prompt: r.prompt,
  };
}

// 名称排序：用 ICU 的 zh 排序规则（中文按拼音、拉丁字母按字母序），
// 不引入自建拼音表，中英文用户共用同一规则。
const NAME_COLLATOR = new Intl.Collator('zh-CN', { numeric: true, sensitivity: 'base' });

// 开关：用于启用/停用角色。
function Toggle({
  checked,
  onChange,
  label,
  disabled = false,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={(e) => {
        e.stopPropagation();
        if (disabled) return;
        onChange(!checked);
      }}
      className={`relative inline-flex h-6 w-11 flex-shrink-0 items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50 ${
        checked ? 'bg-green-600' : 'bg-neutral-300 dark:bg-neutral-600'
      }`}
    >
      <span
        className={`inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform ${
          checked ? 'translate-x-6' : 'translate-x-1'
        }`}
      />
    </button>
  );
}

// 角色头像：首字圆形底。
function RoleAvatar({ name }: { name: string }) {
  return (
    <span className="flex h-9 w-9 flex-shrink-0 items-center justify-center rounded-full bg-amber-100 text-base font-semibold text-amber-700 dark:bg-amber-900/40 dark:text-amber-300">
      {(name || '?').slice(0, 1).toUpperCase()}
    </span>
  );
}

// 角色详情面板：从右侧滑入，与偏好/技能的编辑面板同一套外壳。
function RolePanel({
  item,
  shown,
  readOnly = false,
  pickerModels,
  paramDefaults,
  onClose,
  onSaved,
  onDeleted,
}: {
  item: ChatRole | null;
  shown: boolean;
  // 只能查看（别人的角色）：字段置灰、不渲染保存/删除
  readOnly?: boolean;
  pickerModels: PickerModel[];
  paramDefaults: { temperature: number; reasoning: ReasoningValue };
  onClose: () => void;
  onSaved: (role: ChatRole) => Promise<void>;
  onDeleted: (id: string) => Promise<void>;
}) {
  const isNew = !item;
  const [nickname, setNickname] = useState(item?.nickname ?? '');
  const [description, setDescription] = useState(item?.description ?? '');
  const [model, setModel] = useState<{ vendor: string; name: string } | null>(item?.model ?? null);
  // 全局参数是异步拉取的：打开面板时拍一份快照作基准，避免拉取完成后被误判为“已修改”。
  const [initialDefaults] = useState(paramDefaults);
  const [temperature, setTemperature] = useState(item?.temperature ?? initialDefaults.temperature);
  const [reasoning, setReasoning] = useState<ReasoningValue>(
    item?.reasoning ?? initialDefaults.reasoning,
  );
  const [prompt, setPrompt] = useState(item?.prompt ?? '');
  // 启用/停用只在列表里操作，面板不重复提供开关
  const enabled = item?.enabled ?? true;
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [closeConfirmOpen, setCloseConfirmOpen] = useState(false);
  const { notice, setNotice, clearNotice } = usePanelNotice();
  const [saving, setSaving] = useState(false);
  const anyModalOpen = deleteOpen || closeConfirmOpen;

  const baseNick = item?.nickname ?? '';
  const baseDesc = item?.description ?? '';
  const baseModel = item?.model ?? null;
  const basePrompt = item?.prompt ?? '';
  const baseTemp = item?.temperature ?? initialDefaults.temperature;
  const baseReasoning = item?.reasoning ?? initialDefaults.reasoning;

  const dirty = readOnly
    ? false
    : isNew
      ? nickname !== '' || description !== '' || prompt !== '' || model !== null
      : nickname !== baseNick ||
        description !== baseDesc ||
        model?.vendor !== baseModel?.vendor ||
        model?.name !== baseModel?.name ||
        temperature !== baseTemp ||
        reasoning !== baseReasoning ||
        prompt !== basePrompt;

  const requestClose = () => {
    if (dirty) {
      setCloseConfirmOpen(true);
      return;
    }
    onClose();
  };

  const save = async () => {
    if (saving) return;
    const name = nickname.trim();
    if (!name) {
      setNotice('error', '请填写昵称');
      return;
    }
    if (!model) {
      setNotice('error', '请选择模型');
      return;
    }
    clearNotice();
    setSaving(true);
    try {
      await onSaved({
        id: item?.id ?? '',
        nickname: name,
        description: description.trim(),
        model,
        temperature,
        reasoning,
        prompt: prompt.trim(),
        owner: item?.owner ?? '',
        mine: true,
        enabled,
      });
      setNotice('success', '已保存');
    } catch (e: any) {
      setNotice('error', e?.mesg || '保存失败');
    } finally {
      setSaving(false);
    }
  };

  const confirmDelete = async () => {
    if (!item) return;
    setDeleteOpen(false);
    try {
      await onDeleted(item.id);
      onClose();
    } catch (e: any) {
      setNotice('error', e?.mesg || '删除失败');
    }
  };

  useEscape(() => {
    if (anyModalOpen) return;
    requestClose();
  }, shown);

  return (
    <PanelShell shown={shown} onRequestClose={requestClose} widthClass="md:w-1/2 md:max-w-[760px]">
      <PanelHeader
        icon={<RobotIcon size={14} className="flex-shrink-0 text-amber-600" />}
        name={nickname}
        onDelete={item && !readOnly ? () => setDeleteOpen(true) : undefined}
        onClose={requestClose}
      />
      <PanelNoticeBar notice={notice} onDismiss={clearNotice} />
      <div className="flex-1 overflow-y-auto min-h-0 px-6 sm:px-8 pt-6 pb-6">
        <div className="min-h-full flex flex-col gap-5">
          {readOnly && (
            <div className="rounded-md border border-amber-300 bg-amber-50 px-3 py-2 text-sm text-amber-700 dark:border-amber-700 dark:bg-amber-900/30 dark:text-amber-400">
              这是其他用户的角色，只能查看。
            </div>
          )}
          <div>
            <label
              htmlFor="role-nickname"
              className="block text-[13px] text-[#8a8378] dark:text-neutral-400 mb-2"
            >
              昵称
            </label>
            <Input
              id="role-nickname"
              value={nickname}
              onChange={(e) => {
                setNickname(e.target.value);
                clearNotice();
              }}
              placeholder="聊天室里显示的名字，不要求唯一"
              maxLength={32}
              className="text-base"
              autoFocus={isNew}
              disabled={readOnly}
            />
          </div>

          <div>
            <label
              htmlFor="role-description"
              className="block text-[13px] text-[#8a8378] dark:text-neutral-400 mb-2"
            >
              说明（可选）
            </label>
            <Input
              id="role-description"
              value={description}
              onChange={(e) => {
                setDescription(e.target.value);
                clearNotice();
              }}
              placeholder="一句话说明这个角色做什么，显示在名称后面"
              maxLength={64}
              className="text-base"
              disabled={readOnly}
            />
          </div>

          {/* 模型：PC 上与 label 左右排（其余字段仍上下排）；手机上下排且控件撑满宽度 */}
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:gap-2">
            <span className="block text-[13px] text-[#8a8378] dark:text-neutral-400">模型</span>
            <ChatModelPicker
              models={pickerModels}
              selected={model}
              onSelect={(m) => {
                setModel(m ? { vendor: m.vendor, name: m.name } : null);
                clearNotice();
              }}
              disabled={readOnly}
              className="flex items-center gap-1 w-full sm:w-auto"
              triggerClassName="w-full max-w-none sm:w-auto sm:max-w-[24rem]"
              temperature={temperature}
              reasoning={reasoning}
              defaults={paramDefaults}
              onTemperatureChange={(v) => {
                setTemperature(v);
                clearNotice();
              }}
              onReasoningChange={(v) => {
                setReasoning(v);
                clearNotice();
              }}
            />
          </div>

          <div className="flex flex-1 flex-col min-h-0">
            <label
              htmlFor="role-prompt"
              className="block flex-shrink-0 text-[13px] text-[#8a8378] dark:text-neutral-400 mb-2"
            >
              行事规则（可选）
            </label>
            <textarea
              id="role-prompt"
              value={prompt}
              onChange={(e) => {
                setPrompt(e.target.value);
                clearNotice();
              }}
              placeholder="指导 Agent 判断是否回复、如何回复；留空则使用默认规则"
              spellCheck={false}
              disabled={readOnly}
              className="w-full flex-1 min-h-[180px] rounded-md border border-neutral-200 dark:border-neutral-800 bg-transparent p-3 text-base md:text-sm leading-[1.8] outline-none resize-none focus-visible:ring-1 focus-visible:ring-neutral-950 dark:focus-visible:ring-neutral-300 placeholder:text-neutral-400 disabled:opacity-50"
            />
          </div>

          {!readOnly && (
            <div className="flex items-center justify-end gap-2 pt-2">
              <Button variant="outline" size="sm" onClick={requestClose}>
                取消
              </Button>
              <Button size="sm" onClick={save} disabled={saving}>
                {isNew ? '创建' : '保存'}
              </Button>
            </div>
          )}
        </div>
      </div>
      {deleteOpen && item && (
        <ConfirmModal
          title={`删除 ${item.nickname}`}
          confirmText="删除"
          destructive
          onConfirm={confirmDelete}
          onClose={() => setDeleteOpen(false)}
        >
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            {`将删除角色「${item.nickname}」，确定？`}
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

// 聊天室角色 tab：列表 + 右侧滑入的编辑面板。
export function ChatroomRolesTab() {
  const [roles, setRoles] = useState<ChatRole[]>([]);
  const [query, setQuery] = useState('');
  const [panelOpen, setPanelOpen] = useState(false);
  const [panelShown, setPanelShown] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const { notice, setNotice, clearNotice } = usePanelNotice();

  const selected = roles.find((r) => r.id === selectedId) ?? null;

  // 模型列表：与 chat composer 完全同源（含白名单过滤与排序），保证菜单与图标一致。
  const pickerModels: PickerModel[] = useActiveModels().data ?? [];
  // 全局参数：模型参数面板的偏离基准（GET /api/chat-params）。
  const [paramDefaults, setParamDefaults] = useState<{
    temperature: number;
    reasoning: ReasoningValue;
  }>({ temperature: 0.7, reasoning: 'medium' });

  useEffect(() => {
    let stale = false;
    getChatParams()
      .then((val) => {
        if (stale || !val) return;
        try {
          const p = JSON.parse(val) as { temperature?: number; reasoning?: string };
          setParamDefaults({
            temperature: p.temperature ?? 0.7,
            reasoning: (p.reasoning || 'medium') as ReasoningValue,
          });
        } catch {
          /* 全局参数 JSON 非法时保持默认 */
        }
      })
      .catch(() => {
        /* 404=未初始化，保持默认 */
      });
    return () => {
      stale = true;
    };
  }, []);

  // 挂载时拉取角色列表。
  useEffect(() => {
    let stale = false;
    listChatRoles()
      .then((list) => {
        if (!stale) setRoles(list);
      })
      .catch((e: { mesg?: string }) => {
        if (!stale) setNotice('error', e?.mesg || '加载角色失败');
      });
    return () => {
      stale = true;
    };
  }, [setNotice]);

  // 面板打开后延迟一帧置位 shown，触发从右滑入的过渡动画。
  useEffect(() => {
    if (panelOpen) {
      requestAnimationFrame(() => setPanelShown(true));
    } else {
      setPanelShown(false);
    }
  }, [panelOpen]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return roles
      .filter((r) => {
        if (!q) return true;
        const hay =
          `${r.nickname}\u0000${r.description}\u0000${r.model?.vendor ?? ''}\u0000${r.model?.name ?? ''}`.toLowerCase();
        return hay.includes(q);
      })
      .sort((a, b) => {
        // 自己的角色在前，其他人的在后；同类内按名称排序（中文拼音、拉丁字母序）。
        if (a.mine !== b.mine) return a.mine ? -1 : 1;
        return NAME_COLLATOR.compare(a.nickname, b.nickname);
      });
  }, [roles, query]);

  const openRole = (id: string) => {
    setSelectedId(id);
    setPanelOpen(true);
  };

  const openNew = () => {
    setSelectedId(null);
    setPanelOpen(true);
  };

  const closePanel = () => setPanelOpen(false);

  const onSaved = async (role: ChatRole) => {
    const input = toRoleInput(role);
    const saved = role.id ? await updateChatRole(role.id, input) : await createChatRole(input);
    setRoles((prev) => {
      const exists = prev.some((r) => r.id === saved.id);
      return exists ? prev.map((r) => (r.id === saved.id ? saved : r)) : [saved, ...prev];
    });
    if (!selectedId) setSelectedId(saved.id);
  };

  const onDeleted = async (id: string) => {
    await deleteChatRole(id);
    setRoles((prev) => prev.filter((r) => r.id !== id));
    setSelectedId(null);
  };

  const toggleEnabled = async (id: string, enabled: boolean) => {
    const target = roles.find((r) => r.id === id);
    if (!target?.mine) return;
    setRoles((prev) => prev.map((r) => (r.id === id ? { ...r, enabled } : r)));
    try {
      await setChatRoleEnabled(id, enabled);
    } catch (e: any) {
      setRoles((prev) => prev.map((r) => (r.id === id ? { ...r, enabled: !enabled } : r)));
      setNotice('error', e?.mesg || '操作失败');
    }
  };

  const ownerLabel = (r: ChatRole) => (r.mine ? '我' : r.owner);

  return (
    <div className="h-full flex flex-col min-h-0">
      <PanelNoticeBar notice={notice} onDismiss={clearNotice} />
      <p className="flex-shrink-0 mb-5 text-sm text-neutral-600 dark:text-neutral-400">
        每个角色对应聊天室里的一个参与者，Agent 在后台以该身份收发消息。
      </p>

      {/* 搜索（左）+ 新建（右） */}
      <div className="flex items-center gap-3 flex-shrink-0 mb-3">
        <div className="relative w-full max-w-xs flex-1 min-w-[160px]">
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索角色…"
            className={`${CONTROL_H} text-base w-full pr-8`}
          />
          <SearchIcon
            size={16}
            className="absolute right-2.5 top-1/2 -translate-y-1/2 text-neutral-400 pointer-events-none"
          />
        </div>
        <Button onClick={openNew} className="ml-auto flex-shrink-0">
          <PlusCircleIcon size={16} />
          <span>新建角色</span>
        </Button>
      </div>

      {/* 列表 */}
      <div className="flex-1 min-h-0 rounded-lg shadow border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 flex flex-col overflow-hidden">
        {/* 表头：仅桌面显示 */}
        <div className="hidden md:grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)_5rem_4rem] items-center gap-3 px-4 py-2.5 text-sm text-neutral-500 dark:text-neutral-400 bg-neutral-50 dark:bg-neutral-800/50 border-b border-neutral-200 dark:border-neutral-800 flex-shrink-0">
          <span>角色</span>
          <span>模型</span>
          <span>归属</span>
          <span className="text-center">启用</span>
        </div>
        <div className="flex-1 overflow-y-auto min-h-0">
          {filtered.length === 0 && (
            <div className="p-6 text-base text-neutral-400 text-center">还没有角色</div>
          )}
          {filtered.map((r) => (
            <div
              key={r.id}
              onClick={() => openRole(r.id)}
              className="grid grid-cols-[minmax(0,1fr)_auto] md:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_5rem_4rem] items-center gap-3 px-4 py-3 cursor-pointer border-b border-neutral-100 dark:border-neutral-800/60 transition-colors hover:bg-neutral-50 dark:hover:bg-neutral-800/50"
            >
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  openRole(r.id);
                }}
                className="flex items-center gap-3 min-w-0 text-left"
              >
                <RoleAvatar name={r.nickname} />
                <div className="min-w-0">
                  <div className="truncate font-medium text-neutral-900 dark:text-neutral-100">
                    {r.nickname}
                    {r.description && (
                      <span className="hidden md:inline font-normal text-neutral-500 dark:text-neutral-400">
                        （{r.description}）
                      </span>
                    )}
                  </div>
                  {/* 移动端：模型与归属并入第二行（说明不在移动端显示） */}
                  <div className="md:hidden mt-0.5 truncate text-sm text-neutral-500 dark:text-neutral-400">
                    {modelLabel(r)} · {ownerLabel(r)}
                  </div>
                </div>
              </button>
              <div className="hidden md:block truncate text-sm text-neutral-500 dark:text-neutral-400">
                {modelLabel(r)}
              </div>
              <div className="hidden md:block truncate text-sm text-neutral-500 dark:text-neutral-400">
                {ownerLabel(r)}
              </div>
              <div className="flex justify-center">
                <Toggle
                  checked={r.enabled}
                  onChange={(v) => toggleEnabled(r.id, v)}
                  label={`启用 ${r.nickname}`}
                  disabled={!r.mine}
                />
              </div>
            </div>
          ))}
        </div>
      </div>

      {/* 详情面板：从右侧滑入 */}
      {panelOpen && (
        <RolePanel
          key={selectedId ?? 'new'}
          item={selected}
          shown={panelShown}
          readOnly={!!selected && !selected.mine}
          pickerModels={pickerModels}
          paramDefaults={paramDefaults}
          onClose={closePanel}
          onSaved={onSaved}
          onDeleted={onDeleted}
        />
      )}
    </div>
  );
}

// skill 详情面板：名称 + 描述 + SKILL.md 正文 + 附件卡，单一编辑态。
// 与 pref 面板（pref-panel.tsx）完全独立，互不共用状态机。
// 新建态（item=null）：名称门禁 + 附件仅暂存于内存，点「完成」才建 skill 并落盘附件。
import { useEffect, useRef, useState } from 'react';
import { FolderIcon, MagicIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import {
  deleteSkill,
  deleteSkillFile,
  getSkillFile,
  listSessions,
  saveSkill,
  saveSkillFile,
} from '@/lib/api';
import { DirPickerDialog } from '../chat/dir-picker-dialog';
import {
  BodyCard,
  ConfirmModal,
  type CreatedItem,
  DescField,
  Modal,
  NameField,
  PanelHeader,
  type PanelItem,
  PanelNoticeBar,
  PanelShell,
  usePanelNotice,
} from './panel-common';

// 名称即 skill 目录名，只接受 kebab-case
const KEBAB = /^[a-z0-9]+(-[a-z0-9]+)*$/;

// 新建态暂存的附件：尚未落盘，仅存在于面板内存
interface StagedFile {
  path: string;
  content: string;
}

export function SkillPanel({
  item,
  shown,
  isAdmin = false,
  scopes = [],
  onClose,
  onChanged,
}: {
  item: PanelItem | null;
  shown: boolean;
  // 当前用户是否 admin：仅影响全局分区的写权限
  isAdmin?: boolean;
  // 已知项目分区路径（来自当前列表），供新建时选择
  scopes?: string[];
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
  // accordion：当前展开的区块（'body' | 文件路径），同时只允许一个展开
  const [openSection, setOpenSection] = useState<string | null>('body');
  const [fileContent, setFileContent] = useState('');
  const [fileLoading, setFileLoading] = useState(false);
  const [fileSaving, setFileSaving] = useState(false);
  const [fileEditing, setFileEditing] = useState(false);
  const [fileBaseline, setFileBaseline] = useState('');
  const [fileError, setFileError] = useState('');
  const [fileDeleteOpen, setFileDeleteOpen] = useState(false);
  const [fileDeleteTarget, setFileDeleteTarget] = useState<string | null>(null);
  const [newFileDialogOpen, setNewFileDialogOpen] = useState(false);
  const [newFileName, setNewFileName] = useState('');
  const [newFileError, setNewFileError] = useState('');
  const [stagedFiles, setStagedFiles] = useState<StagedFile[]>([]);
  // 已落盘附件列表：本地维护，保存/删除附件时同步更新；
  // 父级的列表/详情刷新已改为面板关闭后才执行，不能依赖 item.files 实时更新
  const [files, setFiles] = useState<string[]>(item?.files ?? []);
  // 新建态的分区选择：'' = 全局；非空 = 项目 workdir 绝对路径
  const [newScope, setNewScope] = useState('');
  // 描述失焦自动保存进行中：此期间忽略关面板请求，避免竞态误弹「放弃修改」确认框
  const descSavingRef = useRef(false);
  const { notice, setNotice, clearNotice } = usePanelNotice();
  // 保存位置目录选择对话框：复用聊天的 DirPickerDialog，需要借一个已有 session 的 sid
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [pickerSid, setPickerSid] = useState('');
  const scope = isNew ? newScope || undefined : item?.scope;
  // 项目分区人人可管理，全局分区仅 admin；新建态先放开编辑，保存时由服务端校验分区权限
  const canEdit = isNew || isAdmin || !!scope;
  const anyModalOpen =
    deleteOpen || fileDeleteOpen || closeConfirmOpen || newFileDialogOpen || dirPickerOpen;
  // 名称合法才解锁正文编辑与附件创建
  const nameValid = KEBAB.test(name.trim());

  // 新建态打开面板时取最近一个 session 的 id，供 DirPickerDialog 浏览文件系统用
  useEffect(() => {
    if (!isNew || !shown || pickerSid) return;
    listSessions()
      .then((rows) => setPickerSid(rows[0]?.id ?? ''))
      .catch(() => setPickerSid(''));
  }, [isNew, shown, pickerSid]);

  // 详情异步到达后同步草稿与基线，避免列表缓存与真实内容不一致导致误判未保存
  useEffect(() => {
    if (!item) {
      setName('');
      setDescription('');
      setBody('');
      setBodyBaseline('');
      setBaseline({ name: '', description: '' });
      setBodyEditing(true);
      setOpenSection('body');
      setFileEditing(false);
      setStagedFiles([]);
      setFiles([]);
      return;
    }
    setName(item.name);
    setDescription(item.description);
    setBody(item.body);
    setBodyBaseline(item.body);
    setBaseline({ name: item.name, description: item.description });
    setBodyEditing(false);
    setOpenSection('body');
    setFileEditing(false);
    setStagedFiles([]);
    setFiles(item.files ?? []);
  }, [item?.name, item?.description, item?.body]);

  const dirty = () =>
    isNew
      ? name !== '' || description !== '' || body !== '' || stagedFiles.length > 0
      : bodyEditing ||
        fileEditing ||
        name !== baseline.name ||
        description !== baseline.description;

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
      setNotice('error', '名称需为 kebab-case：小写字母/数字/连字符，如 my-skill');
      return false;
    }
    clearNotice();
    setSaving(true);
    try {
      await saveSkill(trimmed, { description, body }, scope);
      // 新建：skill 落盘后再按顺序把暂存附件写进磁盘
      if (isNew) {
        for (const f of stagedFiles) {
          await saveSkillFile(trimmed, f.path, f.content, scope);
        }
      }
      setBaseline({ name: trimmed, description });
      setBodyBaseline(body);
      setNotice('success', '已保存');
      await onChanged(
        isNew
          ? {
              type: 'skill',
              name: trimmed,
              description,
              body,
              files: stagedFiles.map((f) => f.path),
              scope,
            }
          : undefined,
      );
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
      await deleteSkill(item.name, item.scope);
      setDeleteOpen(false);
      await onChanged();
      showToast(`已删除 ${item.name}`);
      onClose();
    } catch (e: any) {
      setNotice('error', e.mesg || '删除失败');
    }
  };

  const confirmRemoveFile = async () => {
    if (!item) return;
    try {
      await deleteSkillFile(item.name, fileDeleteTarget ?? '', item.scope);
      // 本地同步附件列表（父级刷新延迟到面板关闭后）
      setFiles((prev) =>
        prev.filter((f) => f !== fileDeleteTarget && f !== `${fileDeleteTarget}/`),
      );
      setFileDeleteOpen(false);
      setFileDeleteTarget(null);
      if (openSection === fileDeleteTarget) {
        setOpenSection(null);
        setFileEditing(false);
      }
      await onChanged();
      setNotice('success', `已删除 ${fileDeleteTarget ?? ''}`);
    } catch (e: any) {
      setNotice('error', e.mesg || '删除失败');
    }
  };

  // 正文卡展开/收起：与附件卡共用 openSection，切换时清掉另一侧的编辑态
  const toggleBodyCard = () => {
    if (openSection === 'body') {
      setOpenSection(null);
      setBodyEditing(false);
      return;
    }
    setOpenSection('body');
    // 新建态正文始终是编辑态；已存在条目展开时进入预览态
    setBodyEditing(isNew);
    setFileEditing(false);
  };

  const startBodyEdit = () => {
    setBodyBaseline(body);
    setBodyEditing(true);
  };

  // 展开文件区块时按需加载内容；再次点击收起
  const toggleFileCard = async (path: string) => {
    if (openSection === path) {
      setOpenSection(null);
      setFileEditing(false);
      return;
    }
    // 新建态：附件只在内存里，直接进编辑态
    if (isNew) {
      const staged = stagedFiles.find((f) => f.path === path);
      setOpenSection(path);
      setFileEditing(true);
      setFileContent(staged?.content ?? '');
      setFileBaseline(staged?.content ?? '');
      setFileError('');
      return;
    }
    if (!item) return;
    setOpenSection(path);
    setFileEditing(false);
    setFileContent('');
    setFileError('');
    setFileLoading(true);
    try {
      const content = await getSkillFile(item.name, path, item.scope);
      setFileContent(content);
    } catch (e: any) {
      // 不收起区块：让用户看到失败原因，否则表现为“点击无响应”
      setFileError(e.mesg || '读取文件失败');
    } finally {
      setFileLoading(false);
    }
  };

  const saveFileCard = async () => {
    if (!openSection || openSection === 'body') return;
    // 新建态：只更新暂存内容并退出编辑态，不落盘
    if (isNew) {
      setStagedFiles((prev) =>
        prev.map((f) => (f.path === openSection ? { ...f, content: fileContent } : f)),
      );
      setFileEditing(false);
      setNotice('success', '已暂存');
      return;
    }
    if (!item || fileSaving) return;
    setFileSaving(true);
    try {
      await saveSkillFile(item.name, openSection, fileContent, item.scope);
      setOpenSection(null);
      setFileEditing(false);
      await onChanged();
      setNotice('success', '已保存');
    } catch (e: any) {
      setNotice('error', e.mesg || '保存失败');
    } finally {
      setFileSaving(false);
    }
  };

  // 取消附件编辑：回滚到进入编辑态时的内容
  const cancelFileEdit = () => {
    // 新建态：从没暂存过内容的卡片，取消即整张卡片消失
    if (isNew) {
      const staged = stagedFiles.find((f) => f.path === openSection);
      if (staged && staged.content === '') {
        setStagedFiles((prev) => prev.filter((f) => f.path !== openSection));
        setOpenSection(null);
        setFileEditing(false);
        setFileContent('');
        return;
      }
      setFileContent(staged?.content ?? '');
      setFileEditing(false);
      return;
    }
    setFileContent(fileBaseline);
    setFileEditing(false);
  };

  const openNewFileDialog = () => {
    setNewFileName('');
    setNewFileError('');
    setNewFileDialogOpen(true);
  };

  const confirmNewFile = () => {
    const raw = newFileName.trim();
    if (!raw) {
      setNewFileError('文件名不能为空');
      return;
    }
    // 统一按 / 分隔，兼容 Windows 风格输入
    const p = raw.replace(/\\/g, '/');
    if (p.startsWith('/') || /^[a-zA-Z]:/.test(p)) {
      setNewFileError('请填写相对路径，不要以盘符或 / 开头');
      return;
    }
    const segs = p.split('/');
    if (segs.some((s) => s === '' || s === '.' || s === '..')) {
      setNewFileError('路径含有非法的目录段（空 / . / ..）');
      return;
    }
    // 同名拦截需覆盖 SKILL.md（正文卡已渲染）、已存在目录与已暂存附件
    const existing = files;
    if (
      p === 'SKILL.md' ||
      existing.includes(p) ||
      existing.includes(`${p}/`) ||
      stagedFiles.some((f) => f.path === p)
    ) {
      setNewFileError('同名文件已存在');
      return;
    }
    setNewFileDialogOpen(false);
    setStagedFiles((prev) => [...prev, { path: p, content: '' }]);
    setOpenSection(p);
    setFileEditing(true);
    setFileContent('');
    setFileBaseline('');
    setFileError('');
  };

  const requestRemoveFile = (path: string) => {
    // 新建态：附件未落盘，直接移除，无需确认
    if (isNew) {
      setStagedFiles((prev) => prev.filter((f) => f.path !== path));
      if (openSection === path) {
        setOpenSection(null);
        setFileEditing(false);
        setFileContent('');
      }
      return;
    }
    setFileDeleteTarget(path);
    setFileDeleteOpen(true);
  };

  // Esc 逐层退出：正文编辑 → 附件编辑 → 收起展开区块 → 关面板（有未保存修改时关面板会先弹确认）
  // 新建态正文默认就是编辑态，Esc 不在此处退出正文编辑，直接往下走
  useEscape(() => {
    if (!isNew && bodyEditing) {
      cancelBodyEdit();
    } else if (fileEditing) {
      cancelFileEdit();
    } else if (openSection !== null) {
      setOpenSection(null);
    } else {
      requestClose();
    }
  }, shown && !anyModalOpen);

  // 附件列表里不出现 SKILL.md（正文卡已渲染）与目录；新建态只列暂存附件
  const fileCards = files.filter((f) => !f.endsWith('/') && f !== 'SKILL.md');
  const cards = isNew ? stagedFiles.map((f) => f.path) : fileCards;

  return (
    <PanelShell shown={shown} onRequestClose={requestClose}>
      <PanelHeader
        icon={<MagicIcon size={14} className="text-green-600 flex-shrink-0" />}
        name={name}
        usage={item?.usage}
        // 未保存过：垃圾桶=丢弃草稿关面板；已保存过：真删除（无写权限时不渲染垃圾桶）
        onDelete={item ? (canEdit ? () => setDeleteOpen(true) : undefined) : requestClose}
        onClose={requestClose}
      />
      <PanelNoticeBar notice={notice} onDismiss={clearNotice} />
      <div className="flex-1 overflow-y-auto min-h-0 px-10 pt-7 pb-7">
        {/* min-h-full：内容短时卡片可 flex-1 填满到底部，内容长时正常滚动 */}
        <div className="min-h-full flex flex-col">
          {/* 非 admin 看全局 skill：界面与 admin 一致，仅隐藏写入口（编辑/删除/增加文件） */}
          {isNew && (
            <div className="mb-5">
              <label htmlFor="skill-scope-input" className="mb-1.5 block text-sm text-neutral-500">
                保存位置
              </label>
              <div className="relative">
                <Input
                  id="skill-scope-input"
                  value={newScope}
                  onChange={(e) => {
                    setNewScope(e.target.value);
                    clearNotice();
                  }}
                  list="skill-scope-options"
                  placeholder="留空 = 全局分区；或填入项目目录路径"
                  className="text-sm pr-10"
                />
                <button
                  type="button"
                  onClick={() => setDirPickerOpen(true)}
                  disabled={!pickerSid}
                  title={pickerSid ? '浏览文件系统选择目录' : '暂无可用会话，请手动填写路径'}
                  aria-label="选择目录"
                  className="absolute right-1.5 top-1/2 -translate-y-1/2 h-7 w-7 flex items-center justify-center rounded-md cursor-pointer text-[#6f695f] dark:text-neutral-300 hover:bg-[#f2efe8] dark:hover:bg-neutral-700 disabled:cursor-not-allowed disabled:opacity-50"
                >
                  <FolderIcon size={16} />
                </button>
              </div>
              <datalist id="skill-scope-options">
                {scopes.map((s) => (
                  <option key={s} value={s} />
                ))}
              </datalist>
              {!isAdmin && !newScope && (
                <p className="mt-1 text-sm text-neutral-400">
                  非管理员只能保存到项目分区，请填入项目目录路径
                </p>
              )}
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
            placeholder="一句话描述这个 skill 的用途与触发时机（会用于意图匹配）…"
            onCommit={saveDescription}
            canEdit={canEdit}
          />
          <div
            className={`rounded-[10px] border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-900 overflow-hidden flex flex-col ${
              openSection === 'body' && (bodyEditing || isNew)
                ? 'flex-1 min-h-0 mt-[26px]'
                : 'mt-[26px]'
            }`}
          >
            <BodyCard
              label="SKILL.md"
              body={body}
              open={openSection === 'body'}
              editing={bodyEditing}
              saving={saving}
              onToggle={toggleBodyCard}
              onStartEdit={startBodyEdit}
              onCancelEdit={cancelBodyEdit}
              onSave={save}
              onChange={(v) => {
                setBody(v);
                clearNotice();
              }}
              disabled={isNew && !nameValid}
              canEdit={canEdit}
              placeholder={isNew && !nameValid ? '请先设定 skill 名称' : undefined}
              fill={openSection === 'body' && (bodyEditing || isNew)}
            />
            {cards.map((f) => (
              <div key={f} className="border-b border-[#e4dfd4] dark:border-neutral-800">
                <div className="flex items-center px-4 py-3 hover:bg-[#f7f4ee] dark:hover:bg-neutral-800">
                  <button
                    type="button"
                    onClick={() => toggleFileCard(f)}
                    className="flex-1 flex items-center min-w-0 text-left cursor-pointer"
                  >
                    <span
                      className="text-[15px] font-semibold text-[#33302a] dark:text-neutral-100 truncate"
                      title={f}
                    >
                      {f}
                    </span>
                  </button>
                  {canEdit && openSection === f && !fileEditing && !isNew && (
                    <button
                      type="button"
                      onClick={() => {
                        // 进入编辑态前存档，取消时回滚
                        setFileBaseline(fileContent);
                        setFileEditing(true);
                      }}
                      className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#6f695f] dark:text-neutral-300 hover:bg-[#f2efe8] dark:hover:bg-neutral-700"
                    >
                      编辑
                    </button>
                  )}
                  {canEdit && openSection === f && !fileEditing && !isNew && (
                    <button
                      type="button"
                      onClick={() => requestRemoveFile(f)}
                      className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#b04a3a] dark:text-red-400 hover:bg-[#f7ecea] dark:hover:bg-red-950/40"
                    >
                      删除
                    </button>
                  )}
                  {canEdit && openSection === f && (fileEditing || isNew) && (
                    <>
                      <button
                        type="button"
                        onClick={cancelFileEdit}
                        className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#6f695f] dark:text-neutral-300 hover:bg-[#f2efe8] dark:hover:bg-neutral-700"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        onClick={saveFileCard}
                        disabled={fileSaving}
                        className="ml-2 flex-shrink-0 border-none rounded-md text-xs px-2.5 py-1 cursor-pointer bg-[#3d6b52] dark:bg-green-700 text-white hover:bg-[#325a44] dark:hover:bg-green-600 disabled:opacity-60"
                      >
                        {fileSaving ? '保存中…' : isNew ? '暂存' : '保存'}
                      </button>
                      <button
                        type="button"
                        onClick={() => requestRemoveFile(f)}
                        className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#b04a3a] dark:text-red-400 hover:bg-[#f7ecea] dark:hover:bg-red-950/40"
                      >
                        删除
                      </button>
                    </>
                  )}
                  <button
                    type="button"
                    onClick={() => toggleFileCard(f)}
                    aria-label={openSection === f ? '收起' : '展开'}
                    className="ml-1 flex-shrink-0 text-xs text-[#a39c8f] dark:text-neutral-500 cursor-pointer p-1.5 -mr-1"
                  >
                    <span
                      className={`inline-block transition-transform ${openSection === f ? '' : 'rotate-90'}`}
                    >
                      ▾
                    </span>
                  </button>
                </div>
                {openSection === f && (
                  <div className="px-4 pb-4">
                    {fileError ? (
                      <div className="text-sm text-[#b04a3a] dark:text-red-400">
                        读取失败：{fileError}
                      </div>
                    ) : fileLoading ? (
                      <div className="text-sm text-[#a39c8f] dark:text-neutral-500">加载中…</div>
                    ) : fileEditing || isNew ? (
                      <textarea
                        value={fileContent}
                        onChange={(e) => {
                          setFileContent(e.target.value);
                          clearNotice();
                        }}
                        spellCheck={false}
                        className="w-full h-48 p-3 text-sm font-mono leading-relaxed rounded-md border border-[#e4dfd4] dark:border-neutral-800 bg-transparent resize-none focus:outline-none focus:border-[#3d6b52] dark:focus:border-green-600"
                      />
                    ) : fileContent.trim() ? (
                      <pre className="text-[13px] font-mono leading-[1.7] text-[#33302a] dark:text-neutral-100 whitespace-pre-wrap break-all bg-[#f7f4ee] dark:bg-neutral-800 rounded-md p-3 border border-[#e4dfd4] dark:border-neutral-800">
                        {fileContent}
                      </pre>
                    ) : (
                      <div className="text-sm text-[#b8b1a3] dark:text-neutral-500">空文件</div>
                    )}
                  </div>
                )}
              </div>
            ))}
            {canEdit && (item || isNew) && (
              <div>
                <button
                  type="button"
                  onClick={openNewFileDialog}
                  disabled={isNew && !nameValid}
                  className="w-full flex items-center px-4 py-3 text-left cursor-pointer hover:bg-[#f7f4ee] dark:hover:bg-neutral-800 disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-transparent"
                >
                  <span className="text-[15px] font-semibold text-[#3d6b52] dark:text-green-400">
                    ＋ 增加文件
                  </span>
                </button>
                {isNew && !nameValid && (
                  <div className="px-4 pb-3 text-sm text-[#b8b1a3] dark:text-neutral-500">
                    请先设定 skill 名称
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      </div>

      {dirPickerOpen && isNew && (
        <DirPickerDialog
          zIndex={80}
          open={dirPickerOpen}
          sid={pickerSid}
          mode="browse"
          initialPid={0}
          title="选择保存位置"
          onClose={() => setDirPickerOpen(false)}
          onPick={(picked) => setNewScope(picked)}
        />
      )}
      {deleteOpen && item && (
        <ConfirmModal
          title={`删除 ${item.name}`}
          confirmText="删除"
          destructive
          onConfirm={confirmDelete}
          onClose={() => setDeleteOpen(false)}
        >
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            将删除技能{' '}
            <span className="text-[#b04a3a] dark:text-red-400 font-semibold">{item.name}</span>
            ，确定？
          </div>
        </ConfirmModal>
      )}
      {fileDeleteOpen && (
        <Modal
          title={`删除 ${fileDeleteTarget ?? ''}`}
          onClose={() => setFileDeleteOpen(false)}
          footer={
            <>
              <Button variant="outline" size="sm" onClick={() => setFileDeleteOpen(false)}>
                取消
              </Button>
              <Button size="sm" onClick={confirmRemoveFile}>
                删除
              </Button>
            </>
          }
        >
          <div className="text-base text-neutral-600 dark:text-neutral-300">
            将从 {item?.name ?? ''} 中删除该文件，删除后不可恢复。
          </div>
        </Modal>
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
      {newFileDialogOpen && (
        <Modal
          title="增加文件"
          onClose={() => setNewFileDialogOpen(false)}
          footer={
            <>
              <Button variant="outline" size="sm" onClick={() => setNewFileDialogOpen(false)}>
                取消
              </Button>
              <Button size="sm" onClick={confirmNewFile}>
                创建
              </Button>
            </>
          }
        >
          <Input
            value={newFileName}
            onChange={(e) => {
              setNewFileName(e.target.value);
              setNewFileError('');
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') confirmNewFile();
            }}
            placeholder="文件名（相对路径，如 data/price-table.json）"
            spellCheck={false}
            autoFocus
            aria-label="文件名"
          />
          {newFileError && (
            <div className="mt-2 text-sm text-[#b04a3a] dark:text-red-400">{newFileError}</div>
          )}
          <div className="mt-2 text-sm text-[#a39c8f] dark:text-neutral-500">
            可用 / 建立子目录；创建后进入编辑态，点击保存才写入磁盘。
          </div>
        </Modal>
      )}
    </PanelShell>
  );
}

// skill / pref 详情面板共用组件：弹窗容器、顶栏、名称/描述/正文卡、确认弹窗。
import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react';
import { CloseIcon, PenIcon, TrashIcon } from '@/components/icons';
import { Markdown } from '@/components/Markdown';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';

export function Modal({
  title,
  onClose,
  children,
  footer,
  wide = false,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
}) {
  return (
    <div
      className="fixed inset-0 z-[70] bg-black/50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className={`bg-white dark:bg-neutral-900 rounded-2xl shadow-2xl w-full ${
          wide ? 'max-w-2xl' : 'max-w-lg'
        } flex flex-col max-h-[80vh]`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-5 py-3 border-b border-neutral-200 dark:border-neutral-700 flex items-center justify-between flex-shrink-0">
          <h3 className="font-semibold">{title}</h3>
          <Button variant="ghost" size="sm" onClick={onClose} aria-label="关闭">
            <CloseIcon size={16} />
          </Button>
        </div>
        <div className="p-5 overflow-y-auto flex-1 min-h-0">{children}</div>
        {footer && (
          <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-700 flex justify-end gap-2 flex-shrink-0">
            {footer}
          </div>
        )}
      </div>
    </div>
  );
}

// 面板内反馈：toast 层级低于滑出面板会被遮挡，故直接在面板顶部提示
export interface PanelNotice {
  type: 'success' | 'error';
  msg: string;
}

export function usePanelNotice() {
  const [notice, setNoticeState] = useState<PanelNotice | null>(null);
  const timerRef = useRef<number | null>(null);

  const clearNotice = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setNoticeState(null);
  }, []);

  const setNotice = useCallback((type: PanelNotice['type'], msg: string) => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setNoticeState({ type, msg });
    if (type === 'success') {
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null;
        setNoticeState(null);
      }, 3000);
    }
  }, []);

  useEffect(
    () => () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    },
    [],
  );

  return { notice, setNotice, clearNotice };
}

export function PanelNoticeBar({
  notice,
  onDismiss,
}: {
  notice: PanelNotice | null;
  onDismiss: () => void;
}) {
  if (!notice) return null;
  return (
    <div
      role={notice.type === 'error' ? 'alert' : 'status'}
      className={`flex items-center gap-2 px-6 py-2 text-sm border-b flex-shrink-0 ${
        notice.type === 'error'
          ? 'bg-red-50 text-red-800 border-red-300 dark:bg-red-950/40 dark:text-red-300 dark:border-red-800'
          : 'bg-green-50 text-green-800 border-green-300 dark:bg-green-950/40 dark:text-green-300 dark:border-green-800'
      }`}
    >
      <span className="flex-1">{notice.msg}</span>
      <button
        type="button"
        onClick={onDismiss}
        aria-label="关闭提示"
        className="w-6 h-6 flex items-center justify-center rounded hover:bg-black/10 cursor-pointer"
      >
        ✕
      </button>
    </div>
  );
}

// 面板顶栏：类型图标 + 名称 + 使用次数 + 删除 + 关闭
export function PanelHeader({
  icon,
  name,
  usage,
  onDelete,
  onClose,
}: {
  icon: ReactNode;
  name: string;
  usage?: number;
  onDelete?: () => void;
  onClose: () => void;
}) {
  return (
    <div className="flex items-center gap-3 px-6 py-3.5 border-b border-[#e8e4db] dark:border-neutral-800 bg-white dark:bg-neutral-900 flex-shrink-0">
      <span className="text-[13px] text-[#9a938a] dark:text-neutral-400 truncate flex items-center gap-1.5">
        {icon}
        <b className="text-[15px] text-[#3d3830] dark:text-neutral-100 font-normal">
          {name || '未命名'}
        </b>
      </span>
      {usage !== undefined && (
        <span className="text-xs text-[#8a8378] dark:text-neutral-400 bg-[#efece5] dark:bg-neutral-800 rounded-full px-2.5 py-[3px] ml-2 flex-shrink-0">
          使用 {usage} 次
        </span>
      )}
      <div className="flex-1" />
      {onDelete && (
        <button
          type="button"
          aria-label="删除"
          onClick={onDelete}
          className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded-lg text-red-500 hover:text-red-600 hover:bg-red-50 dark:hover:bg-red-950/40`}
        >
          <TrashIcon size={17} />
        </button>
      )}
      <button
        type="button"
        aria-label="关闭"
        onClick={onClose}
        className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded-lg text-[#8a8378] dark:text-neutral-400 hover:text-[#3d3830] dark:hover:text-neutral-100 hover:bg-[#efece5] dark:hover:bg-neutral-800`}
      >
        <CloseIcon size={18} />
      </button>
    </div>
  );
}

// 名称：行内大标题，点笔才进入编辑
export function NameField({
  value,
  onChange,
  autoEdit = false,
  locked = false,
}: {
  value: string;
  onChange: (v: string) => void;
  // 新建态：面板打开即处于编辑态，光标就位
  autoEdit?: boolean;
  // 已落盘：名称即目录名，改名等于新建第二个 skill，锁为纯文本
  locked?: boolean;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [editing, setEditing] = useState(autoEdit);
  useEffect(() => {
    if (editing && inputRef.current) {
      inputRef.current.focus();
      inputRef.current.setSelectionRange(0, 0);
    }
  }, [editing]);
  return (
    <div className="flex items-baseline gap-2">
      {locked ? (
        <span className="text-[30px] font-extrabold text-[#2e2a24] dark:text-neutral-100 tracking-[0.5px] leading-tight">
          {value || '未命名'}
        </span>
      ) : editing ? (
        <input
          ref={inputRef}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onBlur={() => setEditing(false)}
          placeholder="未命名"
          spellCheck={false}
          className="field-sizing-content text-[30px] font-extrabold text-[#2e2a24] dark:text-neutral-100 tracking-[0.5px] bg-transparent outline-none border-b-2 border-dashed border-[#c9c2b4] dark:border-neutral-600 focus:border-[#c9c2b4] dark:focus:border-neutral-600 placeholder:text-[#c9c2b4] dark:placeholder:text-neutral-600 max-w-full"
        />
      ) : (
        <span className="text-[30px] font-extrabold text-[#2e2a24] dark:text-neutral-100 tracking-[0.5px] leading-tight">
          {value || '未命名'}
        </span>
      )}
      {!locked && (
        <PenIcon
          size={14}
          className="text-[#b0a99c] dark:text-neutral-500 flex-shrink-0 cursor-pointer hover:text-[#6f695f] dark:hover:text-neutral-300"
          onClick={() => setEditing(true)}
        />
      )}
    </div>
  );
}

// 描述：左边框引导块，展示态笔图标跟随文字末尾
export function DescField({
  value,
  onChange,
  placeholder,
  canEdit = true,
  // 失焦时回调：用于「失焦即保存」的内联提交（值未变时调用方自行忽略）
  onCommit,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
  // false = 只读展示，不渲染笔图标
  canEdit?: boolean;
  onCommit?: () => void;
}) {
  const ref = useRef<HTMLTextAreaElement>(null);
  const [editing, setEditing] = useState(false);
  useEffect(() => {
    if (editing && ref.current) {
      ref.current.focus();
      ref.current.setSelectionRange(0, 0);
    }
  }, [editing]);
  return (
    <div className="mt-3.5 border-l-[3px] border-[#d8d2c4] dark:border-neutral-700 focus-within:border-[#3d6b52] dark:focus-within:border-green-600 pl-3.5 py-1">
      {editing ? (
        <textarea
          ref={ref}
          onFocus={(e) => e.target.setSelectionRange(0, 0)}
          onBlur={() => {
            setEditing(false);
            onCommit?.();
          }}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder={placeholder}
          rows={2}
          className="w-full text-[15px] leading-[1.7] text-[#6f695f] dark:text-neutral-300 bg-transparent outline-none resize-none placeholder:text-[#b8b1a3] dark:placeholder:text-neutral-600"
        />
      ) : (
        <span className="text-[15px] leading-[1.7] text-[#6f695f] dark:text-neutral-300">
          {value || <span className="text-[#b8b1a3] dark:text-neutral-500">{placeholder}</span>}
          {canEdit && (
            <PenIcon
              size={13}
              className="inline-block ml-1.5 text-[#b0a99c] dark:text-neutral-500 cursor-pointer hover:text-[#6f695f] dark:hover:text-neutral-300"
              onClick={() => setEditing(true)}
            />
          )}
        </span>
      )}
    </div>
  );
}

// 正文卡：展开渲染 Markdown 预览，"编辑"切换 textarea
export function BodyCard({
  label,
  body,
  open,
  editing,
  saving,
  onToggle,
  onStartEdit,
  onCancelEdit,
  onSave,
  onChange,
  disabled = false,
  canEdit = true,
  placeholder = '正文（markdown）…',
  // true = 填满父容器剩余高度（编辑态用）：textarea 自动伸缩，卡片底部钉在容器底
  fill = false,
}: {
  label: string;
  body: string;
  open: boolean;
  editing: boolean;
  saving: boolean;
  onToggle?: () => void;
  onStartEdit: () => void;
  onCancelEdit: () => void;
  onSave: () => void;
  onChange: (v: string) => void;
  // 前置条件未满足（如未设定名称）：textarea 禁用且不渲染编辑/取消/完成
  disabled?: boolean;
  // false = 只读展示，不渲染编辑按钮
  canEdit?: boolean;
  placeholder?: string;
  fill?: boolean;
}) {
  return (
    <div
      className={`border-b border-[#e4dfd4] dark:border-neutral-800 ${fill ? 'flex-1 flex flex-col min-h-0' : ''}`}
    >
      <div className="flex items-center px-4 py-3 hover:bg-[#f7f4ee] dark:hover:bg-neutral-800">
        {onToggle ? (
          <button
            type="button"
            onClick={onToggle}
            className="flex-1 flex items-center min-w-0 text-left cursor-pointer"
          >
            <span className="text-[15px] font-semibold text-[#33302a] dark:text-neutral-100 truncate">
              {label}
            </span>
          </button>
        ) : (
          <span className="flex-1 flex items-center min-w-0 text-[15px] font-semibold text-[#33302a] dark:text-neutral-100 truncate">
            {label}
          </span>
        )}
        {open && !editing && !disabled && canEdit && (
          <button
            type="button"
            onClick={onStartEdit}
            className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#6f695f] dark:text-neutral-300 hover:bg-[#f2efe8] dark:hover:bg-neutral-700"
          >
            编辑
          </button>
        )}
        {open && editing && !disabled && (
          <>
            <button
              type="button"
              onClick={onCancelEdit}
              className="ml-2 flex-shrink-0 border border-[#e4dfd4] dark:border-neutral-800 bg-white dark:bg-neutral-800 rounded-md text-xs px-2.5 py-1 cursor-pointer text-[#6f695f] dark:text-neutral-300 hover:bg-[#f2efe8] dark:hover:bg-neutral-700"
            >
              取消
            </button>
            <button
              type="button"
              onClick={onSave}
              disabled={saving}
              className="ml-2 flex-shrink-0 border-none rounded-md text-xs px-2.5 py-1 cursor-pointer bg-[#3d6b52] dark:bg-green-700 text-white hover:bg-[#325a44] dark:hover:bg-green-600 disabled:opacity-60"
            >
              {saving ? '保存中…' : '完成'}
            </button>
          </>
        )}
        {onToggle && (
          <button
            type="button"
            onClick={onToggle}
            aria-label={open ? '收起' : '展开'}
            className="ml-1 flex-shrink-0 text-xs text-[#a39c8f] dark:text-neutral-500 cursor-pointer p-1.5 -mr-1"
          >
            <span className={`inline-block transition-transform ${open ? '' : 'rotate-90'}`}>
              ▾
            </span>
          </button>
        )}
      </div>
      {open && (
        <div className={`px-4 pb-4 ${fill ? 'flex-1 min-h-0 flex flex-col' : ''}`}>
          {editing ? (
            <textarea
              value={body}
              onChange={(e) => onChange(e.target.value)}
              spellCheck={false}
              disabled={disabled}
              placeholder={placeholder}
              className={`w-full text-[14px] font-mono leading-[1.8] text-[#33302a] dark:text-neutral-100 bg-transparent outline-none border border-[#e4dfd4] dark:border-neutral-800 rounded-md p-3 focus:border-[#3d6b52] dark:focus:border-green-600 placeholder:text-[#b8b1a3] dark:placeholder:text-neutral-600 ${
                fill ? 'flex-1 min-h-[200px] resize-none' : 'min-h-[300px] resize-y'
              }`}
            />
          ) : body.trim() ? (
            <Markdown content={body} />
          ) : (
            <div className="text-sm text-[#b8b1a3] dark:text-neutral-500">暂无正文</div>
          )}
        </div>
      )}
    </div>
  );
}

// 通用确认弹窗：删除条目、放弃修改、删除附件共用
export function ConfirmModal({
  title,
  children,
  confirmText,
  destructive = false,
  disabled = false,
  onConfirm,
  onClose,
}: {
  title: string;
  children: ReactNode;
  confirmText: string;
  destructive?: boolean;
  disabled?: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <Modal
      title={title}
      onClose={onClose}
      footer={
        <>
          <Button variant="outline" size="sm" onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            disabled={disabled}
            className={
              destructive ? 'bg-red-600 hover:bg-red-700 text-white border-red-600' : undefined
            }
            onClick={onConfirm}
          >
            {confirmText}
          </Button>
        </>
      }
    >
      {children}
    </Modal>
  );
}

// 新建保存成功后回传父级的条目数据，父级据此立刻切到已存在态
export interface CreatedItem {
  type: 'pref' | 'skill';
  name: string;
  description: string;
  body: string;
  files?: string[];
  scope?: string;
}

// 面板入参：已存在条目的详情；新建条目时传 null，由面板自持空草稿。
export interface PanelItem {
  type: 'pref' | 'skill';
  name: string;
  description: string;
  body: string;
  files?: string[];
  usage: number;
  rank: number;
  updated?: number;
  scope?: string;
  source?: string; // pref 来源标注：private/shared/overridden
}

// 滑出面板外壳：背景点击等同于点击关闭按钮，走未保存确认
export function PanelShell({
  shown,
  onRequestClose,
  children,
  widthClass = 'md:w-[min(92vw,880px)]',
}: {
  shown: boolean;
  onRequestClose: () => void;
  children: ReactNode;
  // 面板宽度（仅 md+ 生效）：默认与 pref/skill 一致，调用方可按内容密度覆盖
  widthClass?: string;
}) {
  return (
    <div className="fixed inset-0 z-[60] bg-black/45" onClick={onRequestClose}>
      <div
        className={`absolute top-0 right-0 h-full w-full ${widthClass} bg-[#fbfaf7] dark:bg-neutral-900 shadow-[-12px_0_40px_rgba(0,0,0,0.35)] flex flex-col transition-transform duration-200 ${
          shown ? 'translate-x-0' : 'translate-x-full'
        }`}
        onClick={(e) => e.stopPropagation()}
      >
        {children}
      </div>
    </div>
  );
}

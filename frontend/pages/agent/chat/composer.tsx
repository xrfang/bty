import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { FolderIcon, PaperPlaneIcon, StopIcon, UploadIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { ChatModelPicker } from '@/components/ui/chat-model-picker';
import { useConfirm } from '@/components/ui/confirm';
import { CONTROL_ICON } from '@/components/ui/control';
import { showToast } from '@/components/ui/toast';
import { getChatParams } from '@/lib/api/admin';
import { deleteUpload, getEscapeState, getSessionParams, setEscape } from '@/lib/api/session';
import { copyToClipboard } from '@/lib/clipboard';
import { MAX_TEXTAREA_ROWS } from '@/lib/layout';
import type { ReasoningKey } from '@/lib/reasoning-labels';
import {
  clearAtts,
  clearDraft,
  clearPendingParams,
  getAtts,
  getDraft,
  getPendingParams,
  type PendingParams,
  setAtts,
  setDraft,
  setPendingParams,
} from './draft-store';
import { EscapeUnlockDialog } from './escape-unlock-dialog';
import type { Attachment, ChatParamPatch, DrawerItem, ModelOption } from './types';

// 「下次不提示」的持久化键：置 1 后开锁不再弹说明
const ESCAPE_MODAL_DISMISSED_KEY = 'botany-escape-modal-dismissed';

interface MessageComposerProps {
  sessionId?: string;
  onSend: (
    text: string,
    drawerItems: DrawerItem[],
    imageDataUrls: string[],
    overrideModel?: { vendor: string; name: string },
    /** 本轮生成参数（面板选择值）；缺省时服务端沿用会话覆盖 / 全局默认 */
    params?: ChatParamPatch,
  ) => void;
  availableModels: ModelOption[];
  selectedModel: { vendor: string; name: string } | null;
  onSelectModel: (model: { vendor: string; name: string } | null) => void;
  streaming?: boolean;
  connected?: boolean;
  onStop?: () => void;
  showJumpButton?: boolean;
  onJumpToBottom?: () => void;
  initialValue?: string;
  /** 建议动作注入：seq 递增，保证同一文本重复注入也能重新覆盖输入框 */
  injectedText?: { text: string; seq: number } | null;
  /** 图片上传成功时回调，参数是所属 sid；父组件用来刷新文件抽屉（uploads 目录条目是动态生成的） */
  onUploadSuccess?: (sid: string) => void;
  /** 插嘴缓存层（LLM 输出中发送、待迁移进消息区的消息），显示在输入框上方 */
  pendingInterrupts?: Array<{ id: string; text: string }>;
  /** 取消排队中的插嘴（按 id） */
  onRemoveInterrupt?: (id: string) => void;
  /** 欢迎页大尺寸模式：输入区最小高度加大 */
  large?: boolean;
  /** 有值时在右上角显示"选择项目目录"按钮（仅欢迎页传入）；点击后由父组件建 session 并打开目录 picker */
  onPickProjectDir?: () => void;
  /** 欢迎页点发送时由父组件创建会话并切入，返回新 sid；失败返回 null */
  onEnsureSession?: () => Promise<string | null>;
  /** 直发指定 session 的消息（欢迎页发送时建会话后首发用，绕过 currentSessionId 的异步 race） */
  onSendToSession?: (
    sid: string,
    text: string,
    drawerItems: DrawerItem[],
    imageDataUrls: string[],
    params?: ChatParamPatch,
  ) => void;
}

export function MessageComposer({
  sessionId,
  onSend,
  availableModels,
  selectedModel,
  onSelectModel,
  streaming,
  connected = true,
  onStop,
  showJumpButton,
  onJumpToBottom,
  initialValue,
  injectedText,
  onUploadSuccess,
  pendingInterrupts,
  onRemoveInterrupt,
  large,
  onPickProjectDir,
  onEnsureSession,
  onSendToSession,
}: MessageComposerProps) {
  const { alert: showAlert } = useConfirm();
  const [input, setInput] = useState('');
  // 沙箱越狱锁：服务端按实态读出的状态（锁按用户沙箱唯一，与会话无关）
  const [escapeUnlocked, setEscapeUnlocked] = useState(false);
  const [escapeBusy, setEscapeBusy] = useState(false);
  const [escapeModalOpen, setEscapeModalOpen] = useState(false);
  const [temperature, setTemperature] = useState(0.7);
  const [reasoning, setReasoning] = useState<ReasoningKey>('medium');
  // 全局默认值（GET /params 返回的 defaults）：面板展示与覆盖点算的基准
  const [paramDefaults, setParamDefaults] = useState({
    temperature: 0.7,
    reasoning: 'medium' as ReasoningKey,
  });
  // 覆盖点由 ModelParamsPanel 内部根据 defaults 派生
  // “改而不发”：只写本会话的本地草稿，不请求服务端——参数的唯一持久化是随消息落盘
  const scheduleParamsSave = useCallback(
    (patch: PendingParams) => {
      setPendingParams(sessionId ?? null, patch);
    },
    [sessionId],
  );
  // 挂载/切会话时拉取参数：本地草稿 > 会话当前生效值（jsonl 基线叠加默认）
  useEffect(() => {
    if (!sessionId) {
      // 欢迎页：拉取全局默认参数展示（未初始化时保持硬编码默认）
      let stale = false;
      getChatParams()
        .then((val) => {
          if (stale || !val) return;
          try {
            const p = JSON.parse(val) as { temperature?: number; reasoning?: string };
            const defTemp = p.temperature ?? 0.7;
            const defReason = (p.reasoning || 'medium') as ReasoningKey;
            setParamDefaults({ temperature: defTemp, reasoning: defReason });
            // 欢迎页：若用户已调整过参数（草稿），优先展示草稿值
            const pending = getPendingParams(null);
            setTemperature(pending.temperature ?? defTemp);
            setReasoning((pending.reasoning || defReason) as ReasoningKey);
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
    }
    let stale = false;
    getSessionParams(sessionId)
      .then((r) => {
        if (stale) return;
        const defTemp = r.defaults.temperature ?? 0.7;
        const defReason = (r.defaults.reasoning || 'medium') as ReasoningKey;
        setParamDefaults({ temperature: defTemp, reasoning: defReason });
        // current 已是基线叠加默认后的生效值；本会话的草稿（改而不发）优先于它
        const pending = getPendingParams(sessionId);
        setTemperature(pending.temperature ?? r.current.temperature);
        setReasoning((pending.reasoning || r.current.reasoning || defReason) as ReasoningKey);
      })
      .catch(() => showToast('加载会话参数失败', 'error'));
    return () => {
      stale = true;
    };
  }, [sessionId]);
  // 模型菜单底部参数区已抽为共享组件 ModelParamsPanel（折叠态由组件内部维护）
  // 父级只存 {vendor;name}，但触发按钮要画能力徽章。在 composer 内按 vendor/name 反查可用模型；
  // 查不到（例如模型刚被停用）就回退到 null——触发按钮只显示模型名，不画徽章，行为可预期。
  const selectedOption: ModelOption | null = useMemo(() => {
    if (!selectedModel) return null;
    return (
      availableModels.find(
        (m) => m.vendor === selectedModel.vendor && m.name === selectedModel.name,
      ) ?? null
    );
  }, [selectedModel, availableModels]);
  // 挂载时读锁态：锁是按用户沙箱唯一的，与会话无关（欢迎页同样显示与操作）
  useEffect(() => {
    let stale = false;
    getEscapeState()
      .then((unlocked) => {
        if (!stale) setEscapeUnlocked(unlocked);
      })
      .catch(() => {
        /* 读失败保持当前值，不阻断输入 */
      });
    return () => {
      stale = true;
    };
  }, []);

  // 乐观更新 + 服务端回读；失败回滚到点击前的状态
  const applyEscape = useCallback(
    async (action: 'unlock' | 'lock') => {
      if (escapeBusy) return;
      const prev = escapeUnlocked;
      setEscapeUnlocked(action === 'unlock');
      setEscapeBusy(true);
      try {
        // sessionId 只传给服务端做审计归属；无会话（欢迎页）时为 undefined
        const unlocked = await setEscape(action, sessionId);
        setEscapeUnlocked(unlocked);
        if (action === 'lock') showToast('宿主侧钥匙已清除', 'success');
      } catch (err) {
        setEscapeUnlocked(prev);
        const mesg = (err as { mesg?: string })?.mesg ?? String(err);
        showToast(`钥匙操作失败：${mesg}`, 'error');
      } finally {
        setEscapeBusy(false);
      }
    },
    [sessionId, escapeBusy, escapeUnlocked],
  );

  const handleLockClick = () => {
    if (escapeBusy) return;
    if (escapeUnlocked) {
      void applyEscape('lock');
      return;
    }
    if (localStorage.getItem(ESCAPE_MODAL_DISMISSED_KEY) === '1') {
      void applyEscape('unlock');
      return;
    }
    setEscapeModalOpen(true);
  };

  const [attachments, setAttachments] = useState<Attachment[]>([]);
  const [previewAttachmentId, setPreviewAttachmentId] = useState<string | null>(null);
  const previewAttachment = attachments.find((a) => a.id === previewAttachmentId) ?? null;
  // 欢迎页发送中标志：建会话+上传是异步串行过程，期间禁用发送按钮防重复提交
  const [sending, setSending] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // 图片能力校验：有图片附件但当前模型不支持图片时，发送按钮置灰。
  // 粘贴/上传不阻止（图片是用户资产），只在发送前拦截。
  const hasImage = attachments.some((a) => a.kind === 'image');
  const imageBlocked = hasImage && selectedOption?.image !== '1';
  const canSend = input.trim() !== '' || attachments.length > 0;
  // 挂载时恢复本 session 的草稿；initialValue（撤回重填）优先，并同步进草稿
  const mountedRef = useRef(false);
  useEffect(() => {
    if (initialValue != null) {
      setInput(initialValue);
      setDraft(sessionId ?? null, initialValue);
      textareaRef.current?.focus();
    } else if (!mountedRef.current) {
      setInput(getDraft(sessionId ?? null));
    }
    mountedRef.current = true;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialValue]);
  // 挂载或切换 session 时恢复该 session 的附件草稿（内存 Map，页面刷新即失）
  useEffect(() => {
    setAttachments(getAtts(sessionId ?? null));
  }, [sessionId]);
  // 建议动作注入：只认挂载之后发生的新 seq。首帧记下当前 seq 即跳过，避免空态切正常态
  // （composer 移到 footer 重挂载）时把已发送的建议文案又回填一次。
  const injectedSeqRef = useRef(injectedText?.seq ?? -1);
  useEffect(() => {
    if (!injectedText || injectedText.seq === injectedSeqRef.current) return;
    injectedSeqRef.current = injectedText.seq;
    setInput(injectedText.text);
    setDraft(sessionId ?? null, injectedText.text);
    textareaRef.current?.focus();
  }, [injectedText]);

  const autoResize = useCallback(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = 'auto';
    const lineHeight = 24;
    const maxHeight = lineHeight * MAX_TEXTAREA_ROWS;
    el.style.height = `${Math.min(el.scrollHeight, maxHeight)}px`;
    el.style.overflowY = el.scrollHeight > maxHeight ? 'auto' : 'hidden';
  }, []);

  useEffect(() => {
    autoResize();
  }, [input, autoResize]);

  const updateAttachment = (id: string, patch: Partial<Attachment>) => {
    setAttachments((prev) => {
      const next = prev.map((a) => (a.id === id ? { ...a, ...patch } : a));
      setAtts(sessionId ?? null, next);
      return next;
    });
  };

  const addFiles = (files: FileList | File[]) => {
    const all = Array.from(files);

    // 欢迎页（无 session）：文件只进本地附件条，点发送时才建会话并上传
    if (!sessionId) {
      const atts: Attachment[] = all.map((file) => ({
        id: `${Date.now()}-${Math.random().toString(36).slice(2)}`,
        name: file.name,
        size: file.size,
        kind: file.type.startsWith('image/') ? ('image' as const) : ('file' as const),
        file,
        localUrl: file.type.startsWith('image/') ? URL.createObjectURL(file) : undefined,
      }));
      setAttachments((prev) => {
        const next = [...prev, ...atts];
        setAtts(null, next);
        return next;
      });
      return;
    }

    const imgs = all.filter((f) => f.type.startsWith('image/'));
    const others = all.filter((f) => !f.type.startsWith('image/'));

    // session 内：图片进附件条并立即上传，随消息以 image_url 嵌入
    if (imgs.length > 0) {
      const pendingImgAtts: Attachment[] = imgs.map((file) => ({
        id: `${Date.now()}-${Math.random().toString(36).slice(2)}`,
        name: file.name,
        size: file.size,
        kind: 'image' as const,
        file,
        localUrl: URL.createObjectURL(file),
      }));
      setAttachments((prev) => {
        const next = [...prev, ...pendingImgAtts];
        setAtts(sessionId, next);
        return next;
      });
      void (async () => {
        for (const att of pendingImgAtts) {
          try {
            const { path } = await uploadImage(att.file, sessionId);
            // 后端只回全路径，relpath 派生为 basename
            updateAttachment(att.id, { relpath: basename(path) });
            // 上传成功：通知 parent 刷新抽屉（listDrawerEntries 会动态加 uploads 条目）
            onUploadSuccess?.(sessionId);
          } catch (err) {
            updateAttachment(att.id, { uploadError: String(err) });
          }
        }
      })();
    }

    // 非图片：立即上传，只进抽屉，不随消息发送
    if (others.length > 0) {
      void (async () => {
        for (const file of others) {
          try {
            const { path } = await uploadImage(file, sessionId);
            await copyToClipboard(path);
            showToast(`文件上传成功：${file.name}`, 'success');
            onUploadSuccess?.(sessionId);
          } catch (err) {
            showToast(`文件上传失败：${file.name}（${String(err)}）`, 'error');
          }
        }
      })();
    }
  };

  const handleSend = async () => {
    if (sending) return;
    if (!input.trim() && attachments.length === 0) return;

    // 本轮生成参数：参数是请求的一部分，面板当前值即本轮有效值（草稿 > jsonl 基线 > 全局默认）；
    // 服务端按「帧值 > jsonl 基线 > 全局默认」再解析，落盘快照即下一轮基线。
    const params: ChatParamPatch = { temperature, reasoning };

    // 欢迎页（无 session）：点发送才建会话 → 上传全部附件 → 直发首条消息。
    // 任一附件上传失败则中止发送，保留输入与附件供重试。
    if (!sessionId) {
      if (imageBlocked) return;
      setSending(true);
      try {
        const sid = (await onEnsureSession?.()) ?? null;
        if (!sid) return;
        const drawerItems: DrawerItem[] = [];
        const imageDataUrls: string[] = [];
        const notes: string[] = [];
        let failed = false;
        for (const att of attachments) {
          try {
            const { path } = await uploadImage(att.file, sid);
            if (att.kind === 'image') {
              drawerItems.push({ relpath: basename(path), mime: att.file.type || undefined });
              if (att.localUrl) imageDataUrls.push(att.localUrl);
            } else {
              notes.push(`（附件：${path}）`);
            }
            onUploadSuccess?.(sid);
          } catch (err) {
            failed = true;
            updateAttachment(att.id, { uploadError: String(err) });
          }
        }
        if (failed) return;
        const fullText = [input.trim(), ...notes].filter(Boolean).join('\n');
        if (fullText || drawerItems.length > 0) {
          if (showJumpButton && onJumpToBottom) onJumpToBottom();
          onSendToSession?.(sid, fullText, drawerItems, imageDataUrls, params);
          setInput('');
          clearDraft(null);
          clearPendingParams(null);
          setAttachments([]);
          clearAtts(null);
        }
      } finally {
        setSending(false);
      }
      return;
    }

    const imageAttachments = attachments.filter((a) => a.kind === 'image');
    const stillUploading = imageAttachments.some((a) => a.relpath == null);
    if (stillUploading) {
      void showAlert({ title: '提示', message: '还有图片正在上传，请稍候' });
      return;
    }

    const drawerItems: DrawerItem[] = imageAttachments
      .filter((a): a is typeof a & { relpath: string; file: File } => a.relpath != null)
      .map((a) => ({ relpath: a.relpath, mime: a.file.type || undefined }));
    const imageDataUrls = imageAttachments
      .map((a) => a.localUrl)
      .filter((url): url is string => url != null);

    if (showJumpButton && onJumpToBottom) {
      onJumpToBottom();
    }
    onSend(input, drawerItems, imageDataUrls, selectedModel ?? undefined, params);
    setInput('');
    clearDraft(sessionId);
    // 帧值已送出，草稿使命结束；此后展示值来自 jsonl 基线
    clearPendingParams(sessionId);
    setAttachments([]);
    clearAtts(sessionId);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      handleSend();
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    const files: File[] = [];
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f?.type.startsWith('image/')) {
          files.push(f);
        }
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      addFiles(files);
    }
  };

  const removeAttachment = useCallback(
    (att: Attachment) => {
      // 已上传成功的附件：异步调后端删除，不阻塞 UI 移除；失败仅提示
      if (att.relpath != null && sessionId) {
        deleteUpload(sessionId, att.relpath).catch((err: unknown) => {
          showToast(`删除服务器文件失败：${String(err)}`, 'error');
        });
      }
      setAttachments((prev) => {
        const next = prev.filter((a) => a.id !== att.id);
        setAtts(sessionId ?? null, next);
        return next;
      });
    },
    [sessionId],
  );

  useEffect(() => {
    if (previewAttachmentId == null) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setPreviewAttachmentId(null);
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [previewAttachmentId]);

  return (
    <div className="relative border border-neutral-300 dark:border-neutral-700 rounded-2xl bg-white dark:bg-neutral-900 shadow-sm focus-within:border-primary transition-colors select-none">
      <input
        ref={fileInputRef}
        type="file"
        accept="*"
        multiple
        className="hidden"
        onChange={(e) => {
          if (e.target.files && e.target.files.length > 0) {
            addFiles(e.target.files);
            e.target.value = '';
          }
        }}
      />
      {onPickProjectDir && (
        <button
          type="button"
          onClick={onPickProjectDir}
          aria-label="选择项目目录"
          title="选择项目目录，进入该项目的会话"
          className={`absolute right-0 top-0 inline-flex ${CONTROL_ICON} items-center justify-center rounded-tr-2xl rounded-bl-2xl bg-neutral-100 text-neutral-500 transition-[background-color,color,opacity] duration-150 hover:bg-primary hover:text-white dark:bg-neutral-800 dark:text-neutral-400 dark:hover:bg-primary dark:hover:text-white ${input.trim() !== '' ? 'opacity-20 hover:opacity-100' : ''}`}
        >
          <FolderIcon size={18} />
        </button>
      )}
      {showJumpButton && onJumpToBottom && (
        <button
          type="button"
          onClick={onJumpToBottom}
          aria-label="跳到最新消息"
          title="跳到最新消息"
          className={`absolute -top-11 right-2 z-10 inline-flex ${CONTROL_ICON} rounded-full bg-red-500 hover:bg-red-600 border border-red-600 shadow-md items-center justify-center text-white transition-colors`}
        >
          <svg
            className="w-4 h-4"
            fill="none"
            viewBox="0 0 24 24"
            stroke="currentColor"
            strokeWidth="2"
          >
            <path strokeLinecap="round" strokeLinejoin="round" d="M19 14l-7 7m0 0l-7-7m7 7V3" />
          </svg>
        </button>
      )}
      {pendingInterrupts && pendingInterrupts.length > 0 && (
        <div className="px-4 pt-2 space-y-1">
          {pendingInterrupts.map((x) => (
            <div
              key={x.id}
              className="flex items-center gap-2 text-xs text-neutral-500 dark:text-neutral-400"
            >
              <span className="shrink-0 px-1.5 py-0.5 rounded bg-primary/10 text-primary-600 dark:text-primary-400">
                插嘴
              </span>
              <span className="truncate">{x.text || '（图片）'}</span>
              <button
                type="button"
                onClick={() => onRemoveInterrupt?.(x.id)}
                aria-label="取消这条插嘴"
                title="取消这条插嘴"
                className="shrink-0 w-4 h-4 rounded-full hover:bg-neutral-200 dark:hover:bg-neutral-700 flex items-center justify-center text-neutral-400 hover:text-neutral-700 dark:hover:text-neutral-200 transition-colors"
              >
                <svg
                  className="w-3 h-3"
                  fill="none"
                  viewBox="0 0 24 24"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <path strokeLinecap="round" strokeLinejoin="round" d="M6 18L18 6M6 6l12 12" />
                </svg>
              </button>
            </div>
          ))}
        </div>
      )}
      <textarea
        autoComplete="off"
        ref={textareaRef}
        onChange={(e) => {
          setInput(e.target.value);
          setDraft(sessionId ?? null, e.target.value);
        }}
        value={input}
        onKeyDown={handleKeyDown}
        onPaste={handlePaste}
        placeholder={
          streaming
            ? '正在生成…可继续输入（插嘴），或点停止中断'
            : '输入消息...（Shift+Enter 换行，可粘贴图片）'
        }
        rows={1}
        className={`block w-full resize-none bg-transparent outline-none px-4 pt-3 pb-2 text-base leading-6 ${large ? 'min-h-[96px]' : 'min-h-[64px]'} max-h-[192px] text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400 disabled:opacity-60`}
      />
      {attachments.length > 0 && (
        <div className="px-4 pb-2 flex flex-wrap gap-2">
          {attachments.map((att) => (
            <div
              key={att.id}
              className={`relative flex items-center gap-1 text-xs rounded-md pl-2 pr-1 py-1 border ${att.localUrl ? 'cursor-pointer' : ''} ${
                att.uploadError
                  ? 'bg-red-50 dark:bg-red-900/20 border-red-200 dark:border-red-800'
                  : 'bg-neutral-100 dark:bg-neutral-800 border-transparent'
              }`}
              title={att.uploadError || att.name}
            >
              {att.localUrl && (
                <button
                  type="button"
                  className="absolute inset-0 cursor-pointer rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
                  aria-label={`预览图片 ${att.name}`}
                  onClick={() => setPreviewAttachmentId(att.id)}
                />
              )}
              {att.localUrl ? (
                <img
                  src={att.localUrl}
                  alt={att.name}
                  className="pointer-events-none relative w-8 h-8 object-cover rounded"
                />
              ) : (
                <span className="pointer-events-none relative text-neutral-500">🖼</span>
              )}
              <span className="pointer-events-none relative max-w-[120px] truncate">
                {att.name}
              </span>
              {/* 欢迎页暂存态（无 session）不上传，不显示转圈 */}
              {sessionId && att.relpath == null && att.uploadError == null && (
                <span className="pointer-events-none relative w-3 h-3 border-2 border-primary/30 border-t-primary rounded-full animate-spin" />
              )}
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  removeAttachment(att);
                }}
                className="relative w-4 h-4 rounded-full hover:bg-neutral-200 dark:hover:bg-neutral-700 flex items-center justify-center text-neutral-400"
                aria-label="移除附件"
              >
                ×
              </button>
            </div>
          ))}
          {imageBlocked && (
            <span className="relative inline-flex items-center text-xs text-amber-600 dark:text-amber-400 bg-amber-50 dark:bg-amber-900/20 border border-amber-200 dark:border-amber-800 rounded-md px-2 py-1">
              {/* 双层三角：外层边框色 + 内层背景色，视觉上与气泡边框连续 */}
              <span className="absolute -left-[6px] top-1/2 -translate-y-1/2 w-0 h-0 border-y-[6px] border-y-transparent border-r-[6px] border-r-amber-200 dark:border-r-amber-800" />
              <span className="absolute -left-[5px] top-1/2 -translate-y-1/2 w-0 h-0 border-y-[5px] border-y-transparent border-r-[5px] border-r-amber-50 dark:border-r-amber-900/20" />
              当前模型不支持识图，请更换模型
            </span>
          )}
        </div>
      )}
      <div className="flex items-center justify-between gap-2 px-2 pb-2">
        <div className="flex items-center gap-1 min-w-0">
          <ChatModelPicker
            models={availableModels}
            selected={selectedModel}
            onSelect={onSelectModel}
            className="flex items-center gap-1"
            temperature={temperature}
            reasoning={reasoning}
            defaults={paramDefaults}
            onTemperatureChange={(v) => {
              setTemperature(v);
              scheduleParamsSave({ temperature: v });
            }}
            onReasoningChange={(v) => {
              setReasoning(v);
              scheduleParamsSave({ reasoning: v });
            }}
          />
          <Button
            variant="outline"
            size="icon"
            onClick={handleLockClick}
            disabled={escapeBusy}
            aria-label={escapeUnlocked ? '沙箱已解锁，点击上锁' : '沙箱已上锁，点击解锁'}
            title={escapeUnlocked ? '沙箱已解锁，点击上锁' : '沙箱已上锁，点击解锁'}
            className={
              escapeUnlocked
                ? 'text-red-600 border-red-500 dark:border-red-600'
                : 'text-gray-500 dark:text-gray-400'
            }
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              width={18}
              height={18}
              fill="currentColor"
              viewBox="0 0 16 16"
              className="shrink-0"
              aria-hidden="true"
            >
              {!escapeUnlocked ? (
                <path
                  fill-rule="evenodd"
                  d="M8 0a4 4 0 0 1 4 4v2.05a2.5 2.5 0 0 1 2 2.45v5a2.5 2.5 0 0 1-2.5 2.5h-7A2.5 2.5 0 0 1 2 13.5v-5a2.5 2.5 0 0 1 2-2.45V4a4 4 0 0 1 4-4M4.5 7A1.5 1.5 0 0 0 3 8.5v5A1.5 1.5 0 0 0 4.5 15h7a1.5 1.5 0 0 0 1.5-1.5v-5A1.5 1.5 0 0 0 11.5 7zM8 1a3 3 0 0 0-3 3v2h6V4a3 3 0 0 0-3-3"
                />
              ) : (
                <path
                  fill-rule="evenodd"
                  d="M12 0a4 4 0 0 1 4 4v2.5h-1V4a3 3 0 1 0-6 0v2h.5A2.5 2.5 0 0 1 12 8.5v5A2.5 2.5 0 0 1 9.5 16h-7A2.5 2.5 0 0 1 0 13.5v-5A2.5 2.5 0 0 1 2.5 6H8V4a4 4 0 0 1 4-4M2.5 7A1.5 1.5 0 0 0 1 8.5v5A1.5 1.5 0 0 0 2.5 15h7a1.5 1.5 0 0 0 1.5-1.5v-5A1.5 1.5 0 0 0 9.5 7z"
                />
              )}
            </svg>
          </Button>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <Button
            variant="outline"
            size="icon"
            onClick={() => fileInputRef.current?.click()}
            aria-label="上传文件"
            title="上传文件"
          >
            <UploadIcon size={16} className="shrink-0" />
          </Button>
          {streaming && (
            <Button
              onClick={onStop}
              size="icon"
              className="sm:w-auto sm:px-3 bg-red-500 hover:bg-red-600 text-white"
              aria-label="停止生成"
              title="停止生成"
            >
              <StopIcon size={16} className="shrink-0" />
              <span className="hidden sm:inline">停止</span>
            </Button>
          )}
          {(!streaming || canSend) && (
            <Button
              onClick={handleSend}
              disabled={
                !connected || sending || (!input.trim() && attachments.length === 0) || imageBlocked
              }
              size="icon"
              className="sm:w-auto sm:px-3 bg-primary hover:bg-primary-600 text-white disabled:bg-neutral-300 disabled:text-neutral-500 dark:disabled:bg-neutral-700 dark:disabled:text-neutral-500"
              aria-label="发送"
              title="发送"
            >
              <PaperPlaneIcon size={16} className="shrink-0" />
              <span className="hidden sm:inline">发送</span>
            </Button>
          )}
        </div>
      </div>
      <EscapeUnlockDialog
        open={escapeModalOpen}
        onConfirm={(dontAsk) => {
          if (dontAsk) localStorage.setItem(ESCAPE_MODAL_DISMISSED_KEY, '1');
          setEscapeModalOpen(false);
          void applyEscape('unlock');
        }}
        onCancel={() => setEscapeModalOpen(false)}
      />
      {previewAttachment &&
        createPortal(
          <div
            className="fixed inset-0 z-[100] flex items-center justify-center bg-black/80 p-4 backdrop-blur-sm"
            role="dialog"
            aria-modal="true"
            aria-label="图片预览"
            onClick={() => setPreviewAttachmentId(null)}
          >
            <div className="absolute top-4 right-4">
              <button
                type="button"
                aria-label="关闭预览"
                title="关闭预览"
                onClick={(e) => {
                  e.stopPropagation();
                  setPreviewAttachmentId(null);
                }}
                className="flex h-10 w-10 items-center justify-center rounded-full bg-white/15 text-2xl leading-none text-white hover:bg-white/25 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white"
              >
                ×
              </button>
            </div>
            <img
              src={previewAttachment.localUrl}
              alt={previewAttachment.name}
              className="max-h-full max-w-full rounded-lg object-contain shadow-2xl"
              onClick={(e) => e.stopPropagation()}
            />
            <div className="absolute bottom-4 left-1/2 max-w-[80%] -translate-x-1/2 truncate rounded-full bg-black/60 px-4 py-1 text-sm text-white">
              {previewAttachment.name}
            </div>
          </div>,
          document.body,
        )}
    </div>
  );
}

// ========== 文件上传 helpers ==========

const UPLOAD_CHUNK_SIZE = 1 * 1024 * 1024; // 1MB

// sanitizeFileName 净化原始文件名：去路径分隔符、控制字符、前导点与 ..，
// 后端 validUploadName 会做同样校验，这里保证前端不先把非法名发出去。
function sanitizeFileName(name: string): string {
  // 只取 basename（去 / 和 \\）
  let n = name.replace(/^.*[\\/]/, '');
  // 去控制字符
  n = Array.from(n)
    .filter((c) => c.charCodeAt(0) >= 0x20 && c.charCodeAt(0) !== 0x7f)
    .join('');
  // 去前导点与 .. 片段
  n = n.replace(/^\.+/, '').replace(/\.\./g, '');
  return n || 'file';
}

// basename 从全路径取文件名（后端只回全路径，relpath 由这里派生）。
function basename(p: string): string {
  return p.split('/').pop() ?? p;
}

async function uploadImage(
  file: File,
  sid: string,
  opts: {
    chunkSize?: number;
    onProgress?: (p: { current: number; total: number } | null) => void;
  } = {},
): Promise<{ path: string }> {
  const chunkSize = opts.chunkSize ?? UPLOAD_CHUNK_SIZE;
  // 不自检凭据：device cookie 是 HttpOnly，document.cookie 读不到；
  // 但浏览器对同源 /upload 请求会自动带上该 cookie，后端 api_upload.go:uploadBeforeUpload
  // 从 device 中间件写入的 request context 取 uid 校验，与 lib/api.ts 走 fetch 的逻辑一致。
  // 文件名用净化后的原始文件名，后端不再要求 img_<uuid> 格式。
  // 扩展名前插时间戳：粘贴截图统一叫 image.png，同名会互相覆盖，
  // 删附件 chip 会误删共享文件，导致后续发送构建失败。
  const raw = sanitizeFileName(file.name);
  const dot = raw.lastIndexOf('.');
  const stem = dot > 0 ? raw.slice(0, dot) : raw;
  const ext = dot > 0 ? raw.slice(dot) : '';
  const name = `${stem}-${Date.now()}${ext}`;

  const slices: Blob[] = [];
  for (let off = 0; off < file.size; off += chunkSize) {
    slices.push(file.slice(off, Math.min(off + chunkSize, file.size)));
  }
  const cnt = slices.length;

  // 每片上传。后端 Check/Verify 都关掉了：
  //   - 最后一片到达时合并立即完成，response.code=200，data={path}；
  //   - 其它片返回 code=100（continue），继续下一片。
  // 所以「最后一片的响应」就是最终结果，不需要单独的 verify 请求。
  let lastResp: { code: number; data?: any; mesg?: string } | null = null;
  for (let i = 0; i < cnt; i++) {
    const slice = slices[i];
    const url =
      `/upload?name=${encodeURIComponent(name)}` +
      `&t=${encodeURIComponent(sid)}` +
      `&cnt=${cnt}&idx=${i + 1}&size=${slice.size}`;
    const resp = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/octet-stream' },
      body: slice,
    });
    const j = await resp.json();
    if (j.code !== 100 && j.code !== 200) {
      throw new Error(`upload failed at slice ${i + 1}/${cnt}: code=${j.code} ${j.mesg}`);
    }
    lastResp = j;
    opts.onProgress?.({ current: i + 1, total: cnt });
  }
  if (lastResp?.code !== 200 || !lastResp.data) {
    throw new Error(`upload final: code=${lastResp?.code} ${lastResp?.mesg ?? ''}`);
  }
  return lastResp.data as { path: string };
}

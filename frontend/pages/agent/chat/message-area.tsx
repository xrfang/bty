import {
  type ComponentProps,
  lazy,
  memo,
  type ReactNode,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  BarsSpinnerIcon,
  CheckIcon,
  CopyIcon,
  DownloadIcon,
  EyeIcon,
  FolderIcon,
  Logo,
  PenIcon,
  UserListIcon,
} from '@/components/icons';
import { showToast } from '@/components/ui/toast';
import {
  downloadFile,
  getPathDiff,
  getPathFile,
  listRecentProjects,
  type PathDiffInfo,
  type PathFileInfo,
  type RecentProject,
  rawFileUrl,
  type SessionNavEntry,
} from '@/lib/api';
import { copyToClipboard } from '@/lib/clipboard';
import { reasoningLabel } from '@/lib/reasoning-labels';
import { StreamingMarkdown } from '@/lib/streaming-markdown';
import { ErrorCard } from '@/pages/agent/chat/ErrorCard';
import { ThinkingBlock } from '@/pages/agent/chat/ThinkingBlock';
import { ToolCallCard } from '@/pages/agent/chat/ToolCallCard';
import { MessageComposer } from './composer';
import { TaskDetailTab } from './task-detail-tab';
import type {
  ChatParamPatch,
  DrawerItem,
  Message,
  MessageSegment,
  ModelOption,
  Tab,
} from './types';
import { stripSystemContext } from './types';

// FilePreview 只在用户点开 file tab 时才需要，连同它携带的 react-syntax-highlighter
// + 60+ 种 prism 语言定义一起懒加载，从 chat 首屏砍掉约 350 KB raw / 110 KB gz。
// 包一层 Suspense 后，所有 <FilePreview ... /> 调用点都不用改。
const FilePreviewLazy = lazy(() =>
  import('@/pages/agent/chat/FilePreview').then((m) => ({ default: m.FilePreview })),
);
type FilePreviewProps = ComponentProps<typeof FilePreviewLazy>;
function FilePreview(props: FilePreviewProps) {
  return (
    <Suspense
      fallback={
        <div className="flex items-center gap-2 text-sm text-neutral-500 p-4">
          <BarsSpinnerIcon size={14} /> 加载文件预览…
        </div>
      }
    >
      <FilePreviewLazy {...props} />
    </Suspense>
  );
}
/** file tab 的内部模式（与 Tab 类型无关，由父组件通过 fileTabModes 维护） */
interface FileTabMode {
  mode: 'preview' | 'diff';
  staged: boolean;
}

interface MessageAreaProps {
  tabs: Tab[];
  activeTabId: string;
  messages: Message[];
  streaming: boolean;
  /** 当前 session 最后一次收到输出的时刻（Unix ms）；仅内存态，用于气泡底部显示"最后输出时间" */
  lastOutputAt?: number | null;
  connected: boolean;
  sessionKey?: string;
  /** 当前 session id（用于文件 tab 调 API） */
  currentSid?: string;
  /**
   * file tab 内部视图模式：key=tab.id
   * 由父组件（ChatPage）拥有；缺失时按 'preview' 兜底。
   */
  fileTabModes: Record<string, FileTabMode>;
  /** 父组件提供的 setter：用于在 tab 内切换 mode */
  onSetFileTabMode: (id: string, mode: FileTabMode['mode'], staged: boolean) => void;
  onSend: (
    text: string,
    drawerItems: DrawerItem[],
    imageDataUrls: string[],
    overrideModel?: { vendor: string; name: string },
    /** 本轮生成参数（面板选择值）；缺省时服务端沿用会话覆盖 / 全局默认 */
    params?: ChatParamPatch,
  ) => void;
  selectedModel?: { vendor: string; name: string } | null;
  onSelectModel?: (model: { vendor: string; name: string } | null) => void;
  onStop: () => void;
  /** active 模型全集（菜单用）；由父组件加载 */
  availableModels: ModelOption[];
  onRevoke: () => void;
  /** max_calls 错误时显示"继续"按钮：复用 send 路径但 content="继续" */
  onContinue?: () => void;
  onRetryNow?: () => void;
  /** 撤回编辑时回填到 composer 的文本 */
  revokeText?: string | null;
  /** 上传图片成功时回调；用来刷新文件抽屉（uploads 目录条目由 listDrawerEntries 动态生成） */
  onUploadSuccess?: (sid: string) => void;
  /** 有值时 composer 右上角显示"选择项目目录"按钮（仅欢迎页传入） */
  onPickProjectDir?: () => void;
  /** 无 session（欢迎页）上传时创建会话并切入，返回新 sid；失败返回 null */
  onEnsureSession?: () => Promise<string | null>;
  /** 直发指定 session 的消息（欢迎页上传后自动首发用） */
  onSendToSession?: (
    sid: string,
    text: string,
    drawerItems: DrawerItem[],
    imageDataUrls: string[],
    params?: ChatParamPatch,
  ) => void;
  /** 点击近期项目 chip：以该项目的参照 session 克隆新会话（仅欢迎页传入） */
  onOpenProject?: (sid: string) => void;
  /** 是否还有更早历史可加载（滑动窗口） */
  hasMoreOlder?: boolean;
  /** 是否正在加载更早历史 */
  loadingOlder?: boolean;
  /** 向上滚动接近顶部时触发；参数为 currentSid */
  onLoadOlder?: (sid: string) => void;
  /** 消息导航索引（user 消息 raw 序号列表），由父组件管理 */
  navPositions: number[];
  navEntries: SessionNavEntry[];
  onLoadBefore?: (sid: string, before: number) => void;
  /** 插嘴缓存层（仅当前 session），显示在 composer 上方 */
  pendingInterrupts?: Array<{ id: string; text: string }>;
  /** 取消排队中的插嘴（按 id） */
  onRemoveInterrupt?: (id: string) => void;
  /** 空会话页上下文行：当前会话项目根路径（无项目时为空串） */
  proj?: string;
  /** 空会话页上下文行：额外授权的只读目录数（0 时不显示） */
  authorizedDirs?: number;
  /** 点击空会话页上下文行，打开文件抽屉 */
  onOpenDrawer?: () => void;
  /** 从 task 详情页切入关联的执行会话（定时任务执行会话不在侧栏） */
  onOpenSession?: (sid: string) => void;
}

export function MessageArea({
  tabs,
  activeTabId,
  messages,
  streaming,
  lastOutputAt,
  connected,
  sessionKey,
  currentSid,
  fileTabModes,
  onSetFileTabMode,
  onSend,
  pendingInterrupts,
  onRemoveInterrupt,
  onStop,
  onContinue,
  onRetryNow,
  onRevoke,
  revokeText,
  selectedModel,
  onSelectModel,
  availableModels,
  onUploadSuccess,
  onPickProjectDir,
  onEnsureSession,
  onSendToSession,
  onOpenProject,
  hasMoreOlder,
  loadingOlder,
  onLoadOlder,
  navPositions,
  navEntries,
  onLoadBefore,
  proj,
  authorizedDirs,
  onOpenDrawer,
  onOpenSession,
}: MessageAreaProps) {
  const scrollRef = useRef<HTMLDivElement>(null);
  const initialScrollDoneRef = useRef(false);
  const prevFirstIdRef = useRef<string | null>(null);
  const prevScrollHeightRef = useRef(0);
  const [showJumpButton, setShowJumpButton] = useState(false);
  // 建议动作注入信号：seq 递增，保证重复点同一句也能重新覆盖输入框
  const [injected, setInjected] = useState<{ text: string; seq: number } | null>(null);
  const injectText = (text: string) => setInjected((p) => ({ text, seq: (p?.seq ?? 0) + 1 }));
  const showJumpButtonRef = useRef(false);
  const atBottomRef = useRef(true);
  const stickyProgrammaticRef = useRef(false); // 标记程序触发的滚动，避免误判
  // 消息导航 popover：开关 + hover 关闭缓冲定时器 + 容器 ref（点外部关闭判断）
  const [navOpen, setNavOpen] = useState(false);
  const navOpenTimerRef = useRef<number | null>(null);
  const navRootRef = useRef<HTMLDivElement>(null);
  // 导航跳转到未加载消息时记录目标 seq，加载完成后滚到它
  // 导航跳转到未加载消息时记录目标 seq，加载完成后滚到它
  const pendingScrollSeqRef = useRef<number | null>(null);
  const activeTab = tabs.find((t) => t.id === activeTabId);

  // hover 进按钮/列表 → 立即打开；hover 离开 → 200ms 缓冲后关闭（给鼠标移入列表的窗口期）
  const openNav = () => {
    if (navOpenTimerRef.current !== null) {
      window.clearTimeout(navOpenTimerRef.current);
      navOpenTimerRef.current = null;
    }
    setNavOpen(true);
  };
  const closeNavDelayed = () => {
    if (navOpenTimerRef.current !== null) window.clearTimeout(navOpenTimerRef.current);
    navOpenTimerRef.current = window.setTimeout(() => setNavOpen(false), 200);
  };

  // popover 打开时：Esc 关闭 + 点击外部关闭
  useEffect(() => {
    if (!navOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setNavOpen(false);
    };
    const onDown = (e: MouseEvent) => {
      if (navRootRef.current && !navRootRef.current.contains(e.target as Node)) {
        setNavOpen(false);
      }
    };
    window.addEventListener('keydown', onKey);
    document.addEventListener('mousedown', onDown);
    return () => {
      window.removeEventListener('keydown', onKey);
      document.removeEventListener('mousedown', onDown);
    };
  }, [navOpen]);

  // 初始挂载及新消息到达时：若用户当前在底部，则自动滚底
  // 新消息到达时滚底；prepend 更早历史时保持视口锚定。
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;

    // prepend 检测：头部插入了更早消息（首条 id 变化）且不在底部 → 保持视口锚定
    if (
      prevFirstIdRef.current !== null &&
      messages.length > 0 &&
      messages[0].id !== prevFirstIdRef.current
    ) {
      if (!atBottomRef.current) {
        const delta = el.scrollHeight - prevScrollHeightRef.current;
        if (delta > 0) {
          stickyProgrammaticRef.current = true;
          el.scrollTop += delta;
          requestAnimationFrame(() => {
            stickyProgrammaticRef.current = false;
          });
        }
      }
      prevFirstIdRef.current = messages[0].id;
      prevScrollHeightRef.current = el.scrollHeight;
      return;
    }
    prevFirstIdRef.current = messages.length > 0 ? messages[0].id : null;
    prevScrollHeightRef.current = el.scrollHeight;

    if (!initialScrollDoneRef.current) {
      initialScrollDoneRef.current = true;
      stickyProgrammaticRef.current = true;
      el.scrollTop = el.scrollHeight;
      requestAnimationFrame(() => {
        el.scrollTop = el.scrollHeight;
        stickyProgrammaticRef.current = false;
      });
      return;
    }

    if (atBottomRef.current) {
      stickyProgrammaticRef.current = true;
      el.scrollTop = el.scrollHeight;
      requestAnimationFrame(() => {
        stickyProgrammaticRef.current = false;
      });
    }
  }, [messages]);
  // 用户向上滚动 -> 显示"跳到最新"按钮；同时记录当前是否在底部，用于自动滚底
  const prevScrollTopRef = useRef(0);
  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    prevScrollTopRef.current = el.scrollTop; // 以当前位置为基准，才能识别第一次向上滚动
    const handleScroll = () => {
      if (stickyProgrammaticRef.current) {
        // 程序滚动总是向底部；若当前位置远离底部，说明用户已向上滚
        const d = el.scrollHeight - el.scrollTop - el.clientHeight;
        if (d < 10) {
          prevScrollTopRef.current = el.scrollTop;
          return; // 在底部附近 = 程序滚动，忽略
        }
        // 用户已向上滚，取消程序滚动模式，放行后续逻辑
        stickyProgrammaticRef.current = false;
        atBottomRef.current = false;
      }
      const currentScrollTop = el.scrollTop;
      const dist = el.scrollHeight - currentScrollTop - el.clientHeight;
      const atBottom = dist < 10;
      atBottomRef.current = atBottom;
      // 仅当 scrollTop 真正"向上"移动且当前不在底部时，才显示按钮。
      // 防止内容缩短（如流式 spinner 消失）导致浏览器夹紧 scrollTop 被误判为用户向上滚动。
      if (currentScrollTop < prevScrollTopRef.current && !showJumpButtonRef.current && !atBottom) {
        showJumpButtonRef.current = true;
        setShowJumpButton(true);
      }
      prevScrollTopRef.current = currentScrollTop;
      // 接近顶部时触发加载更早历史（滑动窗口）
      if (currentScrollTop < 80 && hasMoreOlder && !loadingOlder && currentSid) {
        onLoadOlder?.(currentSid);
      }
    };
    el.addEventListener('scroll', handleScroll, { passive: true });
    return () => el.removeEventListener('scroll', handleScroll);
  }, [showJumpButton, messages, hasMoreOlder, loadingOlder, currentSid, onLoadOlder]);
  // 切 session 或切 active tab 时重置 jumpButton 状态：
  // - sessionKey 变（切 session）→ 球消失 + 自动滚到新 session 最新
  // - activeTabId 变（切 tab）→ 球消失
  // 重置后 atBottomRef=true，useLayoutEffect([messages]) 会滚到底。
  useEffect(() => {
    initialScrollDoneRef.current = false;
    prevFirstIdRef.current = null;
    prevScrollHeightRef.current = 0;
    showJumpButtonRef.current = false;
    setShowJumpButton(false);
    atBottomRef.current = true;
    // 消息导航重置：清 pending 跳转（目标 session 已变）
    pendingScrollSeqRef.current = null;
  }, [sessionKey, activeTabId]);
  // 切换 session 的另一种触发路径：父组件 resetChat() 会把 messages 清空，长度从 >0 变成 0
  const prevMessagesLengthRef = useRef(messages.length);
  useEffect(() => {
    if (prevMessagesLengthRef.current > 0 && messages.length === 0) {
      showJumpButtonRef.current = false;
      setShowJumpButton(false);
      initialScrollDoneRef.current = false;
      prevFirstIdRef.current = null;
      prevScrollHeightRef.current = 0;
      atBottomRef.current = true;
    }
    prevMessagesLengthRef.current = messages.length;
  }, [messages]);

  // 消息导航：滚动到指定 raw seq 的 user 消息；未加载时先加载包含它的页
  const scrollToUserMsg = (seq: number) => {
    const el = scrollRef.current;
    if (!el) return;
    const node = el.querySelector<HTMLElement>(`[data-seq="${seq}"]`);
    if (node) {
      stickyProgrammaticRef.current = true;
      node.scrollIntoView({ behavior: 'smooth', block: 'start' });
      requestAnimationFrame(() => {
        stickyProgrammaticRef.current = false;
      });
      return;
    }
    // 目标未加载：记录待滚动 seq，加载包含它的页（loadBefore 会 prependHistory）
    pendingScrollSeqRef.current = seq;
    if (currentSid && onLoadBefore) onLoadBefore(currentSid, seq + 1);
  };

  // 导航跳转到未加载消息：prepend 完成后目标 seq 出现在 DOM 则滚动到位
  useLayoutEffect(() => {
    if (pendingScrollSeqRef.current === null) return;
    const el = scrollRef.current;
    if (!el) return;
    const seq = pendingScrollSeqRef.current;
    const node = el.querySelector<HTMLElement>(`[data-seq="${seq}"]`);
    if (!node) return;
    pendingScrollSeqRef.current = null;
    stickyProgrammaticRef.current = true;
    node.scrollIntoView({ behavior: 'smooth', block: 'start' });
    stickyProgrammaticRef.current = true;
    node.scrollIntoView({ behavior: 'smooth', block: 'start' });
  });

  // 点击"跳到最新"：强制滚到底 + 隐藏按钮
  const jumpToBottom = () => {
    const el = scrollRef.current;
    if (!el) return;
    stickyProgrammaticRef.current = true;
    prevScrollTopRef.current = el.scrollHeight;
    el.scrollTop = el.scrollHeight;
    showJumpButtonRef.current = false;
    setShowJumpButton(false);
    atBottomRef.current = true;
    requestAnimationFrame(() => {
      stickyProgrammaticRef.current = false;
    });
  };

  const messageList = useMemo(() => {
    // 只有最后一条 assistant 消息可能是正在 streaming 的；
    // 其他消息（包括之前出错的）都已经是历史，不应该显示动态图标。
    const lastAssistantId = (() => {
      for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i].role === 'assistant') return messages[i].id;
      }
      return null;
    })();
    return messages.map((msg, mi) => {
      // 撤回编辑合法条件：出错 assistant 消息的前一条是 user，且本条除 error 外无任何 LLM 输出
      const prev = mi > 0 ? messages[mi - 1] : undefined;
      const canRevoke =
        prev?.role === 'user' &&
        msg.role === 'assistant' &&
        !!msg.segments &&
        msg.segments.length === 1 &&
        msg.segments[0].type === 'error';
      return (
        <MessageBubble
          key={msg.id}
          message={msg}
          streaming={streaming && msg.id === lastAssistantId}
          lastOutputAt={lastOutputAt}
          isLast={mi === messages.length - 1}
          canRevoke={canRevoke}
          onRevoke={onRevoke}
          onContinue={onContinue}
          onRetryNow={onRetryNow}
        />
      );
    });
  }, [messages, streaming, onContinue, onRetryNow]);

  const isFileTab = activeTab?.type === 'file';
  const isTaskTab = activeTab?.type === 'task';
  const isEmpty = !isFileTab && !isTaskTab && messages.length === 0;
  const composer = (
    <MessageComposer
      key={sessionKey}
      sessionId={currentSid}
      onSend={onSend}
      streaming={streaming}
      connected={connected}
      onStop={onStop}
      showJumpButton={showJumpButton}
      onJumpToBottom={jumpToBottom}
      availableModels={availableModels}
      selectedModel={selectedModel ?? null}
      onSelectModel={onSelectModel ?? (() => {})}
      initialValue={revokeText ?? undefined}
      onUploadSuccess={onUploadSuccess}
      onPickProjectDir={onPickProjectDir}
      onEnsureSession={onEnsureSession}
      onSendToSession={onSendToSession}
      pendingInterrupts={pendingInterrupts}
      onRemoveInterrupt={onRemoveInterrupt}
      injectedText={injected}
      large={isEmpty}
    />
  );

  // 单一 return：上半区放 tab 内容，下半区放 composer footer。
  // composer 在 DOM 中只挂一份：非空态挂在 footer，空态（欢迎页/新会话页）挂在中部区，两分支互斥。
  // 这避免了之前在 empty 分支和 footer 各渲染一份导致 composer 卸载重建、丢失输入的 bug。
  // session 切换由 `<MessageComposer key={sessionKey} ... />` 触发重置（key 变 -> 卸载重建）。
  // jumpToBottom 红圆球是 composer 内部 `relative` 包裹层的绝对定位子元素，定位上下文随 composer 一起保留。
  const fileTabMode: FileTabMode = fileTabModes[activeTab?.id ?? ''] ?? {
    mode: 'preview',
    staged: false,
  };
  return (
    <div className="flex-1 flex flex-col bg-white dark:bg-neutral-900 overflow-hidden relative">
      {/* 消息导航：浮动按钮 + hover popover 列出 user 消息（≥1 条时显示） */}
      {(activeTab?.type ?? 'chat') === 'chat' && navPositions.length >= 1 && (
        <div
          ref={navRootRef}
          className="absolute top-2/3 -translate-y-1/2 right-4 z-30"
          onMouseEnter={openNav}
          onMouseLeave={closeNavDelayed}
        >
          <button
            type="button"
            aria-label="用户消息列表"
            className="flex items-center gap-1.5 bg-white/90 dark:bg-neutral-800/90 backdrop-blur-sm rounded-lg shadow-md border border-neutral-200 dark:border-neutral-700 px-2 py-1.5 text-neutral-500 dark:text-neutral-400 hover:text-neutral-900 dark:hover:text-neutral-100"
          >
            <UserListIcon size={16} />
            <span className="text-xs tabular-nums">{navPositions.length}</span>
          </button>
          {navOpen && (
            <div className="absolute bottom-full right-0 mb-2 w-80 max-h-80 overflow-y-auto bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1">
              {/* 正序渲染：与聊天消息流方向一致（最早在最上）；序号 1 = 最早 */}
              {navEntries.map((entry, i) => (
                <button
                  key={entry.seq}
                  type="button"
                  onClick={() => {
                    setNavOpen(false);
                    scrollToUserMsg(entry.seq);
                  }}
                  className="flex w-full items-baseline gap-2 px-3 py-1.5 text-left text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700/60"
                >
                  <span className="shrink-0 w-5 text-right text-xs tabular-nums text-neutral-400 dark:text-neutral-500">
                    {i + 1}
                  </span>
                  <span className="truncate text-neutral-700 dark:text-neutral-200">
                    {entry.snippet || '[图片]'}
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}
      <div className="flex-1 min-h-0 overflow-hidden">
        {isTaskTab && activeTab.type === 'task' ? (
          <TaskDetailTab taskId={activeTab.taskId} onOpenSession={onOpenSession} />
        ) : isFileTab && currentSid ? (
          <FileTabContent
            sid={currentSid}
            pid={activeTab.pid}
            relpath={activeTab.relpath}
            title={activeTab.title}
            tabId={activeTab.id}
            mode={fileTabMode.mode}
            staged={fileTabMode.staged}
            onSetMode={(mode, staged) => onSetFileTabMode(activeTab.id, mode, staged)}
          />
        ) : isEmpty ? (
          currentSid ? (
            <NewSessionEmpty
              composer={composer}
              proj={proj}
              authorizedDirs={authorizedDirs}
              onOpenDrawer={onOpenDrawer}
              onInject={injectText}
            />
          ) : (
            <NewSessionWelcome composer={composer} onOpenProject={onOpenProject} />
          )
        ) : (
          <div ref={scrollRef} className="h-full overflow-y-auto overflow-anchor-none relative">
            <div className="max-w-3xl mx-auto p-4 space-y-4">
              {hasMoreOlder && (
                <div className="flex justify-center py-2">
                  <button
                    type="button"
                    onClick={() => currentSid && onLoadOlder?.(currentSid)}
                    disabled={loadingOlder}
                    className="flex items-center gap-2 text-sm text-neutral-500 hover:text-neutral-700 dark:text-neutral-400 dark:hover:text-neutral-200 disabled:opacity-60"
                  >
                    {loadingOlder ? (
                      <>
                        <BarsSpinnerIcon size={14} /> 正在加载更早消息…
                      </>
                    ) : (
                      '加载更早消息'
                    )}
                  </button>
                </div>
              )}
              {messageList}
            </div>
          </div>
        )}
      </div>
      {/* 下半区：composer footer。只有非空态才挂在这里；空态由中部区渲染这一份同样的
          composer 元素（DOM 中始终只有一份，不卸载重建，避免丢输入）。 */}
      <div
        className={
          isFileTab || isTaskTab || isEmpty ? 'flex-shrink-0 p-4 hidden' : 'flex-shrink-0 p-4'
        }
      >
        <div className="max-w-3xl mx-auto">{!isEmpty && composer}</div>
      </div>
    </div>
  );
}
/** 按本地小时分段的问候语 */
function greeting(): string {
  const h = new Date().getHours();
  if (h < 5) return '夜深了';
  if (h < 11) return '早上好';
  if (h < 13) return '中午好';
  if (h < 18) return '下午好';
  return '晚上好';
}

/**
 * 空态骨架：中部组垂直居中，底部品牌区贴边。
 * 只用 my-auto 不用 justify-center——内容高于容器时 justify-center 会产出负偏移把顶部裁掉。
 */
function EmptyShell({ children }: { children: ReactNode }) {
  return (
    <div className="h-full overflow-y-auto relative">
      <div className="w-full max-w-3xl mx-auto px-6 min-h-full flex flex-col">
        <div className="my-auto py-8 flex flex-col">{children}</div>
        <div className="shrink-0 pb-6 flex flex-row items-center justify-center gap-2 text-neutral-400 dark:text-neutral-500">
          <Logo size={28} />
          <span className="text-xs">from seeds to solutions</span>
        </div>
      </div>
    </div>
  );
}
/**
 * 空会话页上下文行：工作目录 basename + 额外授权目录数；无项目时整行不渲染。
 */
function SessionContextLine({
  proj,
  authorizedDirs,
  onOpenDrawer,
}: {
  proj?: string;
  authorizedDirs?: number;
  onOpenDrawer?: () => void;
}) {
  if (!proj) return null;
  // 只显示 basename；溢出由 truncate 兜底（basename 过长如手机端），tooltip 显示全路径
  const name = proj.split('/').filter(Boolean).pop() ?? proj;
  const cls =
    'mt-0 flex items-center justify-center gap-1.5 text-sm text-neutral-400 dark:text-neutral-500 min-w-0';
  const body = (
    <>
      <FolderIcon size={14} className="shrink-0" />
      <span className="shrink-0">工作目录</span>
      <span className="truncate" title={proj}>
        {name}
      </span>
      {authorizedDirs ? (
        <span
          className="shrink-0 ml-2 rounded-full border border-neutral-200 dark:border-neutral-700 px-1.5 py-px"
          title={`另有 ${authorizedDirs} 个授权目录`}
        >
          +{authorizedDirs}
        </span>
      ) : null}
    </>
  );
  if (!onOpenDrawer) return <div className={cls}>{body}</div>;
  return (
    <button
      type="button"
      onClick={onOpenDrawer}
      title="打开文件抽屉"
      className={`${cls} hover:text-primary`}
    >
      {body}
    </button>
  );
}

/** 建议动作文案：点击填入输入框，不自动发送 */
const SUGGESTIONS = [
  '总结一下这个项目的结构',
  '看看当前工作区有什么改动',
  '读一下 README，说说这个项目是做什么的',
  '最近一次提交改了什么？',
];
const suggestionChipCls =
  'rounded-full border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 px-3.5 py-1.5 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer transition-colors hover:border-primary';

/** 有会话但尚无消息：问候语 + 上下文行 + composer + 建议动作 */
function NewSessionEmpty({
  composer,
  proj,
  authorizedDirs,
  onOpenDrawer,
  onInject,
}: {
  composer: ReactNode;
  proj?: string;
  authorizedDirs?: number;
  onOpenDrawer?: () => void;
  onInject: (text: string) => void;
}) {
  return (
    <EmptyShell>
      <SessionContextLine proj={proj} authorizedDirs={authorizedDirs} onOpenDrawer={onOpenDrawer} />
      <div className="mt-2">{composer}</div>
      <div className="mt-8 flex flex-wrap justify-center gap-2.5">
        {SUGGESTIONS.map((s) => (
          <button key={s} type="button" className={suggestionChipCls} onClick={() => onInject(s)}>
            {s}
          </button>
        ))}
      </div>
    </EmptyShell>
  );
}

/** 欢迎页（无任何 session）：问候语 + composer + 近期项目 chip */
function NewSessionWelcome({
  composer,
  onOpenProject,
}: {
  composer: ReactNode;
  onOpenProject?: (sid: string) => void;
}) {
  const [projects, setProjects] = useState<RecentProject[] | null>(null);
  useEffect(() => {
    let alive = true;
    listRecentProjects()
      .then((items) => alive && setProjects(items))
      .catch(() => alive && setProjects([]));
    return () => {
      alive = false;
    };
  }, []);
  return (
    <EmptyShell>
      <div className="flex items-center justify-center gap-2.5">
        <Logo size={24} showText={false} />
        <span className="text-xl font-medium text-neutral-800 dark:text-neutral-200">
          {greeting()}，今天想做点什么？
        </span>
      </div>
      <div className="mt-6">{composer}</div>
      {projects != null && projects.length > 0 && (
        <div className="mt-10">
          <h3 className="text-sm font-medium text-neutral-500 dark:text-neutral-400 mb-3">
            近期项目
          </h3>
          <RecentProjectChips projects={projects} onOpenProject={onOpenProject} />
        </div>
      )}
    </EmptyShell>
  );
}

/** 单个 chip 的最大宽度（px）：超出由 CSS 截断，避免超长路径撑破布局 */
const chipMaxWidth = 220;

function RecentProjectChips({
  projects,
  onOpenProject,
}: {
  projects: RecentProject[];
  onOpenProject?: (sid: string) => void;
}) {
  const rowRef = useRef<HTMLDivElement>(null);
  // 隐藏测量行：始终渲染全部 chip，用于计算一行能完整放下几个
  const measureRef = useRef<HTMLDivElement>(null);
  // 容器实际宽度决定 chip 可用上限：窄屏时按比例收缩，宽屏不超过 chipMaxWidth
  const [maxW, setMaxW] = useState(chipMaxWidth);
  // 一行内能完整显示的 chip 数量：放不下的整颗丢弃，绝不出现半截
  const [visibleCount, setVisibleCount] = useState(projects.length);
  useLayoutEffect(() => {
    const el = rowRef.current;
    const ms = measureRef.current;
    if (!el || !ms) return;
    const update = () => {
      setMaxW(Math.min(chipMaxWidth, Math.max(96, el.clientWidth / 3)));
      // 逐个累加 chip 宽度 + gap，统计能完整放下的数量
      const kids = Array.from(ms.children) as HTMLElement[];
      const gap = 12;
      let used = 0;
      let count = 0;
      for (const kid of kids) {
        const w = kid.offsetWidth;
        if (count > 0 && used + gap + w > el.clientWidth) break;
        used += (count > 0 ? gap : 0) + w;
        count++;
      }
      setVisibleCount(count);
    };
    update();
    const ro = new ResizeObserver(update);
    ro.observe(el);
    return () => ro.disconnect();
  }, [projects]);
  const chipCls =
    'rounded-full border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 px-3.5 py-1.5 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer transition-colors hover:border-primary';
  return (
    <>
      <div ref={measureRef} aria-hidden className="absolute invisible flex flex-nowrap gap-3">
        {projects.map((p) => (
          <button key={p.sid} type="button" className={chipCls} tabIndex={-1}>
            <span className="block truncate" style={{ maxWidth: maxW }}>
              {p.path.split('/').pop() || p.path}
            </span>
          </button>
        ))}
      </div>
      <div ref={rowRef} className="flex flex-nowrap gap-3">
        {projects.slice(0, visibleCount).map((p) => (
          <button
            key={p.sid}
            type="button"
            title={p.path}
            onClick={() => onOpenProject?.(p.sid)}
            className={chipCls}
          >
            <span className="block truncate" style={{ maxWidth: maxW }}>
              {p.path.split('/').pop() || p.path}
            </span>
          </button>
        ))}
      </div>
    </>
  );
}

export const MessageBubble = memo(function MessageBubble({
  message,
  streaming,
  lastOutputAt,
  isLast,
  canRevoke,
  onRevoke,
  onContinue,
  onRetryNow,
  readOnly = false,
}: {
  message: Message;
  streaming: boolean;
  /** 当前 session 最后一次收到输出的时刻（Unix ms）；仅内存态，用于气泡底部显示"最后输出时间" */
  lastOutputAt?: number | null;
  /** 是否为消息列表最后一条：决定 error 段的操作按钮是否显示 */
  isLast: boolean;
  /** 撤回编辑是否合法：前一条是 user 且本条 assistant 除 error 外无任何 LLM 输出 */
  canRevoke: boolean;
  onContinue?: () => void;
  onRetryNow?: () => void;
  onRevoke?: () => void;
  /** 归档只读视图：不提供继续/撤回，工具详情不请求活跃会话接口 */
  readOnly?: boolean;
}) {
  // 10 秒 tick 驱动"最后输出时间/无输出提示"重渲染；仅流式期间存在。
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!streaming) return;
    const timer = setInterval(() => setNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, [streaming]);
  // 气泡只显示本轮实际发送给模型的值。
  const sp = message.params;
  if (message.role === 'user') {
    return (
      <div className="flex justify-end" data-role="user" data-seq={message.seq ?? undefined}>
        <div className="max-w-xl sm:max-w-2xl px-4 py-2 rounded-lg bg-primary text-white">
          {message.refs && message.refs.length > 0 && (
            <div className="flex flex-wrap gap-2 mb-2">
              {message.refs.map((src, i) => (
                <img
                  key={src}
                  src={src}
                  alt={`attachment ${i + 1}`}
                  className="max-h-32 rounded border border-primary-100/30 object-cover"
                />
              ))}
            </div>
          )}
          {message.content && (
            <div className="whitespace-pre-wrap break-words">
              {stripSystemContext(message.content)}
            </div>
          )}
          <div className="text-xs mt-1 text-primary-100 flex items-center gap-2">
            <span>{message.time}</span>
            {sp && (sp.temperature !== undefined || sp.reasoning) && (
              <span className="opacity-80" title="本轮实际发送给模型的值">
                {sp.temperature !== undefined && `温度 ${sp.temperature.toFixed(1)}`}
                {sp.temperature !== undefined && sp.reasoning && ' · '}
                {sp.reasoning && `推理 ${reasoningLabel(sp.reasoning)}`}
              </span>
            )}
          </div>
        </div>
      </div>
    );
  }
  // assistant: 直接用 segments 渲染（保留时序）
  const segments = message.segments;
  const hasContent = segments?.some((s) => s.type === 'text' && s.text) ?? false;
  const hasReasoning = segments?.some((s) => s.type === 'reasoning' && s.text) ?? false;
  const hasTools = segments?.some((s) => s.type === 'tool') ?? false;

  // 等待首段内容（reasoning/text/tool 任一）到达前的占位：跳动音柱 spinner。
  // streaming 为 true 但 segments 全空时显示，提示"已发出请求、LLM 还没回来"。
  // 注意：只有"最后一条正在 streaming 的 assistant 气泡"才会被传入 streaming=true，
  // 历史消息（包括已出错的消息）streaming 永远为 false，不会触发这个动画。
  const waitingFirst = streaming && !hasContent && !hasReasoning && !hasTools;

  return (
    <div className="flex justify-start">
      <div className="max-w-xl sm:max-w-2xl w-full px-4 py-2 rounded-lg bg-neutral-100 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100">
        {segments?.map((seg, i) => (
          <SegmentView
            // biome-ignore lint/suspicious/noArrayIndexKey: 单条消息的 segments 只追加不重排，位置即稳定唯一键
            key={i}
            seg={seg}
            streaming={streaming}
            interactive={!readOnly && isLast && i === segments.length - 1}
            readOnly={readOnly}
            onContinue={onContinue}
            onRetryNow={onRetryNow}
            onRevoke={canRevoke ? onRevoke : undefined}
          />
        ))}
        {waitingFirst && <BarsSpinnerIcon className="text-neutral-400" />}
        {!hasContent && hasReasoning && !hasTools && streaming && (
          <div className="text-sm text-neutral-500">思考中…</div>
        )}
        <div className="flex items-center gap-2 text-xs mt-1 text-neutral-400">
          <span>{message.time}</span>
          {streaming && lastOutputAt != null && (
            <span className="tabular-nums">
              {`~ ${formatHm(lastOutputAt)}`}
              {now - lastOutputAt > 60_000 && (
                <span className="ml-1 text-amber-500">
                  {`(已${Math.floor((now - lastOutputAt) / 60_000)}分钟无输出)`}
                </span>
              )}
            </span>
          )}
          {message.model && (
            <span className="text-neutral-500">
              {message.vendor ? `${message.vendor} / ${message.model}` : message.model}
            </span>
          )}
        </div>
      </div>
    </div>
  );
});

const SegmentView = memo(function SegmentView({
  seg,
  streaming,
  interactive = true,
  onContinue,
  onRetryNow,
  onRevoke,
  readOnly = false,
}: {
  seg: MessageSegment;
  streaming?: boolean;
  /** 是否允许显示操作按钮（继续/撤回）：仅列表最后一条消息的最后一个 segment */
  interactive?: boolean;
  onContinue?: () => void;
  onRetryNow?: () => void;
  onRevoke?: () => void;
  readOnly?: boolean;
}) {
  if (seg.type === 'reasoning') {
    return <ThinkingBlock text={seg.text} />;
  }
  if (seg.type === 'tool') {
    if (readOnly) {
      return (
        <div className="rounded-lg border border-neutral-200 dark:border-neutral-700 px-3 py-2 text-sm">
          <div className="font-medium">{seg.tool.name}</div>
          {seg.tool.summary && (
            <div className="text-neutral-500 dark:text-neutral-400">{seg.tool.summary}</div>
          )}
        </div>
      );
    }
    return <ToolCallCard tool={seg.tool} />;
  }
  if (seg.type === 'error') {
    return (
      <ErrorCard
        type={seg.errType}
        title={seg.title}
        message={seg.message}
        onRevoke={interactive ? onRevoke : undefined}
        onContinue={interactive ? onContinue : undefined}
        retryAttempt={seg.retryAttempt}
        retryDelay={seg.retryDelay}
        onRetryNow={interactive ? onRetryNow : undefined}
      />
    );
  }
  // text
  if (!seg.text) return null;
  // 用 StreamingMarkdown：完整块渲染后不重渲染，只有尾部 pending 随流式更新
  return <StreamingMarkdown content={seg.text} streaming={streaming} />;
});

/** Unix ms -> HH:MM（气泡底部"最后输出时间"用） */
function formatHm(ms: number): string {
  const d = new Date(ms);
  const pad = (x: number) => String(x).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// ============ 文件 / Diff Tab 内容组件 ============

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(2)} MB`;
}

function formatTime(sec: number): string {
  const d = new Date(sec * 1000);
  const pad = (x: number) => String(x).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/**
 * 文件预览 tab 内容：按 info.kind / text_type 分发到 FileBody 的真预览
 * （image → <img> / source → 行号高亮 / markdown → Markdown / plain → <pre>），
 * 不支持的 kind 退化为 FileInfoCard 信息卡。
 *
 * 顶部内嵌 segmented control（Preview | Working tree | Staged）替代原抽屉右侧
 * 的 diff 按钮：不在顶层 tab 栏套嵌套 tab，避免视觉权重混乱；segmented 与
 * fileBody 一起属于同一 file tab 的内部视图切换。
 */
function FileTabContent({
  sid,
  pid,
  relpath,
  mode,
  staged,
  onSetMode,
}: {
  sid: string;
  pid: number;
  relpath: string;
  title: string;
  tabId: string;
  mode: 'preview' | 'diff';
  staged: boolean;
  onSetMode?: (mode: 'preview' | 'diff', staged: boolean) => void;
}) {
  // 三段：Preview | Working tree | Staged。
  // - 点 Preview   → mode='preview', staged 维持现状
  // - 点 Working   → mode='diff',    staged=false  (worktree vs index)
  // - 点 Staged    → mode='diff',    staged=true   (index vs HEAD)
  // 任何一段都被允许——未暂存的文件点 Staged 会得到空 diff 视图（DiffBody 自有兜底）。
  const isPreview = mode === 'preview';
  const isStaged = mode === 'diff' && staged;
  const isWorking = mode === 'diff' && !staged;

  const handleDownload = async () => {
    try {
      await downloadFile(sid, pid, relpath);
    } catch (e: any) {
      showToast(e?.message || '下载失败', 'error');
    }
  };

  return (
    <div className="h-full flex flex-col bg-white dark:bg-neutral-900 overflow-hidden">
      {/* 顶部切换条：内嵌 segmented + 右侧下载按钮。不与顶 tab 栏视觉冲突——纯文本按钮组合，不带 X、不带下边框。 */}
      <div className="px-4 sm:px-6 pt-3 flex-shrink-0 flex items-center justify-between">
        <div
          role="tablist"
          aria-label="文件视图"
          className="inline-flex items-center gap-1 p-1 rounded-lg bg-neutral-100 dark:bg-neutral-800 text-sm"
        >
          <SegmentedBtn
            label="Preview"
            icon={<EyeIcon size={16} />}
            active={isPreview}
            onClick={() => onSetMode?.('preview', false)}
          />
          <SegmentedBtn
            label="Working tree"
            icon={<PenIcon size={16} />}
            active={isWorking}
            onClick={() => onSetMode?.('diff', false)}
          />
          <SegmentedBtn
            label="Staged"
            icon={<CheckIcon size={16} />}
            active={isStaged}
            onClick={() => onSetMode?.('diff', true)}
          />
        </div>
        <button
          type="button"
          onClick={handleDownload}
          title="下载到本地"
          aria-label="下载到本地"
          className="inline-flex shrink-0 items-center gap-1.5 px-2 sm:px-3 py-1 text-sm text-neutral-500 dark:text-neutral-400 rounded-md hover:text-neutral-700 dark:hover:text-neutral-200 hover:bg-neutral-100 dark:hover:bg-neutral-800 cursor-pointer whitespace-nowrap"
        >
          <DownloadIcon size={16} className="shrink-0" />
          {/* 手机端只显示图标，避免与 segmented 挤在一起换行 */}
          <span className="hidden sm:inline">下载</span>
        </button>
      </div>
      {/* 内容区：preview / diff 二选一。复用现成的 PreviewBody / DiffBody 不动内部实现。 */}
      <div className="flex-1 min-h-0 overflow-hidden">
        {mode === 'diff' ? (
          <DiffBody sid={sid} pid={pid} relpath={relpath} staged={staged} />
        ) : (
          <PreviewBody sid={sid} pid={pid} relpath={relpath} />
        )}
      </div>
    </div>
  );
}

/** segmented control 单段按钮：纯视觉小组件，逻辑由调用方决定 onClick。 */
function SegmentedBtn({
  label,
  icon,
  active,
  onClick,
}: {
  label: string;
  icon: ReactNode;
  active: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      role="tab"
      aria-selected={active}
      onClick={onClick}
      className={`inline-flex items-center gap-1.5 px-2 sm:px-3 py-1 rounded-md transition-colors cursor-pointer whitespace-nowrap ${
        active
          ? 'bg-white dark:bg-neutral-700 text-neutral-900 dark:text-neutral-50 shadow-sm font-medium'
          : 'text-neutral-500 dark:text-neutral-400 hover:text-neutral-700 dark:hover:text-neutral-200'
      }`}
    >
      {icon}
      {/* 手机端只显示激活段的文字避免换行，sm+ 全显示 */}
      <span className={active ? '' : 'hidden sm:inline'}>{label}</span>
    </button>
  );
}

/** 文件预览主体：取 path/file + 可选的 diff-status（仅作信息展示，不渲染按钮） */
function PreviewBody({ sid, pid, relpath }: { sid: string; pid: number; relpath: string }) {
  const [info, setInfo] = useState<PathFileInfo | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setLoading(true);
    setErr(null);
    getPathFile(sid, pid, relpath)
      .then(setInfo)
      .catch((e: any) => setErr(e?.mesg || '读取失败'))
      .finally(() => setLoading(false));
  }, [sid, pid, relpath]);

  return (
    <div className="h-full flex flex-col bg-white dark:bg-neutral-900 overflow-hidden">
      <div className="flex-1 overflow-y-auto p-4 sm:p-6">
        <div className="max-w-4xl mx-auto">
          {loading ? (
            <div className="flex items-center gap-2 text-sm text-neutral-500">
              <BarsSpinnerIcon size={14} /> 加载中…
            </div>
          ) : err ? (
            <div className="text-sm text-red-500 dark:text-red-400">读取失败：{err}</div>
          ) : info ? (
            <FileBody sid={sid} pid={pid} relpath={relpath} info={info} />
          ) : null}
        </div>
      </div>
    </div>
  );
}

/**
 * 文件主体：真预览（按 kind 分发）+ 下方一行精简元信息 + diff 按钮。
 *
 * 真预览按 info.kind/text_type 分发到 FilePreview：
 *   - image → <img data:URL>
 *   - text/source → PrismLight 行号高亮
 *   - text/markdown → 复用 Markdown 组件
 *   - text/plain → <pre>
 *   - unsupported → FileInfoCard 全量信息卡
 */
function FileBody({
  sid,
  pid,
  relpath,
  info,
}: {
  sid: string;
  pid: number;
  relpath: string;
  info: PathFileInfo;
}) {
  // 元信息统一放顶部（与 DiffBody 风格一致），下面紧跟预览本体
  const Meta = <FileMetaRow info={info} />;
  if (info.kind === 'unsupported') {
    return <FileInfoCard info={info} />;
  }
  if (info.kind === 'text' && info.text_type === 'markdown') {
    return (
      <div className="space-y-4">
        {Meta}
        <FilePreview
          info={{ kind: 'text', textType: 'markdown', language: '', content: info.content }}
        />
      </div>
    );
  }
  if (info.kind === 'text' && info.text_type === 'source') {
    return (
      <div className="space-y-4">
        {Meta}
        <FilePreview
          info={{
            kind: 'text',
            textType: 'source',
            language: info.language || 'text',
            content: info.content,
          }}
        />
      </div>
    );
  }
  if (info.kind === 'text' && info.text_type === 'plain') {
    return (
      <div className="space-y-4">
        {Meta}
        <FilePreview
          info={{ kind: 'text', textType: 'plain', language: '', content: info.content }}
        />
      </div>
    );
  }
  if (info.kind === 'text' && info.text_type === 'csv') {
    return (
      <div className="space-y-4">
        {Meta}
        <FilePreview
          info={{ kind: 'text', textType: 'csv', language: info.language, content: info.content }}
        />
      </div>
    );
  }
  if (info.kind === 'image') {
    const rawUrl = rawFileUrl(sid, pid, relpath);
    return (
      <div className="space-y-4">
        {Meta}
        <FilePreview info={{ kind: 'image', src: rawUrl, size: info.size }} />
      </div>
    );
  }
  return null;
}

/** 文件类型中文标签（FileMetaRow / FileInfoCard 共用） */
const KIND_LABELS: Record<string, string> = {
  image: '图片',
  text: '文本',
  unsupported: '不可预览',
};
const TEXT_TYPE_LABELS: Record<string, string> = {
  source: '源代码',
  markdown: 'Markdown',
  plain: '纯文本',
  csv: '表格',
};

/** 单行精简元信息（贴在预览顶部，风格与 DiffBody 的状态条一致）。 */
function FileMetaRow({ info }: { info: PathFileInfo }) {
  const [copied, setCopied] = useState(false);

  // 复制按钮：直接复制原始内容，绕开高亮渲染层的 DOM 选中（逐 token 元素会
  // 把换行/空格拆碎，选中复制出来满屏空行），这是加这个按钮的根本原因。
  const onCopy = useCallback(async () => {
    if (info.kind !== 'text') return;
    const ok = await copyToClipboard(info.content);
    if (ok) {
      showToast('已复制文件内容', 'success');
      setCopied(true);
      setTimeout(() => setCopied(false), 1500);
    } else {
      showToast('复制失败，请手动复制', 'error');
    }
  }, [info]);

  const typePill = (
    <span className="inline-block px-2 py-0.5 rounded bg-neutral-200 dark:bg-neutral-700 text-neutral-800 dark:text-neutral-100">
      {KIND_LABELS[info.kind] ?? info.kind}
      {info.text_type ? ` · ${TEXT_TYPE_LABELS[info.text_type] ?? info.text_type}` : ''}
      {info.language ? ` (${info.language})` : ''}
    </span>
  );
  return (
    <div className="flex items-center gap-2 mb-3 text-xs">
      {typePill}
      <span className="text-neutral-500 font-mono">{formatBytes(info.size)}</span>
      <span className="text-neutral-400">·</span>
      <span className="text-neutral-500 font-mono">{formatTime(info.updated)}</span>
      {info.kind === 'text' && (
        <button
          type="button"
          onClick={onCopy}
          title="复制文件内容"
          className="ml-auto inline-flex items-center gap-1 px-2 py-0.5 rounded border border-neutral-300 dark:border-neutral-600 text-neutral-500 dark:text-neutral-400 hover:text-neutral-800 dark:hover:text-neutral-100 hover:bg-neutral-100 dark:hover:bg-neutral-800 transition-colors cursor-pointer"
        >
          {copied ? <CheckIcon size={12} /> : <CopyIcon size={12} />}
          {copied ? '已复制' : '复制'}
        </button>
      )}
    </div>
  );
}

/** 文件信息卡（仅用于 unsupported）。 */
function FileInfoCard({ info }: { info: PathFileInfo }) {
  return (
    <div className="border border-neutral-200 dark:border-neutral-700 rounded-lg p-4 bg-neutral-50 dark:bg-neutral-800/50">
      <div className="grid grid-cols-2 gap-y-2 gap-x-4 text-sm">
        <div className="text-neutral-500">类型</div>
        <div>
          <span className="inline-block px-2 py-0.5 rounded bg-neutral-200 dark:bg-neutral-700 text-neutral-800 dark:text-neutral-100">
            {KIND_LABELS[info.kind] ?? info.kind}
            {info.text_type ? ` · ${TEXT_TYPE_LABELS[info.text_type] ?? info.text_type}` : ''}
            {info.language ? ` (${info.language})` : ''}
          </span>
          {info.mime ? (
            <span className="ml-2 text-xs text-neutral-400 font-mono">{info.mime}</span>
          ) : null}
        </div>

        <div className="text-neutral-500">大小</div>
        <div className="font-mono">{formatBytes(info.size)}</div>

        <div className="text-neutral-500">修改时间</div>
        <div className="font-mono">{formatTime(info.updated)}</div>

        <div className="text-neutral-500">绝对路径</div>
        <div className="font-mono text-xs break-all">{info.path}</div>

        {info.reason === 'too-large' ? (
          <>
            <div className="text-neutral-500">提示</div>
            <div className="text-amber-600 dark:text-amber-400 text-xs">
              文件过大，仅显示信息。完整预览请在桌面端打开。
            </div>
          </>
        ) : null}
      </div>
    </div>
  );
}

/**
 * Diff 视图主体（嵌在 file tab 内部，由父组件根据 mode 决定渲染）。
 *
 * 不再是独立 tab，也无"返回"按钮——离开 diff 视图的唯一路径是：
 *   - 在抽屉里点别的文件名（或同一个文件名的左侧区域）→ 同 tab 切回 preview
 *   - 关闭该 tab
 */
function DiffBody({
  sid,
  pid,
  relpath,
  staged,
}: {
  sid: string;
  pid: number;
  relpath: string;
  staged: boolean;
}) {
  const [info, setInfo] = useState<PathDiffInfo | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setLoading(true);
    setErr(null);
    // staged=true → git diff --cached（index vs HEAD）
    // staged=false → git diff（worktree vs index，默认）
    getPathDiff(sid, pid, relpath, '', staged)
      .then(setInfo)
      .catch((e: any) => setErr(e?.mesg || '读取失败'))
      .finally(() => setLoading(false));
  }, [sid, pid, relpath, staged]);

  const diffTypeLabel: Record<string, string> = {
    modified: '已修改',
    untracked: '未跟踪',
    deleted: '已删除',
  };

  return (
    <div className="h-full flex flex-col bg-white dark:bg-neutral-900 overflow-hidden">
      <div className="flex-1 overflow-y-auto p-4 sm:p-6">
        <div className="max-w-4xl mx-auto">
          {loading ? (
            <div className="flex items-center gap-2 text-sm text-neutral-500">
              <BarsSpinnerIcon size={14} /> 加载中…
            </div>
          ) : err ? (
            <div className="text-sm text-red-500 dark:text-red-400">读取失败：{err}</div>
          ) : info ? (
            <>
              <div className="flex items-center gap-2 mb-3 text-xs">
                <span
                  className={
                    staged
                      ? 'inline-block px-2 py-0.5 rounded bg-green-100 dark:bg-green-900/40 text-green-700 dark:text-green-300'
                      : 'inline-block px-2 py-0.5 rounded bg-red-100 dark:bg-red-900/40 text-red-700 dark:text-red-300'
                  }
                  title={staged ? 'index vs HEAD（已暂存）' : 'worktree vs index（未暂存）'}
                >
                  {staged ? '已暂存' : '未暂存'}
                </span>
                <span className="inline-block px-2 py-0.5 rounded bg-neutral-200 dark:bg-neutral-700 text-neutral-800 dark:text-neutral-100">
                  {diffTypeLabel[info.diff_type] ?? info.diff_type}
                </span>
                <span className="text-neutral-500 font-mono">{formatBytes(info.size)}</span>
                {info.binary ? (
                  <span className="text-amber-600 dark:text-amber-400">二进制文件</span>
                ) : info.too_large ? (
                  <span className="text-amber-600 dark:text-amber-400">diff 过大，仅显示信息</span>
                ) : null}
              </div>

              {info.binary ? (
                <div className="border border-neutral-200 dark:border-neutral-700 rounded-lg p-4 bg-neutral-50 dark:bg-neutral-800/50 text-sm text-neutral-500">
                  二进制文件无法显示 diff。
                </div>
              ) : info.too_large ? (
                <div className="border border-neutral-200 dark:border-neutral-700 rounded-lg p-4 bg-neutral-50 dark:bg-neutral-800/50 text-sm text-neutral-500">
                  diff 输出超过 1 MB，未取回内容。请在桌面端查看。
                </div>
              ) : (
                <FilePreview
                  info={{
                    kind: 'text',
                    textType: 'source',
                    language: 'diff',
                    content: info.content || '(无 diff 内容)',
                  }}
                  showLineNumbers={false}
                />
              )}
            </>
          ) : null}
        </div>
      </div>
    </div>
  );
}

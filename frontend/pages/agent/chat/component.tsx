// ChatPage 主组件。
// 原本 751 行的单体组件按状态域拆到 4 个自定义 hook：
//   - useChatStream    -- 多 session 并行 chat 流式状态 + WS 消息路由
//   - useFileDrawer    -- 文件抽屉 + 目录选择器
//   - useSidebarResize -- 侧栏宽度 + 移动端断点
//   - useUserMenu      -- 用户菜单 + 当前用户 + LLM 状态
// 本文件只保留跨域的会话列表/tab 状态、WS 桥接和组合渲染。

import { useQuery, useQueryClient } from '@tanstack/react-query';
import { type SetStateAction, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { CONTROL_H } from '@/components/ui/control';
import { showToast } from '@/components/ui/toast';
import { GW_CONN_PLACEHOLDER, useActiveModels, useGwConn } from '@/hooks/api-queries';
import { useClickOutside } from '@/hooks/use-click-outside';
import { useEscape } from '@/hooks/use-escape';
import {
  cloneSession,
  createSession,
  deleteSession,
  getSessionHistory,
  getSessionMeta,
  getSessionNav,
  getTaskDetail,
  listSessions,
  pinSession,
  renameSession,
  type SessionNavEntry,
  setSessionHome,
  type TaskSummary,
} from '@/lib/api';
import { RESIZE_HANDLE_CLASS } from '@/lib/layout';
import { setAutoRefreshGuard } from '@/lib/stale-build';
import { ConfirmDialog } from '@/pages/agent/chat/confirm-dialog';
import { useTabNotification } from '@/pages/agent/chat/use-tab-notification';
import { useWebSocket } from '@/pages/agent/chat/useWebSocket';
import { ChatHeader } from './chat-header';
import { DirPickerDialog } from './dir-picker-dialog';
import { hasAnyAttachments } from './draft-store';
import { FileDrawerContent } from './file-drawer';
import { MessageArea } from './message-area';
import { NotificationTopBanner, pullAndShowBanner } from './notifications';
import { SessionSidebar } from './sidebar';
import { TokenUsageDialog } from './token-usage-dialog';
import {
  formatMessageTime,
  type Message,
  type Session,
  stripSystemContext,
  type Tab,
  toMessage,
  toSession,
  type WSMessage,
} from './types';
import { useChatStream } from './use-chat-stream';
import { useFileDrawer } from './use-file-drawer';
import { useSidebarResize } from './use-sidebar-resize';
import { useUpgradeRun } from './use-upgrade-run';
import { useUserMenu } from './use-user-menu';

// 过滤掉后端 GC 已删除的旧空 session（createSession 响应的 removed 字段）
function dropRemoved(prev: Session[], removed?: string[]): Session[] {
  if (!removed?.length) return prev;
  return prev.filter((s) => !removed.includes(s.id));
}

// LLM 就绪步骤：status != 0 时显示遮罩，按钮跳到第一个未完成步骤对应的设置 tab。
// 目前只有一步（供应商/模型）；系统任务的模型不构成门槛，不进本列表。
const READY_STEPS: { title: string; tab: 'llm' }[] = [{ title: '添加供应商和模型', tab: 'llm' }];

// 历史分页页大小：首屏 tail 取这么多条可见消息，向上滚动按 cursor 加载更早
const HISTORY_PAGE_SIZE = 20;

// 会话标题为空时的显示占位（新会话 / 尚无消息）
const NEW_SESSION_TITLE = '新会话';

export default function ChatPage() {
  // === 跨域状态：session 列表 + 当前 session + tabs ===
  // sessions 列表入 query 缓存：HTTP 拉取与 WS 推送共享同一份数据；
  // WS 回写（onSessionMeta / 新建 / 删除等）通过 setSessions → queryClient.setQueryData 完成
  const queryClient = useQueryClient();
  const sessionsQuery = useQuery({
    queryKey: ['sessions'],
    queryFn: async () => (await listSessions()).map(toSession),
    staleTime: 30_000,
  });
  const sessions = sessionsQuery.data ?? [];
  const setSessions = useCallback(
    (update: SetStateAction<Session[]>) => {
      queryClient.setQueryData<Session[]>(['sessions'], (prev) =>
        typeof update === 'function' ? update(prev ?? []) : update,
      );
    },
    [queryClient],
  );
  const [pendingDelete, setPendingDelete] = useState<{ id: string; title: string } | null>(null);
  const [pendingRename, setPendingRename] = useState<{ id: string; title: string } | null>(null);
  const [renameValue, setRenameValue] = useState('');
  const [pendingTokenUsage, setPendingTokenUsage] = useState<{ id: string; title: string } | null>(
    null,
  );
  useEscape(() => setPendingRename(null), !!pendingRename);
  const [currentSession, setCurrentSession] = useState<Session | null>(null);
  const [tabs, setTabs] = useState<Tab[]>([{ id: 'chat', type: 'chat', title: '新会话' }]);
  // 历史分页（滑动窗口）：cursor/has_more 存 ref（不触发渲染），loading 状态用于 UI + 防重入
  const paginationRef = useRef<Record<string, { cursor: number; hasMore: boolean }>>({});
  // 同一 sid 的 tail 历史请求代次：并发响应只允许最新一次落地
  const historyGenRef = useRef<Record<string, number>>({});
  // 消息导航索引（user 消息 raw 序号列表）；ref 供 onMsgCommitted 读最新值（避免闭包过期）
  const [navPositions, setNavPositions] = useState<number[]>([]);
  const [navEntries, setNavEntries] = useState<SessionNavEntry[]>([]);
  const navPositionsRef = useRef<number[]>([]);
  // seq 跳变（上一轮含 tool 调用等）期间因本轮在途而推迟的整批刷新，待 chat-finished 补做
  const pendingReloadRef = useRef<Set<string>>(new Set());
  const loadingOlderRef = useRef<Record<string, boolean>>({});
  const [historyHasMore, setHistoryHasMore] = useState<Record<string, boolean>>({});
  const [loadingOlder, setLoadingOlder] = useState<Record<string, boolean>>({});
  const [activeTabId, setActiveTabId] = useState('chat');
  // file tab 的内部视图模式：'preview' = 文件预览；'diff' = diff 视图
  // 不属于 Tab 数据，因为同一 file tab 只能存在一个；键用 tab.id 索引
  const [fileTabModes, setFileTabModes] = useState<
    Record<string, { mode: 'preview' | 'diff'; staged: boolean }>
  >({});

  // active 模型全集：query 缓存加载一次，供 hook 解析会话模型和 MessageArea 模型菜单。
  const activeModels = useActiveModels().data ?? [];
  // 切到"新会话"页时拉取通知：level-2 自动上 banner
  useEffect(() => {
    if (activeTabId === 'chat') pullAndShowBanner();
  }, [activeTabId]);

  // === 单 WS 连接 ===
  const wsUrl = useMemo(() => {
    if (typeof window === 'undefined') return null;
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return `${protocol}//${window.location.host}/ws`;
  }, []);

  // 桥接 useWebSocket 与 useChatStream.onMessage：
  // useWebSocket 内部用 ref 持 onMessage，所以传 ref.current 调用即可，
  // 我们把 chat.onMessage 通过 effect 注入 ref。
  const onMessageRef = useRef<(m: WSMessage) => void>(() => {});
  // onOpen 同样走 ref 桥接：连接建立（含重连）时的恢复逻辑在下方 effect 注入
  const onOpenRef = useRef<() => void>(() => {});
  const { status: wsStatus, send: wsSend } = useWebSocket<WSMessage>(wsUrl, {
    onMessage: (m) => onMessageRef.current(m),
    onOpen: () => onOpenRef.current(),
  });

  // === 4 个状态域 hook ===
  const tabNotify = useTabNotification();
  const userMenu = useUserMenu();
  // === Gateway 连接状态：query 轮询 /api/gwconn（5s），前端只显示图标有无 ===
  const gwConn = useGwConn().data ?? GW_CONN_PLACEHOLDER;
  const gatewayUrl = gwConn.connected ? gwConn.gateway_url : '';
  const gwHost = (() => {
    if (!gatewayUrl) return '';
    try {
      return new URL(gatewayUrl).hostname;
    } catch {
      return gatewayUrl;
    }
  })();

  const sidebar = useSidebarResize();

  const drawer = useFileDrawer({
    currentSessionId: currentSession?.id ?? null,
    fallbackDirs: currentSession?.files?.dirs,
    onError: (msg) => showToast(msg, 'error'),
  });
  // 上传图片成功后：刷新文件抽屉（uploads 目录条目由 listDrawerEntries 动态生成）
  const handleUploadSuccess = useCallback(
    (sid: string) => {
      drawer.loadSessionPaths(sid);
      // 刷新当前目录列表（uploads 子目录内的新文件立即出现）
      drawer.bumpRefresh();
    },
    [drawer.loadSessionPaths, drawer.bumpRefresh],
  );

  // 升级流程：settings 跳转带来的迁移任务在连接就绪后自动发送执行。发送函数依赖
  // 下方的 chat.handleSend，故先用 ref 承接，创建 chat 后回填。
  const upgradeSendRef = useRef<(text: string) => void>(() => {});
  useUpgradeRun({
    wsStatus,
    modelsReady: activeModels.length > 0,
    onSend: (text) => upgradeSendRef.current(text),
  });

  const chat = useChatStream({
    currentSessionId: currentSession?.id ?? null,
    activeModels,
    wsSend,
    wsStatus,
    onNewSession: (sid, info) => {
      const newSession: Session = {
        id: sid,
        title: info.title,
        unread: 0,
        streaming: false,
        messages: [],
        files: { dirs: [] },
        // 后端在 session 事件前已同步落 project home，这里直接带上，
        // 侧栏 homedir 与抽屉 workdir 随会话创建同帧出现
        proj: info.home || '',
        updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
        timestamp: Date.now(),
      };
      setCurrentSession(newSession);
      chat.resetModelToDefault();
      pullAndShowBanner();
      setSessions((prev) => {
        if (prev.some((s) => s.id === sid)) return prev;
        return [newSession, ...prev];
      });
      drawer.setSelectedLoc(null);
      drawer.loadSessionPaths(sid);
    },
    onSessionMeta: (sid, meta) => {
      // 空 session 被后端 GC 删除（另一 tab 新建触发）：即时移除侧栏条目；
      // 若是当前 session 则回到"无会话"空状态，避免向已删 sid 发消息。
      if (meta.type === 'session-deleted') {
        setSessions((prev) => prev.filter((s) => s.id !== sid));
        if (sid === currentSessionIdRef.current) {
          setCurrentSession(null);
          // 会话已被后端删除，等同"删除当前会话后回退"到新会话页，需恢复默认模型；
          // 此处会话已不存在，不构成后台事件覆盖进行中会话的模型选择
          chat.resetModelToDefault();
          navPositionsRef.current = [];
          setNavPositions([]);
          setNavEntries([]);
        }
        return;
      }
      // 上下文占用率：runChat 结束同步 usage 后推送，直接回写侧栏进度条
      if (meta.ctx_pct !== undefined) {
        const ctxPct = meta.ctx_pct;
        setSessions((prev) => prev.map((s) => (s.id === sid ? { ...s, ctxPct } : s)));
      }
      // 隐式 workdir 自动切换：后端已永久改 home，同步侧栏 proj 与抽屉 workdir
      if (meta.type === 'workdir-switched' && meta.proj) {
        setSessions((prev) => prev.map((s) => (s.id === sid ? { ...s, proj: meta.proj! } : s)));
        if (currentSessionIdRef.current === sid) {
          setCurrentSession((cur) => (cur ? { ...cur, proj: meta.proj! } : cur));
          drawer.loadSessionPaths(sid);
        }
        return;
      }
      // unread 由后端决定（runChat 退出时已根据"是否还有 ws 在 watch"标 0/1），
      // 前端不再用 currentSession 做覆盖。
      if (meta.title !== undefined || meta.unread !== undefined) {
        setSessions((prev) =>
          prev.map((s) =>
            s.id === sid
              ? {
                  ...s,
                  title: meta.title ?? s.title,
                  unread: meta.unread ?? s.unread,
                  updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
                  timestamp: Date.now(),
                }
              : s,
          ),
        );
        // 同步更新当前 session 的标题，确保 tab / 聊天头同步刷新
        if (meta.title !== undefined && currentSession?.id === sid) {
          setCurrentSession((cur) => (cur ? { ...cur, title: meta.title ?? cur.title } : cur));
        }
      }
      // 消息落盘后刷新导航索引（runChat 已把新 user 消息写入 jsonl）。
      // 仅对当前 session 刷新，避免后台 session 结束时把别人的 navPositions 覆盖到 UI 上。
      if (meta.type === 'chat-finished') {
        // 后台 tab 提醒：hook 内部按 visibility 判断是否闪烁 / 弹通知
        const sessionTitle = meta.title ?? sessions.find((s) => s.id === sid)?.title;
        tabNotify.notify(sessionTitle);
        if (sid === currentSessionIdRef.current) {
          // 本轮发送期间因 seq 跳变推迟的整批刷新，此刻补做（内部已含 loadNav）
          if (pendingReloadRef.current.delete(sid)) reloadSession(sid);
          else loadNav(sid);
        }
      }
    },
    // user 消息落盘：推进当前 session 的导航索引（气泡 seq 回填/插入由 hook 内完成）。
    // 后台 session 不实时推进，切入时由 loadNav 全量拉取。
    onMsgCommitted: (sid, ev) => {
      if (sid !== currentSessionIdRef.current) return;
      const known = [
        ...navPositionsRef.current,
        ...chat.chatMessages
          .filter((m) => m.sessionId === sid && m.seq !== undefined)
          .map((m) => m.seq!),
      ];
      if (known.length === 0) {
        // 本地尚无任何坐标（如新 session 首条）：直接全量拉取
        loadNav(sid);
        return;
      }
      const maxKnown = Math.max(...known);
      const minKnown = Math.min(...known);
      if (ev.seq > maxKnown + 1 || ev.seq < minKnown) {
        // 上一轮含 tool 调用（或整轮被取消）会把 jsonl raw 序号顶高，
        // 刚发出的这条消息 seq 必然跳 > 1——而此时本轮 handler 已在途（未收 chunk），
        // 整批刷新会把乐观等待泡泡抹掉。推迟到本轮结束（chat-finished）再补做。
        if (chat.isAwaitingFirstChunk(sid)) {
          pendingReloadRef.current.add(sid);
          setNavPositions((prev) => (prev.includes(ev.seq) ? prev : [...prev, ev.seq]));
          setNavEntries((prev) =>
            prev.some((e) => e.seq === ev.seq)
              ? prev
              : [...prev, { seq: ev.seq, snippet: stripSystemContext(ev.content ?? '') }],
          );
          return;
        }
        reloadSession(sid);
        return;
      }
      if (known.includes(ev.seq)) {
        // 窗口内插入（后端注入 / 另一 tab 发送的历史位置消息）
        setNavPositions((prev) => [...prev, ev.seq].sort((a, b) => a - b));
        setNavEntries((prev) =>
          prev.some((e) => e.seq === ev.seq)
            ? prev
            : [...prev, { seq: ev.seq, snippet: stripSystemContext(ev.content ?? '') }].sort(
                (a, b) => a.seq - b.seq,
              ),
        );
        return;
      }
      // 恰好接在已知最大 seq 之后：正常发送路径，追加
      setNavPositions((prev) => [...prev, ev.seq]);
      setNavEntries((prev) => [
        ...prev,
        { seq: ev.seq, snippet: stripSystemContext(ev.content ?? '') },
      ]);
    },
    onError: (msg) => showToast(msg, 'error'),
  });
  upgradeSendRef.current = (text) => chat.handleSend(text);
  // 版本过期自动刷新前的保护：存在未发送附件或流式回复时暂停刷新。
  useEffect(() => {
    setAutoRefreshGuard(() => hasAnyAttachments() || chat.streamingSessions.size > 0);
    return () => setAutoRefreshGuard(null);
  }, [chat.streamingSessions]);
  // 把 chat.onMessage 接入 ws 桥接 ref
  useEffect(() => {
    onMessageRef.current = chat.onMessage;
  }, [chat.onMessage]);
  // 同步当前 session id 给回调用（onSessionMeta chat-finished 等判断"是否当前 session"），
  // 避免后台 session 结束污染当前 navPositions。
  const currentSessionIdRef = useRef<string | null>(null);
  useEffect(() => {
    currentSessionIdRef.current = currentSession?.id ?? null;
  }, [currentSession?.id]);
  // WS 连接建立（含断线重连）后重发当前 session 的 watch：恢复订阅并从 lastSeq
  // 续传回放断线期间的 chunk（服务端只回放 seq > from_seq，不会重复 append）。
  // 首次连接时 currentSessionIdRef 为 null，自然跳过，由 selectSession 路径负责 watch。
  useEffect(() => {
    onOpenRef.current = () => {
      const sid = currentSessionIdRef.current;
      if (!sid) return;
      wsSend({ type: 'watch', session_id: sid, data: { from_seq: chat.getLastSeq(sid) } });
    };
  }, [chat.getLastSeq, wsSend]);

  // 显示标题：title 非空用它；为空则取第一条 user 消息首行（去系统注入），
  // 取不到（纯图片/空）用占位。只影响显示，不写回 session.title。
  const displayTitle = useCallback(
    (session: Session | null): string => {
      if (session?.title) return session.title;
      if (session) {
        const firstUser = chat.chatMessages.find(
          (m) => m.sessionId === session.id && m.role === 'user',
        );
        if (firstUser) {
          const line = stripSystemContext(firstUser.content).split('\n')[0]?.trim();
          if (line) return line;
        }
      }
      return NEW_SESSION_TITLE;
    },
    [chat.chatMessages],
  );
  const chatTabTitle = displayTitle(currentSession);

  // === 跨域 effect：切 session -> 清 selectedLoc + 重置 tabs；拉历史 ===
  // 注意：deps 故意不放 chatTabTitle。标题刷新（首条消息兜底 / title-changed meta）
  // 只是同 session 内的显示更新，不应触发抽屉位置重置（否则用户发首条消息后抽屉立刻退回根目录）。
  useEffect(() => {
    drawer.setSelectedLoc(null);
    // 回到"新会话"页（无当前 session）时收起抽屉：此时开关按钮也被隐藏，不收会残留且无法关闭
    if (!currentSession) drawer.setDrawerOpen(false);
    setTabs([{ id: 'chat', type: 'chat', title: chatTabTitle }]);
    setActiveTabId('chat');
  }, [currentSession?.id, drawer.setSelectedLoc, drawer.setDrawerOpen]);
  // === 当前 session 显示标题变化：仅同步 chat tab 标题，不动抽屉位置 ===
  // title 为空时用首条 user 消息兜底，LLM 生成成功后 title-changed 让 title 非空自然覆盖。
  useEffect(() => {
    setTabs((prev) => prev.map((t) => (t.id === 'chat' ? { ...t, title: chatTabTitle } : t)));
  }, [chatTabTitle]);
  // === 兜底同步：sessions 列表的 pinned/title/proj 变化时拉齐 currentSession ===
  // handleTogglePinSession 已经主动 setCurrentSession，但其它路径（ws meta / 兜底刷新 /
  // 用户操作其它 session）也可能让 currentSession 落后于列表，这里做最后一道防护。
  useEffect(() => {
    if (!currentSession) return;
    const fromList = sessions.find((s) => s.id === currentSession.id);
    if (!fromList) return;
    if (
      fromList.pinned !== currentSession.pinned ||
      fromList.title !== currentSession.title ||
      fromList.proj !== currentSession.proj
    ) {
      setCurrentSession(fromList);
    }
  }, [sessions, currentSession]);
  // === 拉 sessions 列表 ===
  // 首屏由 useQuery 拉取；这里负责 60s 兜底刷新 + visibilitychange 立即刷新。
  const refreshSessions = useCallback(() => {
    listSessions()
      .then((rows) => {
        queryClient.setQueryData<Session[]>(['sessions'], rows.map(toSession));
        // 同步 streaming 状态：listSessions 的 streaming 字段是后端 in-memory 的
        // 真实反映。meta 推送是主通道（实时），这里是兜底：
        // streaming=1 点亮，streaming=0 清除（防止漏收 chat-finished 导致卡住）。
        for (const row of rows) {
          chat.setStreaming(row.id, row.streaming === '1');
        }
      })
      .catch(() => {});
  }, [chat.setStreaming, queryClient]);
  useEffect(() => {
    // 后台 GC / pack 会改 sessions 表但不会主动通知前端。60s 兜底刷新，
    // 接受 GC 30 天老 session 滞后 ≤ 1 分钟；visibilitychange 切回前台
    // 时立即刷一次并重启 timer，避免后台空转。
    let timer: ReturnType<typeof setInterval> | null = setInterval(refreshSessions, 60_000);
    const onVis = () => {
      if (document.visibilityState === 'visible') {
        if (timer === null) {
          timer = setInterval(refreshSessions, 60_000);
        }
        refreshSessions();
      } else {
        if (timer !== null) {
          clearInterval(timer);
          timer = null;
        }
      }
    };
    document.addEventListener('visibilitychange', onVis);
    return () => {
      if (timer !== null) clearInterval(timer);
      document.removeEventListener('visibilitychange', onVis);
    };
  }, [refreshSessions]);

  // === 跨域 handlers ===
  // 加载 session 消息导航索引（user 消息 raw 序号列表）。
  // 打开 session 与 seq 整批刷新时调用；失败静默降级为空（导航控件隐藏）。
  const loadNav = useCallback((sid: string) => {
    getSessionNav(sid)
      .then((nav) => {
        navPositionsRef.current = nav.positions;
        setNavPositions(nav.positions);
        setNavEntries(nav.entries ?? []);
      })
      .catch(() => {
        navPositionsRef.current = [];
        setNavPositions([]);
        setNavEntries([]);
      });
  }, []);
  // msg-committed 的 seq 与本地窗口不连续（如 Replace 压缩重排、会话重建）时，
  // 退化为整批刷新：重拉末页历史 + 导航索引。
  const reloadSession = (sid: string) => {
    const gen = (historyGenRef.current[sid] ?? 0) + 1;
    historyGenRef.current[sid] = gen;
    getSessionHistory(sid, { tail: HISTORY_PAGE_SIZE })
      .then((page) => {
        if (historyGenRef.current[sid] !== gen) return;
        paginationRef.current[sid] = { cursor: page.cursor, hasMore: page.has_more };
        setHistoryHasMore((prev) => ({ ...prev, [sid]: page.has_more }));
        const lastHm = page.messages[page.messages.length - 1];
        chat.loadHistory(
          sid,
          page.messages.map((hm) => toMessage(hm, sid)),
          lastHm?.active,
        );
      })
      .catch(() => {});
    loadNav(sid);
  };

  const handleSessionSelect = (session: Session) => {
    setCurrentSession(session);
    // 立即清空上一 session 的 navPositions，避免短暂显示旧 total；下面 loadNav(sid) 异步返回后再覆盖。
    navPositionsRef.current = [];
    setNavPositions([]);
    setNavEntries([]);
    // 切 session 自动关掉 sidebar 上的"…"菜单（无论是切到别的 session 还是重新点当前 session）。
    userMenu.setOpenMenuId(null);
    // 立即清掉本地 unread
    setSessions((prev) => prev.map((s) => (s.id === session.id ? { ...s, unread: 0 } : s)));
    if (sidebar.isMobile) sidebar.setSidebarOpen(false);
    drawer.loadSessionPaths(session.id);
    // 首屏只取末尾一页（tail），向上滚动接近顶部时再按 cursor 加载更早
    // 串行化：HTTP 拿到 active 消息后先创建 handler 设 lastSeq，再发 watch 带 from_seq，
    // 这样 watch replay 的 chunk 才不会与 handler 已累积的 segments 重复 append。
    // 关键：wsSend watch 必须无条件发送（.finally）。HTTP 失败时若不发 watch，
    // session 永远不被订阅，后续 live chunk 全部静默丢失；此时 from_seq=0 全量回放，
    // handler 未创建也无 segments，行为正确。
    const sid = session.id;
    // 与历史加载并行拉导航索引
    loadNav(sid);
    // 请求代次守卫：同一 sid 的连续 select 会产生并发 tail 请求，响应到达顺序不保证。
    // 早期快照（工具执行间隙会报告"无正在流式的消息"）若晚于晚期快照落地，会整批覆盖掉
    // 正在流式的气泡。只允许最新一次请求落地。
    const gen = (historyGenRef.current[sid] ?? 0) + 1;
    historyGenRef.current[sid] = gen;
    getSessionHistory(sid, { tail: HISTORY_PAGE_SIZE })
      .then((page) => {
        if (historyGenRef.current[sid] !== gen) {
          return;
        }
        paginationRef.current[sid] = { cursor: page.cursor, hasMore: page.has_more };
        setHistoryHasMore((prev) => ({ ...prev, [sid]: page.has_more }));
        const lastHm = page.messages[page.messages.length - 1];
        chat.loadHistory(
          sid,
          page.messages.map((hm) => toMessage(hm, sid)),
          lastHm?.active,
          session.lastModel ?? null,
        );
      })
      .catch(() => {
        showToast('加载历史失败', 'error');
      })
      .finally(() => {
        // 过期请求不发 watch：最新那次自己会发。
        if (historyGenRef.current[sid] !== gen) return;
        if (wsStatus === 'connected') {
          wsSend({
            type: 'watch',
            session_id: sid,
            data: { from_seq: chat.getLastSeq(sid) },
          });
        }
      });
  };

  // 打开指定会话（包括侧栏不显示的定时任务执行会话）：拉一份元信息构造 Session 后
  // 复用 handleSessionSelect 的全套切换逻辑（历史/导航/watch/抽屉）。
  // 入口仅来自 task 详情页，普通会话仍走侧栏。
  const handleOpenSessionById = (sid: string) => {
    getSessionMeta(sid)
      .then((row) => handleSessionSelect(toSession(row)))
      .catch(() => showToast('执行会话不存在或已被清理', 'error'));
  };

  // 按显式 before 加载更早一页并 prepend（滑动窗口 + 消息导航跳转共用）。
  // 防重入：同一 sid 同时只允许一个 in-flight 请求。
  const loadBefore = useCallback(
    (sid: string, before: number) => {
      if (loadingOlderRef.current[sid]) return;
      loadingOlderRef.current[sid] = true;
      setLoadingOlder((prev) => ({ ...prev, [sid]: true }));
      getSessionHistory(sid, { before })
        .then((page) => {
          paginationRef.current[sid] = { cursor: page.cursor, hasMore: page.has_more };
          setHistoryHasMore((prev) => ({ ...prev, [sid]: page.has_more }));
          if (page.messages.length > 0) {
            chat.prependHistory(page.messages.map((hm) => toMessage(hm, sid)));
          }
        })
        .catch(() => {
          showToast('加载更早消息失败', 'error');
        })
        .finally(() => {
          loadingOlderRef.current[sid] = false;
          setLoadingOlder((prev) => ({ ...prev, [sid]: false }));
        });
    },
    [chat],
  );

  // 向上滚动接近顶部 / 点击"加载更早"：按 cursor 请求更早一页并 prepend。
  const loadOlder = useCallback(
    (sid: string) => {
      const p = paginationRef.current[sid];
      if (!p?.hasMore) return;
      loadBefore(sid, p.cursor);
    },
    [loadBefore],
  );

  const handleNewSession = () => {
    setCurrentSession(null);
    chat.resetModelToDefault();
    // 回到"新会话"页时拉取通知：level-2 自动上 banner（activeTabId 未变，useEffect 不会触发）
    pullAndShowBanner();
    // 清空 navPositions：回退到"无 session"页面时不显示任何 session 的导航
    navPositionsRef.current = [];
    setNavPositions([]);
    setNavEntries([]);
    userMenu.setOpenMenuId(null);
    if (sidebar.isMobile) sidebar.setSidebarOpen(false);
  };

  /**
   * 菜单项"开新会话"：以源 session 为模板克隆（服务端复制 home 与额外授权，并剔除固定条目），
   * 在源 session 的项目下得到新空会话并切入；错误时回滚删除半成品 session。
   */
  const handleNewSessionInProj = async (source: Session) => {
    if (!source.proj) return; // 防御：菜单层已按 projName 过滤
    // 清空上一会话的导航索引，避免带到新空会话。
    navPositionsRef.current = [];
    setNavPositions([]);
    setNavEntries([]);

    let newId: string | null = null;
    try {
      const created = await cloneSession(source.id);
      newId = created.id;
      if (!newId) throw new Error('创建会话失败');
      const newSession: Session = {
        id: newId,
        title: created.title || '会话',
        unread: 0,
        streaming: false,
        messages: [],
        files: { dirs: [] },
        proj: source.proj,
        updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
        timestamp: Date.now(),
      };
      setCurrentSession(newSession);
      chat.resetModelToDefault();
      pullAndShowBanner();
      setSessions((prev) => {
        const base = dropRemoved(prev, created.removed);
        if (base.some((s) => s.id === newId)) return base;
        return [newSession, ...base];
      });
      drawer.setSelectedLoc(null);
      drawer.loadSessionPaths(newId);
      // 本地 proj 来自源会话，后端复制的 home 可能已规范化：拉一次列表用权威值收敛
      refreshSessions();
      if (wsStatus === 'connected') {
        wsSend({ type: 'watch', session_id: newId });
      }
      userMenu.setOpenMenuId(null);
      if (sidebar.isMobile) sidebar.setSidebarOpen(false);
    } catch (err: any) {
      showToast(err?.mesg || '创建会话失败', 'error');
      if (newId) {
        deleteSession(newId).catch(() => {});
        setSessions((prev) => prev.filter((s) => s.id !== newId));
      }
    }
  };
  /**
   * 欢迎页"近期项目"chip：克隆参照 session（后端复制全部路径授权）得到新会话并切入。
   * 失败时回滚删除半成品 session。
   */
  const handleOpenProject = async (sid: string) => {
    navPositionsRef.current = [];
    setNavPositions([]);
    setNavEntries([]);
    let newId: string | null = null;
    try {
      const created = await cloneSession(sid);
      newId = created.id;
      if (!newId) throw new Error('创建会话失败');
      const newSession: Session = {
        id: newId,
        title: created.title || '会话',
        unread: 0,
        streaming: false,
        messages: [],
        files: { dirs: [] },
        updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
        timestamp: Date.now(),
      };
      setCurrentSession(newSession);
      chat.resetModelToDefault();
      pullAndShowBanner();
      setSessions((prev) => {
        const base = dropRemoved(prev, created.removed);
        if (base.some((s) => s.id === newId)) return base;
        return [newSession, ...base];
      });
      drawer.setSelectedLoc(null);
      drawer.loadSessionPaths(newId);
      // 克隆出的 proj 在服务端（可能被升级到 git 根）：拉一次列表，让上下文行/侧栏即时显示
      refreshSessions();
      if (wsStatus === 'connected') {
        wsSend({ type: 'watch', session_id: newId });
      }
      if (sidebar.isMobile) sidebar.setSidebarOpen(false);
    } catch (err: any) {
      showToast(err?.mesg || '创建会话失败', 'error');
      if (newId) {
        deleteSession(newId).catch(() => {});
        setSessions((prev) => prev.filter((s) => s.id !== newId));
      }
    }
  };
  const handleDeleteSessionById = (id: string) => {
    const target = sessions.find((s) => s.id === id);
    if (!target) return;
    setPendingDelete({ id: target.id, title: target.title });
    userMenu.setOpenMenuId(null);
  };

  const confirmDeleteSession = async () => {
    if (!pendingDelete) return;
    const id = pendingDelete.id;
    setPendingDelete(null);
    // 若该 session 仍在 streaming（菜单上还会显示"停止"），先发 cancel 再删，
    // 与 sidebar 的"停止"按钮走同一乐观清路径，避免 handler 残留。
    if (chat.streamingSessions.has(id)) {
      chat.setStreaming(id, false);
      wsSend({ type: 'cancel', session_id: id });
    }
    try {
      await deleteSession(id);
      setSessions((prev) => prev.filter((s) => s.id !== id));
      if (currentSession?.id === id) {
        // 删除当前正在查看的 session 时回到“新会话”界面，并清理消息与 tab 标题
        setCurrentSession(null);
        chat.resetModelToDefault();
        chat.clearMessages(id);
      }
      chat.unregisterHandler(id);
    } catch (err: any) {
      showToast(err.mesg || '删除失败', 'error');
    }
  };

  // 停止后台活跃 session 的生成：从 sidebar 的 "…" 菜单触发。
  // 与 useChatStream.handleStop 同样需要乐观清 streamingSessions，
  // 避免 chat-finished meta 到达前用户重发被静默丢弃。
  // 与 handleStop 的区别：可以停止任意 session，不限于 currentSession。
  const handleRenameSessionById = (id: string, currentTitle: string) => {
    setPendingRename({ id, title: currentTitle });
    setRenameValue(currentTitle);
    userMenu.setOpenMenuId(null);
  };

  const handleShowTokenUsage = (id: string, title: string) => {
    setPendingTokenUsage({ id, title });
    userMenu.setOpenMenuId(null);
  };

  const handleTogglePinSession = async (id: string) => {
    try {
      const { pinned } = await pinSession(id);
      const nextPinned = pinned === '1';
      setSessions((prev) => prev.map((s) => (s.id === id ? { ...s, pinned: nextPinned } : s)));
      if (currentSession?.id === id) {
        setCurrentSession((cur) => (cur ? { ...cur, pinned: nextPinned } : cur));
      }
    } catch (err: any) {
      showToast(err?.mesg || '置顶失败', 'error');
    }
  };

  const confirmRenameSession = async () => {
    if (!pendingRename) return;
    const id = pendingRename.id;
    const title = renameValue.trim();
    if (!title) {
      showToast('标题不能为空', 'error');
      return;
    }
    try {
      await renameSession(id, title);
      setSessions((prev) =>
        prev.map((s) =>
          s.id === id
            ? {
                ...s,
                title,
                updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
                timestamp: Date.now(),
              }
            : s,
        ),
      );
      if (currentSession?.id === id) {
        setCurrentSession((cur) => (cur ? { ...cur, title } : cur));
      }
      setPendingRename(null);
    } catch (err: any) {
      showToast(err.mesg || '重命名失败', 'error');
    }
  };

  const handleStopSession = useCallback(
    (id: string) => {
      chat.setStreaming(id, false);
      wsSend({ type: 'cancel', session_id: id });
      userMenu.setOpenMenuId(null);
    },
    [chat.setStreaming, wsSend, userMenu.setOpenMenuId],
  );

  const closeTab = (id: string) => {
    setTabs((prev) => {
      const next = prev.filter((t) => t.id !== id);
      if (activeTabId === id) setActiveTabId(next[0]?.id || 'chat');
      return next;
    });
  };

  // 打开/切换到 file tab：同 tab.id 存在则切换过去；否则关掉所有非 chat tab
  // （只允许一个 file tab），再插入新 tab。
  // tab 内部的 mode（preview / diff）由 fileTabModes 单独管理，不在这里处理。
  const openPathTab = useCallback((pid: number, relpath: string) => {
    const title = relpath.split('/').filter(Boolean).pop() || '(root)';
    const id = `file:${pid}:${relpath}`;
    setTabs((prev) => {
      // 关掉所有非 chat 的旧 tab；id 重复时只是切回去
      const withoutOld = prev.filter((t) => t.type === 'chat');
      if (withoutOld.some((t) => t.id === id)) return withoutOld;
      const tab: Tab = { id, type: 'file', title, pid, relpath };
      return [...withoutOld, tab];
    });
    setActiveTabId(id);
  }, []);

  // 打开/切换到任务详情 tab：同 file tab 一样只允许一个非 chat tab。
  // 深度链接（/chat?task=<id>）与任务列表入口都走这里，只依赖 task_id 与标题。
  const openTaskTabById = useCallback((taskId: string, title: string) => {
    const id = `task:${taskId}`;
    setTabs((prev) => {
      const withoutOld = prev.filter((x) => x.type === 'chat');
      if (withoutOld.some((x) => x.id === id)) return withoutOld;
      return [...withoutOld, { id, type: 'task', title, taskId }];
    });
    setActiveTabId(id);
  }, []);

  const openTaskTab = useCallback(
    (t: TaskSummary) => openTaskTabById(t.task_id, t.title),
    [openTaskTabById],
  );

  // 深度链接：/chat?task=<task_id> 直接打开该任务详情 tab（定时任务列表「点行进详情」走这条）。
  // 参数读取后立即从地址栏摘掉，避免刷新/回退时重复打开；任务已被清理则提示后留在当前页。
  // 声明在 tabs 重置 effect 之后，保证挂载时先建 chat tab 再追加 task tab。
  const deepLinkTaskRef = useRef(false);
  useEffect(() => {
    if (deepLinkTaskRef.current) return;
    deepLinkTaskRef.current = true;
    const params = new URLSearchParams(window.location.search);
    const taskId = params.get('task');
    if (!taskId) return;
    params.delete('task');
    const qs = params.toString();
    window.history.replaceState(null, '', `${window.location.pathname}${qs ? `?${qs}` : ''}`);
    getTaskDetail(taskId)
      .then((r) => openTaskTabById(taskId, r.task.title))
      .catch(() => showToast('任务不存在或已被清理', 'error'));
  }, [openTaskTabById]);

  // 打开文件 tab，并根据文件的 git_status 决定 file tab 内的默认 view。
  // 智能默认规则：
  //   - 'staged' / 'unstaged' → 默认进对应 diff 视图（抽屉里点击即看 diff，无需"..."按钮）
  //   - 其他（含 undefined / 'untracked'） → 默认进文件预览（preview）
  // 若该 file tab 已经打开过，则保留用户上次的 mode，避免来回切换丢失上下文。
  const openFilePreview = useCallback(
    (pid: number, relpath: string, gitStatus?: 'unstaged' | 'staged' | 'untracked') => {
      openPathTab(pid, relpath);
      const id = `file:${pid}:${relpath}`;
      setFileTabModes((m) => {
        if (m[id]) return m; // 已存在的 tab 保留用户当前 mode
        let initial: { mode: 'preview' | 'diff'; staged: boolean };
        if (gitStatus === 'staged') initial = { mode: 'diff', staged: true };
        else if (gitStatus === 'unstaged') initial = { mode: 'diff', staged: false };
        else initial = { mode: 'preview', staged: false };
        return { ...m, [id]: initial };
      });
    },
    [openPathTab],
  );

  // 欢迎页 picker 预创建的 session：picker 取消（未选目录）时删除并退回欢迎页
  const welcomePickerSidRef = useRef<string | null>(null);
  const welcomePickerPickedRef = useRef(false);

  // picker 关闭：非欢迎页流程只收起弹窗；欢迎页流程若未选中目录，清理预创建的空 session
  const handlePickerClose = () => {
    drawer.setPickerOpen(false);
    const sid = welcomePickerSidRef.current;
    if (!sid) return;
    welcomePickerSidRef.current = null;
    if (welcomePickerPickedRef.current) {
      welcomePickerPickedRef.current = false;
      return;
    }
    deleteSession(sid).catch(() => {});
    setSessions((prev) => prev.filter((s) => s.id !== sid));
    setCurrentSession(null);
    chat.resetModelToDefault();
    chat.clearMessages(sid);
    chat.unregisterHandler(sid);
  };

  // === 添加目录授权：无 session 时先创建 ===
  const handleAddDirWithSession = useCallback(async () => {
    if (currentSession) {
      drawer.handleAddDir();
      return;
    }
    try {
      const { id, removed, home } = await createSession();
      if (!id) throw new Error('创建会话失败');
      const newSession: Session = {
        id,
        title: '新会话',
        unread: 0,
        streaming: false,
        messages: [],
        files: { dirs: [] },
        // 创建响应已带 project home：侧栏 proj 与抽屉 workdir 同帧出现
        proj: home || '',
        updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
        timestamp: Date.now(),
      };
      setCurrentSession(newSession);
      chat.resetModelToDefault();
      pullAndShowBanner();
      setSessions((prev) => {
        const base = dropRemoved(prev, removed);
        if (base.some((s) => s.id === id)) return base;
        return [newSession, ...base];
      });
      drawer.setSelectedLoc(null);
      drawer.loadSessionPaths(id);
      // 直接打开 picker（不等 currentSessionId 传播到 hook）
      drawer.setPickerMode('browse');
      drawer.setPickerInitialPid(0);
      drawer.setPickerOpen(true);
      welcomePickerSidRef.current = id;
      welcomePickerPickedRef.current = false;
    } catch (err: any) {
      showToast(err?.mesg || '准备会话失败', 'error');
    }
  }, [chat.resetModelToDefault, currentSession, drawer]);

  // 欢迎页上传文件：无 session 时自动创建并切入，返回新 sid（失败返回 null）。
  // 与 handleAddDirWithSession 的区别：不打开目录 picker，直接得到可用会话。
  const handleEnsureSession = useCallback(async (): Promise<string | null> => {
    if (currentSession) return currentSession.id;
    try {
      const { id, removed, home } = await createSession();
      if (!id) throw new Error('创建会话失败');
      const newSession: Session = {
        id,
        title: '新会话',
        unread: 0,
        streaming: false,
        messages: [],
        files: { dirs: [] },
        // 创建响应已带 project home：侧栏 proj 与抽屉 workdir 同帧出现
        proj: home || '',
        updatedAt: formatMessageTime(Math.floor(Date.now() / 1000)),
        timestamp: Date.now(),
      };
      setCurrentSession(newSession);
      chat.resetModelToDefault();
      pullAndShowBanner();
      setSessions((prev) => {
        const base = dropRemoved(prev, removed);
        if (base.some((x) => x.id === id)) return base;
        return [newSession, ...base];
      });
      drawer.setSelectedLoc(null);
      drawer.loadSessionPaths(id);
      if (wsStatus === 'connected') {
        wsSend({ type: 'watch', session_id: id });
      }
      return id;
    } catch (err: any) {
      showToast(err?.mesg || '创建会话失败', 'error');
      return null;
    }
  }, [chat.resetModelToDefault, currentSession, drawer, wsStatus, wsSend]);

  // 抽屉「…」菜单：设为项目目录（后端原子换绑 is_home）
  const handleSetHome = useCallback(
    async (path: string) => {
      if (!currentSession) return;
      try {
        await setSessionHome(currentSession.id, path);
        showToast('已设为项目目录', 'success');
        drawer.loadSessionPaths(currentSession.id);
        // proj 换绑在后端完成（可能升级到 git 根）：拉一次列表让上下文行/侧栏即时拿到权威值
        refreshSessions();
      } catch (err: any) {
        showToast(err?.mesg || '设置项目目录失败', 'error');
      }
    },
    [currentSession, drawer.loadSessionPaths, refreshSessions],
  );

  // === 抽屉 UI 内容 ===
  const drawerContent = (
    <FileDrawerContent
      refreshSignal={drawer.refreshSignal}
      sid={drawer.drawerSid}
      topDirs={drawer.drawerTopDirs}
      loc={drawer.selectedLoc}
      error={drawer.drawerError}
      onDrillIn={drawer.handleDrillIn}
      onGoUp={drawer.handleGoUp}
      onAddDir={handleAddDirWithSession}
      onRemoveDir={drawer.handleRemoveDir}
      onSetHome={handleSetHome}
      onToggleWritable={drawer.handleToggleWritable}
      pendingWritablePid={drawer.pendingWritablePid}
      onOpenFile={openFilePreview}
    />
  );

  // 当前 session 的消息（渲染用）
  const visibleMessages: Message[] = currentSession
    ? chat.chatMessages.filter((m) => m.sessionId === currentSession.id)
    : [];

  // === useClickOutside：菜单关闭 ===
  useClickOutside(
    null,
    () => userMenu.setOpenMenuId(null),
    !!userMenu.openMenuId,
    '[data-session-menu]',
  );
  useClickOutside(
    userMenu.userMenuRef,
    () => userMenu.setUserMenuOpen(false),
    userMenu.userMenuOpen,
  );
  useClickOutside(
    sidebar.sidebarRef,
    (e) => {
      if ((e.target as HTMLElement).closest('.chat-area')) sidebar.setSidebarOpen(false);
    },
    sidebar.isMobile && sidebar.sidebarOpen,
  );

  return (
    <>
      <div className="flex h-dvh overflow-hidden">
        <SessionSidebar
          sessions={sessions}
          currentSession={currentSession}
          user={userMenu.user}
          workDir={userMenu.workDir}
          isMobile={sidebar.isMobile}
          gatewayUrl={gatewayUrl}
          gwHost={gwHost}
          wsStatus={wsStatus}
          streamingIds={chat.streamingSessions}
          sidebarOpen={sidebar.sidebarOpen}
          sidebarWidth={sidebar.sidebarWidth}
          openMenuId={userMenu.openMenuId}
          userMenuOpen={userMenu.userMenuOpen}
          sidebarRef={sidebar.sidebarRef}
          userMenuRef={userMenu.userMenuRef}
          onCloseSidebar={() => sidebar.setSidebarOpen(false)}
          onNewSession={handleNewSession}
          onNewSessionInProj={handleNewSessionInProj}
          onSessionSelect={handleSessionSelect}
          onDeleteSession={handleDeleteSessionById}
          onTogglePinSession={handleTogglePinSession}
          onRenameSession={handleRenameSessionById}
          onStopSession={handleStopSession}
          onShowTokenUsage={handleShowTokenUsage}
          onToggleMenu={userMenu.setOpenMenuId}
          onToggleUserMenu={userMenu.setUserMenuOpen}
          onLogout={userMenu.handleLogout}
        />
        <ConfirmDialog
          open={!!pendingDelete}
          title="删除会话"
          message={pendingDelete ? `确定删除会话 "${pendingDelete.title}" 吗？` : ''}
          confirmText="删除"
          destructive
          onConfirm={confirmDeleteSession}
          onCancel={() => setPendingDelete(null)}
        />
        <TokenUsageDialog
          open={!!pendingTokenUsage}
          sessionId={pendingTokenUsage?.id ?? ''}
          sessionTitle={pendingTokenUsage?.title}
          onClose={() => setPendingTokenUsage(null)}
        />
        {pendingRename && (
          <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
            <div className="bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-xl shadow-xl max-w-sm w-full p-5 space-y-4">
              <h3 className="text-base font-semibold text-neutral-900 dark:text-neutral-100">
                重命名会话
              </h3>
              <input
                type="text"
                autoComplete="off"
                value={renameValue}
                onChange={(e) => setRenameValue(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') confirmRenameSession();
                  if (e.key === 'Escape') setPendingRename(null);
                }}
                className={`w-full ${CONTROL_H} px-3 rounded-md border border-neutral-300 dark:border-neutral-600 bg-white dark:bg-neutral-900 text-neutral-900 dark:text-neutral-100 text-sm focus:outline-none focus:ring-2 focus:ring-primary`}
                placeholder="输入新标题"
              />
              <div className="flex justify-end gap-2">
                <Button variant="outline" size="sm" onClick={() => setPendingRename(null)}>
                  取消
                </Button>
                <Button size="sm" onClick={confirmRenameSession}>
                  确定
                </Button>
              </div>
            </div>
          </div>
        )}
        {!sidebar.isMobile && sidebar.sidebarOpen && (
          <div
            className={`${RESIZE_HANDLE_CLASS} select-none ${sidebar.isResizing ? 'bg-primary' : ''}`}
            onMouseDown={sidebar.startResize}
          />
        )}
        <div className="flex-1 flex flex-col bg-neutral-200 dark:bg-neutral-800 chat-area min-w-0 relative">
          <ChatHeader
            tabs={tabs}
            activeTabId={activeTabId}
            drawerOpen={drawer.drawerOpen}
            hasDrawerEntries={drawer.drawerTopDirs.length > 0}
            onToggleSidebar={sidebar.toggleSidebar}
            onSelectTab={setActiveTabId}
            onCloseTab={closeTab}
            onToggleDrawer={drawer.toggleDrawer}
            sessionId={currentSession?.id}
            onOpenTask={openTaskTab}
            isMobile={sidebar.isMobile}
            hideDrawerButton={!currentSession}
          />
          <div className="bg-white dark:bg-neutral-900 px-4 pt-3">
            <NotificationTopBanner />
          </div>

          <MessageArea
            tabs={tabs}
            activeTabId={activeTabId}
            messages={visibleMessages}
            streaming={chat.isCurrentStreaming}
            lastOutputAt={chat.lastOutputAt}
            connected={wsStatus === 'connected'}
            sessionKey={currentSession?.id ?? 'new'}
            availableModels={activeModels}
            currentSid={currentSession?.id}
            proj={currentSession?.proj}
            authorizedDirs={drawer.drawerTopDirs.filter((d) => d.role === '').length}
            onOpenDrawer={drawer.toggleDrawer}
            onOpenSession={handleOpenSessionById}
            fileTabModes={fileTabModes}
            onSetFileTabMode={(id, mode, staged) =>
              setFileTabModes((m) => ({ ...m, [id]: { mode, staged } }))
            }
            onSend={(text, drawerItems, imageDataUrls, _overrideModel, params) => {
              // overrideModel 不传：doSend 内部统一走 currentModel（用户当下选中的）。
              // 用户手势中请求桌面通知授权（仅首次会弹窗）
              tabNotify.requestPermission();
              chat.handleSend(text, drawerItems, imageDataUrls, undefined, params);
            }}
            selectedModel={chat.currentModel}
            onSelectModel={(model) => chat.selectModel(model)}
            onStop={chat.handleStop}
            onRevoke={chat.handleRevoke}
            onContinue={chat.handleContinue}
            onRetryNow={chat.handleRetryNow}
            revokeText={chat.revokeSignal?.text ?? null}
            pendingInterrupts={
              currentSession?.id
                ? chat.pendingInterrupts
                    .filter((x) => x.sid === currentSession.id)
                    .map((x) => ({ id: x.id, text: x.text }))
                : []
            }
            onRemoveInterrupt={chat.removePendingInterrupt}
            onUploadSuccess={handleUploadSuccess}
            onPickProjectDir={currentSession ? undefined : handleAddDirWithSession}
            onEnsureSession={handleEnsureSession}
            onSendToSession={(sid, text, refs, urls, params) =>
              chat.sendTo(sid, text, refs, urls, null, params)
            }
            hasMoreOlder={historyHasMore[currentSession?.id ?? ''] ?? false}
            loadingOlder={loadingOlder[currentSession?.id ?? ''] ?? false}
            onOpenProject={currentSession ? undefined : handleOpenProject}
            onLoadOlder={loadOlder}
            navPositions={navPositions}
            navEntries={navEntries}
            onLoadBefore={loadBefore}
          />

          {/* LLM 未配置遮罩：缺 active 供应商/模型时显示，按钮跳到服务管理。 */}
          {userMenu.llmStatus && userMenu.llmStatus.status !== 0 && (
            <div className="absolute inset-0 bg-white/70 dark:bg-neutral-900/70 backdrop-blur-sm z-10 flex items-center justify-center p-4 select-none">
              <div className="bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-2xl shadow-xl max-w-md w-full p-6 sm:p-8">
                <div className="text-center">
                  <div className="mx-auto w-12 h-12 rounded-full bg-amber-100 dark:bg-amber-900/40 flex items-center justify-center mb-4">
                    <svg
                      className="w-6 h-6 text-amber-600 dark:text-amber-400"
                      fill="none"
                      viewBox="0 0 24 24"
                      stroke="currentColor"
                      strokeWidth="2"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        d="M12 9v2m0 4h.01M5 19h14a2 2 0 001.84-2.75L13.74 4a2 2 0 00-3.48 0L3.16 16.25A2 2 0 005 19z"
                      />
                    </svg>
                  </div>
                  <h2 className="text-lg sm:text-xl font-semibold mb-6 text-neutral-900 dark:text-neutral-50">
                    尚未配置 LLM
                  </h2>
                </div>
                <ol className="text-sm space-y-3 mb-6">
                  {READY_STEPS.map((step, i) => (
                    <li key={step.tab} className="flex items-center justify-center gap-2">
                      <span className="flex-shrink-0 w-5 h-5 rounded-full text-xs font-medium flex items-center justify-center bg-amber-100 dark:bg-amber-900/40 text-amber-700 dark:text-amber-300">
                        {i + 1}
                      </span>
                      <span className="text-neutral-700 dark:text-neutral-300">{step.title}</span>
                    </li>
                  ))}
                </ol>
                {userMenu.user?.admin === '1' ? (
                  <Button
                    onClick={() => {
                      window.location.href = `/settings?tab=${READY_STEPS[0].tab}`;
                    }}
                    className="w-full"
                  >
                    前往设置
                  </Button>
                ) : (
                  <p className="text-sm text-center text-neutral-500 dark:text-neutral-400">
                    请联系管理员完成 LLM 配置。
                  </p>
                )}
              </div>
            </div>
          )}
        </div>
        {!sidebar.isMobile && (
          <>
            {drawer.drawerOpen && (
              <div
                className={`${RESIZE_HANDLE_CLASS} select-none ${drawer.isDrawerResizing ? 'bg-primary' : ''}`}
                onMouseDown={drawer.startDrawerResize}
              />
            )}
            <div
              className={`flex-shrink-0 select-none overflow-hidden transition-[width] duration-300 ease-in-out border-l border-neutral-200 dark:border-neutral-800 ${
                drawer.drawerOpen ? '' : 'w-0 border-l-0'
              }`}
              style={{ width: drawer.drawerOpen ? drawer.drawerWidth : 0 }}
            >
              <div
                className="bg-white dark:bg-neutral-900 flex flex-col h-full"
                style={{ width: drawer.drawerWidth }}
              >
                {drawerContent}
              </div>
            </div>
          </>
        )}
        {sidebar.isMobile && (
          <>
            <div
              className={`fixed inset-0 bg-black/30 z-30 select-none transition-opacity duration-300 ${
                drawer.drawerOpen ? 'opacity-100' : 'opacity-0 pointer-events-none'
              }`}
              onClick={() => drawer.setDrawerOpen(false)}
            />
            <div
              className={`fixed left-0 right-0 max-h-[75vh] select-none bg-white dark:bg-neutral-900 border-t border-neutral-200 dark:border-neutral-800 shadow-[0_-4px_20px_rgba(0,0,0,0.15)] z-40 flex flex-col transition-[bottom] duration-300 ease-in-out rounded-t-sm ${
                drawer.drawerOpen ? 'bottom-0' : '-bottom-full'
              }`}
            >
              <div className="w-full flex justify-center pt-2 pb-1">
                <div className="w-10 h-1 rounded-full bg-neutral-300 dark:bg-neutral-600" />
              </div>
              {drawerContent}
            </div>
          </>
        )}
      </div>
      <DirPickerDialog
        open={drawer.pickerOpen}
        sid={currentSession?.id ?? ''}
        mode={drawer.pickerMode}
        initialPid={drawer.pickerInitialPid}
        onClose={handlePickerClose}
        onPick={
          drawer.pickerMode === 'browse'
            ? async (picked) => {
                welcomePickerPickedRef.current = true;
                await drawer.handlePickDir(picked);
                // 目录落库后 is_home 已定（后端可能升级到 git 根），刷新列表让项目名/上下文行即时可用
                refreshSessions();
              }
            : undefined
        }
      />
    </>
  );
}

import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  BoxArrowRightIcon,
  DoorOpenIcon,
  GlobeIcon,
  Logo,
  PaperPlaneIcon,
  PersonIcon,
  PlusCircleIcon,
  RobotIcon,
  ThreeDotsIcon,
  UserListIcon,
} from '@/components/icons';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import {
  type ChatApiError,
  type ChatChannel,
  type ChatMe,
  type ChatMember,
  type ChatMessage,
  type ChatWaitEvent,
  chatCreateChannel,
  chatLeaveChannel,
  chatListChannels,
  chatListMembers,
  chatListMessages,
  chatMe,
  chatPostMessage,
  chatRegister,
  chatSearchParticipants,
  chatWait,
} from '@/lib/api';
import { RESIZE_HANDLE_CLASS } from '@/lib/layout';
import { dateGroupKey } from '@/pages/agent/chat/types';
import { useSidebarResize } from '@/pages/agent/chat/use-sidebar-resize';

// 已读水位线只在客户端 localStorage：键 = 参与者 UUID + 频道 ID，值 = 最后读到的 seq。
const WM_PREFIX = 'bty-chat-wm';

function wmKey(participant: string, channel: string): string {
  return `${WM_PREFIX}:${participant}:${channel}`;
}

function getWatermark(participant: string, channel: string): number {
  try {
    const v = localStorage.getItem(wmKey(participant, channel));
    return v ? Number(v) || 0 : 0;
  } catch {
    return 0;
  }
}

// 水位线只前进不回退。
function advanceWatermark(participant: string, channel: string, seq: number): void {
  try {
    if (seq > getWatermark(participant, channel)) {
      localStorage.setItem(wmKey(participant, channel), String(seq));
    }
  } catch {
    // localStorage 不可用时忽略
  }
}

// 客户端生成 uuidv4；crypto.randomUUID 不可用时退回手工构造。
function newUUID(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

function isChat401(err: unknown): err is ChatApiError {
  return !!err && typeof err === 'object' && (err as ChatApiError).code === 401;
}

function isAbort(err: unknown): boolean {
  return !!err && typeof err === 'object' && (err as { name?: string }).name === 'AbortError';
}

// 把 unix 秒格式化成侧栏时间：今天显示 HH:MM，昨天显示"昨天"，更早显示日期。
function formatLastTime(unixSec: number): string {
  if (!unixSec) return '';
  const d = new Date(unixSec * 1000);
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  if (sameDay) {
    return d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' });
  }
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  const isYesterday =
    d.getFullYear() === y.getFullYear() &&
    d.getMonth() === y.getMonth() &&
    d.getDate() === y.getDate();
  if (isYesterday) return '昨天';
  return `${d.getMonth() + 1}/${d.getDate()}`;
}

function formatMessageTime(unixSec: number): string {
  if (!unixSec) return '';
  return new Date(unixSec * 1000).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
  });
}

// 乐观气泡：seq=0 表示尚未落库，按 uuid 与真实消息对账。
interface OptimisticMessage extends ChatMessage {
  pending: true;
}

// 按 uuid 去重合并，保持 seq 升序（乐观气泡 seq=0 不参与排序）。
function mergeMessages(prev: ChatMessage[], incoming: ChatMessage[]): ChatMessage[] {
  const byUuid = new Map<string, ChatMessage>();
  for (const m of prev) byUuid.set(m.uuid, m);
  for (const m of incoming) byUuid.set(m.uuid, m);
  return Array.from(byUuid.values()).sort((a, b) => a.seq - b.seq);
}

// 成员头像配色：按身份分四类（自己 / 人 / 内部 agent / 外部 agent），不再按昵称哈希。
type AvatarKind = 'self' | 'human' | 'internal-agent' | 'external-agent';

const AVATAR_KIND_CLASS: Record<AvatarKind, string> = {
  self: 'bg-teal-600 dark:bg-teal-500',
  human: 'bg-blue-600 dark:bg-blue-500',
  'internal-agent': 'bg-amber-600 dark:bg-amber-500',
  'external-agent': 'bg-violet-600 dark:bg-violet-500',
};

// 由成员身份推导头像类别：自己优先，其次人 / 内部 agent / 外部 agent。
function avatarKind(
  uuid: string,
  isAgent: boolean,
  external: boolean,
  meUuid?: string,
): AvatarKind {
  if (uuid === meUuid) return 'self';
  if (!isAgent) return 'human';
  return external ? 'external-agent' : 'internal-agent';
}

function Avatar({
  name,
  size = 28,
  kind,
  className = '',
}: {
  name: string;
  size?: number;
  kind: AvatarKind;
  className?: string;
}) {
  return (
    <span
      className={`flex items-center justify-center rounded-full font-semibold text-white shrink-0 ${AVATAR_KIND_CLASS[kind]} ${className}`}
      style={{ width: size, height: size, fontSize: size * 0.45 }}
      aria-hidden="true"
    >
      {name.charAt(0).toUpperCase()}
    </span>
  );
}

// 频道卡片配色与 agent chat 的会话卡片一致（选中 teal 描边，未选中中性描边）。
function channelBadgeClass(active: boolean): string {
  if (active) return 'bg-white dark:bg-neutral-900 border border-teal-600 dark:border-teal-500';
  return 'bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-700/70 hover:border-neutral-300 dark:hover:border-neutral-600';
}

// 频道分组配色与 chat session 侧栏一致（今天=主题绿 / 昨天=琥珀 / 本周=纯蓝 / 30 天内=中性灰）。
type ChannelGroupKey = 'today' | 'yesterday' | 'week' | 'older';
const CHANNEL_GROUP_STYLE: Record<
  ChannelGroupKey,
  { bar: string; label: string; time: string; badge: string }
> = {
  today: {
    bar: 'bg-grp-today',
    label: 'text-grp-today-text',
    time: 'text-grp-today-text',
    badge: 'bg-grp-today/13 text-grp-today-text',
  },
  yesterday: {
    bar: 'bg-grp-yesterday',
    label: 'text-grp-yesterday',
    time: 'text-grp-yesterday',
    badge: 'bg-grp-yesterday/13 text-grp-yesterday',
  },
  week: {
    bar: 'bg-grp-week',
    label: 'text-grp-week',
    time: 'text-grp-week',
    badge: 'bg-grp-week/13 text-grp-week',
  },
  older: {
    bar: 'bg-neutral-300 dark:bg-neutral-600',
    label: 'text-neutral-500 dark:text-neutral-400',
    time: 'text-neutral-400 dark:text-neutral-500',
    badge: 'bg-neutral-200 dark:bg-neutral-700 text-neutral-500 dark:text-neutral-400',
  },
};
const CHANNEL_GROUP_LABELS: { key: ChannelGroupKey; label: string }[] = [
  { key: 'today', label: '今天' },
  { key: 'yesterday', label: '昨天' },
  { key: 'week', label: '本周' },
  { key: 'older', label: '30 天内' },
];

// 按最后活跃时间把频道分到 今天/昨天/本周/30 天内 四组（与 chat session 侧栏同款分组）。
// 频道无归档机制，故不丢弃 30 天外的频道，统一落入「30 天内」组。
function groupChannelsByDate(channels: ChatChannel[]) {
  const buckets: Record<ChannelGroupKey, ChatChannel[]> = {
    today: [],
    yesterday: [],
    week: [],
    older: [],
  };
  for (const c of channels) {
    buckets[dateGroupKey(c.last_time * 1000)].push(c);
  }
  return CHANNEL_GROUP_LABELS.map(({ key, label }) => ({
    key,
    label,
    items: buckets[key],
  })).filter((g) => g.items.length > 0);
}

const MEMBER_MIN_WIDTH = 180;
const MEMBER_MAX_WIDTH = 400;
const MEMBER_DEFAULT_WIDTH = 224;

// 待登记凭据：gateway 登录页在"未登记"时写入 sessionStorage，供 /chatroom 页内取昵称用。
const PENDING_KEY = 'bty-chat-pending';

interface PendingCreds {
  agent_name: string;
  login: string;
  passwd: string;
}

function readPendingCreds(): PendingCreds | null {
  try {
    const raw = sessionStorage.getItem(PENDING_KEY);
    if (!raw) return null;
    const p = JSON.parse(raw);
    if (p?.agent_name && p.login && p.passwd) return p as PendingCreds;
  } catch {
    // ignore
  }
  return null;
}

function clearPendingCreds(): void {
  try {
    sessionStorage.removeItem(PENDING_KEY);
  } catch {
    // ignore
  }
}

function ChatroomPage() {
  const [authState, setAuthState] = useState<'loading' | 'ready' | 'not_registered' | 'error'>(
    'loading',
  );
  const [authError, setAuthError] = useState('');
  const [me, setMe] = useState<ChatMe | null>(null);

  const [channels, setChannels] = useState<ChatChannel[]>([]);
  const [activeChannelId, setActiveChannelId] = useState<string | null>(null);
  const [members, setMembers] = useState<ChatMember[]>([]);
  const memberByUuid = useMemo(() => new Map(members.map((m) => [m.uuid, m])), [members]);
  const [messages, setMessages] = useState<ChatMessage[]>([]);
  const [optimistic, setOptimistic] = useState<OptimisticMessage[]>([]);
  // 进入频道时的本地水位线快照：seq 大于它的消息渲染为"新消息"。
  const [newFromSeq, setNewFromSeq] = useState<number | null>(null);
  // 水位线变化后自增，驱动未读红点重算（localStorage 不是响应式的）。
  const [wmVersion, setWmVersion] = useState(0);

  const [draft, setDraft] = useState('');
  const [showMembers, setShowMembers] = useState(true);
  const [channelMenuId, setChannelMenuId] = useState<string | null>(null);
  const channelMenuRef = useRef<HTMLDivElement>(null);
  useClickOutside(channelMenuRef, () => setChannelMenuId(null), channelMenuId !== null);
  // 左下角用户区「...」菜单（目前只有「退出」一项）。
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const userMenuRef = useRef<HTMLDivElement>(null);
  useClickOutside(userMenuRef, () => setUserMenuOpen(false), userMenuOpen);
  const [newChannelOpen, setNewChannelOpen] = useState(false);
  const [newChannelName, setNewChannelName] = useState('');
  const [newChannelError, setNewChannelError] = useState('');

  // 页内取昵称表单（401 not_registered 时显示）。
  const [nickname, setNickname] = useState('');
  const [nicknameError, setNicknameError] = useState('');
  const [nicknameLoading, setNicknameLoading] = useState(false);

  // @ 提及候选。
  const [mentionQuery, setMentionQuery] = useState<string | null>(null);
  const [mentionCandidates, setMentionCandidates] = useState<ChatMember[]>([]);
  const [pendingMentions, setPendingMentions] = useState<ChatMember[]>([]);

  const listRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const sidebar = useSidebarResize();

  // 右侧成员栏：独立可拖拽宽度（从左边缘拖动）。
  const [memberWidth, setMemberWidth] = useState(MEMBER_DEFAULT_WIDTH);
  const [memberResizing, setMemberResizing] = useState(false);
  const startMemberResize = (e: React.MouseEvent) => {
    e.preventDefault();
    setMemberResizing(true);
  };
  useEffect(() => {
    if (!memberResizing) return;
    const mm = (e: MouseEvent) =>
      setMemberWidth(
        Math.min(MEMBER_MAX_WIDTH, Math.max(MEMBER_MIN_WIDTH, window.innerWidth - e.clientX)),
      );
    const mu = () => setMemberResizing(false);
    document.addEventListener('mousemove', mm);
    document.addEventListener('mouseup', mu);
    return () => {
      document.removeEventListener('mousemove', mm);
      document.removeEventListener('mouseup', mu);
    };
  }, [memberResizing]);

  // 供长轮询循环读取的最新值（避免闭包拿到旧 state）。
  const meRef = useRef<ChatMe | null>(null);
  const activeChannelIdRef = useRef<string | null>(null);
  const stoppedRef = useRef(false);
  const waitAbortRef = useRef<AbortController | null>(null);
  const waitGenRef = useRef(0);
  const switchTokenRef = useRef(0);
  const refreshTimerRef = useRef<number | null>(null);
  const mentionTimerRef = useRef<number | null>(null);

  useEffect(() => {
    meRef.current = me;
  }, [me]);
  useEffect(() => {
    activeChannelIdRef.current = activeChannelId;
  }, [activeChannelId]);

  const activeChannel = useMemo(
    () => channels.find((c) => c.id === activeChannelId) ?? null,
    [channels, activeChannelId],
  );

  // 当前用户是否为活跃频道的成员（订阅者）：决定是否显示「退出频道」按钮。
  const isMember = useMemo(() => !!me && members.some((m) => m.uuid === me.uuid), [members, me]);

  // 停掉所有定时器与等待循环（401 跳转前必须调用，避免继续请求轰炸）。
  const stopAll = useCallback(() => {
    stoppedRef.current = true;
    waitGenRef.current += 1;
    waitAbortRef.current?.abort();
    if (refreshTimerRef.current !== null) {
      window.clearInterval(refreshTimerRef.current);
      refreshTimerRef.current = null;
    }
    if (mentionTimerRef.current !== null) {
      window.clearTimeout(mentionTimerRef.current);
      mentionTimerRef.current = null;
    }
  }, []);

  // 401 统一处理：not_registered 走页内取昵称，其余停轮询后跳 gateway 登录页。
  const handle401 = useCallback(
    (err: ChatApiError) => {
      if (err.reason === 'not_registered') {
        stopAll();
        setAuthState('not_registered');
        return;
      }
      stopAll();
      window.location.href = '/';
    },
    [stopAll],
  );

  const handleApiError = useCallback(
    (err: unknown) => {
      if (isChat401(err)) {
        handle401(err);
        return;
      }
      if (isAbort(err)) return;
      const mesg = (err as ChatApiError)?.mesg || '请求失败';
      showToast(mesg, 'error');
    },
    [handle401],
  );

  // 刷新频道列表（侧栏 30 秒定时 + 长轮询命中后调用）。
  const refreshChannels = useCallback(async () => {
    try {
      const res = await chatListChannels();
      setChannels(res.channels ?? []);
    } catch (err) {
      handleApiError(err);
    }
  }, [handleApiError]);

  const loadMembers = useCallback(
    async (channelId: string) => {
      try {
        const res = await chatListMembers(channelId);
        if (activeChannelIdRef.current === channelId) {
          setMembers(res.members ?? []);
        }
      } catch (err) {
        handleApiError(err);
      }
    },
    [handleApiError],
  );

  // 增量拉取：按本地水位线 after 拉取并合并，渲染后推进水位线。
  const loadIncremental = useCallback(
    async (channelId: string) => {
      const m = meRef.current;
      if (!m) return;
      const wm = getWatermark(m.uuid, channelId);
      try {
        const page = await chatListMessages(channelId, { after: wm, limit: 200 });
        if (activeChannelIdRef.current !== channelId) return;
        if (page.messages.length > 0) {
          setMessages((prev) => mergeMessages(prev, page.messages));
        }
        // 已看到的消息推进水位线（只前进）。
        advanceWatermark(m.uuid, channelId, page.max_seq);
        setWmVersion((v) => v + 1);
      } catch (err) {
        handleApiError(err);
      }
    },
    [handleApiError],
  );

  // 进入频道：拉成员 + 拉最新 50 条消息，快照本地水位线用于"新消息"分隔。
  const enterChannel = useCallback(
    async (channelId: string) => {
      const m = meRef.current;
      if (!m) return;
      const token = ++switchTokenRef.current;
      setActiveChannelId(channelId);
      activeChannelIdRef.current = channelId;
      setMembers([]);
      setMessages([]);
      setOptimistic([]);
      setPendingMentions([]);
      setMentionQuery(null);
      setNewFromSeq(getWatermark(m.uuid, channelId));
      void loadMembers(channelId);
      try {
        const page = await chatListMessages(channelId, { limit: 50 });
        if (switchTokenRef.current !== token) return;
        setMessages(page.messages ?? []);
        // 渲染后推进水位线到当前 max_seq（只前进）。
        advanceWatermark(m.uuid, channelId, page.max_seq);
        setWmVersion((v) => v + 1);
      } catch (err) {
        handleApiError(err);
      }
    },
    [handleApiError, loadMembers],
  );

  // 长轮询主循环：返回带 channels 时刷新列表并对活跃频道增量拉取；空列表立即续等。
  const runWaitLoop = useCallback(
    async (gen: number) => {
      while (!stoppedRef.current && waitGenRef.current === gen) {
        const ac = new AbortController();
        waitAbortRef.current = ac;
        try {
          const res = await chatWait(30, ac.signal);
          if (stoppedRef.current) return;
          const events: ChatWaitEvent[] = res.channels ?? [];
          if (events.length > 0) {
            await refreshChannels();
            const activeId = activeChannelIdRef.current;
            if (activeId && events.some((e) => e.channel === activeId)) {
              await loadIncremental(activeId);
            }
          }
        } catch (err) {
          if (stoppedRef.current || isAbort(err)) return;
          if (isChat401(err)) {
            handle401(err);
            return;
          }
          // 网络抖动：稍等再续等，避免紧循环。
          await new Promise((r) => window.setTimeout(r, 2000));
        }
      }
    },
    [refreshChannels, loadIncremental, handle401],
  );

  // 启动：先取当前身份，再拉频道并开启轮询循环。
  const bootstrap = useCallback(async () => {
    setAuthState('loading');
    setAuthError('');
    try {
      const identity = await chatMe();
      meRef.current = identity;
      setMe(identity);
      setAuthState('ready');
      await refreshChannels();
      stoppedRef.current = false;
      const gen = ++waitGenRef.current;
      void runWaitLoop(gen);
      // 频道列表 30 秒定时刷新；页面隐藏时暂停，回到可见时立即刷新一次。
      if (refreshTimerRef.current === null) {
        refreshTimerRef.current = window.setInterval(() => {
          if (document.visibilityState === 'visible') void refreshChannels();
        }, 30000);
      }
    } catch (err) {
      if (isChat401(err)) {
        if (err.reason === 'not_registered') {
          setAuthState('not_registered');
        } else {
          window.location.href = '/';
        }
        return;
      }
      setAuthState('error');
      setAuthError((err as ChatApiError)?.mesg || '加载失败');
    }
  }, [refreshChannels, runWaitLoop]);

  useEffect(() => {
    void bootstrap();
    return () => stopAll();
    // 仅首次挂载启动
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 页面可见性变化：隐藏暂停定时刷新，回到可见立即刷新一次。
  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState === 'visible' && authState === 'ready') {
        void refreshChannels();
      }
    };
    document.addEventListener('visibilitychange', onVis);
    return () => document.removeEventListener('visibilitychange', onVis);
  }, [authState, refreshChannels]);

  // 发送消息：先放乐观气泡（key=uuid），拿到 {max_seq} 后增量拉取并按 uuid 认领。
  const send = useCallback(async () => {
    const m = meRef.current;
    const channelId = activeChannelIdRef.current;
    if (!m || !channelId) return;
    const text = draft.trim();
    if (!text) return;
    const uuid = newUUID();
    const mentions = pendingMentions.map((x) => x.uuid);
    const opt: OptimisticMessage = {
      uuid,
      seq: 0,
      sender: m.uuid,
      sender_nickname: m.nickname,
      sender_is_agent: m.is_agent,
      created: Math.floor(Date.now() / 1000),
      content: text,
      mentions,
      pending: true,
    };
    setOptimistic((prev) => [...prev, opt]);
    setDraft('');
    setMentionQuery(null);
    setMentionCandidates([]);
    setPendingMentions([]);
    requestAnimationFrame(() => {
      listRef.current?.scrollTo({ top: listRef.current.scrollHeight, behavior: 'smooth' });
    });
    try {
      await chatPostMessage(channelId, { uuid, content: text, mentions });
      await loadIncremental(channelId);
      // 发言会自动订阅（成为成员），刷新成员列表让发送者立即出现。
      void loadMembers(channelId);
      setOptimistic((prev) => prev.filter((o) => o.uuid !== uuid));
    } catch (err) {
      setOptimistic((prev) => prev.filter((o) => o.uuid !== uuid));
      handleApiError(err);
    }
  }, [draft, pendingMentions, loadIncremental, loadMembers, handleApiError]);

  const openNewChannel = () => {
    setNewChannelName('');
    setNewChannelError('');
    setNewChannelOpen(true);
  };

  const createChannel = async () => {
    const name = newChannelName.trim();
    if (!name) {
      setNewChannelError('请输入频道名称');
      return;
    }
    try {
      const ch = await chatCreateChannel(name, '');
      setNewChannelOpen(false);
      await refreshChannels();
      void enterChannel(ch.id);
    } catch (err) {
      if (isChat401(err)) {
        handle401(err);
        return;
      }
      setNewChannelError((err as ChatApiError)?.mesg || '创建失败');
    }
  };

  const leaveChannel = async () => {
    const channelId = activeChannelIdRef.current;
    if (!channelId) return;
    try {
      await chatLeaveChannel(channelId);
      // 退出后回到聊天室首页，不保留已退出频道的消息或成员状态。
      switchTokenRef.current += 1;
      activeChannelIdRef.current = null;
      setActiveChannelId(null);
      setMembers([]);
      setMessages([]);
      setOptimistic([]);
      setDraft('');
      setPendingMentions([]);
      setMentionQuery(null);
      setMentionCandidates([]);
      setChannelMenuId(null);
      await refreshChannels();
    } catch (err) {
      handleApiError(err);
    }
  };

  // 退出 = 调 gateway 的 /api/logout（删 device 行 + 清 cookie），回到 gateway 登录页。
  const logout = async () => {
    stopAll();
    await fetch('/api/logout?return=/');
    window.location.href = '/';
  };

  // @ 候选：输入 @ 后按已输入部分过滤，先全量过滤再取前 10（后端保证）。
  const fetchMentionCandidates = useCallback(
    async (q: string) => {
      try {
        const res = await chatSearchParticipants(q, 10);
        setMentionCandidates(res.participants ?? []);
      } catch (err) {
        if (isChat401(err)) handle401(err);
      }
    },
    [handle401],
  );

  const handleDraftChange = (e: React.ChangeEvent<HTMLTextAreaElement>) => {
    const value = e.target.value;
    setDraft(value);
    const pos = e.target.selectionStart ?? value.length;
    const before = value.slice(0, pos);
    const m = before.match(/@([^\s@]*)$/);
    if (m) {
      const q = m[1];
      setMentionQuery(q);
      if (mentionTimerRef.current !== null) window.clearTimeout(mentionTimerRef.current);
      mentionTimerRef.current = window.setTimeout(() => void fetchMentionCandidates(q), 150);
    } else {
      setMentionQuery(null);
      setMentionCandidates([]);
    }
  };

  const selectMention = (p: ChatMember) => {
    const el = textareaRef.current;
    const pos = el?.selectionStart ?? draft.length;
    const before = draft.slice(0, pos);
    const after = draft.slice(pos);
    const m = before.match(/@([^\s@]*)$/);
    const replaced = m ? `${before.slice(0, m.index)}@${p.nickname} ` : `${before}@${p.nickname} `;
    setDraft(replaced + after);
    setPendingMentions((prev) => (prev.some((x) => x.uuid === p.uuid) ? prev : [...prev, p]));
    setMentionQuery(null);
    setMentionCandidates([]);
    requestAnimationFrame(() => {
      el?.focus();
      el?.setSelectionRange(replaced.length, replaced.length);
    });
  };

  const submitNickname = async () => {
    const nick = nickname.trim();
    if (!nick) {
      setNicknameError('请输入昵称');
      return;
    }
    const creds = readPendingCreds();
    if (!creds) {
      setNicknameError('登录凭据已失效，请返回登录页重新进入聊天室');
      return;
    }
    setNicknameLoading(true);
    setNicknameError('');
    try {
      await chatRegister({ ...creds, nickname: nick });
      clearPendingCreds();
      setNicknameLoading(false);
      await bootstrap();
    } catch (err) {
      setNicknameLoading(false);
      if (isChat401(err)) {
        handle401(err);
        return;
      }
      setNicknameError((err as ChatApiError)?.mesg || '登记失败');
    }
  };

  const unreadMap = useMemo(() => {
    const map: Record<string, boolean> = {};
    if (me) {
      for (const c of channels) {
        map[c.id] = getWatermark(me.uuid, c.id) < c.max_seq;
      }
    }
    return map;
  }, [channels, me, wmVersion]);

  const visibleMessages = useMemo(() => {
    const realUuids = new Set(messages.map((m) => m.uuid));
    const pending = optimistic.filter((o) => !realUuids.has(o.uuid));
    return [...messages, ...pending];
  }, [messages, optimistic]);

  // 进入频道时本地水位线之后的第一条消息下标，用于渲染"新消息"分隔。
  const firstNewIdx = useMemo(() => {
    if (newFromSeq === null) return -1;
    return visibleMessages.findIndex((m) => m.seq > newFromSeq);
  }, [visibleMessages, newFromSeq]);

  if (authState === 'loading') {
    return (
      <div className="h-dvh flex items-center justify-center bg-neutral-50 dark:bg-neutral-950 text-neutral-500 dark:text-neutral-400">
        加载中…
      </div>
    );
  }

  if (authState === 'error') {
    return (
      <div className="h-dvh flex flex-col items-center justify-center gap-4 bg-neutral-50 dark:bg-neutral-950">
        <p className="text-red-500 dark:text-red-400">{authError || '加载失败'}</p>
        <Button variant="outline" size="sm" onClick={() => void bootstrap()}>
          重试
        </Button>
      </div>
    );
  }

  if (authState === 'not_registered') {
    return (
      <div className="h-dvh flex flex-col items-center justify-center bg-neutral-50 dark:bg-neutral-950 px-4">
        <div className="w-full max-w-sm rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-6 space-y-4">
          <div className="text-center">
            <Logo size={36} />
            <h1 className="mt-3 text-lg font-semibold text-neutral-900 dark:text-neutral-100">
              取一个聊天昵称
            </h1>
            <p className="mt-1 text-sm text-neutral-500 dark:text-neutral-400">
              你在聊天室还没有昵称，取一个吧。
            </p>
          </div>
          <Input
            type="text"
            placeholder="聊天昵称"
            value={nickname}
            onChange={(e) => setNickname(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') void submitNickname();
            }}
            className="w-full text-base"
            autoComplete="off"
            autoFocus
          />
          {nicknameError && (
            <p className="text-sm text-red-500 dark:text-red-400 text-center">{nicknameError}</p>
          )}
          <Button
            className="w-full"
            onClick={() => void submitNickname()}
            disabled={nicknameLoading}
          >
            {nicknameLoading ? '登记中…' : '进入聊天室'}
          </Button>
        </div>
      </div>
    );
  }

  // 成员面板内容（桌面右侧栏与移动端底部抽屉共用）。
  const memberPanel = (
    <>
      <div className="h-12 flex items-center px-4 border-b border-neutral-200 dark:border-neutral-800 flex-shrink-0">
        <span className="text-sm font-semibold text-neutral-700 dark:text-neutral-200">成员</span>
        <span className="ml-1.5 text-xs text-neutral-400">{members.length}</span>
        {isMember && (
          <button
            type="button"
            onClick={() => void leaveChannel()}
            aria-label="退出频道"
            title="退出频道（取消订阅）"
            className={`ml-auto inline-flex ${CONTROL_ICON} items-center justify-center rounded transition-colors text-neutral-500 hover:bg-neutral-200 hover:text-neutral-700 dark:text-neutral-400 dark:hover:bg-neutral-700 dark:hover:text-neutral-200`}
          >
            <DoorOpenIcon size={18} />
          </button>
        )}
      </div>
      <div className="flex-1 min-h-0 overflow-y-auto p-2 space-y-0.5">
        {members.map((member) => {
          const name = member.nickname;
          const isAgent = !!member.owner;
          const kind = avatarKind(member.uuid, isAgent, member.external, me?.uuid);
          const identity = isAgent
            ? (member.owner ?? '')
            : member.login
              ? member.auth_agent
                ? `${member.login}@${member.auth_agent}`
                : member.login
              : '';
          return (
            <button
              type="button"
              key={member.uuid}
              disabled={member.uuid === me?.uuid}
              onClick={() => {
                if (member.uuid === me?.uuid) return;
                selectMention(member);
                if (sidebar.isMobile) setShowMembers(false);
              }}
              className="w-full text-left flex items-center gap-3 px-3 py-3 rounded-lg hover:bg-neutral-100 dark:hover:bg-neutral-800 disabled:cursor-default disabled:hover:bg-transparent"
            >
              <Avatar
                name={name}
                size={30}
                kind={kind}
                className="ring-2 ring-white dark:ring-neutral-900"
              />
              <div className="flex-1 min-w-0">
                <div className="truncate text-sm font-medium tracking-wide text-neutral-700 dark:text-neutral-200">
                  {name}
                </div>
                <div className="mt-1 flex items-center gap-1.5 truncate text-[11.5px] tracking-wide text-neutral-400">
                  {isAgent ? (
                    member.external ? (
                      <GlobeIcon size={12} className="shrink-0 opacity-60" />
                    ) : (
                      <RobotIcon size={12} className="shrink-0 opacity-60" />
                    )
                  ) : (
                    <PersonIcon size={12} className="shrink-0 opacity-60" />
                  )}
                  <span className="truncate">{identity}</span>
                </div>
              </div>
            </button>
          );
        })}
      </div>
    </>
  );

  return (
    <>
      {sidebar.isMobile && sidebar.sidebarOpen && (
        <div
          className="fixed inset-0 bg-black/50 z-20 select-none"
          onClick={() => sidebar.setSidebarOpen(false)}
        />
      )}
      <div className="flex h-dvh overflow-hidden">
        {/* 左侧：频道列表（沿用 agent chat 侧栏结构与样式） */}
        <div
          ref={sidebar.sidebarRef}
          className={`flex flex-col select-none border-r border-neutral-200 dark:border-neutral-800 transition-all duration-300 overflow-hidden bg-neutral-50 dark:bg-neutral-900 ${
            sidebar.isMobile
              ? `fixed top-0 left-0 h-full z-30 w-full ${sidebar.sidebarOpen ? '' : '-translate-x-full'}`
              : sidebar.sidebarOpen
                ? ''
                : 'w-0'
          }`}
          style={{ width: sidebar.sidebarOpen ? sidebar.sidebarWidth : 0 }}
        >
          <div className="p-3 space-y-2 flex-shrink-0">
            <div className="flex items-center justify-between px-2 py-1">
              <span className="inline-flex items-center gap-2 min-w-0 relative">
                <Logo size={24} showText={false} />
                <span
                  className="text-neutral-900 dark:text-neutral-100"
                  style={{
                    fontSize: '19.2px',
                    fontWeight: 700,
                    lineHeight: 'normal',
                    whiteSpace: 'nowrap',
                  }}
                >
                  Bot.any
                </span>
                {/* 上角标 CHAT：相对 logo 文字右上角定位（方案 E 渐变绿） */}
                <span
                  aria-hidden="true"
                  style={{
                    position: 'absolute',
                    top: '0px',
                    right: '-39px',
                    fontSize: '9px',
                    fontWeight: 700,
                    letterSpacing: '0.04em',
                    lineHeight: 1,
                    whiteSpace: 'nowrap',
                    userSelect: 'none',
                    padding: '3px 5px',
                    borderRadius: '4px',
                    background: 'linear-gradient(135deg, #66bb6a, #388e3c)',
                    color: '#fff',
                  }}
                >
                  CHAT
                </span>
              </span>
              <div className="flex items-center gap-1 flex-shrink-0">
                <ThemeToggle size={16} />
              </div>
            </div>
            <Button variant="outline" className="w-full justify-center" onClick={openNewChannel}>
              <PlusCircleIcon />
              <span className="text-base">新频道</span>
            </Button>
          </div>
          <div className="flex-1 relative overflow-hidden">
            <div className="h-full overflow-y-auto px-3">
              {groupChannelsByDate(channels).map((group) => (
                <div key={group.key} className="mb-2">
                  <div className="flex items-center gap-1.5 px-3 pt-1 pb-1.5 select-none">
                    <span
                      className={`w-1 h-3 rounded-sm ${CHANNEL_GROUP_STYLE[group.key].bar}`}
                      aria-hidden="true"
                    />
                    <span
                      className={`text-xs font-bold tracking-wide ${CHANNEL_GROUP_STYLE[group.key].label}`}
                    >
                      {group.label}
                    </span>
                    <span
                      className={`text-[10px] font-semibold px-1.5 rounded ${CHANNEL_GROUP_STYLE[group.key].badge}`}
                    >
                      {group.items.length}
                    </span>
                  </div>
                  <div className="space-y-1.5">
                    {group.items.map((channel) => {
                      const active = channel.id === activeChannel?.id;
                      const timeStyle = CHANNEL_GROUP_STYLE[group.key].time;
                      return (
                        <div
                          key={channel.id}
                          ref={channelMenuId === channel.id ? channelMenuRef : undefined}
                          className={`group relative rounded-lg ${channelBadgeClass(active)}`}
                        >
                          <button
                            type="button"
                            onClick={() => void enterChannel(channel.id)}
                            className="w-full text-left pl-3 pr-9 py-2 rounded-lg text-sm transition-colors cursor-pointer flex items-center gap-2.5 overflow-hidden focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 focus-visible:ring-offset-1 dark:focus-visible:ring-offset-neutral-900"
                          >
                            <div className="flex-1 min-w-0">
                              <div className="truncate text-neutral-900 dark:text-neutral-100">
                                {channel.name}
                              </div>
                              <div className="text-[13px] truncate mt-1">
                                <span className={timeStyle}>
                                  {formatLastTime(channel.last_time)}
                                </span>
                              </div>
                            </div>
                          </button>
                          {unreadMap[channel.id] && (
                            <span
                              aria-hidden="true"
                              className="pointer-events-none absolute right-[10px] top-[10px] z-10 w-2 h-2"
                              title="有新消息"
                            >
                              <span className="absolute inset-0 rounded-full bg-rose-500 dark:bg-rose-400" />
                              <span className="absolute inset-0 rounded-full border border-rose-500 dark:border-rose-400 animate-breathe" />
                            </span>
                          )}
                          <div
                            className={`absolute right-1 top-1/2 -translate-y-1/2 flex items-center transition-opacity ${
                              active || channelMenuId === channel.id || unreadMap[channel.id]
                                ? 'opacity-100'
                                : 'opacity-0 group-hover:opacity-100'
                            }`}
                          >
                            <button
                              type="button"
                              aria-label={`${channel.name} 菜单`}
                              title="频道菜单"
                              onClick={() =>
                                setChannelMenuId((v) => (v === channel.id ? null : channel.id))
                              }
                              className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 text-neutral-500`}
                            >
                              <ThreeDotsIcon size={14} />
                            </button>
                          </div>
                          {channelMenuId === channel.id && (
                            <div className="absolute right-1 top-full mt-1 w-32 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-20">
                              <button
                                type="button"
                                onClick={() => {
                                  if (active) {
                                    void leaveChannel();
                                  } else {
                                    setChannelMenuId(null);
                                    void (async () => {
                                      try {
                                        await chatLeaveChannel(channel.id);
                                        await refreshChannels();
                                      } catch (err) {
                                        handleApiError(err);
                                      }
                                    })();
                                  }
                                }}
                                className="w-full text-left px-3 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 flex items-center gap-2 text-red-600 dark:text-red-400"
                              >
                                <DoorOpenIcon size={16} />
                                <span>退出频道</span>
                              </button>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              ))}
            </div>
          </div>
          {/* 底部当前用户 + 「...」菜单（沿用 agent chat 用户区样式） */}
          <div className="px-2 pb-2 relative" ref={userMenuRef}>
            <button
              type="button"
              onClick={() => setUserMenuOpen((v) => !v)}
              className="w-full text-left px-3 py-2 rounded-lg text-sm truncate transition-colors hover:bg-neutral-50 dark:hover:bg-neutral-800 flex items-center gap-3"
            >
              <div className="w-8 h-8 rounded-full bg-neutral-200 dark:bg-neutral-700 flex items-center justify-center flex-shrink-0 text-neutral-700 dark:text-neutral-200">
                {me?.nickname.charAt(0).toUpperCase()}
              </div>
              <div className="flex-1 min-w-0">
                <div className="text-sm font-medium truncate">{me?.nickname}</div>
              </div>
              <ThreeDotsIcon />
            </button>
            {userMenuOpen && (
              <div className="absolute left-2 right-2 bottom-full mb-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10">
                <button
                  type="button"
                  onClick={() => {
                    setUserMenuOpen(false);
                    void logout();
                  }}
                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 flex items-center gap-2 text-red-600 dark:text-red-400"
                >
                  <BoxArrowRightIcon />
                  <span>退出</span>
                </button>
              </div>
            )}
          </div>
        </div>

        {!sidebar.isMobile && sidebar.sidebarOpen && (
          <div
            className={`${RESIZE_HANDLE_CLASS} select-none ${sidebar.isResizing ? 'bg-primary' : ''}`}
            onMouseDown={sidebar.startResize}
          />
        )}

        {/* 中间：聊天区（沿用 agent chat 头部/消息区/输入区样式） */}
        <div className="flex-1 flex flex-col bg-neutral-200 dark:bg-neutral-800 chat-area min-w-0 relative">
          <div className="h-12 flex items-center px-2 sm:px-4 border-b border-neutral-200 select-none dark:border-neutral-700 flex-shrink-0 bg-white dark:bg-neutral-900 gap-1">
            <Button
              variant="ghost"
              size="sm"
              onClick={sidebar.toggleSidebar}
              aria-label="切换侧栏"
              className="-ml-1 sm:-ml-2"
            >
              ☰
            </Button>
            <div className="flex-1 flex items-end overflow-x-auto gap-0 min-w-0 h-full">
              {activeChannel && (
                <button
                  type="button"
                  className="flex items-center gap-1.5 px-4 h-full max-w-[200px] min-w-0 text-sm border-t-2 transition-colors whitespace-nowrap bg-white dark:bg-neutral-900 text-neutral-900 dark:text-neutral-100 border-t-primary"
                >
                  <span className="truncate min-w-0 flex-1">{activeChannel.name}</span>
                </button>
              )}
            </div>
            {activeChannel && (
              <button
                type="button"
                onClick={() => setShowMembers((v) => !v)}
                aria-label="切换成员列表"
                title="切换成员列表"
                className={`inline-flex ${CONTROL_ICON} flex-shrink-0 items-center justify-center rounded transition-colors ${
                  showMembers
                    ? 'bg-neutral-200 text-neutral-500 dark:bg-neutral-700 dark:text-neutral-400'
                    : 'text-primary hover:bg-primary/10'
                }`}
              >
                <UserListIcon size={18} />
              </button>
            )}
          </div>

          {activeChannel ? (
            <div className="flex-1 flex flex-col bg-white dark:bg-neutral-900 overflow-hidden relative">
              <div
                ref={listRef}
                className="flex-1 min-h-0 overflow-y-auto overflow-anchor-none relative"
              >
                <div className="max-w-3xl mx-auto p-4 space-y-4">
                  {visibleMessages.map((msg, idx) => {
                    const mine = msg.sender === me?.uuid;
                    const sender = msg.sender_nickname || '未知';
                    const kind = avatarKind(
                      msg.sender,
                      msg.sender_is_agent,
                      memberByUuid.get(msg.sender)?.external ?? false,
                      me?.uuid,
                    );
                    const isPending = 'pending' in msg && (msg as OptimisticMessage).pending;
                    const divider =
                      firstNewIdx >= 0 && idx === firstNewIdx ? (
                        <div className="flex items-center gap-2 text-xs text-neutral-400 py-1">
                          <span className="flex-1 h-px bg-neutral-200 dark:bg-neutral-700" />
                          新消息
                          <span className="flex-1 h-px bg-neutral-200 dark:bg-neutral-700" />
                        </div>
                      ) : null;
                    if (mine) {
                      return (
                        <div key={msg.uuid}>
                          {divider}
                          <div className="flex justify-end">
                            <div
                              className={`max-w-xl sm:max-w-2xl px-4 py-2 rounded-lg bg-primary text-white ${
                                isPending ? 'opacity-70' : ''
                              }`}
                            >
                              <div className="whitespace-pre-wrap break-words">{msg.content}</div>
                              <div className="text-xs mt-1 text-primary-100 flex items-center gap-2">
                                <span>{formatMessageTime(msg.created)}</span>
                              </div>
                            </div>
                          </div>
                        </div>
                      );
                    }
                    return (
                      <div key={msg.uuid}>
                        {divider}
                        <div className="flex justify-start gap-2.5">
                          <Avatar name={sender} size={32} kind={kind} />
                          <div className="max-w-xl sm:max-w-2xl w-full">
                            <div className="text-xs font-medium text-neutral-500 dark:text-neutral-400 mb-1">
                              {sender}
                            </div>
                            <div className="px-4 py-2 rounded-lg bg-neutral-100 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100">
                              <div className="whitespace-pre-wrap break-words">{msg.content}</div>
                              <div className="flex items-center gap-2 text-xs mt-1 text-neutral-400">
                                <span>{formatMessageTime(msg.created)}</span>
                              </div>
                            </div>
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>

              {/* 输入区（沿用 agent chat composer 容器样式） */}
              <div className="flex-shrink-0 p-4">
                <div className="max-w-3xl mx-auto relative">
                  {mentionQuery !== null && mentionCandidates.length > 0 && (
                    <div className="absolute bottom-full left-0 mb-2 w-64 max-h-60 overflow-y-auto rounded-lg border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 shadow-lg z-10">
                      {mentionCandidates.map((p) => (
                        <button
                          type="button"
                          key={p.uuid}
                          onClick={() => selectMention(p)}
                          className="w-full text-left px-3 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-800 flex items-center gap-2"
                        >
                          <Avatar
                            name={p.nickname}
                            size={22}
                            kind={avatarKind(p.uuid, !!p.owner, p.external, me?.uuid)}
                          />
                          <span className="truncate flex-1">{p.nickname}</span>
                          <span className="text-xs text-neutral-400 truncate">
                            {p.owner
                              ? p.owner
                              : p.login
                                ? p.auth_agent
                                  ? `${p.login}@${p.auth_agent}`
                                  : p.login
                                : ''}
                          </span>
                        </button>
                      ))}
                    </div>
                  )}
                  <div className="relative border border-neutral-300 dark:border-neutral-700 rounded-2xl bg-white dark:bg-neutral-900 shadow-sm focus-within:border-primary transition-colors select-none">
                    <textarea
                      ref={textareaRef}
                      autoComplete="off"
                      value={draft}
                      onChange={handleDraftChange}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && !e.shiftKey) {
                          e.preventDefault();
                          void send();
                        }
                        if (e.key === 'Escape') {
                          setMentionQuery(null);
                          setMentionCandidates([]);
                        }
                      }}
                      placeholder="输入消息...（Enter 发送，Shift+Enter 换行，@ 提及）"
                      rows={1}
                      className="block w-full resize-none bg-transparent outline-none px-4 pt-3 pb-2 text-base leading-6 min-h-[64px] max-h-[192px] text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400"
                    />
                    <div className="flex items-center justify-end gap-1 px-2 pb-2">
                      <Button
                        onClick={() => void send()}
                        disabled={!draft.trim()}
                        size="icon"
                        className="sm:w-auto sm:px-3 bg-primary hover:bg-primary-600 text-white disabled:bg-neutral-300 disabled:text-neutral-500 dark:disabled:bg-neutral-700 dark:disabled:text-neutral-500"
                        aria-label="发送"
                        title="发送"
                      >
                        <PaperPlaneIcon size={16} className="shrink-0" />
                        <span className="hidden sm:inline">发送</span>
                      </Button>
                    </div>
                  </div>
                </div>
              </div>
            </div>
          ) : (
            <div className="flex-1 flex flex-col bg-white dark:bg-neutral-900 overflow-hidden relative">
              <div className="h-full overflow-y-auto relative">
                <div className="w-full max-w-3xl mx-auto px-6 min-h-full flex flex-col">
                  <div className="my-auto py-8 flex flex-col items-center text-center">
                    <h1 className="text-2xl font-bold text-neutral-900 dark:text-neutral-100">
                      欢迎光临 Bot.any 聊天室
                    </h1>
                    <p className="mt-3 text-neutral-500 dark:text-neutral-400">
                      从左侧选择一个频道开始聊天，或新建一个频道。
                    </p>
                    <Button className="mt-8" onClick={openNewChannel}>
                      <PlusCircleIcon />
                      <span className="text-base">新建频道</span>
                    </Button>
                  </div>
                  <div className="shrink-0 pb-6 flex flex-row items-center justify-center gap-2 text-neutral-400 dark:text-neutral-500">
                    <Logo size={28} />
                    <span className="text-xs">from seeds to solutions</span>
                  </div>
                </div>
              </div>
            </div>
          )}
        </div>

        {/* 右侧：成员列表（桌面可拖拽宽度；移动端底部上滑抽屉，与 chat session 文件抽屉同款） */}
        {activeChannel && (
          <>
            {!sidebar.isMobile && showMembers && (
              <>
                <div
                  className={`${RESIZE_HANDLE_CLASS} select-none ${memberResizing ? 'bg-primary' : ''}`}
                  onMouseDown={startMemberResize}
                />
                <aside
                  className="flex flex-col select-none border-l border-neutral-200 dark:border-neutral-800 bg-neutral-50 dark:bg-neutral-900 overflow-hidden"
                  style={{ width: memberWidth }}
                >
                  {memberPanel}
                </aside>
              </>
            )}
            {sidebar.isMobile && (
              <>
                <div
                  className={`fixed inset-0 bg-black/30 z-30 select-none transition-opacity duration-300 ${
                    showMembers ? 'opacity-100' : 'opacity-0 pointer-events-none'
                  }`}
                  onClick={() => setShowMembers(false)}
                />
                <div
                  className={`fixed left-0 right-0 max-h-[75vh] select-none bg-white dark:bg-neutral-900 border-t border-neutral-200 dark:border-neutral-800 shadow-[0_-4px_20px_rgba(0,0,0,0.15)] z-40 flex flex-col transition-[bottom] duration-300 ease-in-out rounded-t-sm ${
                    showMembers ? 'bottom-0' : '-bottom-full'
                  }`}
                >
                  <div className="w-full flex justify-center pt-2 pb-1">
                    <div className="w-10 h-1 rounded-full bg-neutral-300 dark:bg-neutral-600" />
                  </div>
                  {memberPanel}
                </div>
              </>
            )}
          </>
        )}
      </div>

      {newChannelOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div className="bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-xl shadow-xl max-w-sm w-full p-5 space-y-4">
            <h3 className="text-base font-semibold text-neutral-900 dark:text-neutral-100">
              新建频道
            </h3>
            <Input
              type="text"
              autoComplete="off"
              value={newChannelName}
              onChange={(e) => setNewChannelName(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') void createChannel();
                if (e.key === 'Escape') setNewChannelOpen(false);
              }}
              className="w-full text-base"
              placeholder="频道名称"
              autoFocus
            />
            {newChannelError && (
              <p className="text-sm text-red-500 dark:text-red-400 text-center">
                {newChannelError}
              </p>
            )}
            <div className="flex justify-end gap-2">
              <Button variant="outline" size="sm" onClick={() => setNewChannelOpen(false)}>
                取消
              </Button>
              <Button size="sm" onClick={() => void createChannel()}>
                创建
              </Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

export default ChatroomPage;

import { type RefObject, useEffect, useRef, useState } from 'react';

import {
  BoxArrowRightIcon,
  ChatIcon,
  CoinIcon,
  GatewayIcon,
  GearIcon,
  Logo,
  PenIcon,
  PinFillIcon,
  PinIcon,
  PlusCircleIcon,
  SearchIcon,
  SearchOutlineIcon,
  StopCircleIcon,
  ThreeDotsIcon,
  TrashIcon,
} from '@/components/icons';
import { ClockIcon } from '@/components/icons/ClockIcon';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import { useTheme } from '@/hooks/useTheme';
import { fetchCurrentAgentName, getAgentVisual, isViaGateway } from '@/lib/agent-identity';
import { copyToClipboard } from '@/lib/clipboard';
import { TruncatedText } from '@/pages/agent/chat/truncated-text';
import {
  dateGroupKey,
  formatMessageTime,
  groupSessionsByDate,
  type Session,
  type SessionGroup,
} from './types';

// 会话标题为空时的显示占位（title 由 LLM 异步生成，生成前为空）
const NEW_SESSION_TITLE = '新会话';

// Session 分组配色：今天=主题绿 / 昨天=琥珀 / 本周=纯蓝 / 30 天内=中性灰
// 颜色值定义在 styles.css 的 @theme（--color-grp-*），light 值同时写入 :root、dark 覆盖写入 .dark。
const GROUP_STYLE: Record<
  SessionGroup['key'],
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
  // 置顶组不显示标题，时间行配色按各会话自身日期分组取，与普通卡一致
  pinned: { bar: '', label: '', time: '', badge: '' },
};

/**
 * 状态背景：
 *   unread 奇数 → 浅红整卡（chat 异常终止：error / cancel / no_profile）
 *   unread 偶数 → 浅绿整卡（chat 正常结束：stop / length / tool_calls）
 *   active      → 白卡 + 深青绿描边（teal-600 / dark teal-500）
 *   streaming   → 白卡 + 灰描边（右上角呼吸红点由 button 内 span 加）
 *   default     → 白卡 + 中性描边 + hover 描边加深
 *
 * unread 奇偶由后端 runChat defer 计算（aux_chat.go），不再透传 lastReason——前端只看奇偶，
 * 具体 reason 在 history.jsonl 的 meta 行里，需要时可按 sid 反查。
 *
 * cancel 严格说不是后端故障——用户主动停止按理不会变未读（用户在 watch 时 unread=0）。
 * 所以一旦看到奇数 unread（粉红）= cancel，等于发现一个 bug 实例：
 *   "有 ws 在 watch 时 session 被 cancel 了"。给那个悬案的发现机制
 */
function badgeClass(session: Session, isActive: boolean, isStreaming: boolean): string {
  // 注意：row.unread 在 wire 上是字符串（dbop.FetchRows 把所有列转 string），
  // 不能用 !== 0（"0" !== 0 永远 true 会让所有 session 染色）。用 > 0 字符串自动转数字。
  if (session.unread > 0) {
    return Number(session.unread) % 2 === 1
      ? 'bg-red-50 dark:bg-red-950/40 border border-red-200 dark:border-red-900/60 hover:bg-red-100/50 dark:hover:bg-red-900/30'
      : 'bg-green-50 dark:bg-green-950/40 border border-green-200 dark:border-green-900/60 hover:bg-green-100/50 dark:hover:bg-green-900/30';
  }
  if (isActive) return 'bg-white dark:bg-neutral-900 border border-teal-600 dark:border-teal-500';
  if (isStreaming)
    return 'bg-white dark:bg-neutral-900 border border-neutral-300 dark:border-neutral-600';
  return 'bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-700/70 hover:border-neutral-300 dark:hover:border-neutral-600';
}

/**
 * 复制 session 完整绝对路径到剪贴板并 toast 通知。
 */
async function copySessionPathWithToast(path: string) {
  const ok = await copyToClipboard(path);
  if (ok) {
    showToast('已复制会话历史', 'success');
  } else {
    showToast('复制失败，请手动复制', 'error');
  }
}

import { type SearchHit, searchSessions, type User } from '@/lib/api';

/** 顶部 gateway 云图标：点击在新 tab 打开 gateway 窗口；直连与经 gateway 访问行为一致。 */
interface GatewayBadgeProps {
  url: string;
  host: string;
  /** 与左侧文字同源的 Tailwind 文字色 class，图标用 currentColor 跟随它。 */
  colorClass: string;
  /** hover 时的高对比线条色，只改线条不背景。 */
  hoverClass: string;
}

function GatewayBadge({ url, host, colorClass, hoverClass }: GatewayBadgeProps) {
  const label = `已连接 Gateway：${host || url}`;
  return (
    <button
      type="button"
      onClick={() => window.open(url, '_blank', 'noopener')}
      className={`${colorClass} ${hoverClass} p-1 flex-shrink-0 cursor-pointer`}
      title={label}
      data-testid="gateway-icon"
      aria-label={label}
    >
      <GatewayIcon size={20} />
    </button>
  );
}

/** 搜索结果列表（后端 /api/sessions/search）：每项显示 role 标签 + 标题 + 命中片段 + 时间。 */
function SearchResults({
  query,
  hits,
  sessions,
  loading,
  onSelect,
}: {
  query: string;
  hits: SearchHit[];
  sessions: Session[];
  loading: boolean;
  onSelect: (s: Session) => void;
}) {
  if (query.trim().length < 2) {
    return (
      <div className="px-3 py-10 text-center text-sm text-neutral-400">
        输入至少 2 个字符开始搜索
      </div>
    );
  }
  return (
    <div>
      <div className="flex items-center justify-between px-3 pt-1 pb-2 select-none">
        <span className="text-xs font-bold tracking-wide text-neutral-500 dark:text-neutral-400">
          搜索结果
        </span>
        <span className="text-[10px] text-neutral-400">
          {loading ? '搜索中…' : `${hits.length} 条`}
        </span>
      </div>
      {hits.length === 0 ? (
        <div className="px-3 py-10 text-center text-sm text-neutral-400">
          {loading ? '搜索中…' : '没有匹配的会话'}
        </div>
      ) : (
        <div className="space-y-1.5">
          {hits.map((hit) => {
            const target = sessions.find((s) => s.id === hit.sid);
            const roleLabel =
              hit.hit_role === 'title' ? '标题' : hit.hit_role === 'user' ? '用户' : '助手';
            const roleClass =
              hit.hit_role === 'title'
                ? 'bg-emerald-100 dark:bg-emerald-900/40 text-emerald-700 dark:text-emerald-300'
                : hit.hit_role === 'user'
                  ? 'bg-blue-100 dark:bg-blue-900/40 text-blue-700 dark:text-blue-300'
                  : 'bg-violet-100 dark:bg-violet-900/40 text-violet-700 dark:text-violet-300';
            return (
              <button
                key={hit.sid}
                type="button"
                onClick={() => target && onSelect(target)}
                className="w-full text-left px-3 py-2 rounded-lg border border-neutral-200 dark:border-neutral-700 bg-white dark:bg-neutral-900 hover:border-emerald-500 dark:hover:border-emerald-500 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500"
              >
                <div className="flex items-center gap-2">
                  <span
                    className={`text-[10px] font-semibold px-1.5 rounded flex-shrink-0 ${roleClass}`}
                  >
                    {roleLabel}
                  </span>
                  <TruncatedText
                    text={hit.title}
                    className="truncate text-sm text-neutral-900 dark:text-neutral-100"
                  />
                </div>
                <div className="mt-1 text-xs text-neutral-500 dark:text-neutral-400 line-clamp-2">
                  {hit.hit_snippet}
                </div>
                <div className="mt-1 text-[11px] text-neutral-400">
                  {formatMessageTime(hit.updated)}
                </div>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

interface SessionSidebarProps {
  sessions: Session[];
  currentSession: Session | null;
  user: User | null;
  workDir: string;
  isMobile: boolean;
  wsStatus?: 'connecting' | 'connected' | 'disconnected' | 'closed';
  /** Agent 当前连接到的 Gateway URL；空串表示未配置 / 未连接（隐藏图标）。 */
  gatewayUrl?: string;
  /** 仅剥协议与端口后的 Gateway 域名 / IP，供 tooltip / aria-label 显示。 */
  gwHost?: string;
  streamingIds: Set<string>;
  sidebarOpen: boolean;
  sidebarWidth: number;
  openMenuId: string | null;
  userMenuOpen: boolean;
  sidebarRef: RefObject<HTMLDivElement | null>;
  userMenuRef: RefObject<HTMLDivElement | null>;
  onCloseSidebar: () => void;
  onNewSession: () => void;
  /** 在当前 session 的项目目录下开一个新 session（跳过 picker）；菜单项按 session.proj 存在性条件渲染。 */
  onNewSessionInProj: (s: Session) => void;
  onSessionSelect: (s: Session) => void;
  onDeleteSession: (id: string) => void;
  onTogglePinSession: (id: string) => void;
  onRenameSession: (id: string, currentTitle: string) => void;
  onStopSession: (id: string) => void;
  onShowTokenUsage: (id: string, title: string) => void;
  onToggleMenu: (id: string | null) => void;
  onToggleUserMenu: (open: boolean) => void;
  onLogout: () => void;
}

export function SessionSidebar({
  sessions,
  currentSession,
  user,
  workDir,
  isMobile,
  sidebarOpen,
  sidebarWidth,
  openMenuId,
  userMenuOpen,
  sidebarRef,
  userMenuRef,
  onCloseSidebar,
  onNewSession,
  onNewSessionInProj,
  onSessionSelect,
  onDeleteSession,
  onTogglePinSession,
  onRenameSession,
  onStopSession,
  onShowTokenUsage,
  onToggleMenu,
  onToggleUserMenu,
  onLogout,
  wsStatus = 'disconnected',
  gatewayUrl = '',
  gwHost = '',
  streamingIds,
}: SessionSidebarProps) {
  const sessionGroups = groupSessionsByDate(sessions);
  // 顶部 logo 尺寸锚点：与 Logo 组件 DEFAULT_RATIO=0.8 配合 → 文字 19.2px / lineHeight normal / weight 700
  // 改这里时同步看 frontend/components/icons/Logo.tsx
  const LOGO_SIZE = 24;
  const [agentName, setAgentName] = useState('');

  // === 会话搜索（后端 /api/sessions/search，per-user 30 天窗口）===
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [searching, setSearching] = useState(false);
  const searchInputRef = useRef<HTMLInputElement>(null);
  // 请求代次：只允许最新一次请求的结果落地（防竞态）
  const searchSeqRef = useRef(0);

  // 展开时自动聚焦输入框
  useEffect(() => {
    if (searchOpen) searchInputRef.current?.focus();
  }, [searchOpen]);

  // 关闭搜索：清空查询、作废在途请求并收起（再次点图标 / Esc 都走这里）
  const closeSearch = () => {
    setSearchOpen(false);
    setSearchQuery('');
    setDebouncedQuery('');
    searchSeqRef.current += 1;
    setSearchHits([]);
    setSearching(false);
  };
  useEscape(closeSearch, searchOpen);

  // 250ms 防抖
  useEffect(() => {
    const t = setTimeout(() => setDebouncedQuery(searchQuery), 250);
    return () => clearTimeout(t);
  }, [searchQuery]);
  // debouncedQuery < 2 字符 → 清空不发请求；≥ 2 → 调后端，按代次防竞态
  useEffect(() => {
    const q = debouncedQuery.trim();
    const seq = ++searchSeqRef.current;
    if (q.length < 2) {
      setSearchHits([]);
      setSearching(false);
      return;
    }
    setSearching(true);
    searchSessions(q).then(
      (hits) => {
        if (searchSeqRef.current !== seq) return;
        setSearchHits(hits);
        setSearching(false);
      },
      () => {
        if (searchSeqRef.current !== seq) return;
        setSearchHits([]);
        setSearching(false);
      },
    );
  }, [debouncedQuery]);

  const { isDark } = useTheme();

  const viaGateway = isViaGateway();
  const agentVisual = viaGateway && agentName ? getAgentVisual(agentName) : null;

  useEffect(() => {
    fetchCurrentAgentName().then(setAgentName);
  }, []);

  return (
    <>
      {isMobile && sidebarOpen && (
        <div className="fixed inset-0 bg-black/50 z-20 select-none" onClick={onCloseSidebar} />
      )}
      <div
        ref={sidebarRef}
        className={`flex flex-col select-none border-r border-neutral-200 dark:border-neutral-800 transition-all duration-300 overflow-hidden bg-neutral-50 dark:bg-neutral-900 ${
          isMobile
            ? `fixed top-0 left-0 h-full z-30 w-full ${sidebarOpen ? '' : '-translate-x-full'}`
            : sidebarOpen
              ? ''
              : 'w-0'
        }`}
        style={{ width: sidebarOpen ? sidebarWidth : 0 }}
      >
        <div className="p-3 space-y-2 flex-shrink-0">
          <div className="flex items-center justify-between px-2 py-1">
            {viaGateway && agentName && agentVisual ? (
              <span className="inline-flex items-center gap-2 min-w-0" title={agentName}>
                <Logo
                  size={LOGO_SIZE}
                  iconColor={isDark ? agentVisual.darkHex : agentVisual.hex}
                  showText={false}
                />

                <span
                  className={`truncate ${agentVisual.colorClass}`}
                  style={{
                    fontSize: `${LOGO_SIZE * 0.8}px`,
                    fontWeight: 700,
                    lineHeight: 'normal',
                    whiteSpace: 'nowrap',
                  }}
                >
                  {agentName}
                </span>

                {gatewayUrl && (
                  <GatewayBadge
                    url={gatewayUrl}
                    host={gwHost}
                    colorClass={agentVisual.colorClass}
                    hoverClass="hover:text-neutral-900 dark:hover:text-neutral-100"
                  />
                )}
              </span>
            ) : (
              <div className="flex items-center gap-1 min-w-0">
                <Logo size={LOGO_SIZE} showText={false} />

                <span
                  className="text-neutral-900 dark:text-neutral-100"
                  style={{
                    fontSize: `${LOGO_SIZE * 0.8}px`,
                    fontWeight: 700,
                    lineHeight: 'normal',
                    whiteSpace: 'nowrap',
                  }}
                >
                  Bot.any
                </span>

                {gatewayUrl && (
                  <GatewayBadge
                    url={gatewayUrl}
                    host={gwHost}
                    colorClass="text-neutral-900 dark:text-neutral-100"
                    hoverClass="hover:text-emerald-600 dark:hover:text-emerald-400"
                  />
                )}
              </div>
            )}
            <div className="flex items-center gap-1 flex-shrink-0">
              <ThemeToggle size={16} />
              <button
                type="button"
                onClick={() => (searchOpen ? closeSearch() : setSearchOpen(true))}
                className={`h-7 w-7 flex items-center justify-center rounded-md transition-colors cursor-pointer ${
                  searchOpen
                    ? 'bg-emerald-100 dark:bg-emerald-900/40 text-emerald-700 dark:text-emerald-300'
                    : 'text-neutral-500 hover:text-neutral-700 dark:hover:text-neutral-300 hover:bg-neutral-100 dark:hover:bg-neutral-800'
                }`}
                title="搜索会话"
                aria-label="搜索会话"
                aria-pressed={searchOpen}
                data-testid="session-search-toggle"
              >
                <SearchOutlineIcon size={20} />
              </button>
            </div>
          </div>
          <Button variant="outline" className="w-full justify-center" onClick={onNewSession}>
            <PlusCircleIcon />
            <span className="text-base">新会话</span>
          </Button>
        </div>
        <div className="flex-1 relative overflow-hidden">
          {searchOpen && (
            <div className="absolute top-2 left-3 right-3 z-10">
              <div className="flex items-center gap-2 bg-white dark:bg-neutral-800 border border-emerald-500 dark:border-emerald-600 rounded-lg shadow-lg px-2.5 h-9">
                <SearchIcon size={15} className="text-neutral-400 flex-shrink-0" />
                <input
                  ref={searchInputRef}
                  type="text"
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder="搜索会话（标题/正文）"
                  aria-label="搜索会话"
                  className="flex-1 bg-transparent outline-none text-sm text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400"
                />
              </div>
              <p className="mt-1.5 px-1 text-[11px] leading-relaxed text-neutral-400 dark:text-neutral-500">
                仅搜索最近 30 天数据，更早数据
                <a
                  href="/settings?tab=archive"
                  className="text-emerald-600 hover:underline dark:text-emerald-500"
                >
                  已归档
                </a>
                。
              </p>
            </div>
          )}
          <div className={`h-full overflow-y-auto px-3 ${searchOpen ? 'pt-[96px]' : ''}`}>
            {searchOpen ? (
              <SearchResults
                query={debouncedQuery}
                hits={searchHits}
                sessions={sessions}
                loading={searching}
                onSelect={(s) => {
                  onSessionSelect(s);
                  closeSearch();
                }}
              />
            ) : (
              sessionGroups.map((group) => (
                <div key={group.key} className="mb-2">
                  {group.label && (
                    <div className="flex items-center gap-1.5 px-3 pt-1 pb-1.5 select-none">
                      <span
                        className={`w-1 h-3 rounded-sm ${GROUP_STYLE[group.key].bar}`}
                        aria-hidden="true"
                      />
                      <span
                        className={`text-xs font-bold tracking-wide ${GROUP_STYLE[group.key].label}`}
                      >
                        {group.label}
                      </span>
                      <span
                        className={`text-[10px] font-semibold px-1.5 rounded ${GROUP_STYLE[group.key].badge}`}
                      >
                        {group.items.length}
                      </span>
                    </div>
                  )}
                  <div className="space-y-1.5">
                    {group.items.map((session) => {
                      const isActive = currentSession?.id === session.id;
                      const menuOpen = openMenuId === session.id;
                      const isStreaming = streamingIds.has(session.id);
                      // 置顶会话按自身日期分组取色，其余用所在组配色
                      const timeStyle =
                        group.key === 'pinned'
                          ? GROUP_STYLE[dateGroupKey(session.timestamp)].time
                          : GROUP_STYLE[group.key].time;
                      // proj 目录 basename（会话卡时间行显示）；有真实 proj 时展示
                      const projName = session.proj
                        ? (session.proj.split('/').filter(Boolean).pop() ?? session.proj)
                        : '';
                      // session 历史文件完整路径；workDir 未返回时回退只复制 session.id
                      const sessionPath =
                        user && workDir
                          ? `${workDir}/users/${user.login}/${session.id}/history.jsonl`
                          : session.id;
                      // 状态矩阵：
                      //   unread        -> 红底（未读，与 streaming 互斥）
                      //   active+stream -> 浅灰填充 + 右上角呼吸红点
                      //   active        -> 浅灰填充
                      //   bg+stream     -> 灰描边 + 右上角呼吸红点（后台 streaming）
                      //   bg            -> 无填充 + hover
                      return (
                        <div key={session.id} className="relative group" data-session-menu>
                          {session.pinned && (
                            <span
                              title="已置顶"
                              className="pointer-events-none absolute left-1.5 top-1.5 z-10 text-neutral-500 dark:text-neutral-400"
                            >
                              <PinFillIcon size={12} aria-hidden="true" />
                            </span>
                          )}
                          {/* biome-ignore lint/a11y/useSemanticElements: 内嵌 button 会产生 button-in-button 无效嵌套 */}
                          <div
                            role="button"
                            tabIndex={0}
                            aria-label={`打开会话 ${session.title || NEW_SESSION_TITLE}`}
                            onClick={() => onSessionSelect(session)}
                            onKeyDown={(e) => {
                              if (e.key === 'Enter' || e.key === ' ') {
                                e.preventDefault();
                                onSessionSelect(session);
                              }
                            }}
                            className={`relative w-full text-left pl-3 pr-9 py-2 rounded-lg text-sm transition-colors cursor-pointer flex items-center gap-2.5 overflow-hidden focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 focus-visible:ring-offset-1 dark:focus-visible:ring-offset-neutral-900 ${badgeClass(session, isActive, isStreaming)}`}
                          >
                            <button
                              type="button"
                              className="shrink-0 rounded p-0.5 hover:bg-neutral-200 dark:hover:bg-neutral-700 cursor-pointer text-neutral-600 dark:text-neutral-500"
                              title={`${session.ctxPct !== undefined ? `上下文占用 ${session.ctxPct}% · ` : ''}复制会话路径：${sessionPath}`}
                              aria-label={`${session.ctxPct !== undefined ? `上下文占用 ${session.ctxPct}% · ` : ''}复制会话路径 ${sessionPath}`}
                              onClick={(e) => {
                                e.stopPropagation();
                                copySessionPathWithToast(sessionPath);
                              }}
                            >
                              <ChatIcon size={18} className="pointer-events-none" />
                            </button>
                            <div className="flex-1 min-w-0">
                              <TruncatedText
                                text={session.title || NEW_SESSION_TITLE}
                                className="truncate"
                              />
                              <div className="text-[13px] truncate mt-1 text-neutral-400">
                                {projName && (
                                  <>
                                    <span
                                      className={`font-mono ${isActive ? timeStyle : 'text-neutral-900 dark:text-neutral-100'}`}
                                      title={session.proj}
                                    >
                                      {projName}
                                    </span>
                                    <span> · </span>
                                  </>
                                )}
                                <span className={timeStyle}>{session.updatedAt}</span>
                              </div>
                            </div>
                            {session.ctxPct !== undefined && (
                              <span className="ctx-bar" aria-hidden="true">
                                <span
                                  style={{ clipPath: `inset(0 ${100 - session.ctxPct}% 0 0)` }}
                                />
                              </span>
                            )}
                            {isStreaming && (
                              <span
                                aria-hidden="true"
                                className="pointer-events-none absolute right-[10px] top-[10px] z-10 w-2 h-2"
                              >
                                <span className="absolute inset-0 rounded-full bg-rose-500 dark:bg-rose-400" />
                                <span className="absolute inset-0 rounded-full border border-rose-500 dark:border-rose-400 animate-breathe" />
                              </span>
                            )}
                          </div>
                          <div
                            className={`absolute right-1 top-1/2 -translate-y-1/2 flex items-center gap-0.5 transition-opacity ${
                              isActive || menuOpen
                                ? 'opacity-100'
                                : 'opacity-0 group-hover:opacity-100'
                            }`}
                          >
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                onToggleMenu(menuOpen ? null : session.id);
                              }}
                              className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 text-neutral-500`}
                              aria-label="更多操作"
                              title="更多操作"
                            >
                              <ThreeDotsIcon size={14} />
                            </button>
                          </div>
                          {menuOpen && (
                            <div
                              className="absolute right-1 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-20 min-w-[140px]"
                              data-session-menu-popup
                            >
                              {isStreaming && (
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    onStopSession(session.id);
                                  }}
                                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                                >
                                  <StopCircleIcon size={14} />
                                  <span>停止</span>
                                </button>
                              )}
                              {projName && (
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    onNewSessionInProj(session);
                                    onToggleMenu(null);
                                  }}
                                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                                >
                                  <PlusCircleIcon size={14} />
                                  <span>开新会话</span>
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onTogglePinSession(session.id);
                                  onToggleMenu(null);
                                }}
                                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                              >
                                <PinIcon size={14} />
                                <span>{session.pinned ? '取消置顶' : '置顶会话'}</span>
                              </button>
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onShowTokenUsage(session.id, session.title);
                                  onToggleMenu(null);
                                }}
                                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                              >
                                <CoinIcon size={14} />
                                <span>词元消耗</span>
                              </button>
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onRenameSession(session.id, session.title);
                                  onToggleMenu(null);
                                }}
                                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                              >
                                <PenIcon size={14} />
                                <span>重命名</span>
                              </button>
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onDeleteSession(session.id);
                                }}
                                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400 flex items-center gap-2"
                              >
                                <TrashIcon size={14} />
                                <span>删除</span>
                              </button>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
        <div className="px-2 pb-2 relative" ref={userMenuRef}>
          <button
            type="button"
            onClick={() => onToggleUserMenu(!userMenuOpen)}
            className="w-full text-left px-3 py-2 rounded-lg text-sm truncate transition-colors hover:bg-neutral-50 dark:hover:bg-neutral-800 flex items-center gap-3"
          >
            <div className="w-8 h-8 rounded-full bg-neutral-200 dark:bg-neutral-700 flex items-center justify-center flex-shrink-0">
              {user?.name?.[0] || user?.login?.[0] || '👤'}
            </div>
            <div className="flex-1 min-w-0">
              <div
                className="flex items-center gap-1.5 min-w-0"
                title={
                  wsStatus === 'connected'
                    ? 'WebSocket 已连接'
                    : wsStatus === 'connecting'
                      ? 'WebSocket 连接中'
                      : wsStatus === 'disconnected'
                        ? 'WebSocket 已断开'
                        : ''
                }
              >
                <div className="text-sm font-medium truncate">
                  {user?.name || user?.login || '加载中...'}
                </div>
                {/* WebSocket 连接状态点 (用户名右侧紧跟) */}
                <span
                  aria-hidden="true"
                  className={`flex-shrink-0 w-2.5 h-2.5 -mt-[8px] ml-px rounded-full ring-2 ring-white dark:ring-neutral-900 ${
                    wsStatus === 'connected'
                      ? 'bg-green-500'
                      : wsStatus === 'connecting'
                        ? 'bg-yellow-500 animate-pulse'
                        : wsStatus === 'disconnected'
                          ? 'bg-red-500'
                          : 'invisible'
                  }`}
                />
              </div>
              <div className="text-xs text-neutral-500 truncate">{user?.login || ''}</div>
            </div>
            <ThreeDotsIcon />
          </button>
          {userMenuOpen && (
            <div className="absolute left-2 right-2 bottom-full mb-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10">
              <button
                type="button"
                onClick={() => {
                  onToggleUserMenu(false);
                  window.location.href = '/settings';
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 flex items-center gap-2"
              >
                <GearIcon />
                <span>系统设置</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  onToggleUserMenu(false);
                  window.location.href = '/scheduled-tasks';
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 flex items-center gap-2"
              >
                <ClockIcon size={16} />
                <span>定时任务</span>
              </button>
              <button
                type="button"
                onClick={() => {
                  onToggleUserMenu(false);
                  onLogout();
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 flex items-center gap-2 text-red-600 dark:text-red-400"
              >
                <BoxArrowRightIcon />
                <span>退出登录</span>
              </button>
            </div>
          )}
        </div>
      </div>
    </>
  );
}

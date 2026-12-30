import { useEffect, useMemo, useRef, useState } from 'react';
import {
  ChatIcon,
  Logo,
  PaperPlaneIcon,
  PersonIcon,
  PlusCircleIcon,
  RobotIcon,
  UserListIcon,
} from '@/components/icons';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { getAgentVisual } from '@/lib/agent-identity';
import { RESIZE_HANDLE_CLASS } from '@/lib/layout';
import { useSidebarResize } from '@/pages/agent/chat/use-sidebar-resize';

// 聊天室当前为 mock：频道/成员/消息均为假数据，用于讨论排版细节。
// 视觉严格沿用 agent chat 的侧栏/头部/消息区/输入区元素与样式。

interface Member {
  uuid: string;
  nickname: string;
  online: boolean;
  /** agent 参与者：owner = agents.name；人参与者：undefined */
  owner?: string;
  /** 人参与者：认证所用 agent 名 */
  authAgent?: string;
  /** 人参与者：该 agent 侧登录名 */
  authLogin?: string;
}

interface Message {
  id: string;
  senderUuid: string;
  content: string;
  time: string;
}

interface Channel {
  id: string;
  name: string;
  memo: string;
  lastTime: string;
  unread: number;
  members: Member[];
  messages: Message[];
}

const ME: Member = {
  uuid: 'me',
  nickname: '我',
  online: true,
  authLogin: 'user1',
  authAgent: 'agent1',
};

const MOCK_CHANNELS: Channel[] = [
  {
    id: 'c1',
    name: '产品讨论',
    memo: '讨论 Bot.any 聊天室的产品形态与交互细节',
    lastTime: '10:24',
    unread: 2,
    members: [
      ME,
      { uuid: 'u2', nickname: '小林', online: true, authLogin: 'lin', authAgent: 'agent1' },
      { uuid: 'u3', nickname: '阿May', online: true, authLogin: 'may', authAgent: 'agent2' },
      { uuid: 'a1', nickname: '小苗', online: true, owner: 'agent1' },
    ],
    messages: [
      {
        id: 'm1',
        senderUuid: 'u2',
        content: '大家早，今天把聊天室的排版定下来吧。',
        time: '10:02',
      },
      {
        id: 'm2',
        senderUuid: 'me',
        content: '好，我先按 agent chat 的风格搭了个骨架，左侧频道、右侧成员、中间聊天区。',
        time: '10:05',
      },
      { id: 'm3', senderUuid: 'u3', content: '成员列表要不要显示在线状态？', time: '10:12' },
      {
        id: 'm4',
        senderUuid: 'a1',
        content: '建议显示，用一个小圆点表示在线即可，不抢视觉。',
        time: '10:15',
      },
      {
        id: 'm5',
        senderUuid: 'u2',
        content: '同意，另外频道列表里未读数用红点更醒目。',
        time: '10:24',
      },
    ],
  },
  {
    id: 'c2',
    name: '技术交流',
    memo: 'gateway / agent 协议与实现细节',
    lastTime: '昨天',
    unread: 0,
    members: [
      ME,
      { uuid: 'u4', nickname: '老张', online: false, authLogin: 'zhang', authAgent: 'agent1' },
      { uuid: 'a2', nickname: '小苗', online: true, owner: 'agent2' },
    ],
    messages: [
      {
        id: 'm6',
        senderUuid: 'u4',
        content: 'gateway 的 participants 表已经建好了。',
        time: '昨天 16:40',
      },
      {
        id: 'm7',
        senderUuid: 'me',
        content: '收到，登录后按 (auth_agent, auth_login) 查是否已登记。',
        time: '昨天 16:42',
      },
    ],
  },
  {
    id: 'c3',
    name: '闲聊灌水',
    memo: '随便聊聊',
    lastTime: '周一',
    unread: 0,
    members: [
      ME,
      { uuid: 'u5', nickname: '小美', online: false, authLogin: 'mei', authAgent: 'agent3' },
    ],
    messages: [{ id: 'm8', senderUuid: 'u5', content: '周末愉快～', time: '周一 09:00' }],
  },
];

function Avatar({ name, size = 28, online }: { name: string; size?: number; online?: boolean }) {
  const visual = getAgentVisual(name);
  return (
    <span className="relative shrink-0" style={{ width: size, height: size }}>
      <span
        className={`flex items-center justify-center rounded-full font-semibold text-white ${visual.bgClass}`}
        style={{ width: size, height: size, fontSize: size * 0.45 }}
        aria-hidden="true"
      >
        {name.charAt(0).toUpperCase()}
      </span>
      {online && (
        <span
          className="absolute -top-0.5 -right-0.5 w-2.5 h-2.5 rounded-full bg-emerald-500 ring-2 ring-neutral-50 dark:ring-neutral-900"
          title="在线"
        />
      )}
    </span>
  );
}

// 频道卡片配色与 agent chat 的会话卡片一致（选中 teal 描边，未选中中性描边）。
function channelBadgeClass(active: boolean): string {
  if (active) return 'bg-white dark:bg-neutral-900 border border-teal-600 dark:border-teal-500';
  return 'bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-700/70 hover:border-neutral-300 dark:hover:border-neutral-600';
}

const MEMBER_MIN_WIDTH = 180;
const MEMBER_MAX_WIDTH = 400;
const MEMBER_DEFAULT_WIDTH = 224;

function ChatroomPage() {
  const [channels, setChannels] = useState<Channel[]>(MOCK_CHANNELS);
  const [activeChannelId, setActiveChannelId] = useState<string | null>(null);
  const [showMembers, setShowMembers] = useState(true);
  const [draft, setDraft] = useState('');
  const [localMessages, setLocalMessages] = useState<Record<string, Message[]>>({});
  const [newChannelOpen, setNewChannelOpen] = useState(false);
  const [newChannelName, setNewChannelName] = useState('');
  const [newChannelMemo, setNewChannelMemo] = useState('');
  const [newChannelError, setNewChannelError] = useState('');
  const listRef = useRef<HTMLDivElement>(null);

  // 左侧频道栏：复用 agent chat 的侧栏宽度/拖拽/移动端逻辑。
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

  // 当前用户：登录/登记成功后写入 sessionStorage 的昵称；缺失时回退到默认。
  const me = useMemo<Member>(() => {
    let nickname = ME.nickname;
    try {
      const raw = sessionStorage.getItem('bty-chat-participant');
      const p = raw ? JSON.parse(raw) : null;
      if (p && typeof p.nickname === 'string' && p.nickname) nickname = p.nickname;
    } catch {
      // sessionStorage 不可用时用默认昵称
    }
    return { ...ME, nickname };
  }, []);

  const activeChannel = useMemo(
    () => channels.find((c) => c.id === activeChannelId) ?? null,
    [channels, activeChannelId],
  );

  const messages = useMemo(
    () =>
      activeChannel ? [...activeChannel.messages, ...(localMessages[activeChannel.id] ?? [])] : [],
    [activeChannel, localMessages],
  );

  const send = () => {
    if (!activeChannel) return;
    const text = draft.trim();
    if (!text) return;
    const msg: Message = {
      id: `local-${Date.now()}`,
      senderUuid: me.uuid,
      content: text,
      time: new Date().toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }),
    };
    setLocalMessages((prev) => ({
      ...prev,
      [activeChannel.id]: [...(prev[activeChannel.id] ?? []), msg],
    }));
    setDraft('');
    requestAnimationFrame(() => {
      listRef.current?.scrollTo({ top: listRef.current.scrollHeight, behavior: 'smooth' });
    });
  };

  // 新建频道：mock 阶段仅在本地插入频道列表并选中。
  const openNewChannel = () => {
    setNewChannelName('');
    setNewChannelMemo('');
    setNewChannelError('');
    setNewChannelOpen(true);
  };
  const createChannel = () => {
    const name = newChannelName.trim();
    if (!name) {
      setNewChannelError('请输入频道名称');
      return;
    }
    const id = `c-${Date.now()}`;
    const channel: Channel = {
      id,
      name,
      memo: newChannelMemo.trim(),
      lastTime: '刚刚',
      unread: 0,
      members: [me],
      messages: [],
    };
    setChannels((prev) => [channel, ...prev]);
    setActiveChannelId(id);
    setNewChannelOpen(false);
  };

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
              <span className="inline-flex items-center gap-2 min-w-0">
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
              <div className="space-y-1.5">
                {channels.map((channel) => {
                  const active = channel.id === activeChannel?.id;
                  return (
                    <button
                      type="button"
                      key={channel.id}
                      onClick={() => setActiveChannelId(channel.id)}
                      className={`relative w-full text-left pl-3 pr-3 py-2 rounded-lg text-sm transition-colors cursor-pointer flex items-center gap-2.5 overflow-hidden focus:outline-none focus-visible:ring-2 focus-visible:ring-blue-500 focus-visible:ring-offset-1 dark:focus-visible:ring-offset-neutral-900 ${channelBadgeClass(active)}`}
                    >
                      <span className="shrink-0 text-neutral-600 dark:text-neutral-500">
                        <ChatIcon size={18} />
                      </span>
                      <div className="flex-1 min-w-0">
                        <div className="truncate text-neutral-900 dark:text-neutral-100">
                          {channel.name}
                        </div>
                        <div className="text-[13px] truncate mt-1 text-neutral-400">
                          {channel.messages.length > 0 && (
                            <>
                              <span>{channel.messages[channel.messages.length - 1].content}</span>
                              <span> · </span>
                            </>
                          )}
                          <span>{channel.lastTime}</span>
                        </div>
                      </div>
                      {channel.unread > 0 && (
                        <span className="shrink-0 min-w-[18px] h-[18px] px-1 rounded-full bg-red-500 text-white text-[11px] flex items-center justify-center">
                          {channel.unread}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
          {/* 底部当前用户（沿用 agent chat 用户区样式） */}
          <div className="px-2 pb-2 relative">
            <div className="w-full text-left px-3 py-2 rounded-lg text-sm truncate flex items-center gap-3">
              <div className="w-8 h-8 rounded-full bg-neutral-200 dark:bg-neutral-700 flex items-center justify-center flex-shrink-0 text-neutral-700 dark:text-neutral-200">
                {me.nickname.charAt(0).toUpperCase()}
              </div>
              <div className="flex-1 min-w-0">
                <div className="text-sm font-medium truncate">{me.nickname}</div>
              </div>
            </div>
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
                  {messages.map((msg) => {
                    const mine = msg.senderUuid === me.uuid;
                    const senderMember = activeChannel.members.find(
                      (m) => m.uuid === msg.senderUuid,
                    );
                    const sender = senderMember?.nickname ?? '未知';
                    if (mine) {
                      return (
                        <div key={msg.id} className="flex justify-end">
                          <div className="max-w-xl sm:max-w-2xl px-4 py-2 rounded-lg bg-primary text-white">
                            <div className="whitespace-pre-wrap break-words">{msg.content}</div>
                            <div className="text-xs mt-1 text-primary-100 flex items-center gap-2">
                              <span>{msg.time}</span>
                            </div>
                          </div>
                        </div>
                      );
                    }
                    return (
                      <div key={msg.id} className="flex justify-start gap-2.5">
                        <Avatar name={sender} size={32} />
                        <div className="max-w-xl sm:max-w-2xl w-full">
                          <div className="text-xs font-medium text-neutral-500 dark:text-neutral-400 mb-1">
                            {sender}
                          </div>
                          <div className="px-4 py-2 rounded-lg bg-neutral-100 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100">
                            <div className="whitespace-pre-wrap break-words">{msg.content}</div>
                            <div className="flex items-center gap-2 text-xs mt-1 text-neutral-400">
                              <span>{msg.time}</span>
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
                <div className="max-w-3xl mx-auto">
                  <div className="relative border border-neutral-300 dark:border-neutral-700 rounded-2xl bg-white dark:bg-neutral-900 shadow-sm focus-within:border-primary transition-colors select-none">
                    <textarea
                      autoComplete="off"
                      value={draft}
                      onChange={(e) => setDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && !e.shiftKey) {
                          e.preventDefault();
                          send();
                        }
                      }}
                      placeholder="输入消息...（Enter 发送，Shift+Enter 换行）"
                      rows={1}
                      className="block w-full resize-none bg-transparent outline-none px-4 pt-3 pb-2 text-base leading-6 min-h-[64px] max-h-[192px] text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400"
                    />
                    <div className="flex items-center justify-end gap-1 px-2 pb-2">
                      <Button
                        onClick={send}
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
                    <Logo size={48} />
                    <h1 className="mt-4 text-2xl font-bold text-neutral-900 dark:text-neutral-100">
                      欢迎光临 Bot.any 聊天室
                    </h1>
                    <p className="mt-2 text-neutral-500 dark:text-neutral-400">
                      从左侧选择一个频道开始聊天，或新建一个频道。
                    </p>
                    <Button className="mt-6" onClick={openNewChannel}>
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

        {/* 右侧：成员列表（可拖拽宽度） */}
        {activeChannel && showMembers && (
          <>
            <div
              className={`${RESIZE_HANDLE_CLASS} select-none ${memberResizing ? 'bg-primary' : ''}`}
              onMouseDown={startMemberResize}
            />
            <aside
              className="flex flex-col select-none border-l border-neutral-200 dark:border-neutral-800 bg-neutral-50 dark:bg-neutral-900 overflow-hidden"
              style={{ width: memberWidth }}
            >
              <div className="h-12 flex items-center px-4 border-b border-neutral-200 dark:border-neutral-800 flex-shrink-0">
                <span className="text-sm font-semibold text-neutral-700 dark:text-neutral-200">
                  成员
                </span>
                <span className="ml-1.5 text-xs text-neutral-400">
                  {activeChannel.members.length}
                </span>
              </div>
              <div className="flex-1 overflow-y-auto p-2 space-y-0.5">
                {activeChannel.members.map((member) => {
                  const name = member.uuid === me.uuid ? me.nickname : member.nickname;
                  const isAgent = !!member.owner;
                  const identity = isAgent
                    ? (member.owner ?? '')
                    : `${member.authLogin ?? ''}@${member.authAgent ?? ''}`;
                  return (
                    <div
                      key={member.uuid}
                      className="flex items-center gap-2 px-2 py-1.5 rounded-lg hover:bg-neutral-100 dark:hover:bg-neutral-800"
                    >
                      <Avatar name={name} size={28} online={member.online} />
                      <div className="flex-1 min-w-0">
                        <div className="truncate text-sm text-neutral-700 dark:text-neutral-200">
                          {name}
                        </div>
                        <div className="flex items-center gap-1 truncate text-xs text-neutral-400">
                          {isAgent ? (
                            <RobotIcon size={12} className="shrink-0" />
                          ) : (
                            <PersonIcon size={12} className="shrink-0" />
                          )}
                          <span className="truncate">{identity}</span>
                        </div>
                      </div>
                    </div>
                  );
                })}
              </div>
            </aside>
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
                if (e.key === 'Enter') createChannel();
                if (e.key === 'Escape') setNewChannelOpen(false);
              }}
              className="w-full text-base"
              placeholder="频道名称"
              autoFocus
            />
            <Input
              type="text"
              autoComplete="off"
              value={newChannelMemo}
              onChange={(e) => setNewChannelMemo(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') createChannel();
                if (e.key === 'Escape') setNewChannelOpen(false);
              }}
              className="w-full text-base"
              placeholder="频道说明（可选）"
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
              <Button size="sm" onClick={createChannel}>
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

import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { ChevronLeftIcon, CloseIcon } from '@/components/icons';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { CONTROL_H } from '@/components/ui/control';
import { useClickOutside } from '@/hooks/use-click-outside';
import { getUser, type User, type Vendor } from '@/lib/api';
import { MOBILE_BREAKPOINT } from '@/lib/layout';
import { AccountTab } from './account-tab';
import { ArchiveTab } from './archive-tab';
import { ChatParamsTab } from './chat-params-tab';
import { ChatroomRolesTab } from './chatroom-roles-tab';
import { HealthTab } from './health-tab';
import { KeysTab } from './keys-tab';
import { LLMTab } from './llm-tab';
import { ModelSelectTab } from './model-select-tab';
import { PromptTab } from './prompt-tab';
import { RecommendTab } from './recommend-tab';
import { SkillTab } from './skill-tab';
import { SystemTab } from './system-tab';

interface TabItem {
  id: string;
  label: string;
  /** 仅管理员可见的 tab；非管理员不进入侧栏。 */
  adminOnly?: boolean;
  /** 子菜单项：父项点击展开/收起，子项切换内容。 */
  children?: TabItem[];
}

interface TabGroup {
  id: string;
  label?: string;
  items: TabItem[];
}

// 侧边栏按组展示：账户单独一组，其余归「对话能力」；「会话归档」放系统组末尾。
// 服务配置 / 工具配置 为全局配置且仅管理员可见；服务管理人人可见（非管理员只见全局只读项与自己
// 的个人配置）；技能与偏好人人可见。
const TAB_GROUPS: TabGroup[] = [
  { id: 'account', items: [{ id: 'account', label: '账户' }] },
  {
    id: 'dialogue',
    label: '对话能力',
    items: [
      { id: 'llm', label: '服务管理' },
      {
        id: 'prompt',
        label: '服务配置',
        adminOnly: true,
        children: [
          { id: 'system-prompt', label: '系统提示词' },
          { id: 'chat-params', label: '聊天参数' },
          { id: 'model-select', label: '模型选择' },
        ],
      },
      { id: 'keys', label: '工具配置', adminOnly: true },
      { id: 'skills', label: '技能与偏好' },
      { id: 'chatroom-roles', label: '聊天室角色' },
    ],
  },
  {
    id: 'system',
    label: '系统',
    items: [
      { id: 'register', label: '注册与更新', adminOnly: true },
      { id: 'health', label: '系统状态' },
      { id: 'archive', label: '会话归档' },
    ],
  },
];

// 含子项的 tab 一并展开，deep link 与顶栏标题都能命中子项。
const ALL_TABS = TAB_GROUPS.flatMap((g) =>
  g.items.flatMap((t) => (t.children ? [t, ...t.children] : [t])),
);
// 真正仅给 admin 看的 tab —— 静态列出，不依赖遍历时的 adminOnly 标记，
// 以免将来新增「既非 admin 可见也非全局」tab 时漏判。
const ADMIN_TABS = ['prompt', 'system-prompt', 'chat-params', 'model-select', 'keys', 'register'];

export default function SettingsPage() {
  const [activeTab, setActiveTab] = useState(() => {
    if (typeof window === 'undefined') return 'account';
    const params = new URLSearchParams(window.location.search);
    const t = params.get('tab');
    const valid = t && ALL_TABS.some((item) => item.id === t) ? t : 'account';
    // 父项「服务配置」本身不是内容页，deep link 归一化到第一个子项。
    return valid === 'prompt' ? 'chat-params' : valid;
  });
  // 默认展开「服务配置」的子菜单。
  const [expanded, setExpanded] = useState<Record<string, boolean>>({ prompt: true });

  const [selectedVendor, setSelectedVendor] = useState<Vendor | null>(null);
  // 系统页签下的两个子页：体检 / 推荐，默认体检。
  const [systemView, setSystemView] = useState<'health' | 'recommend'>('health');

  // 用户信息入 query 缓存；切 tab 时重新拉取（与原 fetchUsers 时机一致）
  const queryClient = useQueryClient();
  const usersQuery = useQuery({
    queryKey: ['settings-users'],
    queryFn: () => getUser(),
    staleTime: 0,
    select: (res) => ({
      currentUser: (res.data.user ?? null) as User | null,
      users: res.data.users ?? (res.data.user ? [res.data.user] : []),
      workDir: res.data.work_dir ?? '',
    }),
  });
  const currentUser = usersQuery.data?.currentUser ?? null;
  const users = usersQuery.data?.users ?? [];
  const loading = usersQuery.isPending;
  const error = usersQuery.error
    ? (usersQuery.error as { mesg?: string }).mesg || '获取用户信息失败'
    : '';
  // 供子面板刷新：重新拉取用户信息
  const fetchUsers = () => queryClient.invalidateQueries({ queryKey: ['settings-users'] });

  useEffect(() => {
    queryClient.invalidateQueries({ queryKey: ['settings-users'] });
  }, [activeTab, queryClient]);

  const [isMobile, setIsMobile] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const sidebarRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const checkMobile = () => setIsMobile(window.innerWidth < MOBILE_BREAKPOINT);
    checkMobile();
    window.addEventListener('resize', checkMobile);
    return () => window.removeEventListener('resize', checkMobile);
  }, []);

  useClickOutside(
    sidebarRef,
    (e) => {
      if ((e.target as HTMLElement).closest('.settings-content')) setSidebarOpen(false);
    },
    isMobile && sidebarOpen,
  );

  const isAdmin = currentUser?.admin === '1';

  // URL deep link 兜底：非 admin 撞到 adminOnly tab 时回 account。
  useEffect(() => {
    if (!currentUser) return;
    if (!isAdmin && ADMIN_TABS.includes(activeTab)) {
      setActiveTab('account');
    }
  }, [activeTab, isAdmin, currentUser]);

  const visibleGroups = TAB_GROUPS.map((g) => ({
    ...g,
    items: g.items.filter((t) => !t.adminOnly || isAdmin),
  })).filter((g) => g.items.length > 0);
  const activeLabel = ALL_TABS.find((t) => t.id === activeTab)?.label || '';

  const handleTabSelect = (tabId: string) => {
    setActiveTab(tabId);
    setSelectedVendor(null);
    // 同步 URL，刷新/分享链接时能回到当前 tab
    window.history.replaceState(null, '', `/settings?tab=${tabId}`);
    if (isMobile) setSidebarOpen(false);
  };

  return (
    <div className="flex flex-col h-screen bg-neutral-50 dark:bg-neutral-950">
      <div className="grid grid-cols-[auto_1fr_auto] sm:grid-cols-3 items-center h-14 px-2 sm:px-4 border-b border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 flex-shrink-0">
        <div className="flex items-center">
          <Button
            variant="ghost"
            size="sm"
            onClick={() => setSidebarOpen(!sidebarOpen)}
            className="md:hidden"
          >
            ☰
          </Button>
          <button
            type="button"
            onClick={() => (window.location.href = '/chat')}
            className={`hidden md:flex items-center gap-1 ${CONTROL_H} px-3 rounded-md text-base font-medium hover:bg-neutral-100 hover:text-neutral-900 dark:hover:bg-neutral-800 dark:hover:text-neutral-50 transition-colors`}
          >
            <ChevronLeftIcon size={16} />
            <span className="self-center">返回</span>
          </button>
        </div>
        <div className="flex items-center justify-center min-w-0 gap-1">
          <span className="text-lg font-semibold whitespace-nowrap sm:flex-none sm:text-left sm:truncate">
            {selectedVendor && activeTab === 'llm' ? selectedVendor.name : activeLabel}
          </span>
        </div>
        <div className="flex items-center justify-end gap-1">
          <ThemeToggle />
          <Button
            variant="ghost"
            size="sm"
            onClick={() => (window.location.href = '/chat')}
            className="md:hidden"
            aria-label="关闭"
          >
            <CloseIcon size={20} />
          </Button>
        </div>
      </div>
      <div className="flex flex-1 overflow-hidden relative">
        {isMobile && sidebarOpen && (
          <div
            className="fixed inset-0 top-14 bg-black/50 z-20"
            onClick={() => setSidebarOpen(false)}
          />
        )}
        <div
          ref={sidebarRef}
          className={`border-r border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-3 flex-shrink-0 transition-all duration-300 overflow-y-auto ${
            isMobile
              ? `fixed top-14 left-0 h-[calc(100vh-3.5rem)] z-30 w-52 ${sidebarOpen ? '' : '-translate-x-full'}`
              : 'w-52'
          }`}
        >
          {visibleGroups.map((group, gi) => (
            <div key={group.id} className={gi > 0 ? 'mt-4' : ''}>
              {group.label && (
                <div className="px-4 py-1 text-xs font-medium text-neutral-400 dark:text-neutral-500 uppercase tracking-wide">
                  {group.label}
                </div>
              )}
              <div className="space-y-1">
                {group.items.map((tab) => (
                  <div key={tab.id}>
                    {tab.children ? (
                      <>
                        <button
                          type="button"
                          onClick={() =>
                            setExpanded((prev) => ({ ...prev, [tab.id]: !prev[tab.id] }))
                          }
                          className={`w-full flex items-center justify-between px-4 py-3 rounded-lg text-base transition-colors ${
                            tab.children.some((c) => c.id === activeTab)
                              ? 'bg-neutral-100 dark:bg-neutral-800 font-medium'
                              : 'hover:bg-neutral-50 dark:hover:bg-neutral-800'
                          }`}
                        >
                          <span>{tab.label}</span>
                          <span
                            className={`text-neutral-400 transition-transform ${
                              expanded[tab.id] ? 'rotate-90' : ''
                            }`}
                          >
                            ›
                          </span>
                        </button>
                        {expanded[tab.id] && (
                          <div className="ml-3 mt-1 space-y-1 border-l border-neutral-200 dark:border-neutral-800 pl-2">
                            {tab.children.map((child) => (
                              <button
                                type="button"
                                key={child.id}
                                onClick={() => handleTabSelect(child.id)}
                                className={`w-full text-left px-3 py-2 rounded-lg text-sm transition-colors ${
                                  activeTab === child.id
                                    ? 'bg-neutral-100 dark:bg-neutral-800 font-medium'
                                    : 'hover:bg-neutral-50 dark:hover:bg-neutral-800'
                                }`}
                              >
                                {child.label}
                              </button>
                            ))}
                          </div>
                        )}
                      </>
                    ) : (
                      <button
                        type="button"
                        onClick={() => handleTabSelect(tab.id)}
                        className={`w-full text-left px-4 py-3 rounded-lg text-base transition-colors ${
                          activeTab === tab.id
                            ? 'bg-neutral-100 dark:bg-neutral-800 font-medium'
                            : 'hover:bg-neutral-50 dark:hover:bg-neutral-800'
                        }`}
                      >
                        {tab.label}
                      </button>
                    )}
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
        <div className="flex-1 min-w-0 overflow-auto p-4 sm:p-6 settings-content">
          {activeTab === 'account' && (
            <AccountTab
              currentUser={currentUser}
              users={users}
              loading={loading}
              error={error}
              isAdmin={isAdmin}
              onRefresh={fetchUsers}
            />
          )}
          {activeTab === 'archive' && (
            <ArchiveTab
              isAdmin={isAdmin}
              workDir={usersQuery.data?.workDir ?? ''}
              login={currentUser?.login ?? ''}
            />
          )}
          {activeTab === 'llm' && (
            <LLMTab
              selectedVendor={selectedVendor}
              onSelectVendor={setSelectedVendor}
              isAdmin={!!isAdmin}
            />
          )}
          {activeTab === 'system-prompt' && <PromptTab />}
          {activeTab === 'chat-params' && <ChatParamsTab />}
          {activeTab === 'model-select' && <ModelSelectTab />}
          {activeTab === 'keys' && <KeysTab />}
          {activeTab === 'skills' && <SkillTab />}
          {activeTab === 'chatroom-roles' && <ChatroomRolesTab />}
          {/* Mock 评审用，选定方案后移除 */}
          {activeTab === 'register' && <SystemTab />}
          {activeTab === 'health' && (
            <div className="max-w-3xl space-y-4">
              <div className="flex gap-1 border-b border-neutral-200 dark:border-neutral-800">
                {(
                  [
                    ['health', '体检'],
                    ['recommend', '推荐'],
                  ] as const
                ).map(([key, label]) => (
                  <button
                    type="button"
                    key={key}
                    onClick={() => setSystemView(key)}
                    className={`px-3 py-2 -mb-px text-sm border-b-2 transition-colors ${
                      systemView === key
                        ? 'border-amber-500 text-neutral-900 dark:text-neutral-50 font-medium'
                        : 'border-transparent text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200'
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
              {systemView === 'health' ? <HealthTab isAdmin={!!isAdmin} /> : <RecommendTab />}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

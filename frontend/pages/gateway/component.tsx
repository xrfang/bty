import { useEffect, useState } from 'react';
import { ChatOutlineIcon, Logo, RobotIcon } from '@/components/icons';
import { PasswordInput } from '@/components/PasswordInput';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { ToastProvider } from '@/components/ui/toast';
import { getAgentVisual } from '@/lib/agent-identity';
import { get, post } from '@/lib/api';

interface AgentInfo {
  name: string;
  redirect?: string;
}

interface FormState {
  login: string;
  passwd: string;
  loading: boolean;
  chatLoading: boolean;
  error: string;
}

const emptyForm = (): FormState => ({
  login: '',
  passwd: '',
  loading: false,
  chatLoading: false,
  error: '',
});

// 聊天室参与者（登录/登记成功后写入 sessionStorage，供聊天室页读取当前用户）。
const CHAT_PARTICIPANT_KEY = 'bty-chat-participant';

interface ChatParticipant {
  uuid: string;
  nickname: string;
}

function GatewayPage() {
  const [agents, setAgents] = useState<AgentInfo[]>([]);
  const [loggedIn, setLoggedIn] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [expanded, setExpanded] = useState<string | null>(null);
  const [forms, setForms] = useState<Record<string, FormState>>({});
  const [nicknameFor, setNicknameFor] = useState<{
    agentName: string;
    login: string;
    passwd: string;
  } | null>(null);
  const [nickname, setNickname] = useState('');
  const [nicknameError, setNicknameError] = useState('');
  const [nicknameLoading, setNicknameLoading] = useState(false);

  const loadAgents = async () => {
    setLoading(true);
    setLoadError('');
    try {
      const res = await get<{ agents: AgentInfo[]; logged_in?: boolean }>('/api/agents');
      const list = res.data?.agents ?? [];
      // URL 带 ?agent=名字 表示刚被 agent 数据面弹回（会话无效）：
      // 本地清除该 agent 的 redirect，使点击"登录"只展开登录表单
      const bounced = new URLSearchParams(window.location.search).get('agent');
      if (bounced) {
        for (const a of list) if (a.name === bounced) a.redirect = undefined;
        window.history.replaceState(null, '', window.location.pathname);
      }
      setAgents(list);
      setLoggedIn(res.data?.logged_in ?? false);
    } catch (err: any) {
      setLoadError(err?.mesg || '加载失败');
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    loadAgents();
  }, []);

  // bfcache 恢复的页面状态陈旧（loading 卡死、验证码残留），强制刷新
  useEffect(() => {
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) window.location.reload();
    };
    window.addEventListener('pageshow', onPageShow);
    return () => window.removeEventListener('pageshow', onPageShow);
  }, []);

  const updateForm = (name: string, patch: Partial<FormState>) => {
    setForms((prev) => ({ ...prev, [name]: { ...(prev[name] || emptyForm()), ...patch } }));
  };

  // 点击"登录"只展开凭据表单，不预检、不自动跳转。
  const handleEnter = (agent: AgentInfo) => {
    setExpanded((prev) => (prev === agent.name ? null : agent.name));
  };
  const handleLoginSubmit = async (name: string) => {
    const form = forms[name] || emptyForm();
    if (!form.login || !form.passwd) {
      updateForm(name, { error: '请输入登录名和密码' });
      return;
    }
    updateForm(name, { loading: true, error: '' });
    try {
      const res = await post<{ redirect: string }>('/api/select', {
        login: form.login,
        passwd: form.passwd,
        agent_name: name,
      });
      if (res.data?.redirect) {
        window.location.href = res.data.redirect;
      } else {
        updateForm(name, { loading: false, error: '登录成功但缺少跳转地址' });
      }
    } catch (err: any) {
      updateForm(name, { loading: false, error: err?.mesg || '登录失败' });
    }
  };

  // 进入聊天室：先校验凭据，已登记则直接进，未登记则弹昵称输入。
  const enterChatroom = (participant: ChatParticipant, redirect?: string) => {
    try {
      sessionStorage.setItem(CHAT_PARTICIPANT_KEY, JSON.stringify(participant));
    } catch {
      // sessionStorage 不可用时忽略，聊天室页会回退到默认昵称
    }
    window.location.href = redirect || '/chatroom';
  };
  const handleChatSubmit = async (name: string) => {
    const form = forms[name] || emptyForm();
    if (!form.login || !form.passwd) {
      updateForm(name, { error: '请输入登录名和密码' });
      return;
    }
    updateForm(name, { chatLoading: true, error: '' });
    try {
      const res = await post<{
        registered: boolean;
        participant?: ChatParticipant;
        redirect?: string;
      }>('/api/chat/login', {
        login: form.login,
        passwd: form.passwd,
        agent_name: name,
      });
      updateForm(name, { chatLoading: false });
      if (res.data?.registered && res.data.participant) {
        enterChatroom(res.data.participant, res.data.redirect);
      } else {
        setNicknameFor({ agentName: name, login: form.login, passwd: form.passwd });
        setNickname('');
        setNicknameError('');
      }
    } catch (err: any) {
      updateForm(name, { chatLoading: false, error: err?.mesg || '登录失败' });
    }
  };
  const handleNicknameSubmit = async () => {
    if (!nicknameFor) return;
    const nick = nickname.trim();
    if (!nick) {
      setNicknameError('请输入昵称');
      return;
    }
    setNicknameLoading(true);
    setNicknameError('');
    try {
      const res = await post<{ participant?: ChatParticipant; redirect?: string }>(
        '/api/chat/register',
        {
          login: nicknameFor.login,
          passwd: nicknameFor.passwd,
          agent_name: nicknameFor.agentName,
          nickname: nick,
        },
      );
      if (res.data?.participant) {
        enterChatroom(res.data.participant, res.data.redirect);
      } else {
        setNicknameError('登记失败');
        setNicknameLoading(false);
      }
    } catch (err: any) {
      setNicknameError(err?.mesg || '登记失败');
      setNicknameLoading(false);
    }
  };

  // 退出 = 调 gateway 的 /api/logout：服务端删 device 表行 + 清 cookie。
  const handleLogout = async () => {
    await fetch('/api/logout?return=/');
    window.location.href = '/';
  };

  return (
    <div className="h-screen flex flex-col bg-neutral-50 dark:bg-neutral-950 overflow-hidden">
      {loggedIn && (
        <button
          type="button"
          onClick={handleLogout}
          className="fixed top-4 right-4 z-50 text-sm text-neutral-400 hover:text-neutral-600 dark:text-neutral-500 dark:hover:text-neutral-300 underline underline-offset-2"
        >
          退出登录
        </button>
      )}
      {/* 中间：可滚动内容区；Logo + slogan + agent 列表捆绑在一起垂直居中 */}
      <div className="flex-1 overflow-y-auto px-4 py-10">
        <div className="min-h-full flex flex-col justify-center">
          <div className="w-full max-w-md mx-auto">
            <div className="text-center mb-8">
              <div className="relative inline-block">
                <h1>
                  <Logo size={36} />
                </h1>
                <div className="absolute -top-1 -right-8">
                  <ThemeToggle />
                </div>
              </div>
              <p className="text-neutral-500 dark:text-neutral-400 mt-2">From seeds to solutions</p>
            </div>

            {loading ? (
              <div className="text-center py-12 text-neutral-500 dark:text-neutral-400">
                加载中…
              </div>
            ) : loadError ? (
              <div className="text-center py-12 rounded-lg border border-dashed border-neutral-300 bg-white dark:border-neutral-700 dark:bg-neutral-900">
                <p className="text-red-500 dark:text-red-400 mb-3">{loadError}</p>
                <Button variant="outline" size="sm" onClick={loadAgents}>
                  重试
                </Button>
              </div>
            ) : agents.length === 0 ? (
              <div>
                <div className="text-center py-12 rounded-lg border border-dashed border-neutral-300 bg-white dark:border-neutral-700 dark:bg-neutral-900">
                  <p className="text-neutral-500 dark:text-neutral-400">暂无可用节点</p>
                </div>
              </div>
            ) : (
              <div className="space-y-3">
                {agents.map((agent) => {
                  const isExpanded = expanded === agent.name;
                  const form = forms[agent.name] || emptyForm();
                  const visual = getAgentVisual(agent.name);
                  return (
                    <div
                      key={agent.name}
                      className="rounded-lg border border-neutral-200 bg-white overflow-hidden dark:border-neutral-800 dark:bg-neutral-950"
                    >
                      <div className="flex items-stretch">
                        {/* agent 视觉身份：左侧彩色竖条 */}
                        <div className={`w-1.5 ${visual.bgClass}`} />
                        <div className="flex-1 flex items-center justify-between px-4 py-3">
                          <span className="inline-flex min-w-0 items-center gap-2">
                            <svg
                              xmlns="http://www.w3.org/2000/svg"
                              width="16"
                              height="16"
                              fill="currentColor"
                              viewBox="0 0 16 16"
                              className={`shrink-0 ${visual.colorClass}`}
                            >
                              <path d="M0 4s0-2 2-2h12s2 0 2 2v6s0 2-2 2h-4q0 1 .25 1.5H11a.5.5 0 0 1 0 1H5a.5.5 0 0 1 0-1h.75Q6 13 6 12H2s-2 0-2-2zm1.398-.855a.76.76 0 0 0-.254.302A1.5 1.5 0 0 0 1 4.01V10c0 .325.078.502.145.602q.105.156.302.254a1.5 1.5 0 0 0 .538.143L2.01 11H14c.325 0 .502-.078.602-.145a.76.76 0 0 0 .254-.302 1.5 1.5 0 0 0 .143-.538L15 9.99V4c0-.325-.078-.502-.145-.602a.76.76 0 0 0-.302-.254A1.5 1.5 0 0 0 13.99 3H2c-.325 0-.502.078-.602.145" />
                            </svg>
                            <span className={`truncate font-semibold ${visual.colorClass}`}>
                              {agent.name}
                            </span>
                          </span>
                          <Button
                            size="sm"
                            variant="bare"
                            className={visual.softClass}
                            disabled={isExpanded}
                            onClick={() => handleEnter(agent)}
                          >
                            登录
                          </Button>
                        </div>
                      </div>
                      {isExpanded && (
                        <div className="relative px-4 pb-4 border-t border-neutral-100 dark:border-neutral-800">
                          <form
                            className="pt-3 space-y-3"
                            onSubmit={(e) => {
                              e.preventDefault();
                              handleLoginSubmit(agent.name);
                            }}
                          >
                            <Input
                              type="text"
                              placeholder="登录名"
                              value={form.login}
                              onChange={(e) => updateForm(agent.name, { login: e.target.value })}
                              className="w-full text-base"
                              autoComplete="username"
                            />
                            <PasswordInput
                              placeholder="密码"
                              value={form.passwd}
                              onChange={(v) => updateForm(agent.name, { passwd: v })}
                              className="w-full text-base"
                              autoComplete="current-password"
                            />
                            {form.error && (
                              <p className="text-sm text-red-500 dark:text-red-400 text-center">
                                {form.error}
                              </p>
                            )}
                            <div className="grid grid-cols-2 gap-2">
                              <Button
                                type="submit"
                                variant="bare"
                                className={`w-full text-base ${visual.softClass}`}
                                disabled={form.loading || form.chatLoading}
                              >
                                {form.loading ? (
                                  '登录中…'
                                ) : (
                                  <>
                                    <RobotIcon size={17} />
                                    进入 Agent
                                  </>
                                )}
                              </Button>
                              <Button
                                type="button"
                                variant="bare"
                                className={`w-full text-base ${visual.softClass}`}
                                disabled={form.loading || form.chatLoading}
                                onClick={() => handleChatSubmit(agent.name)}
                              >
                                {form.chatLoading ? (
                                  '登录中…'
                                ) : (
                                  <>
                                    <ChatOutlineIcon size={17} />
                                    进入聊天室
                                  </>
                                )}
                              </Button>
                            </div>
                          </form>
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </div>

      <p className="text-center text-sm text-neutral-400 dark:text-neutral-500 px-4 py-6 shrink-0">
        选择一个节点开始工作 |{' '}
        <a
          href="/admin"
          className="text-emerald-600 dark:text-emerald-400 underline underline-offset-2 hover:text-emerald-700 dark:hover:text-emerald-300"
        >
          系统管理
        </a>
      </p>

      {nicknameFor && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div className="bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-xl shadow-xl max-w-sm w-full p-5 space-y-4">
            <div>
              <h3 className="text-base font-semibold text-neutral-900 dark:text-neutral-100">
                取一个聊天昵称
              </h3>
              <p className="mt-1 text-sm text-neutral-500 dark:text-neutral-400">
                你在 {nicknameFor.agentName} 上还没有聊天昵称，取一个吧。
              </p>
            </div>
            <Input
              type="text"
              placeholder="聊天昵称"
              value={nickname}
              onChange={(e) => setNickname(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') handleNicknameSubmit();
                if (e.key === 'Escape') setNicknameFor(null);
              }}
              className="w-full text-base"
              autoComplete="off"
              autoFocus
            />
            {nicknameError && (
              <p className="text-sm text-red-500 dark:text-red-400 text-center">{nicknameError}</p>
            )}
            <div className="flex justify-end gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={() => setNicknameFor(null)}
                disabled={nicknameLoading}
              >
                取消
              </Button>
              <Button size="sm" onClick={handleNicknameSubmit} disabled={nicknameLoading}>
                {nicknameLoading ? '登记中…' : '进入聊天室'}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

export default function GatewayPageWithToast() {
  return (
    <ToastProvider>
      <GatewayPage />
    </ToastProvider>
  );
}

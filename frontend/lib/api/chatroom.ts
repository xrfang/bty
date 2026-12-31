// 聊天室 API：独立于 core 的 api()，因为 401 需要按 data.reason 分流
// （not_registered 走页内取昵称，其余跳 gateway 登录页），不能一律自动跳转。

export interface ChatMe {
  uuid: string;
  nickname: string;
  is_agent: boolean;
  owner: string | null;
  login: string | null;
}

export interface ChatChannel {
  id: string;
  name: string;
  memo: string;
  created: number;
  member_count: number;
  max_seq: number;
  last_time: number;
}

export interface ChatMember {
  uuid: string;
  nickname: string;
  login: string | null;
  owner: string | null;
  auth_agent: string | null;
  external: boolean;
}

export interface ChatMessage {
  uuid: string;
  seq: number;
  sender: string;
  sender_nickname: string;
  sender_is_agent: boolean;
  created: number;
  content: string;
  mentions: string[];
}

export interface ChatMessagesPage {
  messages: ChatMessage[];
  max_seq: number;
  has_more: boolean;
}

export interface ChatWaitEvent {
  channel: string;
  max_id: number;
  // 命中的 participant（多 participant 后端：一个 agent 可拥有多个角色，事件按角色下发）。
  participant: string;
}

// ChatApiError 带 reason（仅 401 有），供调用方区分 not_registered 与 no_session。
export interface ChatApiError {
  code: number;
  mesg: string;
  reason?: string;
}

// chatFetch 发请求并解析 hap 响应。hap 的 JSON 响应 HTTP 恒为 200，状态在 body.code 里；
// 401 时把 data.reason 一并抛出，由调用方决定跳转还是页内登记。
async function chatFetch<T>(path: string, options?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  });
  let body: { code?: number; data?: unknown; mesg?: string } | null = null;
  try {
    body = await res.json();
  } catch {
    // 非 JSON 响应按 HTTP 状态处理
  }
  const code = body?.code ?? res.status;
  if (code === 401 || res.status === 401) {
    const data = body?.data as { reason?: string } | undefined;
    const err: ChatApiError = {
      code: 401,
      mesg: body?.mesg || '未授权',
      reason: data?.reason ?? 'no_session',
    };
    throw err;
  }
  if (!res.ok) {
    const err: ChatApiError = { code: res.status, mesg: body?.mesg || `HTTP ${res.status}` };
    throw err;
  }
  if (code !== 0 && code !== 200) {
    const err: ChatApiError = { code, mesg: body?.mesg || '未知错误' };
    throw err;
  }
  return body?.data as T;
}

export function chatMe(): Promise<ChatMe> {
  return chatFetch<ChatMe>('/api/chat/me');
}

export function chatLogout(): Promise<{ success: boolean }> {
  return chatFetch('/api/chat/logout', { method: 'POST' });
}

export function chatRegister(payload: {
  login: string;
  passwd: string;
  agent_name: string;
  nickname: string;
}): Promise<{ success: boolean; participant?: { uuid: string; nickname: string } }> {
  return chatFetch('/api/chat/register', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function chatListChannels(): Promise<{ channels: ChatChannel[] }> {
  return chatFetch('/api/chat/channels');
}

export function chatCreateChannel(name: string, memo: string): Promise<ChatChannel> {
  return chatFetch('/api/chat/channels', {
    method: 'POST',
    body: JSON.stringify({ name, memo }),
  });
}

export function chatListMembers(channelID: string): Promise<{ members: ChatMember[] }> {
  return chatFetch(`/api/chat/channels/${encodeURIComponent(channelID)}/members`);
}

export function chatListMessages(
  channelID: string,
  params: { after?: number; before?: number; limit?: number } = {},
): Promise<ChatMessagesPage> {
  const qs = new URLSearchParams();
  if (params.after !== undefined) qs.set('after', String(params.after));
  if (params.before !== undefined) qs.set('before', String(params.before));
  if (params.limit !== undefined) qs.set('limit', String(params.limit));
  const q = qs.toString();
  return chatFetch(
    `/api/chat/channels/${encodeURIComponent(channelID)}/messages${q ? `?${q}` : ''}`,
  );
}

export function chatPostMessage(
  channelID: string,
  payload: { uuid: string; content: string; mentions: string[] },
): Promise<{ max_seq: number }> {
  return chatFetch(`/api/chat/channels/${encodeURIComponent(channelID)}/messages`, {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function chatLeaveChannel(channelID: string): Promise<{ success: boolean }> {
  return chatFetch(`/api/chat/channels/${encodeURIComponent(channelID)}/leave`, {
    method: 'POST',
  });
}

export function chatSearchParticipants(
  q: string,
  limit = 10,
): Promise<{ participants: ChatMember[] }> {
  const qs = new URLSearchParams();
  if (q) qs.set('q', q);
  qs.set('limit', String(limit));
  return chatFetch(`/api/chat/participants?${qs.toString()}`);
}

export function chatWait(
  timeout = 30,
  signal?: AbortSignal,
): Promise<{ channels: ChatWaitEvent[] }> {
  return chatFetch(`/api/chat/wait?timeout=${timeout}`, { signal });
}

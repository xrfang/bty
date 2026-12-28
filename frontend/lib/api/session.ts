import { del, get, post } from './core';
// ============ Session 相关 API ============

export interface SessionRow {
  id: string;
  title: string;
  unread: number;
  /** "1"=后端 runChat 仍在跑，"0"=没有。覆盖重载/切页面后 streamingSessions 为空的盲区。 */
  streaming: string;
  created: number;
  updated: number;
  /** 项目目录（proj 完整绝对路径）；chat/ask 为派生 workdir，无行为空串 */
  proj: string;
  /** 是否置顶："1"=置顶，"0"=未置顶。listSessions SQL 已按 pinned DESC, updated DESC 排序 */
  pinned: string;
  /** 沙箱越狱锁："1"=已开锁（钥匙在位），"0"=上锁。服务端已按实态校准 */
  escape?: string;
  /** 该 session 最后一次实际发送的模型（serve 内存记录，发送即权威；重启丢失则缺省） */
  last_vendor?: string;
  last_model?: string;
  /** 上下文占用率百分比 0..100（按最后一条 token_usage.prompt_tokens / 对应模型 context_size 计算；无数据或未知模型时缺省） */
  ctx_pct?: number;
}

export interface HistoryMsg {
  id: string;
  role: string;
  content: string;
  reasoning?: string;
  model?: string;
  vendor?: string;
  time: number;
  /** user 消息自带的图片 dataURL（jsonl 自包含），前端 <img src="data:..."> 直接渲染 */
  images?: string[];
  tool_calls?: {
    id: string;
    name: string;
    summary?: string;
    status: 'success' | 'warn' | 'failed';
    error?: string;
    args_len?: number;
    result_len?: number;
  }[];
  /** 正在流式生成中的半条消息标记。非零值 = 当前最后一片 chunk 的 seq，
   *  前端据此创建 handler 并设 lastSeq=active，避免 replay 重复 append。 */
  active?: number;
  /** raw jsonl 序号（0-based），消息导航定位用（与 SessionNav.positions 对齐） */
  seq?: number;
  /** 落盘时的实际发送参数（仅 user 历史消息有，老会话无此行），来自 SDK 写入的 history.jsonl；
   *  与 msg-committed 事件同源。 */
  params?: {
    temperature?: number;
    reasoning?: string;
    max_tokens?: number;
    max_rounds?: number;
  };
  /** 紧随本条 assistant 消息之后的终止错误（后端 buildHistory 就地挂载的 meta 记录） */
  error?: {
    type?: string;
    title?: string;
    message: string;
    request_id?: string;
    detail?: string;
  };
}

export async function listSessions(): Promise<SessionRow[]> {
  return get<SessionRow[]>('/api/sessions').then((r) =>
    (r.data ?? []).map((x) => ({ ...x, streaming: x.streaming ?? '0' })),
  );
}

export interface SearchHit {
  /** 命中的会话 id */
  sid: string;
  title: string;
  /** 会话最后更新时间（与 SessionRow.updated 同源） */
  updated: number;
  /** 命中来源：标题 / 用户消息 / 助手回复 */
  hit_role: 'title' | 'user' | 'assistant';
  /** 命中片段（命中点前后各约 60 rune 截断） */
  hit_snippet: string;
}

/**
 * 会话搜索（标题 + user/assistant 正文，per-user、30 天窗口）。
 * 服务端做大小写不敏感子串匹配：标题命中优先，同级 updated 倒序，上限 50 条；
 * q 去掉首尾空白后不足 2 个字符时服务端返回空数组。
 */
export async function searchSessions(q: string): Promise<SearchHit[]> {
  return get<SearchHit[]>(`/api/sessions/search?q=${encodeURIComponent(q)}`).then(
    (r) => r.data ?? [],
  );
}

/**
 * 单会话元信息（不再要求会话在侧栏列表里）。
 * 定时任务执行会话 origin='scheduled' 不进侧栏，task 详情页靠本接口拿到标题/项目
 * 后切入查看。
 */
export async function getSessionMeta(id: string): Promise<SessionRow> {
  return get<SessionRow>(`/api/sessions/${id}/meta`).then((r) => ({
    ...r.data,
    streaming: r.data.streaming ?? '0',
  }));
}

export interface SessionHistoryPage {
  messages: HistoryMsg[];
  /** 本页最老可见消息的 raw offset，作为下次 before 请求参数 */
  cursor: number;
  /** 是否还有更早未返回的可见消息 */
  has_more: boolean;
}

/**
 * 加载会话历史（游标分页）。
 * - tail: 取末尾 N 条可见消息（首次加载）
 * - before: 取 raw offset < before 的末尾 N 条可见消息（加载更早）
 */
export async function getSessionHistory(
  id: string,
  opts?: { tail?: number; before?: number },
): Promise<SessionHistoryPage> {
  const params = new URLSearchParams();
  if (opts?.tail) params.set('tail', String(opts.tail));
  if (opts?.before) params.set('before', String(opts.before));
  const qs = params.toString();
  return get<SessionHistoryPage>(`/api/sessions/${id}${qs ? `?${qs}` : ''}`).then(
    (r) => r.data ?? { messages: [], cursor: 0, has_more: false },
    (r) => r.data ?? { messages: [], cursor: 0, has_more: false },
  );
}

export interface SessionNavEntry {
  /** raw jsonl 序号（0-based），与 positions 对齐 */
  seq: number;
  /** 正文 snippet（popover 列表显示），可能为空（纯图片等） */
  snippet: string;
}

export interface SessionNav {
  total: number;
  /** 每条 user 消息的 raw jsonl 序号（0-based），与 HistoryMsg.seq 语义一致 */
  positions: number[];
  /** 每条 user 消息的正文 snippet，与 positions 一一对应 */
  entries: SessionNavEntry[];
}
export async function getSessionNav(id: string): Promise<SessionNav> {
  return get<SessionNav>(`/api/sessions/${id}/nav`).then((r) => {
    const data = r.data ?? { total: 0, positions: [], entries: [] };
    return data;
  });
}

export async function getToolDetail(
  sid: string,
  toolCallId: string,
): Promise<{ arguments: string; result: string; error: string }> {
  const data = await get<{ arguments: string; result: string; error: string }>(
    `/api/sessions/${sid}/tool-detail/${toolCallId}`,
  ).then((r) => r.data);
  // 后端保证非空：失败路径返回的是 hap.Reply(JSON)；前端走 get<>() 默认成功时 r.data 应有值。
  return data ?? { arguments: '', result: '', error: '' };
}

export async function deleteSession(id: string): Promise<void> {
  await del(`/api/sessions/${id}`);
}

export async function pinSession(id: string): Promise<{ pinned: string }> {
  // 后端返回的是 number（Go int 0/1），统一序列化成 "0"/"1"，与 SessionRow.pinned 的字符串约定一致
  return post<{ pinned: number }>(`/api/sessions/${id}/pin`, {}).then((r) => ({
    pinned: r.data?.pinned != null ? String(r.data.pinned) : '0',
  }));
}

// 删除 session uploads 目录下的文件（附件条 X 调用；relpath 为空/非法由后端拒绝）
export async function deleteUpload(sid: string, relpath: string): Promise<void> {
  await del(`/api/uploads/${sid}?relpath=${encodeURIComponent(relpath)}`);
}

export async function renameSession(id: string, title: string): Promise<void> {
  await post(`/api/sessions/${id}`, { title });
}

export interface CreatedSession {
  id: string;
  title: string;
  // 创建即落的 project home 路径；前端据此同步渲染侧栏 proj 与抽屉 workdir
  home?: string;
  // 创建时被 GC 清掉的旧空 session id，前端据此即时从侧栏移除
  removed?: string[];
}

export async function createSession(): Promise<CreatedSession> {
  return post<CreatedSession>('/api/sessions', {}).then(
    (r) => r.data ?? { id: '', title: '日常对话' },
  );
}

export interface RecentProject {
  /** 参照 session id（clone 源） */
  sid: string;
  /** 项目目录绝对路径 */
  path: string;
  last_used: number;
}

/** 近期项目列表（欢迎页 chip）：session_paths is_home=1，已排除派生 workdir 与已删除目录 */
export async function listRecentProjects(): Promise<RecentProject[]> {
  return get<RecentProject[]>('/api/projects/recent').then((r) => r.data ?? []);
}

/** 克隆会话：新会话继承源会话全部路径授权（消息历史不复制） */
export async function cloneSession(id: string): Promise<CreatedSession> {
  return post<CreatedSession>(`/api/sessions/${id}/clone`, {}).then(
    (r) => r.data ?? { id: '', title: '日常对话' },
  );
}

// ============ 沙箱越狱锁 API ============
// 锁是按用户沙箱唯一的，与会话无关：任何页面（含无会话的欢迎页）都可读态与开关。

/** GET/POST /api/escape 的返回：unlocked 为服务端按实态校准后的锁状态 */
export interface EscapeState {
  unlocked: boolean;
  key_comment: string;
}

/** 读当前用户的锁状态：服务端每次读取都按实态（钥匙文件 + ssh config + 宿主公钥）校准 */
export async function getEscapeState(): Promise<boolean> {
  return get<EscapeState>('/api/escape').then((r) => r.data?.unlocked === true);
}

/**
 * 开锁（注入钥匙）/ 关锁（清除钥匙）。
 * sessionId 可选，只用于审计归属；失败抛错由调用方回滚 UI。
 */
export async function setEscape(action: 'unlock' | 'lock', sessionId?: string): Promise<boolean> {
  return post<EscapeState>('/api/escape', { action, session_id: sessionId ?? '' }).then(
    (r) => r.data?.unlocked === true,
  );
}

// ============ 会话参数 API ============

/** 会话当前参数：jsonl 基线逐字段叠加全局默认后的完整生效值 */
export interface SessionParamValues {
  temperature: number;
  max_tokens: number;
  max_rounds: number;
  reasoning: string;
}

export interface SessionParams {
  current: SessionParamValues;
  defaults: SessionParamValues;
}

/** 请求失败时的兜底值：与后端全局默认初始值一致 */
const FALLBACK_PARAMS: SessionParamValues = {
  temperature: 0.7,
  max_tokens: 0,
  max_rounds: 0,
  reasoning: '',
};

export async function getSessionParams(sid: string): Promise<SessionParams> {
  return get<SessionParams>(`/api/sessions/${sid}/params`).then(
    (r) =>
      r.data ?? {
        current: { ...FALLBACK_PARAMS },
        defaults: { ...FALLBACK_PARAMS },
      },
  );
}

// ============ 词元消耗 API ============
// ============ 词元消耗 API ============

export interface TokenUsageRow {
  vendor: string;
  model: string;
  prompt_tokens: number;
  cached_tokens: number;
  completion_tokens: number;
  reasoning_tokens: number;
  unix_secs: number;
}

export interface PricedModel {
  id: number;
  vendor: string;
  model: string;
  price_input: number;
  price_cached: number;
  price_output: number;
}

export interface TokenUsageData {
  rows: TokenUsageRow[];
  models: PricedModel[];
}

export async function getSessionTokenUsage(sid: string): Promise<TokenUsageData> {
  return get<TokenUsageData>(`/api/sessions/${sid}/token-usage`).then(
    (r) => r.data ?? { rows: [], models: [] },
  );
}

import type { HistoryMsg, SessionRow } from '@/lib/api';

// ToolCall 是 UI 侧看到的单次工具调用。arguments / result 不在这里——
// 折叠展开时按 sid+tool_id 走 GET /api/sessions/{id}/tool-detail/{tool_id} 拉取，
// 避免 fs_write.content / sandbox 大输出进 JS heap。
//
// Status 在前端由 WS before 事件设 "pending"，after 事件设后端算好的值；
// 历史加载路径直接用后端填的 status（一定不是 "pending"）。
export interface ToolCall {
  id: string;
  /** 所属 session id——折叠展开时 ToolCallCard 走 getToolDetail(sid, tool.id) 拉取详情。 */
  sessionId: string;
  name: string;
  /** 后端算好的 header 一行内嵌摘要（替代前端 summarizeTool） */
  summary?: string;
  status: 'pending' | 'success' | 'warn' | 'failed';
  /** 仅 "failed" 时有值；体积小直接保留，不必懒加载 */
  error?: string;
  /** header 折叠区"参数"提示长度用 */
  argsLen?: number;
  /** header 折叠区"返回"提示长度用 */
  resultLen?: number;
}

export type MessageSegment =
  | { type: 'reasoning'; text: string }
  | { type: 'text'; text: string }
  | { type: 'tool'; tool: ToolCall }
  | {
      type: 'error';
      id: string;
      errType?: ChatErrorType;
      title?: string;
      message: string;
      requestId?: string;
      detail?: string;
      retryAttempt?: number;
      retryDelay?: number;
    };
export interface Message {
  id: string;
  /** 所属 session id（多 session 并行时路由用） */
  sessionId: string;
  role: 'user' | 'assistant';
  content: string;
  time: string;
  reasoning?: string;
  tool_calls?: ToolCall[];
  vendor?: string;
  model?: string;
  segments?: MessageSegment[];
  /** 用户消息的本地图片 dataURL（乐观 UI / 历史回放用） */
  refs?: string[];
  /** raw jsonl 序号（0-based），消息导航定位用；历史消息才有，乐观新建消息无 */
  seq?: number;
  /** 本轮实际发送给模型的参数（取自消息自带 Params，随 jsonl 落盘）：历史与实时两条路径同源 */
  params?: MsgParams;
}

/** 一组生成参数值；undefined 表示该字段未下发（如未调用 UseTemperature、未设 max_tokens）。 */
export interface MsgParamValues {
  temperature?: number;
  reasoning?: string;
  max_tokens?: number;
  max_rounds?: number;
}

/** 本轮实际发送给模型的参数；气泡只显示这组值，没有「面板选择值」这一层。 */
export type MsgParams = MsgParamValues;

/**
 * WS send 帧携带的本轮生成参数（面板选择值，只含面板暴露的项）。
 * 字段缺省 = 未携带，服务端按「帧值 > 会话覆盖 > 全局默认」逐字段解析——
 * 参数是请求的一部分，前端不推算映射后的值。
 */
export type ChatParamPatch = Pick<MsgParamValues, 'temperature' | 'reasoning'>;

// 模型选择器菜单项（active 模型全集，按 vendor 排序）。
export interface ModelOption {
  /** 供应商展示名（如“火山引擎”）：菜单展示与 localStorage 规范值均用它 */
  vendor: string;
  /** 供应商 id（如 VolcAP）：历史遗留的 lastModel 可能存的是它，匹配时须归一到同一供应商 */
  vendor_id: string;
  name: string;
  charge_by: 'token' | 'quota';
  image: string;
  thinking: string;
  context_size: string;
  /** 归属：global = 全局配置，personal = 当前用户私有（归属继承自 vendor） */
  owner: 'global' | 'personal';
}

// === WebSocket 协议（与后端 chat/protocol.go 一一对应） ===

/** wire 上 data 的形状由消息 type 决定，在各自的 handler 内窄化。 */
type WSData = unknown;

export interface ChunkData {
  seq?: number;
  reasoning?: string;
  content?: string;
  model?: string;
  vendor?: string;
  finish?: string;
  /** Unix 秒；仅在 finish 有值时携带，对应该消息在 jsonl 中落盘的时间。
   *  前端用此覆盖气泡底部显示的"时分"，确保与重载历史时一致。 */
  time?: number;
}
export interface ToolCallData {
  /** OpenAI tool_call id，形如 "call_xxx"。同名 tool 并发时作为前端聚合键。 */
  id: string;
  stage: 'before' | 'after';
  name: string;
  /** before 时由后端算好（替代前端 summarizeTool） */
  summary?: string;
  /** after 时填："success" | "warn" | "failed"（后端按工具返回信封判定） */
  status?: 'success' | 'warn' | 'failed';
  /** after 时填；体积小直接保留 */
  error?: string;
  /** before 时填，header 折叠区提示用 */
  args_len?: number;
  /** after 时填 */
  result_len?: number;
}

export type ChatErrorType =
  | 'cancel'
  | 'retry'
  | 'auth'
  | 'rate_limit'
  | 'server'
  | 'max_calls'
  | 'truncated'
  | 'unknown';

export interface ChatErrorData {
  type?: ChatErrorType;
  title?: string;
  message: string;
  request_id?: string;
  detail?: string;
  fatal?: boolean;
  attempt?: number;
  delay_seconds?: number;
}

/** 新建 session 时后端回传（id 通过 WSMessage.session_id 字段拿） */
export interface SessionInfoData {
  title: string;
  /** 惰性派生的 project home 路径；前端据此同步渲染侧栏 proj 与抽屉 workdir */
  home?: string;
}

export interface WSMessage {
  type:
    | 'watch'
    | 'send'
    | 'cancel'
    | 'retry'
    | 'retry-now'
    | 'cancel-interrupt'
    | 'sync'
    | 'session'
    | 'session-meta'
    | 'chunk'
    | 'tool'
    | 'error';
  session_id?: string;
  data?: WSData;
}

export interface FileDir {
  pid: number; // session_paths.id，DELETE 时用；home 行也是真实 session_paths 行（path = <workDir>/users/<login>/sandbox）；uploads 条目为哨兵值 -1
  path: string;
  label: string;
  source: 'primary' | 'authorized';
  role: 'proj' | 'home' | 'hist' | 'uploads' | ''; // 目录角色：proj=项目目录 home=用户HOME hist=会话历史 uploads=上传目录 ''=普通
  writable?: boolean; // 后端标记是否可写；可写时前端渲染为绿色
  effectiveWritable?: boolean; // 父目录可写时子目录实际可写，与 writable 不同时界面需说明被上级覆盖
  locked?: boolean; // 系统目录（会话历史/数据根等）硬禁止可写，开关禁用
}

export interface Session {
  id: string;
  title: string;
  unread: number;
  /** 后端 listSessions 同步的 streaming 字段。用于首次渲染时点亮红边条。 */
  streaming: boolean;
  messages: Message[];
  updatedAt: string;
  timestamp: number;
  files: { dirs: FileDir[] };
  /** project home 目录完整路径；无 home（空窗期）时为空串 */
  proj?: string;
  /** 是否置顶；true 时 sidebar 排序置顶项放最前 */
  pinned?: boolean;
  /** 该 session 最后一次实际发送的模型（后端内存记录；无记录时 undefined） */
  lastModel?: { vendor: string; name: string };
  /** 上下文占用率百分比 0..100；缺省时按默认蓝色渲染 */
  ctxPct?: number;
}

export interface DrawerItem {
  relpath: string;
  /** 文件 mime，可选。当前后端 buildUserMessage 仍按扩展名自行判定 mime 并校验白名单；
   *  保留此字段是为未来上传接口回包带上 mime 时，前端无需再猜。 */
  mime?: string;
}

export interface Attachment {
  id: string;
  name: string;
  size: number;
  kind: 'image' | 'file';
  file: File;
  /** 上传前/中的本地预览 blob URL */
  localUrl?: string;
  /** 上传成功后后端返回的 relpath */
  relpath?: string;
  /** 上传失败时的错误信息 */
  uploadError?: string;
}

export interface SessionGroup {
  /** 分组语义键，用于取配色；pinned 组不显示标题。 */
  key: 'pinned' | 'today' | 'yesterday' | 'week' | 'older';
  label: string;
  items: Session[];
}

export type Tab =
  | { id: string; type: 'chat'; title: string }
  // file/diff tab 都带 (pid, relpath)，便于复用 tab 查找逻辑
  | {
      /**
       * file tab 同时承载"文件预览"和"diff 视图"两种内容，
       * 由 message-area 内部的 mode 状态决定渲染哪一种（不暴露在 Tab 上）。
       * 同一 session 最多一个 file tab（见 openPathTab）。
       */
      id: string;
      type: 'file';
      title: string;
      pid: number;
      relpath: string;
    }
  // 任务详情 tab（点击任务菜单条目打开）
  | {
      id: string;
      type: 'task';
      title: string;
      taskId: string;
    };

// 未读会话的视觉标记（红点 / 粗体）由 sidebar 根据 session.unread 自行决定
// 这里不强制 CSS class，保留空对象以备扩展
// 将后端 SessionRow 转换为前端 Session
export function toSession(row: SessionRow): Session {
  const ms = row.updated * 1000;
  return {
    id: row.id,
    title: row.title || '无标题',
    unread: row.unread,
    streaming: row.streaming === '1',
    messages: [],
    files: { dirs: [] }, // 文件抽屉：初始空，CRUD 由前端 state 维护
    updatedAt: formatMessageTime(Math.floor(ms / 1000)),
    timestamp: ms,
    proj: row.proj || '',
    pinned: row.pinned === '1',
    lastModel:
      row.last_vendor && row.last_model
        ? { vendor: row.last_vendor, name: row.last_model }
        : undefined,
    ctxPct: row.ctx_pct,
  };
}

// 将后端 HistoryMsg 转换为前端 Message
//
// reasoning 合并策略：
//  - 后端 reasoning_content 字段（独立）→ 一个 reasoning 段
//  - content 里若还嵌有 <think>...</think> → 拆成额外的 reasoning/text 段
//  - 段顺序：reasoning（独立）+ reasoning（从 content 拆出）+ text（content 余下部分）
export function toMessage(hm: HistoryMsg, sessionId: string): Message {
  const segments: MessageSegment[] = [];
  if (hm.reasoning) segments.push({ type: 'reasoning', text: hm.reasoning });
  // 拆 content 里的 <think> 块
  for (const s of splitThinkTags(hm.content)) {
    if (s.type === 'reasoning') segments.push({ type: 'reasoning', text: s.text });
    else if (s.text) segments.push({ type: 'text', text: s.text });
  }
  const tools = (hm.tool_calls ?? []).map((tc) => {
    return {
      id: tc.id,
      name: tc.name,
      sessionId,
      summary: tc.summary,
      status: tc.status,
      error: tc.error,
      argsLen: tc.args_len,
      resultLen: tc.result_len,
    };
  });
  for (const t of tools) segments.push({ type: 'tool', tool: t });
  if (hm.error) {
    segments.push({
      type: 'error',
      id: `err-${hm.seq ?? hm.time}`,
      errType: hm.error.type as ChatErrorType | undefined,
      title: hm.error.title,
      message: hm.error.message,
      requestId: hm.error.request_id,
      detail: hm.error.detail,
    });
  }
  return {
    id: hm.id || `${hm.role}-${hm.time}`,
    sessionId,
    role: hm.role as 'user' | 'assistant',
    content: hm.content,
    time: formatMessageTime(hm.time),
    reasoning: hm.reasoning,
    tool_calls: tools,
    vendor: hm.vendor,
    model: hm.model,
    segments,
    ...(hm.images && hm.images.length > 0 ? { refs: hm.images } : {}),
    seq: hm.seq,
    params: hm.params,
  };
}

/** 剥离后端注入的 <system-context>...</system-context>，仅前端渲染用。 */
export function stripSystemContext(text: string): string {
  return text.replace(/^<system-context>[\s\S]*?<\/system-context>\s*/, '');
}
/**
 * 消息气泡时间戳格式化（按本地日历日区分）：
 *   今天     -> HH:MM
 *   昨天     -> 昨天 HH:MM
 *   前天     -> 前天 HH:MM
 *   今年更早 -> M/D HH:MM
 *   更早     -> YYYY/M/D HH:MM
 */
export function formatMessageTime(sec: number): string {
  const d = new Date(sec * 1000);
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  const now = new Date();
  const todayMidnight = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const dMidnight = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const dayDiff = Math.round((todayMidnight - dMidnight) / 86400000);
  if (dayDiff <= 0) return hm;
  if (dayDiff === 1) return `昨天 ${hm}`;
  if (dayDiff === 2) return `前天 ${hm}`;
  if (d.getFullYear() === now.getFullYear()) return `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
  return `${d.getFullYear()}/${d.getMonth() + 1}/${d.getDate()} ${hm}`;
}

const DAY = 24 * 60 * 60 * 1000;
/** 30 天外的前端兜底边界（与后端 SQL datetime('now', '-30 days') 保持一致） */
const MAX_AGE_DAYS = 30;

/**
 * 按时间戳计算日期分组 key（今天/昨天/本周/30 天内）。
 * 置顶会话也用它取配色，保证置顶卡与普通卡时间行风格一致。
 */
export function dateGroupKey(timestamp: number): Exclude<SessionGroup['key'], 'pinned'> {
  const now = new Date();
  // 本地日历日界，避免凌晨时段被错划入今天
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const yesterdayStart = todayStart - DAY;
  // 自然周：周一为首、周日为尾；getDay()=0(周日) 时距本周一 6 天
  const daysSinceMonday = now.getDay() === 0 ? 6 : now.getDay() - 1;
  const weekStart = todayStart - daysSinceMonday * DAY;
  if (timestamp >= todayStart) return 'today';
  if (timestamp >= yesterdayStart) return 'yesterday';
  if (timestamp >= weekStart) return 'week';
  return 'older';
}

/** 分组 key → 桶下标（与 labels 顺序一致） */
const GROUP_INDEX: Record<Exclude<SessionGroup['key'], 'pinned'>, number> = {
  today: 0,
  yesterday: 1,
  week: 2,
  older: 3,
};

export function groupSessionsByDate(sessions: Session[]): SessionGroup[] {
  const now = new Date();
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  // 30 天边界：再之前的 session 直接丢弃（后端已先行过滤，这里是双保险）
  const thirtyStart = todayStart - MAX_AGE_DAYS * DAY;

  // 置顶项抽出来单独成组（label 留空，sidebar 不显示标签），固定排在最前；
  // 后端 SQL 已按 pinned DESC, updated DESC 排，这里再做桶内二次保险。
  const pinned = sessions.filter((s) => s.pinned).sort((a, b) => b.timestamp - a.timestamp);
  const others = sessions.filter((s) => !s.pinned);
  const buckets: Session[][] = [[], [], [], []];
  for (const s of others) {
    if (s.timestamp >= thirtyStart) buckets[GROUP_INDEX[dateGroupKey(s.timestamp)]].push(s);
    // else: 超过 30 天，不显示
  }
  const labels: { key: SessionGroup['key']; label: string }[] = [
    { key: 'today', label: '今天' },
    { key: 'yesterday', label: '昨天' },
    { key: 'week', label: '本周' },
    { key: 'older', label: '30 天内' },
  ];
  const groups = labels
    .map(({ key, label }, i) => ({
      key,
      label,
      items: buckets[i].sort((a, b) => b.timestamp - a.timestamp),
    }))
    .filter((g) => g.items.length > 0);
  if (pinned.length > 0) {
    groups.unshift({ key: 'pinned', label: '', items: pinned });
  }
  return groups;
}

// ── 思考段切分（与 lib/thinkParser.ts 配合） ──
//
// 重新导出供 types.ts 内部使用，避免 component.tsx 再额外导入。
import { splitThinkTags } from '@/lib/thinkParser';

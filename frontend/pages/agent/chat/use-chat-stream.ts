// useChatStream 封装多 session 并行 chat 的流式状态与消息路由。
//
// 外部依赖通过 opts 注入：wsSend / wsStatus / currentSessionId；
// 上层通过 onNewSession / onSessionMeta / onError 接收路由结果。
import { useCallback, useEffect, useRef, useState } from 'react';
import { showToast } from '@/components/ui/toast';
import { getSessionHistory, getToolDetail } from '@/lib/api';
import { ThinkTagSplitter } from '@/lib/thinkParser';
import { resetHandlerForRetry } from './stream-retry';
import {
  type ChatErrorData,
  type ChatParamPatch,
  type ChunkData,
  type DrawerItem,
  formatMessageTime,
  type Message,
  type MessageSegment,
  type ModelOption,
  type MsgParams,
  type SessionInfoData,
  type ToolCallData,
  toMessage,
  type WSMessage,
} from './types';

// 记住的上次选择模型的 localStorage key（用户主动选择时写入）。
const LAST_MODEL_KEY = 'chat.lastModel';

// 读取用户上次主动选择的模型；从未选过返回 null，由调用方回退到真实模型列表的第一个。
function readLastModel(): { vendor: string; name: string } | null {
  try {
    const raw = localStorage.getItem(LAST_MODEL_KEY);
    if (raw) {
      const m = JSON.parse(raw) as { vendor?: unknown; name?: unknown };
      if (typeof m.vendor === 'string' && typeof m.name === 'string') {
        return { vendor: m.vendor, name: m.name };
      }
    }
  } catch {
    // localStorage 数据损坏或不可用时忽略
  }
  return null;
}

// 记录“最后选择的模型”：主写入点是 selectModel（用户在模型选择器中手工点选）。
// 另一处是 resolveDefaultModel 的规范化回写：把历史遗留写法（vendor 存成 id、
// 模型名缺版本后缀）刷成列表当下的规范值——写的是同一个模型，不改变“选过什么”的语义。
// 严禁在会话结束、切换、发送、模型列表刷新等其它时机写入——写入即意味着
// “用户选过这个模型”，被污染后所有新 session 的默认模型都会跟着错。
// 新对话页与 session 页共用这一个来源，避免两处显示不同模型。
function writeLastModel(m: { vendor: string; name: string }) {
  try {
    localStorage.setItem(LAST_MODEL_KEY, JSON.stringify(m));
  } catch {
    // localStorage 不可用时静默忽略
  }
}

// 默认模型：localStorage 记录的“最后使用的模型”，不可用时回退可用列表第一个。
// 所有设置 currentModel 的路径都必须走这里，否则不同入口会各自兜底成不同模型。
export function resolveDefaultModel(
  active: ModelOption[],
): { vendor: string; name: string } | null {
  const m = pickCurrentModel(readLastModel(), active);
  // 解析用的是容错匹配（见 pickCurrentModel）：命中后把 localStorage 里的历史遗留写法
  // 刷成列表的规范值（vendor 展示名 + 完整模型名），避免脏值反复降级到跨 vendor 匹配。
  // 写回的是同一个模型的规范表示，不改变“用户选过什么”这一语义。
  if (m) writeLastModel(m);
  return m;
}

// vendor 是否相同：saved 侧可能是 vendor id（如 VolcAP），列表侧 vendor 是展示名
// （如 火山引擎），同一供应商的两种写法必须视为相等，否则“vendor 优先”的两级匹配永远失效。
function sameVendor(savedVendor: string, m: ModelOption): boolean {
  const v = savedVendor.trim().toLowerCase();
  if (!v) return false;
  return v === m.vendor.trim().toLowerCase() || v === (m.vendor_id ?? '').trim().toLowerCase();
}

// 模型名前缀匹配：允许版本后缀增删（glm-5-3-flash ↔ glm-5-3-flash-260828）。
// 去掉长短关系后要求长名以短名开头，且下一个字符是分隔符——避免 glm-5 误配 glm-50
// 这类纯字符串前缀的假命中。全等不在此处理（由全等匹配先筛）。
function namePrefixMatch(savedName: string, listName: string): boolean {
  const a = savedName.trim();
  const b = listName.trim();
  if (!a || !b || a === b) return false;
  const [short, long] = a.length < b.length ? [a, b] : [b, a];
  if (!long.startsWith(short)) return false;
  const next = long[short.length];
  return next === '-' || next === '.' || next === '_';
}

// 同组候选中取最长命中：名字越长 = 越接近完整版本号，优先（glm-5-3-flash-260828
// 胜过 glm-5-3-flash-v1 这类更短的其它版本）。
function longestPrefixHit(list: ModelOption[], savedName: string): ModelOption | null {
  let best: ModelOption | null = null;
  for (const m of list) {
    if (!namePrefixMatch(savedName, m.name)) continue;
    if (!best || m.name.length > best.name.length) best = m;
  }
  return best;
}

// 取当前模型：saved 仍可用则用之，否则回退可用列表第一个（配置改动后跟随）。
//
// 身份比较不能要求字符串全等：localStorage 里存的是历史遗留写法——
//   · vendor 可能被存成 vendor id（VolcAP）而非列表的展示名（火山引擎）
//   · 模型名可能缺/多版本后缀（glm-5-3-flash ↔ glm-5-3-flash-260828）
// 严格全等会把仍可用的模型判成“已下线”，静默回退列表第一个（deepseek），
// 表现为用户选了 glm、回合结束后选择器莫名变回 deepseek。
// 故按「vendor 优先」四段匹配，命中即返回列表里的规范值：
//   1 vendor 相等 + 模型名全等
//   2 vendor 相等 + 模型名前缀（取最长）
//   3 vendor 不等 + 模型名全等（同名模型换了供应商）
//   4 vendor 不等 + 模型名前缀（取最长）
//   都不中才回退列表第一个。
export function pickCurrentModel(
  saved: { vendor: string; name: string } | null,
  active: ModelOption[],
): { vendor: string; name: string } | null {
  if (active.length === 0) return null;
  const canon = (m: ModelOption) => ({ vendor: m.vendor, name: m.name });
  if (!saved) return canon(active[0]);
  const sameVendorList = active.filter((m) => sameVendor(saved.vendor, m));
  const exactName = (list: ModelOption[]) => list.find((m) => m.name.trim() === saved.name.trim());
  const hit =
    exactName(sameVendorList) ??
    longestPrefixHit(sameVendorList, saved.name) ??
    exactName(active) ??
    longestPrefixHit(active, saved.name) ??
    active[0];
  return canon(hit);
}

// 会话切换时恢复模型选择的优先级链：
// 1. savedModel（后端内存记录的 session 最后发送模型，随 list/meta 透传）——
//    在途 turn（未落盘/已取消）的模型只有这里有；
// 2. 历史最后一条带 model/vendor 的落盘 assistant 消息；
// 3. 全局默认（localStorage readLastModel）。
export function pickRestoreModel(
  savedModel: { vendor: string; name: string } | null | undefined,
  msgs: Message[],
  fallback: { vendor: string; name: string } | null,
): { vendor: string; name: string } | null {
  const lastAssistant = [...msgs]
    .reverse()
    .find((m) => m.role === 'assistant' && m.model && m.vendor);
  return (
    savedModel ??
    (lastAssistant
      ? { vendor: lastAssistant.vendor as string, name: lastAssistant.model as string }
      : null) ??
    fallback
  );
}

// 单 session 的流式处理状态。每个进行中 emit 独立持有一个 handler。
// replaying=true 表示该 handler 是在重连后从 sink buffer 回放时临时创建的，
// 此时收到 finish/error/cancel 都不应 unregister —— 等后端发 sync 进入 live
// 模式后，再交还给正常的 unregister 逻辑。
interface StreamHandler {
  sessionId: string;
  assistantId: string;
  segments: MessageSegment[];
  model?: string;
  vendor?: string;
  thinkSplitter: ThinkTagSplitter;
  flushTimer: number | null;
  // toolCall 聚合：tool id → segments 数组中的位置。
  // 用 Map 而非单字段的原因：上游 SDK 在 parallel tool call 模式下，
  // before/after 事件会在多个 goroutine 中并发触发，到达顺序不保证；
  // 同名 tool 并发时单字段会被互相覆盖，导致 result/error 丢失。
  // 改为 Map<id, index> 后每条 tool 独立可寻址。
  // 详见 bty_openai_sdk_refactor.md §1.4。
  toolIndexById: Map<string, number>;
  replaying: boolean;
  lastSeq?: number; // 最后处理的 chunk seq（续传去重）
  gotFinish: boolean; // 是否收到过最终轮 Finish（stop/cancel/error）；中间轮 tool_calls/length 不标记
  // 新一轮已启动（doSend / 消费点2）但尚未收到任何 chunk；用于识别迟到的上一轮 chat-finished
  awaitingFirstChunk: boolean;
}

// 插嘴缓存层条目：LLM 输出中发送的消息，暂存显示在 composer 上方。
// 消费点 1（interrupt-consumed）→ 插入最后一条 user 之后；
// 消费点 2（新一轮 session-active）→ append 到消息区尾部并创建新一轮气泡。
interface PendingInterrupt {
  id: string;
  sid: string;
  text: string;
  refs: DrawerItem[];
  imageDataUrls: string[];
  time: string;
}

function nowTime(): string {
  const d = new Date();
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

// 参数补丁进 send 帧：无任何字段时整个 params 不携带，
// 由服务端按「帧值 > 会话覆盖 > 全局默认」解析。
function frameParams(p?: ChatParamPatch): { params?: ChatParamPatch } {
  const has = p && (p.temperature !== undefined || p.reasoning !== undefined);
  return has ? { params: p } : {};
}

interface UseChatStreamOpts {
  activeModels: ModelOption[];
  currentSessionId: string | null;
  wsSend: (msg: WSMessage) => void;
  wsStatus: string;
  onNewSession?: (sid: string, info: { title: string; home?: string }) => void;
  onSessionMeta?: (
    sid: string,
    meta: { type?: string; title?: string; unread?: number; proj?: string; ctx_pct?: number },
  ) => void;
  // user 消息落盘广播（msg-committed）：seq 为 jsonl raw 序号（区别于 chunk 流序号）。
  // matched=true 表示已按 client_id 回填本页气泡；false 表示本页无同 id 气泡，
  // hook 已按 seq 顺序插入新气泡（后端注入 / 另一 tab 发送）。
  onMsgCommitted?: (
    sid: string,
    ev: {
      seq: number;
      clientId?: string;
      content?: string;
      /** 本轮实际发送给模型的参数（取自消息自带 Params）；取不到时缺省 */
      params?: MsgParams;
      matched: boolean;
    },
  ) => void;
  onError?: (message: string) => void;
}

export function useChatStream(opts: UseChatStreamOpts) {
  const {
    currentSessionId,
    activeModels,
    wsSend,
    wsStatus,
    onNewSession,
    onSessionMeta,
    onMsgCommitted,
    onError,
  } = opts;

  const [chatMessages, setChatMessages] = useState<Message[]>([]);
  const chatMessagesRef = useRef<Message[]>([]);
  chatMessagesRef.current = chatMessages;
  // 已迁移进消息区的插嘴 id（同步登记）：msg-committed 可能紧随 interrupt-consumed/
  // session-active 到达，此时 chatMessagesRef 尚未随渲染更新，靠此 Set 判定 matched。
  const migratedInterruptIdsRef = useRef<Set<string>>(new Set());
  // 当前 session 最后一次收到输出的时刻（Unix ms）；仅内存态、不落盘。
  // 供气泡底部显示"最后输出时间"以监控卡死；流式结束或切 session 时清空。
  const [lastOutputAt, setLastOutputAt] = useState<number | null>(null);
  const [streamingSessions, setStreamingSessions] = useState<Set<string>>(new Set());
  const streamingSessionsRef = useRef<Set<string>>(new Set());
  streamingSessionsRef.current = streamingSessions;
  const wsStatusRef = useRef(wsStatus);
  wsStatusRef.current = wsStatus;
  const [currentModel, setCurrentModel] = useState<{ vendor: string; name: string } | null>(null);
  const activeModelsRef = useRef(activeModels);
  activeModelsRef.current = activeModels;

  // 插嘴缓存层（显示在 composer 上方，未进消息区）
  const [pendingInterrupts, setPendingInterrupts] = useState<PendingInterrupt[]>([]);
  const pendingInterruptsRef = useRef<PendingInterrupt[]>([]);
  pendingInterruptsRef.current = pendingInterrupts;
  const streamHandlersRef = useRef<Map<string, StreamHandler>>(new Map());
  const pendingSendRef = useRef<string | null>(null);
  // 新建 session 首发时缓存的本轮参数（与 pendingSendRef 同生命周期）
  const pendingSendParamsRef = useRef<ChatParamPatch | undefined>(undefined);
  const pendingRefsRef = useRef<DrawerItem[]>([]);
  const pendingDataUrlsRef = useRef<string[]>([]);
  // 撤回编辑信息：按 sid 索引（Map），记录最近一次发送的内容用于回填 composer。
  // 模型不存于此：始终跟随用户当下在 composer 中选中的（由 doSend 读 sessionSelectedModels[sid]）。
  const pendingRetryRef = useRef<
    Map<string, { sid: string; text: string; refs: DrawerItem[]; imageDataUrls: string[] }>
  >(new Map());
  // 撤回编辑信号：设置后 composer 会重新填充最后一次发送的内容
  const [revokeSignal, setRevokeSignal] = useState<{
    sid: string;
    text: string;
    refs: DrawerItem[];
    imageDataUrls: string[];
  } | null>(null);
  const doSendRef = useRef<
    (
      text: string,
      sid: string,
      refs?: DrawerItem[],
      imageDataUrls?: string[],
      overrideModel?: { vendor: string; name: string } | null,
      params?: ChatParamPatch,
    ) => void
  >(() => {});
  // 让 onMessage 回调能读到最新的当前 session，而不必把它列进 useCallback deps。
  const currentSessionIdRef = useRef(currentSessionId);
  currentSessionIdRef.current = currentSessionId;

  // 已结束的 sid 集合（前端自记）。防止 replay 已结束 session 的 chunks 时
  // 误把停下来的“停止”按钮重新点亮。doSend 时清掉。
  const finishedSessionsRef = useRef<Set<string>>(new Set());

  // 切 session 时清掉 revokeSignal，避免上一会话的待回填内容出现在新会话；
  // 同时清掉最后输出时间（它只服务当前 session 的气泡）。
  useEffect(() => {
    setRevokeSignal(null);
    setLastOutputAt(null);
  }, [currentSessionId]);

  const isCurrentStreaming = !!currentSessionId && streamingSessions.has(currentSessionId);

  const setStreaming = useCallback((sid: string, on: boolean) => {
    // 目标状态已一致则直接返回，避免初始化/清理路径反复调用。
    const has = streamingSessionsRef.current.has(sid);
    if (has === on) return;
    setStreamingSessions((prev) => {
      const next = new Set(prev);
      if (on) next.add(sid);
      else next.delete(sid);
      return next;
    });
    // 流式结束即泡泡终结：清掉最后输出时间，让气泡底部的时间显示消失。
    if (!on && sid === currentSessionIdRef.current) setLastOutputAt(null);
  }, []);

  // 用户主动选择模型：更新当前状态并持久化到 localStorage，
  // 作为后续新 session 的默认模型（跨 session 记住上次选择）。
  const selectModel = useCallback((m: { vendor: string; name: string } | null) => {
    setCurrentModel(m);
    if (m) writeLastModel(m);
  }, []);

  // 唯一语义：进入“新会话”时把选择器重置为 localStorage 记录的默认模型。
  // 切换到任何已存在会话都不得调用——那会覆盖该会话历史里最后使用的模型。
  const resetModelToDefault = useCallback(() => {
    setCurrentModel(resolveDefaultModel(activeModelsRef.current));
  }, []);

  // 模型列表异步加载完成后**只兜底**：currentModel 尚未确定（首次加载 / 无会话）时填入默认。
  // 严禁覆盖已有选择：['active-models'] 是 staleTime:0 + 窗口聚焦/重连自动 refetch，
  // 若在此无条件重取默认，列表任何一次变动都会把选择器打回“用户上次手工记录 / 列表第一个”，
  // 表现为会话进行中模型无故跳变（曾把 glm 会话的选择打成列表第一个的 deepseek）。
  useEffect(() => {
    setCurrentModel((cur) => cur ?? resolveDefaultModel(activeModels));
  }, [activeModels]);

  // 把 handler.segments 投影到消息区——流式内容落盘的**唯一出口**。
  //
  // 不变量：handler.assistantId 必须存在于 chatMessages。曾出现过"孤儿 handler"：
  // 整批替换 chatMessages 的路径只动消息区、不动 streamHandlersRef，投影按 id 匹配不到
  // 就静默 no-op，此后所有 chunk 内容凭空蒸发且不留痕迹。这里匹配不到就补插气泡自愈。
  const projectHandler = useCallback((handler: StreamHandler) => {
    const aId = handler.assistantId;
    const snap: MessageSegment[] = handler.segments.map((s) => {
      if (s.type === 'tool') {
        return { type: 'tool' as const, tool: { ...s.tool } };
      }
      if (s.type === 'error') {
        return {
          type: 'error' as const,
          id: s.id,
          errType: s.errType,
          title: s.title,
          message: s.message,
          requestId: s.requestId,
          detail: s.detail,
        };
      }
      return { type: s.type, text: s.text };
    });
    setChatMessages((prev) => {
      if (prev.some((m) => m.id === aId)) {
        return prev.map((m) => (m.id === aId ? { ...m, segments: snap } : m));
      }
      return [
        ...prev,
        {
          id: aId,
          sessionId: handler.sessionId,
          role: 'assistant' as const,
          content: '',
          reasoning: '',
          tool_calls: [],
          time: nowTime(),
          segments: snap,
        },
      ];
    });
  }, []);

  const scheduleFlush = useCallback(
    (handler: StreamHandler) => {
      if (handler.flushTimer !== null) return;
      handler.flushTimer = requestAnimationFrame(() => {
        handler.flushTimer = null;
        projectHandler(handler);
      });
    },
    [projectHandler],
  );

  const flushNow = useCallback(
    (handler: StreamHandler) => {
      if (handler.flushTimer !== null) {
        cancelAnimationFrame(handler.flushTimer);
        handler.flushTimer = null;
      }
      projectHandler(handler);
    },
    [projectHandler],
  );

  const appendSeg = useCallback(
    (handler: StreamHandler, type: 'reasoning' | 'text', text: string) => {
      if (!text) return;
      const last = handler.segments[handler.segments.length - 1];
      if (last && last.type === type) last.text += text;
      else if (type === 'reasoning') handler.segments.push({ type: 'reasoning', text });
      else handler.segments.push({ type: 'text', text });
    },
    [],
  );

  const unregisterHandler = useCallback(
    (sid: string) => {
      const h = streamHandlersRef.current.get(sid);
      if (h) {
        // 若 scheduleFlush 还在排队，立即同步落一次，避免丢最后一段 segments。
        // flushNow 内部已 cancel animation frame 并将 flushTimer 置 null，无需再 cancel。
        if (h.flushTimer !== null) flushNow(h);
        streamHandlersRef.current.delete(sid);
      }
      setStreaming(sid, false);
    },
    [setStreaming, flushNow],
  );

  // 缓存层插嘴迁移进消息区。
  // mode=append：追加到消息区尾部（消费点 2：插嘴是新一轮第一条 user 消息）；
  // mode=after-last-msg：插入到当前 session 最后一条消息之后（消费点 1：插嘴在 LLM 回复前）。
  const migrateInterrupts = useCallback((sid: string, mode: 'append' | 'after-last-msg') => {
    const intr = pendingInterruptsRef.current.filter((x) => x.sid === sid);
    if (intr.length === 0) return;
    for (const x of intr) migratedInterruptIdsRef.current.add(x.id);
    pendingInterruptsRef.current = pendingInterruptsRef.current.filter((x) => x.sid !== sid);
    setPendingInterrupts(pendingInterruptsRef.current);
    // 保留插嘴 id：后端落盘的 msg-committed 以该 id 回传，用于回填 seq
    const userMsgs: Message[] = intr.map((x) => ({
      id: x.id,
      sessionId: sid,
      role: 'user' as const,
      content: x.text,
      time: x.time,
      ...(x.imageDataUrls.length > 0 ? { refs: x.imageDataUrls } : {}),
    }));
    setChatMessages((prev) => {
      if (mode === 'append') return [...prev, ...userMsgs];
      // after-last-msg：插入到当前 session 最后一条消息之后（消费点 1：插嘴在 LLM 回复前）
      let idx = -1;
      for (let i = prev.length - 1; i >= 0; i--) {
        if (prev[i].sessionId === sid) {
          idx = i;
          break;
        }
      }
      if (idx < 0) return [...prev, ...userMsgs];
      return [...prev.slice(0, idx + 1), ...userMsgs, ...prev.slice(idx + 1)];
    });
  }, []);

  // 取消排队中的插嘴：本地从缓存层移除 + 通知后端按 id 删除 pending 队列条目。
  // 消息已被消费（迁移进消息区）时缓存层已无此条目，按钮不可见，不会触发。
  const removePendingInterrupt = useCallback(
    (id: string) => {
      const item = pendingInterruptsRef.current.find((x) => x.id === id);
      if (!item) return;
      pendingInterruptsRef.current = pendingInterruptsRef.current.filter((x) => x.id !== id);
      setPendingInterrupts(pendingInterruptsRef.current);
      wsSend({
        type: 'cancel-interrupt',
        session_id: item.sid,
        data: { id },
      });
    },
    [wsSend],
  );

  // 为新一轮 runChat（消费点 2）创建 assistant 气泡 + handler：
  // 后端启动新一轮时前端没有调 doSend，需要手动补齐消息区与 handler。
  const createAssistantBubble = useCallback((sid: string) => {
    const assistantId = `a-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
    // 新轮开始前：若前一条 assistant 气泡为空，先移除。
    // 覆盖场景：新轮启动 + 前轮空泡泡未清理（理论上前轮 finish 时应已清，但保险起见）。
    setChatMessages((prev) => {
      const sidMsgs = prev.filter((m) => m.sessionId === sid);
      if (sidMsgs.length === 0) return prev;
      const last = sidMsgs[sidMsgs.length - 1];
      if (last.role !== 'assistant') return prev;
      const isEmpty =
        !last.segments ||
        last.segments.length === 0 ||
        last.segments.every(
          (s) =>
            s.type !== 'tool' &&
            s.type !== 'error' &&
            s.type !== 'reasoning' &&
            (s.type !== 'text' || !s.text),
        );
      if (isEmpty) return prev.filter((m) => !(m.sessionId === sid && m.id === last.id));
      return prev;
    });
    setChatMessages((prev) => [
      ...prev,
      {
        id: assistantId,
        sessionId: sid,
        role: 'assistant' as const,
        content: '',
        reasoning: '',
        tool_calls: [],
        time: nowTime(),
      },
    ]);
    streamHandlersRef.current.set(sid, {
      sessionId: sid,
      assistantId,
      segments: [],
      thinkSplitter: new ThinkTagSplitter(),
      flushTimer: null,
      toolIndexById: new Map(),
      replaying: false,
      gotFinish: false,
      awaitingFirstChunk: true, // 消费点 2 新一轮启动，尚未收到 chunk
    });
    finishedSessionsRef.current.delete(sid);
  }, []);
  // 消息路由：按 session_id 分发
  const onMessage = useCallback(
    (msg: WSMessage) => {
      try {
        const sid = msg.session_id || '';
        switch (msg.type) {
          case 'chunk': {
            // 切换瞬间可能收到 stale chunk（切 session 前的 watch 还没生效或已 unregister）。
            // chatMessages 只装当前 sid，丢弃 stale chunk；切回时 HTTP tail 会重新建立。
            if (sid !== currentSessionIdRef.current) break;
            let handler = streamHandlersRef.current.get(sid);
            if (!handler) {
              // replay 模式：临时创建 handler 接收 buffer 重放
              const assistantId = `replay-${sid}-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
              const replayMsg: Message = {
                id: assistantId,
                sessionId: sid,
                role: 'assistant',
                content: '',
                time: nowTime(),
              };
              setChatMessages((prev) => [...prev, replayMsg]);
              handler = {
                sessionId: sid,
                assistantId,
                segments: [],
                thinkSplitter: new ThinkTagSplitter(),
                flushTimer: null,
                toolIndexById: new Map(),
                replaying: true,
                // 显式 lastSeq=0：replay 模式不依赖 wsSend 续传，handler 即用即弃；
                // HTTP 失败（watch 永远不发）也不会让 getLastSeq 返回 undefined。
                lastSeq: 0,
                gotFinish: false,
                awaitingFirstChunk: false, // replay 即用即弃，不参与新轮守卫
              };
              streamHandlersRef.current.set(sid, handler);
              // 新 chunk 到达时：若前一条 assistant 气泡为空，先移除。
              // 覆盖场景：前轮 finish 后残留空泡泡 + 同一 sid 继续收到新轮 chunk。
              setChatMessages((prev) => {
                const sidMsgs = prev.filter((m) => m.sessionId === sid);
                if (sidMsgs.length === 0) return prev;
                const last = sidMsgs[sidMsgs.length - 1];
                if (last.role !== 'assistant') return prev;
                const isEmpty =
                  !last.segments ||
                  last.segments.length === 0 ||
                  last.segments.every(
                    (s) =>
                      s.type !== 'tool' &&
                      s.type !== 'error' &&
                      s.type !== 'reasoning' &&
                      (s.type !== 'text' || !s.text),
                  );
                if (isEmpty) return prev.filter((m) => !(m.sessionId === sid && m.id === last.id));
                return prev;
              });
            }
            const raw = msg.data;
            const data: ChunkData = (typeof raw === 'string' ? JSON.parse(raw) : raw) ?? {};
            if (typeof data.seq === 'number') handler.lastSeq = data.seq;
            // 先捕获再判断：迟到的上一轮 finish chunk 会作为新 handler 的首个 chunk
            // 到达，若此处无条件清除 awaitingFirstChunk，下方守卫即失效（误删新轮空气泡）。
            // 仅非 finish chunk（真实内容/工具活动）才解除等待态。
            const wasAwaiting = handler.awaitingFirstChunk;
            if (!data.finish) handler.awaitingFirstChunk = false;
            if (data.reasoning || data.content) {
              handler.segments = handler.segments.filter(
                (s) => s.type !== 'error' || s.errType !== 'retry',
              );
            }
            if (data.reasoning) {
              const last = handler.segments[handler.segments.length - 1];
              if (last && last.type === 'reasoning') last.text += data.reasoning;
              else handler.segments.push({ type: 'reasoning', text: data.reasoning });
              scheduleFlush(handler);
            }
            if (data.content) {
              for (const s of handler.thinkSplitter.push(data.content)) {
                appendSeg(handler, s.type, s.text);
              }
              scheduleFlush(handler);
            }
            // 当前 session 有流式数据到达（且不是 finish 包）-> 按钮应显示“停止”。
            // 这覆盖了 reload/切页面后重新 watch 正在输出的 session 的场景。
            if (
              (data.reasoning || data.content) &&
              sid === currentSessionIdRef.current &&
              !data.finish &&
              !finishedSessionsRef.current.has(sid)
            ) {
              setStreaming(sid, true);
              setLastOutputAt(Date.now());
            }
            if (data.model || data.vendor) {
              handler.model = data.model ?? handler.model;
              handler.vendor = data.vendor ?? handler.vendor;
              const aId = handler.assistantId;
              setChatMessages((prev) =>
                prev.map((m) =>
                  m.id === aId ? { ...m, model: handler.model, vendor: handler.vendor } : m,
                ),
              );
            }
            if (data.finish) {
              for (const s of handler.thinkSplitter.end()) {
                appendSeg(handler, s.type, s.text);
              }
            }
            if (data.finish === 'retry') {
              // 失败轮的 partial 不落盘（SDK 只保留重试后的输出），实时 UI 若把它与重试
              // 输出拼在一起，重载历史后内容会与实时看到的不一致。故清空本轮已聚合的
              // segments / think 缓冲 / 工具索引，复用同一个 assistantId 气泡继续输出。
              resetHandlerForRetry(handler);
              flushNow(handler);
            } else if (data.finish === 'tool_calls' || data.finish === 'length') {
              flushNow(handler);
            } else if (data.finish) {
              // 仅最终轮（stop/cancel/error）标记 gotFinish：中间轮 tool_calls/length
              // 不标记，确保最终轮 finish chunk 丢失时 chat-finished 的 tail:1 补救仍能触发。
              handler.gotFinish = true;
              // cancel / stop 时若 segments 为空，移除 partial 避免空气泡残留：
              // chat-finished 到达时 handler 已 unregister，无路径能清理这条 partial。
              // stop 也覆盖：chunk 丢失导致内容未到达但 finish chunk 到达的场景。
              // awaitingFirstChunk 守卫：新一轮已启动但未收到 chunk 时，此 finish 属于
              // 上一轮（迟到），不得删除新轮空气泡/注销新轮 handler。
              // 代价：新轮零内容立即 stop 的极端场景空气泡残留，由后续
              // createAssistantBubble / replay 分支的空泡泡清理自愈。
              if (
                (data.finish === 'cancel' || data.finish === 'stop') &&
                !handler.replaying &&
                !wasAwaiting &&
                handler.segments.length === 0
              ) {
                const aId = handler.assistantId;
                setChatMessages((prev) => prev.filter((m) => m.id !== aId));
              } else {
                flushNow(handler);
              }
              // finish=error 且已收到 error 段：后端 Emit 错误路径不发 chat-finished，
              // 必须强制收尾，否则 streaming 卡 true、后续发送被静默丢弃。
              // 空 segments 视为迟到旧轮 finish，维持跳过。
              const hasErrorSeg = handler.segments.some((s) => s.type === 'error');
              if (!handler.replaying && (!wasAwaiting || (data.finish === 'error' && hasErrorSeg)))
                unregisterHandler(sid);
              if (data.finish && typeof data.time === 'number') {
                const newTime = formatMessageTime(data.time);
                const aId = handler.assistantId;
                setChatMessages((prev) =>
                  prev.map((m) => (m.id === aId ? { ...m, time: newTime } : m)),
                );
              }
            }
            return;
          }
          case 'tool': {
            const handler = streamHandlersRef.current.get(sid);
            if (!handler) return;
            // 工具调用也是当前 session 仍在活动的表现，应保持停止按钮红色。
            if (sid === currentSessionIdRef.current) {
              setStreaming(sid, true);
              setLastOutputAt(Date.now());
            }
            const raw = msg.data;
            const data: ToolCallData = (typeof raw === 'string' ? JSON.parse(raw) : raw) ?? {};
            if (data.stage === 'before') {
              // 上游保证 data.id 存在（openai.ToolCallEvent.ID 字段）。
              // 同名 tool 并发时 id 是聚合键，前端用它反向定位 segment。
              // arguments / result 不在 wire 上携带——避免 fs_write.content / sandbox
              // 大输出进 JS heap。折叠展开时按 sid+tool.id 走 getToolDetail 拉取。
              const toolId = data.id;
              handler.toolIndexById.set(toolId, handler.segments.length);
              handler.segments.push({
                type: 'tool',
                tool: {
                  id: toolId,
                  sessionId: sid,
                  name: data.name,
                  summary: data.summary,
                  argsLen: data.args_len,
                  status: 'pending',
                },
              });
              flushNow(handler);
            } else if (data.stage === 'after') {
              const idx = handler.toolIndexById.get(data.id);
              if (idx === undefined) {
                // 兜底：interrupt-consumed meta 与 tool after 走不同发送链，meta 可能
                // 先到并触发 createAssistantBubble 覆盖 handler，聚合键随之丢失。
                // 按 id 反查消息区中仍处 pending 的 tool 段直接更新，顺序颠倒可自愈。
                setChatMessages((prev) =>
                  prev.map((m) => {
                    if (m.sessionId !== sid || m.role !== 'assistant' || !m.segments) return m;
                    let changed = false;
                    const segments = m.segments.map((s) => {
                      if (
                        s.type === 'tool' &&
                        s.tool.id === data.id &&
                        s.tool.status === 'pending'
                      ) {
                        changed = true;
                        return {
                          type: 'tool' as const,
                          tool: {
                            ...s.tool,
                            status: data.status ?? (data.error ? 'failed' : 'success'),
                            error: data.error,
                            resultLen: data.result_len,
                          },
                        };
                      }
                      return s;
                    });
                    return changed ? { ...m, segments } : m;
                  }),
                );
                return;
              }
              const seg = handler.segments[idx];
              if (seg && seg.type === 'tool') {
                seg.tool = {
                  ...seg.tool,
                  // 后端按工具返回信封算好 status，前端不解析 result。
                  status: data.status ?? (data.error ? 'failed' : 'success'),
                  error: data.error,
                  resultLen: data.result_len,
                };
              }
              handler.toolIndexById.delete(data.id);
              flushNow(handler);
            }
            return;
          }
          case 'error': {
            const handler = streamHandlersRef.current.get(sid);
            if (!handler) return;
            const raw = msg.data;
            const data: ChatErrorData = (typeof raw === 'string' ? JSON.parse(raw) : raw) ?? {};
            // error 段走 handler.segments 而非直 push 到 m：避免后续
            // Finish:"error" chunk 触发的 flushNow 用空 segments 覆盖 m。
            // 不在此处 unregister：让 Finish:"error" chunk 走完 finish chunk
            // 标准收尾（flushNow + 非 replaying 时 unregister），避免 handler 已移除时
            // chunk finish 触发 auto-create 推 content='' 空气泡。
            const errorSeg = {
              type: 'error' as const,
              id: `err-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
              errType: data.type,
              title: data.title,
              message: data.message,
              requestId: data.request_id,
              detail: data.detail,
              retryAttempt: data.attempt,
              retryDelay: data.delay_seconds,
            };
            if (data.type === 'retry') {
              const index = handler.segments.findIndex((s) => s.type === 'error');
              if (index >= 0) handler.segments[index] = errorSeg;
              else handler.segments.push(errorSeg);
            } else {
              handler.segments.push(errorSeg);
            }
            flushNow(handler);
            return;
          }
          case 'session': {
            // 新建 session 时后端回传：sid 在 msg.session_id，title 在 data
            if (!sid) return;
            // 防御：sid 已是当前 session（前端已通过 listSessions 拿到正确 title），
            // 不能再用后端回传的 defaultSessionTitle 走 onNewSession，否则会重置为新会话。
            // 但仍要触发 pendingSend —— 万一用户从 handleSend 走到这里。
            if (sid === currentSessionIdRef.current) {
              const pending = pendingSendRef.current;
              const pendingParams = pendingSendParamsRef.current;
              const pendingImgs = pendingRefsRef.current;
              const pendingUrls = pendingDataUrlsRef.current;
              if (pending) {
                pendingSendRef.current = null;
                pendingSendParamsRef.current = undefined;
                pendingRefsRef.current = [];
                pendingDataUrlsRef.current = [];
                doSendRef.current(pending, sid, pendingImgs, pendingUrls, null, pendingParams);
              }
              return;
            }
            const raw = msg.data;
            const data: SessionInfoData = (typeof raw === 'string' ? JSON.parse(raw) : raw) ?? {};
            onNewSession?.(sid, { title: data.title || '日常对话', home: data.home });
            // 触发 pendingSend（handleSend 时缓存的 text / refs）
            const pending = pendingSendRef.current;
            const pendingParams = pendingSendParamsRef.current;
            const pendingImgs = pendingRefsRef.current;
            const pendingUrls = pendingDataUrlsRef.current;
            if (pending) {
              pendingSendRef.current = null;
              pendingSendParamsRef.current = undefined;
              pendingRefsRef.current = [];
              pendingDataUrlsRef.current = [];
              doSendRef.current(pending, sid, pendingImgs, pendingUrls, null, pendingParams);
            }
            return;
          }
          case 'session-meta': {
            // 后端推 session 元数据变更（title-changed / chat-finished）。
            if (!sid) return;
            const raw = msg.data;
            const meta: {
              type?: string;
              title?: string;
              proj?: string;
              unread?: number;
              seq?: number;
              client_id?: string;
              content?: string;
              message?: string;
              time?: number;
              params?: MsgParams;
              ctx_pct?: number;
            } = (typeof raw === 'string' ? JSON.parse(raw) : raw) ?? {};
            if (meta.type === 'chat-finished') {
              // 守卫：新一轮已启动（doSend/消费点2）但尚未收到任何 chunk 时，
              // 此 finish 属于上一轮（meta 与正文 chunk 链路不同，可能严重迟到），
              // 其清理会误杀新轮 handler 与 streaming 状态 -> 跳过。详见 docs/chat-finished-race.md
              if (streamHandlersRef.current.get(sid)?.awaitingFirstChunk) break;
              finishedSessionsRef.current.add(sid);
              setStreaming(sid, false);
              // 竞态：handler 从 active 消息创建但从未收到 Finish chunk
              // -> 后端已 ClearBuffered，ReplaySince 返回空，前端永远收不到 Finish
              // -> 用 HTTP tail:1 取该消息的最终内容（jsonl 已由 SDK defer 落盘），原地替换。
              // 用 tail:1 而非 tail:20：避免覆盖用户已向上滚动加载的更早消息（保留位置）。
              const h = streamHandlersRef.current.get(sid);
              if (h && !h.gotFinish) {
                const aId = h.assistantId;
                unregisterHandler(sid);
                getSessionHistory(sid, { tail: 1 })
                  .then((page) => {
                    if (page.messages.length === 0) return;
                    // 防御：最后一条必须是 assistant 消息，否则可能是竞态下
                    // tool/用户消息尾随（多轮 tool-call 循环），不替换 partial。
                    if (page.messages[0].role !== 'assistant') return;
                    // 用 reload 内容覆盖 partial，保留原消息 id（维持滚动位置）。
                    const completed = toMessage(page.messages[0], sid);
                    setChatMessages((prev) =>
                      prev.map((m) => (m.id === aId ? { ...completed, id: aId } : m)),
                    );
                  })
                  .catch(() => {});
              }
            } else if (meta.type === 'session-active') {
              // 后端 runChat 起步通知；与 chat-finished 配对
              // （finishedSessionsRef 不加，doSend 清 gate 时自然会处理）
              setStreaming(sid, true);
              // 消费点 2：新一轮 runChat 启动（旧轮结束时有 pending 插嘴）。
              // 缓存层插嘴 append 进消息区，并创建新一轮 assistant 气泡接住后续 chunk。
              if (pendingInterruptsRef.current.some((x) => x.sid === sid)) {
                migrateInterrupts(sid, 'append');
                createAssistantBubble(sid);
              }
            } else if (meta.type === 'interrupt-consumed') {
              // 消费点 1：插嘴已随工具结果注入本轮，迁移进消息区
              // （插到当前 assistant 泡泡之后），并创建新气泡接住后续 content。
              migrateInterrupts(sid, 'after-last-msg');
              createAssistantBubble(sid);
            } else if (meta.type === 'title-failed') {
              // 后端标题生成失败通知，toast 提示用户
              showToast(meta.message || '会话标题生成失败', 'error');
            } else if (meta.type === 'msg-committed' && meta.seq !== undefined) {
              // user 消息落盘广播：seq 为 jsonl raw 序号（区别于 chunk 流序号）。
              // 仅处理当前 session：后台 session 切入时由 loadHistory/loadNav 全量拉取。
              // 带 client_id 且本页有同 id 气泡 → 回填 seq；否则（后端注入 /
              // 另一 tab 发送）按 seq 顺序插入新 user 气泡。
              if (sid === currentSessionIdRef.current) {
                const inSet =
                  !!meta.client_id && migratedInterruptIdsRef.current.has(meta.client_id);
                const matched =
                  inSet ||
                  (!!meta.client_id &&
                    chatMessagesRef.current.some(
                      (m) => m.id === meta.client_id && m.sessionId === sid && m.role === 'user',
                    ));
                if (inSet && meta.client_id) migratedInterruptIdsRef.current.delete(meta.client_id);
                const seq = meta.seq;
                // 事件 params 即本轮实际发送值；缺省时气泡不显示参数行。
                const evParams = meta.params;
                setChatMessages((prev) => {
                  if (matched) {
                    return prev.map((m) => {
                      if (m.id !== meta.client_id) return m;
                      return { ...m, seq, ...(evParams ? { params: evParams } : {}) };
                    });
                  }
                  const msg: Message = {
                    id: `u-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
                    sessionId: sid,
                    role: 'user',
                    content: meta.content ?? '',
                    time: meta.time ? formatMessageTime(meta.time) : nowTime(),
                    seq,
                    ...(evParams ? { params: evParams } : {}),
                  };
                  // 插到本 session 第一条 seq 更大的消息前；无则追加尾部
                  //（尾部可能是正在流式的无 seq 气泡，保持其在最后）。
                  const idx = prev.findIndex(
                    (m) => m.sessionId === sid && m.seq !== undefined && m.seq > seq,
                  );
                  return idx === -1
                    ? [...prev, msg]
                    : [...prev.slice(0, idx), msg, ...prev.slice(idx)];
                });
                onMsgCommitted?.(sid, {
                  seq,
                  clientId: meta.client_id,
                  content: meta.content,
                  params: evParams,
                  matched,
                });
              }
            }
            onSessionMeta?.(sid, meta);
            return;
          }
          case 'sync': {
            // 后端 replay 完成，进入 live 模式。
            // handler.replaying 置 false 让后续 chunk/error/finish 走正常路径；
            // 不在此处 unregister：sync 后仍有 live chunk（活跃 session 持续 WriteChunk），
            // 且 replay 模式驻留的死 handler 会由下次 doSend 的 streamHandlersRef.set 自然覆盖。
            const h = streamHandlersRef.current.get(sid);
            if (h) h.replaying = false;
            return;
          }
        }
      } catch {}
    },
    [
      scheduleFlush,
      flushNow,
      unregisterHandler,
      onNewSession,
      onSessionMeta,
      setStreaming,
      appendSeg,
      migrateInterrupts,
      onMsgCommitted,
      createAssistantBubble,
    ],
  );

  // 真实发送逻辑（doSend）：创建 handler + 推 userMsg/assistantMsg + 发 send WS 消息
  const doSend = useCallback(
    (
      text: string,
      sid: string,
      refs: DrawerItem[] = [],
      imageDataUrls: string[] = [],
      explicitOverride?: { vendor: string; name: string } | null,
      params?: ChatParamPatch,
    ) => {
      if (!text.trim() && refs.length === 0) return;
      if (wsStatus !== 'connected') {
        onError?.('连接未就绪，请稍候');
        return;
      }
      if (streamingSessions.has(sid)) {
        // LLM 输出中插嘴：消息入缓存层（不 append 消息区、不创建 handler），
        // 仍发 send —— 后端 IsActive 检测后入 pending 队列；缓存层在
        // interrupt-consumed（消费点 1）或新一轮 session-active（消费点 2）时迁移。
        // id 由前端生成并随 send 带给后端，用于取消排队中的插嘴（cancel-interrupt）。
        const intrId = `i-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
        setPendingInterrupts((prev) => [
          ...prev,
          {
            id: intrId,
            sid,
            text,
            refs,
            imageDataUrls,
            time: nowTime(),
          },
        ]);
        // currentModel 尚未由 effect 赋值时（如升级自动发送早于模型列表渲染），按已加载的模型列表解析默认模型
        // 注意：不写回 lastModel——lastModel 只记录用户主动选择的模型，
        // 续聊老会话时发送用的是该会话恢复的模型，写回会污染全局默认。
        const overrideModel =
          explicitOverride ?? currentModel ?? resolveDefaultModel(activeModelsRef.current);
        wsSend({
          type: 'send',
          session_id: sid,
          data: {
            id: intrId,
            content: text,
            ...(refs.length > 0 ? { refs } : {}),
            ...frameParams(params),
            ...(overrideModel ? { vendor: overrideModel.vendor, model: overrideModel.name } : {}),
          },
        });
        return;
      }

      // 发送成功后清掉 revokeSignal，避免下次发送时重复回填
      setRevokeSignal(null);

      // 参数行只显示服务端算出的实际发送值：收到 msg-committed 后回填。
      const userMsg: Message = {
        id: `u-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        sessionId: sid,
        role: 'user',
        content: text,
        time: nowTime(),
        ...(imageDataUrls.length > 0 ? { refs: imageDataUrls } : {}),
      };
      const assistantId = `a-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
      const assistantMsg: Message = {
        id: assistantId,
        sessionId: sid,
        role: 'assistant',
        content: '',
        reasoning: '',
        tool_calls: [],
        time: nowTime(),
      };
      setChatMessages((prev) => [...prev, userMsg, assistantMsg]);
      finishedSessionsRef.current.delete(sid);
      setStreaming(sid, true);

      const handler: StreamHandler = {
        sessionId: sid,
        assistantId,
        segments: [],
        thinkSplitter: new ThinkTagSplitter(),
        flushTimer: null,
        toolIndexById: new Map(),
        replaying: false,
        gotFinish: false,
        awaitingFirstChunk: true,
      };
      streamHandlersRef.current.set(sid, handler);

      // 同上：currentModel 未就绪时按已加载的模型列表解析默认模型；不写回 lastModel（见上）
      const overrideModel =
        explicitOverride ?? currentModel ?? resolveDefaultModel(activeModelsRef.current);
      // 保存撤回编辑信息（不含模型：始终跟随用户当下选中的 model）
      pendingRetryRef.current.set(sid, { sid, text, refs, imageDataUrls });
      wsSend({
        type: 'send',
        session_id: sid,
        data: {
          // client id 与乐观气泡 userMsg.id 一致，后端落盘后经 msg-committed 回传用于回填 data-seq
          id: userMsg.id,
          content: text,
          ...(refs.length > 0 ? { refs } : {}),
          ...frameParams(params),
          ...(overrideModel ? { vendor: overrideModel.vendor, model: overrideModel.name } : {}),
        },
      });
    },
    [wsStatus, wsSend, streamingSessions, setStreaming, onError, currentModel],
  );

  doSendRef.current = doSend;

  const handleSend = useCallback(
    (
      text: string,
      refs: DrawerItem[] = [],
      imageDataUrls: string[] = [],
      overrideModel?: { vendor: string; name: string },
      params?: ChatParamPatch,
    ) => {
      if (currentSessionId) {
        doSend(text, currentSessionId, refs, imageDataUrls, overrideModel ?? null, params);
        return;
      }
      // 新建 session 路径：缓存 text / refs，发 watch{“”} 等 session 消息回来；模型走 currentModel
      if (!text.trim() && refs.length === 0) return;
      if (wsStatus !== 'connected') {
        onError?.('连接未就绪，请稍候');
        return;
      }
      pendingSendRef.current = text;
      pendingSendParamsRef.current = params;
      pendingRefsRef.current = refs;
      pendingDataUrlsRef.current = imageDataUrls;
      wsSend({ type: 'watch', session_id: '' });
    },
    [currentSessionId, wsStatus, wsSend, doSend, onError],
  );

  // 取消当前 session 的生成。
  // 必须乐观地清掉 streamingSessions，否则在 chat-finished meta 到达前端之前
  // 用户立刻重发，doSend 会被 streamingSessions.has 静默丢弃。
  const handleStop = useCallback(() => {
    if (!currentSessionId) return;
    setStreaming(currentSessionId, false);
    wsSend({ type: 'cancel', session_id: currentSessionId });
  }, [wsSend, currentSessionId, setStreaming]);

  const handleRetryNow = useCallback(() => {
    if (!currentSessionId) return;
    wsSend({ type: 'retry-now', session_id: currentSessionId });
  }, [wsSend, currentSessionId]);

  // 撤回最后一条消息（用户消息 + 出错的助手消息），把内容回填到 composer
  // 用于错误时让用户编辑后重新发送，而不是原样重发
  const handleRevoke = useCallback(() => {
    // 撤回只作用于当前 session（撤回按钮渲染在当前 session 的 ErrorCard 上）
    const sid = currentSessionIdRef.current;
    if (!sid) return;
    const retryInfo = pendingRetryRef.current.get(sid);
    if (!retryInfo) return;
    const { text, refs, imageDataUrls } = retryInfo;

    // 从 chatMessages 中移除最后两条：用户消息 + 出错的助手消息
    setChatMessages((prev) => {
      const msgs = prev.filter((m) => m.sessionId === sid);
      if (msgs.length < 2) return prev;

      // 找到最后两条同 session 的消息（应该是 user + assistant）
      const lastTwo = msgs.slice(-2);
      // 检查是否一个是 user 一个是 assistant
      const isPair =
        (lastTwo[0].role === 'user' && lastTwo[1].role === 'assistant') ||
        (lastTwo[0].role === 'assistant' && lastTwo[1].role === 'user');
      if (!isPair) return prev;

      const removeIds = new Set(lastTwo.map((m) => m.id));
      return prev.filter((m) => !removeIds.has(m.id));
    });

    // 清理该 session 的 retry 信息，防止再次误触发重试
    pendingRetryRef.current.delete(sid);

    // 触发 composer 回填
    setRevokeSignal({ sid, text, refs, imageDataUrls });
  }, []);
  // 让 LLM 从上次 tool loop 中断处续跑：复用 doSend 但 content 强制为 "继续"，
  // refs/imageDataUrls 清空（不应重复带附件）。history 末尾是 assistant(tool_calls) +
  // 自动注入的 "tool: ERROR ... please retry"，LLM 会自然收敛、不会重复已成功的步骤。
  // 模型不传，由 doSend 读取 currentModel（用户当下选中的），
  // 与首次发送、撤回编辑后重发保持一致。
  const handleContinue = useCallback(() => {
    // 目标即当前 session（ErrorCard 渲染在当前 session 消息里）。
    // 不读 pendingRetryRef：单值 ref 会被其他 session 覆盖，导致"继续"发错 session。
    const sid = currentSessionIdRef.current;
    if (!sid) return;
    doSendRef.current('继续', sid, [], [], null);
  }, []);
  const loadHistory = useCallback(
    (
      sid: string,
      msgs: Message[],
      activeSeq?: number,
      savedModel?: { vendor: string; name: string } | null,
    ) => {
      // 如果该 sid 还有活跃 handler，先把 handler.segments 落盘
      const h = streamHandlersRef.current.get(sid);
      if (h) flushNow(h);
      // 在途乐观占位：doSend 刚插入、尚未收到任何 chunk 的 assistant 气泡。
      // 它不在服务端历史里（未落盘），整批替换会把它抹掉，等待泡泡随之消失——
      // 故捕获后在非 active 分支补回末尾（active 分支由后端 active 伪消息接管）。
      const inflight = h?.awaitingFirstChunk
        ? chatMessagesRef.current.find((m) => m.id === h.assistantId)
        : undefined;
      // 同一轮的乐观 user 气泡也要连带补回，否则补做刷新会把绿色泡泡抹掉。
      // 已落盘信号 = msg-committed 回填的 seq：有 seq 说明历史里必有，不补（防重复）。
      let inflightUser: Message | undefined;
      if (inflight) {
        const aIdx = chatMessagesRef.current.findIndex((m) => m.id === inflight.id);
        const prev = aIdx > 0 ? chatMessagesRef.current[aIdx - 1] : undefined;
        if (prev && prev.sessionId === sid && prev.role === 'user' && prev.seq === undefined) {
          inflightUser = prev;
        }
      }
      if (activeSeq && activeSeq > 0 && msgs.length > 0) {
        // session 正在生成：从 HTTP active 消息创建 handler，设 lastSeq=activeSeq
        // 替代旧的"流式接续保护"逻辑（active 消息已是 msgs 最后一条）
        const lastMsg = msgs[msgs.length - 1];
        streamHandlersRef.current.set(sid, {
          sessionId: sid,
          assistantId: lastMsg.id,
          segments: lastMsg.segments ? lastMsg.segments.map((s) => ({ ...s })) : [],
          model: lastMsg.model,
          vendor: lastMsg.vendor,
          thinkSplitter: new ThinkTagSplitter(),
          flushTimer: null,
          toolIndexById: new Map(),
          replaying: false,
          lastSeq: activeSeq,
          gotFinish: false,
          awaitingFirstChunk: false, // loadHistory 处于轮次中间，finish 清理对它合法
        });
        // chatMessages 只装当前 sid：直接整批替换。
        setChatMessages(msgs);
      } else {
        // 非生成中：与 active 分支一致，整批替换为当前 sid 的历史 tail。
        // 旧实现保留 prev 是为"流式接续保护"，但切 session 时 prev 是旧 sid 消息，保留会累积。
        // HTTP tail 已含最终内容；落盘延迟时 chat-finished handler 会用 tail:1 原地替换。
        // 在途乐观占位不在历史里，直接替换会让等待泡泡消失——补回末尾。见 inflight 注释。
        // 乐观 user 气泡同理（顺序保持 user 在 assistant 前）。
        const extras: Message[] = [];
        if (inflightUser && !msgs.some((m) => m.id === inflightUser.id)) {
          extras.push(inflightUser);
        }
        if (inflight && !msgs.some((m) => m.id === inflight.id)) {
          extras.push(inflight);
        }
        setChatMessages(extras.length > 0 ? [...msgs, ...extras] : msgs);
      }
      // 进入会话时恢复该 session 上次使用的模型。优先级：
      // 1. savedModel（后端内存记录的 session 最后发送模型，随 list/meta 透传）——
      //    在途 turn（未落盘/已取消）的模型只有这里有；
      // 2. 历史最后一条带 model/vendor 的落盘 assistant 消息；
      // 3. 全局默认（localStorage readLastModel）。
      // 前两级均经 pickCurrentModel 容错匹配（模型已下架/改名时回退下一级）。
      // 仅在"切换进入当前 session"时恢复；同 session 整批刷新（reloadSession）不覆盖
      // 用户当下选中的模型。恢复的模型不写回 localStorage，全局默认语义保持独立；
      // 新会话不走此路径：由新会话入口显式调用 resetModelToDefault。
      // sid 必须是当前 session：后台 session 的 loadHistory 绝不允许改动选择器，
      // 否则别的会话结束会把自己的模型传染到正在进行的会话上。
      const isSwitch =
        sid === currentSessionIdRef.current &&
        !chatMessagesRef.current.some((m) => m.sessionId === sid);
      if (isSwitch) {
        // 前三级优先级链见 pickRestoreModel；结果再经 pickCurrentModel 容错匹配
        setCurrentModel(
          pickCurrentModel(
            pickRestoreModel(savedModel, msgs, readLastModel()),
            activeModelsRef.current,
          ),
        );
      }
    },
    [flushNow],
  );
  // 拉取单个 tool call 的完整 arguments / result（折叠展开时调用）。
  // 不缓存、不进 chatMessages——调用方 fetch 完直接渲染即可。
  const loadToolDetail = useCallback(
    (sid: string, toolCallId: string) => getToolDetail(sid, toolCallId),
    [],
  );

  const getLastSeq = useCallback((sid: string): number => {
    const h = streamHandlersRef.current.get(sid);
    return h?.lastSeq ?? 0;
  }, []);

  // 该 sid 是否存在"刚发出、尚未收到任何 chunk"的在途发送。
  // 调用方（历史整批刷新）据此判断：此刻替换消息区会抹掉乐观占位气泡。
  const isAwaitingFirstChunk = useCallback(
    (sid: string): boolean => !!streamHandlersRef.current.get(sid)?.awaitingFirstChunk,
    [],
  );

  // 把更早的历史消息 prepend 到当前 sid 消息头部（滑动窗口向上加载）。
  // chatMessages 只装当前 sid：按 id 去重防止边界重叠。
  // 异步 inflight 期间用户可能已切换 session，丢弃非当前 sid 的 older。
  const prependHistory = useCallback((older: Message[]) => {
    if (!currentSessionIdRef.current) return;
    setChatMessages((prev) => {
      // setState updater 内再校一次：批量执行期间 sid 可能再变。
      const sid = currentSessionIdRef.current;
      const existing = new Set(prev.map((m) => m.id));
      const fresh = older.filter((m) => m.sessionId === sid && !existing.has(m.id));
      // merge 后按 seq 升序排，保证并发响应下 state 顺序仍按 seq 升序（无 seq 排末尾）。
      return [...fresh, ...prev].sort((a, b) => (a.seq ?? Infinity) - (b.seq ?? Infinity));
    });
  }, []);
  const clearMessages = useCallback((sid: string) => {
    // 先丢弃 handler 再清消息区：否则 handler 上排队的 flush 会命中 projectHandler
    // 的孤儿自愈，把已删 session 的气泡补插回来。
    const h = streamHandlersRef.current.get(sid);
    if (h) {
      if (h.flushTimer !== null) cancelAnimationFrame(h.flushTimer);
      streamHandlersRef.current.delete(sid);
    }
    setChatMessages((prev) => prev.filter((m) => m.sessionId !== sid));
  }, []);

  return {
    chatMessages,
    streamingSessions,
    pendingInterrupts,
    removePendingInterrupt,
    isCurrentStreaming,
    lastOutputAt,
    currentModel,
    selectModel,
    resetModelToDefault,
    setStreaming,
    unregisterHandler,
    handleSend,
    handleStop,
    handleRetryNow,
    handleRevoke,
    handleContinue,
    revokeSignal,
    /**
     * 直接对指定 sid 发送一条消息。区别于 handleSend：
     *   - handleSend 用 hook 内的 currentSessionId（来自 prop），创建 session 后立刻调用会拿到旧值；
     *   - sendTo 由调用方显式指定 sid，避免 React state 异步更新导致 race。
     * 用于"快捷提问"等场景：先创建 session 拿到 sid，再 sendTo(sid, text)。
     */
    sendTo: (
      sid: string,
      text: string,
      refs: DrawerItem[] = [],
      imageDataUrls: string[] = [],
      overrideModel?: { vendor: string; name: string } | null,
      params?: ChatParamPatch,
    ) => doSend(text, sid, refs, imageDataUrls, overrideModel ?? null, params),
    loadHistory,
    getLastSeq,
    loadToolDetail,
    isAwaitingFirstChunk,
    prependHistory,
    clearMessages,
    onMessage,
  };
}

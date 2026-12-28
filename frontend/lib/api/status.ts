import { get, post } from './core';
// ============ LLM 状态 ============

export interface LlmStatus {
  /**
   * 系统就绪状态码（后端 /api/status 返回）：
   *   0 = 就绪（存在 active 的供应商/模型，可聊天，无遮罩）
   *   1 = 缺少至少一个 active 的供应商/模型
   *
   * 系统任务的模型（自动标题等）不构成就绪门槛。
   */
  status: number;
}

/**
 * 查询系统就绪状态（用于聊天页判断是否显示"未配置"遮罩）。
 * 普通已登录用户可调。
 */
export async function getLlmStatus(): Promise<LlmStatus> {
  return get<LlmStatus>('/api/status').then((r) => r.data ?? { status: 1 });
}
// ============ 模式开关（HITL / AUTO）============

export type RunMode = 'HITL' | 'AUTO';

/** 查询当前运行模式（启动时永远为 HITL）。 */
export async function getMode(): Promise<RunMode> {
  return get<{ mode: RunMode }>('/api/mode').then((r) => r.data?.mode ?? 'HITL');
}

/** 切换运行模式。后端内存态，重启后回到 HITL。 */
export async function setMode(mode: RunMode): Promise<RunMode> {
  return post<{ mode: RunMode }>('/api/mode', { mode }).then((r) => r.data?.mode ?? 'HITL');
}

// ============ Gateway 连接状态 ============

export interface GwConnStatus {
  /** 当前是否连接到 Gateway。false 时表示未配置 / 重连中。 */
  connected: boolean;
  /** 已配置的 Gateway URL（无论连接是否成功都返回，hover 时给用户看"连的是谁"）。 */
  gateway_url: string;
  /** 状态变化时刻的 unix 时间戳；0 表示尚未发生过状态切换。 */
  since: number;
  /** 最近一次连接失败的错误信息；连接成功后清空。 */
  last_error?: string;
  /** 本 agent 注册到 gateway 时使用的名称；未注册为空串。 */
  agent_name?: string;
}

/**
 * 查询 Agent 与 Gateway 的连接状态，供 sidebar 轮询显示图标。
 * 未注册到 gateway 时返回 connected=false、gateway_url=""，前端据此隐藏图标。
 */
export async function getGwConn(): Promise<GwConnStatus> {
  return get<GwConnStatus>('/api/gwconn').then(
    (r) =>
      r.data ?? {
        connected: false,
        gateway_url: '',
        since: 0,
      },
  );
}

/**
 * 凭注册码把本 agent 注册到 gateway。握手目标与落库地址均取自注册码内嵌地址。
 * 失败（注册码无效/过期、gateway 不可达等）抛出 {code, mesg}。
 */
export async function registerGateway(
  regCode: string,
): Promise<{ name: string; gateway_url: string }> {
  return post<{ name: string; gateway_url: string }>('/api/gwregister', {
    reg_code: regCode,
  }).then((r) => r.data);
}

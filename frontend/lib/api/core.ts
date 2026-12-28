/**
 * hap API 调用封装
 *
 * hap 返回格式：
 * - HTTP 404: 路径不存在
 * - HTTP 405: 方法错误
 * - HTTP 200: 业务层返回，JSON 格式 {"code": xxx, "data": ..., "mesg": "..."}
 *
 * code 约定：
 * - 0 或 200: 成功
 * - 其他: 业务错误，mesg 包含错误信息
 *
 * 401 处理：
 * - 检测到 HTTP 401 或业务 code === 401（未授权）时，自动跳转到登录页
 * - 凭据在服务端 device 表里，浏览器侧无可清之物，直接跳转登录页
 * - 经 gateway 数据面回来的 401 带 X-Bty-Agent 头（标识是哪个 agent 拒绝的），
 *   此时跳回 gateway 登录页并带上该 agent 名，由 gateway 页做该 agent 的登录
 * - 模块级 redirectingToLogin 标志防止短时间内多次 401 触发重复跳转
 */

import { checkVersion, installChunkErrorHandler, isDev, isStale } from '../stale-build';

// file-local：仅本文件内部使用。外部消费者通过 api<T>() 的推断类型使用即可。
export interface HapResponse<T = unknown> {
  code: number;
  data: T;
  mesg: string;
}

interface ApiError {
  code: number;
  mesg: string;
  data?: unknown;
  stale?: boolean;
}

// 模块级：防止短时间内多次 401 触发重复跳转
let redirectingToLogin = false;
let versionCheckInitialized = false;

function initializeVersionCheck(): void {
  if (versionCheckInitialized || typeof document === 'undefined') return;
  versionCheckInitialized = true;
  if (isDev()) return;

  installChunkErrorHandler();
  void checkVersion();
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') void checkVersion();
  });
  setInterval(() => void checkVersion(), 60000);
}

initializeVersionCheck();

/**
 * 处理 401：跳登录页。
 * agentName 非空表示这次 401 来自 gateway 数据面（响应头 X-Bty-Agent），
 * 应跳回 gateway 登录页而不是 agent 自己的 /login（后者经 gateway 禁止登录）。
 */
function handleUnauthorized(agentName: string) {
  if (redirectingToLogin) return;
  redirectingToLogin = true;
  // 登录态真相在 agent 侧：无论是否带 X-Bty-Agent 头，都经 /api/gwconn
  // 拿 gateway 地址弹回 gateway 登录页（展开对应 agent 的表单）。
  // agent 名优先用响应头；缺失时退回 /api/gwconn 上报的 agent_name。
  fetch('/api/gwconn')
    .then((r) => r.json())
    .then((body) => {
      const gw = (body?.data?.gateway_url ?? '').replace(/\/+$/, '');
      const name = agentName || body?.data?.agent_name || '';
      if (gw) {
        window.location.href = `${gw}/?agent=${encodeURIComponent(name)}`;
      } else {
        // 未注册到 gateway（直连部署）：回 agent 自己的登录页。
        window.location.href = '/login';
      }
    })
    .catch(() => {
      window.location.href = '/login';
    });
}

/**
 * 调用 API
 * @param path API 路径
 * @param options fetch 选项
 * @returns 成功返回 {code, data}，失败抛出错误对象 {code, mesg, data?}
 */
export async function api<T = unknown>(
  path: string,
  options?: RequestInit,
): Promise<HapResponse<T>> {
  if (isStale()) {
    throw { code: 0, mesg: '页面版本已过期', stale: true } satisfies ApiError;
  }
  const res = await fetch(path, {
    headers: {
      'Content-Type': 'application/json',
    },
    ...options,
  });
  const body = await res.json();
  // HTTP 401 → 未授权，自动跳登录；登录接口自身的 401 表示凭证错误，直接抛给调用方展示
  if (res.status === 401 && path !== '/api/admin/login') {
    handleUnauthorized(res.headers.get('X-Bty-Agent') ?? '');
    const err: ApiError = { code: 401, mesg: body.mesg || '未授权' };
    throw err;
  }
  // HTTP 层面失败（404/405）直接抛出
  if (!res.ok) {
    const err: ApiError = {
      code: res.status,
      mesg: body.mesg || `HTTP ${res.status}`,
      data: body.data,
    };
    throw err;
  }
  // 业务层 401 同样处理（防御性，后端通常通过 HTTP 401 返回）；登录接口除外
  if (body.code === 401 && path !== '/api/admin/login') {
    handleUnauthorized(res.headers.get('X-Bty-Agent') ?? '');
    const err: ApiError = { code: 401, mesg: body.mesg || '未授权' };
    throw err;
  }

  // 业务层错误也抛出
  if (body.code !== 0 && body.code !== 200) {
    const err: ApiError = {
      code: body.code,
      mesg: body.mesg || '未知错误',
      data: body.data,
    };
    throw err;
  }

  return body as HapResponse<T>;
}

/**
 * GET 请求
 */
export async function get<T = unknown>(path: string): Promise<HapResponse<T>> {
  return api<T>(path, { method: 'GET' });
}

/**
 * POST 请求
 */
export async function post<T = unknown>(path: string, data?: unknown): Promise<HapResponse<T>> {
  return api<T>(path, {
    method: 'POST',
    body: data ? JSON.stringify(data) : undefined,
  });
}

/**
 * PUT 请求
 */
export async function put<T = unknown>(path: string, data?: unknown): Promise<HapResponse<T>> {
  return api<T>(path, {
    method: 'PUT',
    body: data === undefined ? undefined : JSON.stringify(data),
  });
}

/**
 * multipart 上传；不设 Content-Type，由浏览器自动生成 boundary
 */
export async function upload<T = unknown>(path: string, form: FormData): Promise<HapResponse<T>> {
  return api<T>(path, {
    method: 'POST',
    headers: {},
    body: form,
  });
}

/**
 * DELETE 请求
 */
export async function del<T = unknown>(path: string): Promise<HapResponse<T>> {
  return api<T>(path, { method: 'DELETE' });
}

/* admin 页专用 API 模块：集中 fetch，鉴权失败不跳转 /login（admin 鉴权语义与 agent 侧不同） */

interface ApiBody {
  code?: number;
  mesg?: string;
  help?: string;
  data?: { authenticated?: boolean } & Record<string, unknown>;
}

async function post(path: string, body?: unknown): Promise<ApiBody> {
  const r = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return r.json();
}

/* agent 条目：与 GET /api/admin/agents 返回对齐 */
export interface AdminAgent {
  name: string;
  online: boolean;
  version: string;
  data_port: number | null;
  external: boolean;
  created: number;
  updated: number;
  connected_at?: number;
}

export const adminApi = {
  status: async (): Promise<ApiBody> => {
    const r = await fetch('/api/admin/status');
    return r.json();
  },
  login: (token: string) => post('/api/admin/login', { token }),
  logout: async (): Promise<void> => {
    await post('/api/admin/logout');
  },
  otpSync: (source: string, token: string) => post('/api/otp-sync', { source, token }),
  /* agent 列表（长授权） */
  agents: async (): Promise<ApiBody> => {
    const r = await fetch('/api/admin/agents');
    return r.json();
  },
  /* 短授权：验 OTP，签发 10 分钟滑动窗口 cookie */
  shortauth: (token: string) => post('/api/admin/shortauth', { token }),
  /* 签发注册码（短授权），data: { regcode, expires（unix 秒） } */
  regcode: (name: string) => post('/api/admin/regcode', { name }),
  /* 数据库结构差异（长授权），data: { required, tables, diffs } */
  schema: async (): Promise<ApiBody> => {
    const r = await fetch('/api/admin/schema');
    return r.json();
  },
  /* 创建外部 agent（短授权），data: { name, apikey, memo }；apikey 仅本次返回 */
  createExternalAgent: (name: string, memo: string) =>
    post('/api/admin/agents/external', { name, memo }),
  /* 重置外部 agent 密钥（短授权），data: { name, apikey }；apikey 仅本次返回 */
  rekeyExternalAgent: (name: string) =>
    post('/api/admin/agents/external/rekey', { name }),
  /* 删除 agent（短授权），data_port 记录随行删除 */
  delAgent: async (name: string): Promise<ApiBody> => {
    const r = await fetch(`/api/admin/agents?name=${encodeURIComponent(name)}`, {
      method: 'DELETE',
    });
    return r.json();
  },
};

export const isOk = (b: ApiBody) => b.code === 0 || b.code === 200;

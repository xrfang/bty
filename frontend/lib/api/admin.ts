import { api, del, get, post } from './core';
// ============ LLM 相关 API ============

export async function listVendors(options: { scope?: 'mine' } = {}): Promise<Vendor[]> {
  const query = options.scope ? `?scope=${options.scope}` : '';
  return get<{ vendors: Vendor[] }>(`/api/vendors${query}`).then((r) =>
    (r.data?.vendors ?? []).filter((v): v is Vendor => v != null),
  );
}

export async function createVendor(
  data: Omit<Vendor, 'id' | 'created' | 'updated'>,
): Promise<Vendor> {
  return post<Vendor>('/api/vendors', data).then((r) => r.data);
}

export async function updateVendor(id: string, data: Partial<Vendor>): Promise<Vendor> {
  return post<Vendor>(`/api/vendors/${id}`, data).then((r) => r.data);
}

export async function deleteVendor(id: string): Promise<void> {
  await del(`/api/vendors/${id}`);
}

export async function toggleVendor(id: string): Promise<{ id: number; active: number }> {
  return post<{ id: number; active: number }>(`/api/vendors/${id}/toggle`).then((r) => r.data);
}

export async function listModels(
  options: { all?: boolean; scope?: 'mine' } = {},
): Promise<Model[]> {
  const params = new URLSearchParams();
  if (options.all) params.set('all', '1');
  if (options.scope) params.set('scope', options.scope);
  const query = params.toString() ? `?${params}` : '';
  return get<{ models: Model[] }>(`/api/models${query}`).then((r) =>
    (r.data?.models ?? []).filter((m): m is Model => m != null),
  );
}

export async function createModel(data: Omit<Model, 'id' | 'created' | 'updated'>): Promise<Model> {
  return post<Model>('/api/models', data).then((r) => r.data);
}

export async function updateModel(id: string, data: Partial<Model>): Promise<Model> {
  return post<Model>(`/api/models/${id}`, data).then((r) => r.data);
}

export async function deleteModel(id: string): Promise<void> {
  await del(`/api/models/${id}`);
}

export async function toggleModel(id: string): Promise<{ id: number; active: number }> {
  return post<{ id: number; active: number }>(`/api/models/${id}/toggle`).then((r) => r.data);
}

// ============ 制品（升级分发）============

export interface ArtifactInfo {
  version: string;
  arch: string;
  sha256: string;
  size: number;
  created: number; // unix 秒
}

// 上传制品（multipart，短授权 cookie 自动携带）。服务端解析通过即入库。
export async function uploadArtifact(file: File): Promise<ArtifactInfo> {
  const fd = new FormData();
  fd.append('file', file);
  // 覆盖默认 JSON Content-Type，交由浏览器生成 multipart boundary
  return api<ArtifactInfo>('/api/admin/artifacts', {
    method: 'POST',
    body: fd,
    headers: {},
  }).then((r) => r.data);
}

// 列出已入库制品元信息，附带 gateway 自身版本(self)与运行架构(arch)
export async function listArtifacts(): Promise<{
  artifacts: ArtifactInfo[];
  self: string;
  arch: string;
}> {
  return get<{ artifacts: ArtifactInfo[]; self: string; arch: string }>(
    '/api/admin/artifacts',
  ).then((r) => ({
    artifacts: r.data?.artifacts ?? [],
    self: r.data?.self ?? '',
    arch: r.data?.arch ?? '',
  }));
}

// 安装时若新版会变更库结构，服务端不自动迁移，只返回人工升级说明
export interface ManualUpgrade {
  version: string;
  arch: string;
  /** 说明目录（workdir 下，含新版 DDL、差异说明、旧库快照） */
  dir: string;
  /** 文件名 → 内容说明 */
  files: Record<string, string>;
  /** 迁移与重试的操作指引 */
  hint: string;
}

// 安装指定 (version, arch) 制品到 gateway 自身（校验架构一致后原子替换并延迟重启）；
// 返回非空表示该版本需人工迁移数据库，未安装
export async function installArtifact(
  version: string,
  arch: string,
): Promise<ManualUpgrade | null> {
  const r = await post<ManualUpgrade & { manual_required?: boolean }>(
    `/api/admin/artifacts/apply?version=${encodeURIComponent(version)}&arch=${encodeURIComponent(arch)}`,
  );
  return r.data?.manual_required ? r.data : null;
}
// 删除指定 (version, arch) 的制品
export async function deleteArtifact(version: string, arch: string): Promise<void> {
  await del(
    `/api/admin/artifacts?version=${encodeURIComponent(version)}&arch=${encodeURIComponent(arch)}`,
  );
}

// ============ LLM 相关类型 ============

// ============ LLM 相关类型 ============

export interface Vendor {
  id: string; // 后端过拉值为 string
  name: string;
  base_url: string;
  api_key?: string; // 列表/详情响应中是脱敏字符串（前 5 + "***" + 末 1）；创建时是明文；编辑时可省略/留空表示不修改
  charge_by: 'token' | 'quota';
  /** 自定义 HTTP header，map[string]string 的 JSON。 */
  extra_hdr?: Record<string, string>;
  is_active: string; // "0"/"1"
  /** 归属：0 = 全局配置（管理员维护），非 0 = 该用户私有 */
  owner_uid?: number;
  created: number;
  updated: number;
}

export interface Model {
  id: string; // 后端过拉值为 string
  vendor_id: string;
  name: string;
  image: string; // "0"/"1"，是否支持图片输入
  thinking: string; // "0"/"1"，是否支持推理
  dialect?: Record<string, Record<string, string>>; // 参数方言映射（当前仅 UI 用 reasoning）
  context_size: string; // 上下文大小（token 数），"0" 表示未知
  is_active: string; // "0"/"1"
  /** 归属继承自所属 vendor：0 = 全局，非 0 = 该用户私有 */
  owner_uid?: number;
  /** 价格三列：非管理员查看全局模型时后端不下发 */
  price_input?: string; // 每百万 token 输入价格（元）
  price_cached?: string; // 每百万 token 缓存命中价格（元）
  price_output?: string; // 每百万 token 输出价格（元）
  created: number;
  updated: number;
}

/**
 * 上游 /models 端点返回的单个模型条目。
 * 字段名对齐 go.xrfang.cn/openai 的 ModelEntry（OpenAI 兼容协议）。
 * 失败时接口本身约定走标准 hap 错误流（参见 api_vendors.go 的 mapListModelsError）。
 */
export interface RemoteModelEntry {
  id: string;
  object?: string;
  owned_by?: string;
  created?: number;
}

/**
 * 拉取供应商上游暴露的模型列表。
 * 用于前端「添加/编辑模型」modal 的 datalist 自动补全，也兼任 vendor 连接测试（vendorId="0"）。
 *
 * @param vendorId  供应商 ID（必传）；传 "0" 表示测试模式，body 必须同时传 baseUrl + apiKey
 * @param apiKey    可选：覆盖 db 里的 api_key；测试模式必填
 * @param baseUrl   可选：覆盖 db 里的 base_url；测试模式必填
 */
export async function listVendorRemoteModels(
  vendorId: string,
  apiKey?: string,
  baseUrl?: string,
  model?: string,
): Promise<{ models: RemoteModelEntry[] }> {
  const body: Record<string, string> = {};
  if (apiKey) body.api_key = apiKey;
  if (baseUrl) body.base_url = baseUrl;
  if (model) body.model = model;
  return post<{ models: RemoteModelEntry[] }>(`/api/vendors/${vendorId}/models/list`, body).then(
    (r) => ({ models: r.data?.models ?? [] }),
  );
}

// ============ 模型可用性探测（/api/probe） ============

/**
 * 调用 /api/probe 做模型可用性探测（判定逻辑见 serve/api_probe.go）：向上游发最小
 * chat 请求，只有上游 2xx（code=200）才 resolve；
 * 失败 reject { code, mesg }：400 缺参 / 403 APIKEY 无效 / 501 端点或模型名错误 /
 * 503 端点不可达 / 500 响应无法解析，mesg 含上游 error.message / request_id。
 * probe 不返回模型列表；模型列表走 /api/vendors/{id}/models/list（模型页自动补全）。
 *
 * 凭证二选一：vendor_id（服务端从 db 取 base_url/api_key，vendor 的 api_key 对外脱敏只能走此路径）
 * 或 endpoint+apikey（测试连接场景，body 显式值优先于 db）。
 */
export async function probeModel(body: {
  vendor_id?: string;
  endpoint?: string;
  apikey?: string;
  extra_hdr?: string;
  model?: string;
}): Promise<void> {
  await post('/api/probe', body);
}

// ============ 工具密钥（config 表 usage != '' 行） ============

/** 工具密钥配置行（与 serve/api_config_keys.go 的 maskConfigKey 输出对齐） */
export interface ToolKey {
  key: string; // config.key
  usage: string; // config.usage（界面用途说明，由代码注册写入，不可修改）
  val: string; // 明文键值；redacted 项为脱敏预览串（前 5 + "***" + 末 1），未配置时为空串
  redacted: boolean; // 脱敏：仅配置输入时可见，保存后返回脱敏预览
  configured: boolean; // 是否已配置（redacted 项靠它区分"未配置"与"已配置但脱敏"）
  is_multi?: boolean; // 多行：modal 渲染 textarea（每行一条），否则 Input
  disabled: boolean; // 禁用：toolConfigGet 提取不到值
}

export async function listConfigKeys(): Promise<ToolKey[]> {
  return get<{ keys: ToolKey[] }>('/api/config-keys').then((r) => r.data?.keys ?? []);
}

export async function setConfigKey(key: string, val: string, disabled?: boolean): Promise<ToolKey> {
  return post<ToolKey>('/api/config-keys', { key, val, disabled }).then((r) => r.data);
}

// ============ 聊天底座提示词（专用界面维护，不在工具配置列表） ============

export async function getChatPrompt(): Promise<string> {
  return get<{ val: string }>('/api/chat-prompt').then((r) => r.data?.val ?? '');
}

export async function setChatPrompt(val: string): Promise<string> {
  return post<{ val: string }>('/api/chat-prompt', { val }).then((r) => r.data?.val ?? '');
}

export async function getChatPromptDefault(): Promise<string> {
  return get<{ val: string }>('/api/chat-prompt-default').then((r) => r.data?.val ?? '');
}

// ============ 聊天默认参数（专用界面维护，不在工具配置列表） ============

export async function getChatParams(): Promise<string> {
  return get<{ val: string }>('/api/chat-params').then((r) => r.data?.val ?? '');
}

export async function setChatParams(val: string): Promise<string> {
  return post<{ val: string }>('/api/chat-params', { val }).then((r) => r.data?.val ?? '');
}

// ============ 跨 agent 配置复制 ============

export interface CopyStats {
  vendors_inserted: number;
  vendors_updated: number;
  models_inserted: number;
  models_updated: number;
  models_skipped: number;
}

export async function listCopySources(): Promise<string[]> {
  return get<{ agents: string[] }>('/api/config/copy/sources').then((r) => r.data?.agents ?? []);
}

export async function copyConfigFrom(
  sourceAgent: string,
  login: string,
  passwd: string,
): Promise<CopyStats> {
  return post<CopyStats>('/api/config/copy', {
    source_agent: sourceAgent,
    source_login: login,
    source_passwd: passwd,
  }).then((r) => r.data);
}

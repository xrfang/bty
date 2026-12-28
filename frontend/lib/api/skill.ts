import { del, get, post, put, upload } from './core';

// ============ skill / pref 管理 API ============
//
// 与后端 pref / skill 表对应：
//   - skill 是文件系统 + DB 索引（SKILL.md frontmatter 写 name/description）；
//   - pref 是纯 DB 存储（title + body），按用户隔离（uid=0 为全局行）。
//
// pref 的 uid 传递沿用 profile.ts 约定：GET / DELETE 走查询串 `?uid=N`，
// POST 通过请求体字段 `uid`；uid=0（默认）操作全局行。
function withUid(path: string, uid: number): string {
  return uid > 0 ? `${path}?uid=${uid}` : path;
}

// scope 传递约定：查询串 `?scope=<workdir 绝对路径>`；缺省操作全局分区。
function withScope(path: string, scope?: string): string {
  return scope ? `${path}?scope=${encodeURIComponent(scope)}` : path;
}

// ============ 类型（与后端 JSON 字段一一对应）============

export interface SkillEntry {
  name: string; // 主键，也是 skillsRoot 下的目录名
  description: string;
  body?: string; // 仅详情接口返回
  files?: string[]; // 仅详情接口返回；相对路径，目录以 / 结尾
  usage: number;
  rank: number;
  updated?: number;
  scope?: string; // 项目分区（workdir）；空/缺省 = 全局
}

export interface PrefEntry {
  name: string;
  title: string;
  body?: string; // 仅详情接口返回
  usage: number;
  rank: number;
  updated?: number;
  source?: 'private' | 'shared' | 'overridden'; // 合并视图来源标注
}

// ============ skills ============

/** 列出合并视图的 skill 索引（不含 body）：项目条目在前，其后为未被 shadow 的全局条目；每条带 scope。 */
export async function listSkills(scope?: string): Promise<SkillEntry[]> {
  return get<{ skills: SkillEntry[] }>(withScope('/api/skills', scope)).then(
    (r) => r.data?.skills ?? [],
  );
}

/** 获取单个 skill 详情（含 body 与附属文件清单）。 */
export async function getSkill(name: string, scope?: string): Promise<SkillEntry> {
  return get<SkillEntry>(withScope(`/api/skills/${name}`, scope)).then((r) => r.data);
}

/** 创建/更新 skill（写 SKILL.md + 重建索引）。 */
export async function saveSkill(
  name: string,
  data: { description?: string; body?: string },
  scope?: string,
): Promise<SkillEntry> {
  return post<SkillEntry>(withScope('/api/skills', scope), {
    name,
    description: data.description ?? '',
    body: data.body ?? '',
  }).then((r) => r.data);
}

/** 删除 skill（连同目录一起删）。 */
export async function deleteSkill(name: string, scope?: string): Promise<void> {
  const qs: string[] = [];
  if (scope) qs.push(`scope=${encodeURIComponent(scope)}`);
  await del(`/api/skills/${name}${qs.length ? `?${qs.join('&')}` : ''}`);
}

// ============ skill 附件 ============

/** 读取附件文本内容（二进制文件后端拒绝）。 */
export async function getSkillFile(name: string, path: string, scope?: string): Promise<string> {
  return get<{ content: string }>(withScope(`/api/skills/${name}/files/${path}`, scope)).then(
    (r) => r.data?.content ?? '',
  );
}

/** 创建或覆盖文本附件（upsert，不存在则创建，支持子目录）。 */
export async function saveSkillFile(
  name: string,
  path: string,
  content: string,
  scope?: string,
): Promise<void> {
  await put(withScope(`/api/skills/${name}/files/${path}`, scope), { content });
}

/** 上传附件（multipart，支持子目录，同名覆盖）。 */
export async function uploadSkillFile(
  name: string,
  path: string,
  file: File,
  scope?: string,
): Promise<void> {
  const fd = new FormData();
  fd.append('file', file);
  await upload(withScope(`/api/skills/${name}/files?path=${encodeURIComponent(path)}`, scope), fd);
}

/** 删除附件（文件或空目录）。 */
export async function deleteSkillFile(name: string, path: string, scope?: string): Promise<void> {
  await del(withScope(`/api/skills/${name}/files/${path}`, scope));
}

// ============ prefs ============

/** 列出指定用户的偏好（不含 content）。 */
export async function listPrefs(uid = 0): Promise<PrefEntry[]> {
  return get<{ prefs: PrefEntry[] }>(withUid('/api/prefs', uid)).then((r) => r.data?.prefs ?? []);
}

/** 获取单个偏好详情（含 content）。 */
export async function getPref(name: string, uid = 0): Promise<PrefEntry> {
  return get<PrefEntry>(withUid(`/api/prefs/${name}`, uid)).then((r) => r.data);
}

/** 创建/更新偏好（纯 DB 存储，无文件系统）。 */
export async function savePref(
  name: string,
  data: { description?: string; content?: string },
  uid = 0,
): Promise<PrefEntry> {
  return post<PrefEntry>('/api/prefs', {
    name,
    description: data.description ?? '',
    content: data.content ?? '',
    ...(uid > 0 ? { uid } : {}),
  }).then((r) => r.data);
}

/** 删除偏好。 */
export async function deletePref(name: string, uid = 0): Promise<void> {
  await del(withUid(`/api/prefs/${name}`, uid));
}

// ============ 导出 ============

// 从 Content-Disposition 解析 attachment 文件名；解析不到返回空串。
function attachmentName(res: Response): string {
  const cd = res.headers.get('Content-Disposition') ?? '';
  const m = /filename="?([^";]+)"?/i.exec(cd);
  return m?.[1] ?? '';
}

// zip 附件下载的公共流程：blob → <a download> 触发保存 → 释放对象 URL。
async function downloadZip(res: Response, fallback: string): Promise<void> {
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = attachmentName(res) || fallback;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

// 本地时间戳，与后端文件名格式一致：YYYYMMDD-HHmmss
function exportStamp(): string {
  const d = new Date();
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
}

/**
 * 导出指定偏好为 zip 并触发浏览器下载。
 * 后端为整体失败语义：任一条目失败即非 2xx，解析 mesg 抛错。
 */
export async function exportPrefs(uid: number, names: string[]): Promise<void> {
  const res = await fetch('/api/prefs/export', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ uid, names }),
  });
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new Error(body.mesg || body.help || `HTTP ${res.status}`);
  }
  await downloadZip(res, `bty-export-prefs-${exportStamp()}.zip`);
}

/** 导出指定技能（name+scope）为 zip 并触发浏览器下载。 */
export async function exportSkills(entries: { name: string; scope?: string }[]): Promise<void> {
  const res = await fetch('/api/skills/export', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    // 后端把对象数组的原始 JSON 文本作为 names 参数再解析，直接发对象数组即可
    body: JSON.stringify({ names: entries }),
  });
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new Error(body.mesg || body.help || `HTTP ${res.status}`);
  }
  await downloadZip(res, `bty-export-skills-${exportStamp()}.zip`);
}

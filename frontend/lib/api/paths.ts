import { del, get, post } from './core';
/** 设为/更换项目根目录：后端原子换绑 is_home（home=1 query 参数）；无 project home 时首个目录自动成为 home。 */
export async function setSessionHome(sid: string, path: string): Promise<PathRow> {
  return post<PathRow>(`/api/paths/${sid}?home=1`, { path }).then((r) => r.data);
}

// ============ 文件抽屉 session_paths 相关 API ============

interface PathRow {
  id: number;
  path: string;
  /** 仅 addPath({create: true}) 时有意义：true=本次新建了目录，false=路径已存在/未启用创建 */
  created?: boolean;
  role?: 'proj' | 'home' | 'hist' | 'uploads' | '';
  /** 用户设定的写权限 */
  writable?: boolean;
  /** 归一化后真正生效的写权限（父目录可写时子目录也为 true） */
  effective_writable?: boolean;
  /** 写权限不可由用户切换（系统固定条目、项目目录） */
  locked?: boolean;
}

/** 开关某抽屉条目的写权限；返回更新后的条目（含归一化结果）。 */
export async function setPathWritable(
  sid: string,
  pid: number,
  writable: boolean,
): Promise<PathRow> {
  return post<PathRow>(`/api/paths/${sid}/writable`, { id: pid, writable }).then((r) => r.data);
}

interface PathsListResult {
  entries: PathRow[];
}

export async function listPaths(sid: string): Promise<PathsListResult> {
  return get<PathsListResult>(`/api/paths/${sid}`).then((r) => r.data ?? { entries: [] });
}

/**
 * 加入一条路径到 session 抽屉。
 * opts.create=true 时后端允许自动 mkdir 最后一段（仅当父目录已存在）。
 */
export async function addPath(
  sid: string,
  path: string,
  opts?: { create?: boolean },
): Promise<PathRow> {
  const qs = opts?.create ? '?create=true' : '';
  return post<PathRow>(`/api/paths/${sid}${qs}`, { path }).then((r) => r.data);
}

export async function deletePath(sid: string, pid: number): Promise<void> {
  await del(`/api/paths/${sid}?id=${pid}`);
}

export interface PathListEntry {
  name: string;
  kind: 'dir' | 'file';
  /**
   * git 状态：
   *   - file：自身的 git 状态
   *   - dir ：递归聚合——子树里任一修改文件为 unstaged（红）→ unstaged；
   *           否则任一 untracked（橙）→ untracked；否则任一 staged → staged；否则 undefined
   *
   * 取值：
   *   - 'unstaged'  : 工作区相对 index 有变化（modified）                       → 红色
   *   - 'untracked' : 未纳入 git（git status 的 `??` 标记）                       → 橙色，无 diff 按钮
   *   - 'staged'    : 只有 index 相对 HEAD 有变化（已 git add 但未 commit）        → 绿色
   *   - undefined   : clean 或不在 git 仓库内                                     → 默认色
   */
  git_status?: 'unstaged' | 'staged' | 'untracked';
  /** 文件字节数；dir 时缺省（后端 omitempty）。用于抽屉行右侧的 size 列。 */
  size?: number;
  /** 修改时间（Unix 秒）；时间排序模式下用于混排与显示相对时间。 */
  mtime?: number;
}

interface PathListResult {
  path: string;
  parent: string;
  root: string; // 服务端实际生效的 root 路径（canonicalize 后）。
  // pid>0 时 = 抽屉条目路径；pid=0 时 = 推荐目录或前端传入的 base。
  mode: 'browse' | 'view';
  hidden: boolean; // 服务端实际生效的 hidden 开关
  entries: PathListEntry[];
}

export async function listPathEntries(
  sid: string,
  pid: number,
  dir: string = '',
  hidden: boolean = false,
  base?: string, // 可选：picker 自定义根路径（绝对路径）。pid=0 时生效；pid>0 时后端忽略。
): Promise<PathListResult> {
  const qs = new URLSearchParams();
  qs.set('pid', String(pid)); // 始终带 pid：0=根，>0=条目内部
  if (dir) qs.set('dir', dir);
  if (hidden) qs.set('hidden', '1');
  if (base) qs.set('base', base);
  return get<PathListResult>(`/api/paths/${sid}?${qs}`).then(
    (r) =>
      r.data ?? {
        path: '',
        parent: '',
        root: '',
        mode: 'browse',
        hidden: false,
        entries: [],
      },
  );
}

// 在某 base 路径下追加一段相对路径；处理空 base 和多余斜杠
export function joinSub(base: string, sub: string): string {
  const t = sub.trim();
  if (!t) return base;
  return base ? `${base}/${t}` : t;
}

// 把一段子路径去掉最后一段（dirname）；空串返空串
export function dirnameSub(dir: string): string {
  if (!dir) return '';
  const i = dir.lastIndexOf('/');
  return i < 0 ? '' : dir.slice(0, i);
}

// 从一段 sub 里取最后一段的名字
export function basenameSub(dir: string): string {
  if (!dir) return '';
  const i = dir.lastIndexOf('/');
  return i < 0 ? dir : dir.slice(i + 1);
}

// ============ 单文件预览 / diff ============

export interface PathFileInfo {
  path: string;
  name: string;
  size: number;
  updated: number;
  kind: 'image' | 'text' | 'unsupported';
  text_type: 'source' | 'markdown' | 'plain' | 'csv' | '';
  language: string;
  mime: string;
  content: string;
  reason: string;
}

export interface PathDiffInfo {
  path: string;
  git_root: string;
  base: string;
  diff_type: 'modified' | 'untracked' | 'deleted';
  content: string;
  binary: boolean;
  too_large: boolean;
  size: number;
}

/** 取单文件预览信息（kind/size/updated/content）。 */
export async function getPathFile(
  sid: string,
  pid: number,
  relpath: string,
): Promise<PathFileInfo> {
  const qs = new URLSearchParams();
  qs.set('pid', String(pid));
  if (relpath) qs.set('relpath', relpath);
  return get<PathFileInfo>(`/api/files/${sid}/file?${qs}`).then((r) => r.data);
}

/** 单文件原始字节的 URL（供 <img>/<iframe> 直链，不触发下载）。 */
export function rawFileUrl(sid: string, pid: number, relpath: string): string {
  const qs = new URLSearchParams();
  qs.set('pid', String(pid));
  if (relpath) qs.set('relpath', relpath);
  return `/api/files/${sid}/file/raw?${qs}`;
}

/** 下载单文件原始字节到本地。通过 /file/raw 取回 blob，再触发浏览器保存。 */
export async function downloadFile(sid: string, pid: number, relpath: string): Promise<void> {
  const res = await fetch(rawFileUrl(sid, pid, relpath));
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new Error(body.mesg || body.help || `HTTP ${res.status}`);
  }
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = basenameSub(relpath) || 'download';
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
/**
 * 取单文件的 unified diff。
 *
 *   - staged=true  → git diff --cached（index vs HEAD，已暂存的变化）
 *   - staged=false → git diff（worktree vs index，未暂存的变化；默认）
 *   - base         → 显式 git ref（仅 staged=false 时生效，与原行为兼容）
 */
export async function getPathDiff(
  sid: string,
  pid: number,
  relpath: string,
  base: string = '',
  staged: boolean = false,
): Promise<PathDiffInfo> {
  const qs = new URLSearchParams();
  qs.set('pid', String(pid));
  if (relpath) qs.set('relpath', relpath);
  if (base) qs.set('base', base);
  if (staged) qs.set('staged', 'true');
  return get<PathDiffInfo>(`/api/files/${sid}/diff?${qs}`).then((r) => r.data);
}

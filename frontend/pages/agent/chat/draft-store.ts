// composer 输入草稿：按 session 隔离，切换 session 后切回可恢复。
// 文字走 sessionStorage 兜底页面刷新；附件含 File 对象无法序列化，
// 只存模块级内存 Map（页内切 session 可恢复，刷新丢失）。
import type { Attachment } from './types';

const DRAFT_PREFIX = 'bty-draft:';

function key(sid: string | null): string {
  return DRAFT_PREFIX + (sid ?? 'welcome');
}

export function getDraft(sid: string | null): string {
  return sessionStorage.getItem(key(sid)) ?? '';
}

export function setDraft(sid: string | null, text: string): void {
  if (text === '') {
    clearDraft(sid);
    return;
  }
  sessionStorage.setItem(key(sid), text);
}

export function clearDraft(sid: string | null): void {
  sessionStorage.removeItem(key(sid));
}

const attStore = new Map<string, Attachment[]>();

function attKey(sid: string | null): string {
  return sid ?? 'welcome';
}

export function getAtts(sid: string | null): Attachment[] {
  return attStore.get(attKey(sid)) ?? [];
}

export function setAtts(sid: string | null, atts: Attachment[]): void {
  if (atts.length === 0) {
    clearAtts(sid);
    return;
  }
  attStore.set(attKey(sid), atts);
}

export function clearAtts(sid: string | null): void {
  attStore.delete(attKey(sid));
}

// 是否存在任一 session 的未发送附件（附件含 File 对象，刷新即丢失）。
export function hasAnyAttachments(): boolean {
  for (const atts of attStore.values()) {
    if (atts.length > 0) return true;
  }
  return false;
}

// “改而不发”的参数暂存：按 session 隔离，仅本地回显（localStorage 兜底刷新）。
// 不落库：发送后清空，真正的持久化由消息自带的 Params 完成；欢迎页无 session 用 welcome 槽位。
const PENDING_PARAMS_PREFIX = 'bty-pending-params:';

function pendingKey(sid: string | null): string {
  return PENDING_PARAMS_PREFIX + (sid ?? 'welcome');
}

export interface PendingParams {
  temperature?: number;
  reasoning?: string;
}

export function getPendingParams(sid: string | null): PendingParams {
  try {
    const raw = localStorage.getItem(pendingKey(sid));
    return raw ? (JSON.parse(raw) as PendingParams) : {};
  } catch {
    return {};
  }
}

export function setPendingParams(sid: string | null, patch: PendingParams): void {
  const next = { ...getPendingParams(sid), ...patch };
  localStorage.setItem(pendingKey(sid), JSON.stringify(next));
}

export function clearPendingParams(sid: string | null): void {
  localStorage.removeItem(pendingKey(sid));
}

import { get, post } from './core';
import type { HistoryMsg } from './session';
// ============ 会话归档 API ============

/** 归档列表里的单个会话条目（仅 id + 标题） */
export interface ArchiveSession {
  id: string;
  title: string;
}

/** 一个归档日期分组：已打包（.tar.gz）或未打包（目录） */
export interface ArchiveGroup {
  date: string;
  packed: boolean;
  sessions: ArchiveSession[];
}

/** GET /api/archive 的响应数据（字段名与后端 JSON 严格一致） */
export interface ArchiveList {
  /** 归档根目录展示路径 */
  dir: string;
  /** 统计：跨度天数 */
  span_days: number;
  /** 统计：归档日数 */
  days: number;
  /** 统计：会话数 */
  sessions: number;
  /** 统计：体积（字节） */
  bytes: number;
  /** 备份数据保留天数（0 = 永久保留） */
  retention_days: number;
  groups: ArchiveGroup[];
}

const EMPTY_ARCHIVE: ArchiveList = {
  dir: '',
  span_days: 0,
  days: 0,
  sessions: 0,
  bytes: 0,
  retention_days: 0,
  groups: [],
};

/** 获取当前用户的会话归档列表与统计 */
export async function getArchiveList(): Promise<ArchiveList> {
  return get<ArchiveList>('/api/archive').then((r) => r.data ?? EMPTY_ARCHIVE);
}

/** 只读获取归档会话的可见对话历史（与正常聊天 HistoryMsg 同构） */
export async function getArchiveSession(date: string, id: string): Promise<HistoryMsg[]> {
  return get<{ messages: HistoryMsg[] }>(`/api/archive/${date}/sessions/${id}`).then(
    (r) => r.data?.messages ?? [],
  );
}

/** 设置备份数据保留天数（仅管理员；0=永久保留，100/200/400） */
export async function setArchiveRetention(days: number): Promise<number> {
  return post<{ retention_days: number }>('/api/archive/retention', { days }).then(
    (r) => r.data?.retention_days ?? 0,
  );
}

/** 单日归档 tar.gz 的下载地址 */
export function archiveDayDownloadUrl(date: string): string {
  return `/api/archive/${date}/download`;
}

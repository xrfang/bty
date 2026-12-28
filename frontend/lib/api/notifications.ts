import { get, post } from './core';

/** 通知级别：2=重要（banner 展示，确认后降为 1）, 1=普通（仅通知中心列表）。 */
export type NotificationLevel = 1 | 2;

/** 通知条目，字段镜像后端 serve.Notification 的 JSON tag。 */
export interface Notification {
  ident: string;
  head: string;
  body: string;
  level: NotificationLevel;
  class: string;
  /** unix 秒（UTC） */
  created: number;
  target?: string | null;
  expires?: number | null;
}

/** 获取当前用户收件箱（广播 + 定向，含惰性过期清理）。 */
export async function listNotifications(): Promise<Notification[]> {
  return get<{ notifications: Notification[] }>('/api/notifications').then(
    (r) => r.data?.notifications ?? [],
  );
}

/** 确认一条通知（重要通知 level 2→1）。 */
export async function readNotification(ident: string): Promise<void> {
  await post(`/api/notifications/${encodeURIComponent(ident)}/read`, {});
}

/** 关闭一条通知（level 2→1；level 1 直接删除）。 */
export async function dismissNotification(ident: string): Promise<void> {
  await post(`/api/notifications/${encodeURIComponent(ident)}/dismiss`, {});
}

/** 删除一条通知（不管 level 直接删）。 */
export async function deleteNotification(ident: string): Promise<void> {
  await post(`/api/notifications/${encodeURIComponent(ident)}/delete`, {});
}

/** 全部已读：所有消息 level 置为 1。 */
export async function markAllNotificationsRead(): Promise<void> {
  await post('/api/notifications/read-all', {});
}

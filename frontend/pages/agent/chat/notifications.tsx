'use client';

import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { CONTROL_ICON } from '@/components/ui/control';
import { useClickOutside } from '@/hooks/use-click-outside';
import {
  deleteNotification,
  listNotifications,
  markAllNotificationsRead,
  type Notification,
  readNotification,
} from '@/lib/api';
import { useWebSocket } from './useWebSocket';

/* ===== 共享通知 store：banner 与通知中心共用一份数据，所有变更走真实 API ===== */
let storeNotes: Notification[] = [];
const storeListeners = new Set<() => void>();
let storeLoadStarted = false;

/* banner 已展示过的通知 ident：这些通知不再重复上 banner */
const bannerShown = new Set<string>();

/**
 * 拉取通知：
 * - show：进入 chat 页/新会话/WS 建连成功，level-2 直接上 banner；
 * - silent：仅刷新 store，不改变 banner 展示状态。
 */
async function reloadNotes(mode: 'show' | 'silent' = 'silent') {
  try {
    storeNotes = await listNotifications();
  } catch {
    storeNotes = [];
  }
  if (mode === 'show') {
    storeNotes.forEach((n) => {
      if (n.level === 2) {
        bannerShown.add(n.ident);
      }
    });
  }
  storeListeners.forEach((l) => {
    l();
  });
}

/** 手工拉取并直接展示 banner（进入 chat 页、点击新会话时调用） */
export function pullAndShowBanner() {
  void reloadNotes('show');
}

function subscribeNotes(cb: () => void) {
  storeListeners.add(cb);
  if (!storeLoadStarted) {
    storeLoadStarted = true;
    void reloadNotes('show');
  }
  return () => {
    storeListeners.delete(cb);
    if (storeListeners.size === 0) {
      storeLoadStarted = false;
    }
  };
}

/* ===== WS 实时推送：/ws/notify 下行通知直接并入 store 并上 banner ===== */
function ingestNotification(n: Notification) {
  if (storeNotes.some((x) => x.ident === n.ident)) return;
  storeNotes = [n, ...storeNotes];
  if (n.level === 2) {
    bannerShown.add(n.ident);
  }
  storeListeners.forEach((l) => {
    l();
  });
}

/** 挂载即建立 /ws/notify 连接（鉴权走 cookie）；建连/重连成功后拉取补看离线期间的通知 */
function NotifyWSBridge() {
  const wsUrl = useMemo(() => {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return `${protocol}//${window.location.host}/ws/notify`;
  }, []);
  const onMessage = useCallback((data: Notification) => {
    if (data && typeof data === 'object' && typeof data.ident === 'string') {
      ingestNotification(data);
    }
  }, []);
  const onOpen = useCallback(() => {
    void reloadNotes('show');
  }, []);
  useWebSocket<Notification>(wsUrl, { onMessage, onOpen });
  return null;
}

const getNotes = () => storeNotes;

/* ===== 插队置顶：通知中心点击消息后，该消息立即插到 banner 当前显示位 ===== */
let pinnedIdent: string | null = null;
const pinListeners = new Set<() => void>();

function pinNote(ident: string) {
  pinnedIdent = ident;
  pinListeners.forEach((l) => {
    l();
  });
}

function usePinnedIdent(): string | null {
  return useSyncExternalStore(
    (cb) => {
      pinListeners.add(cb);
      return () => pinListeners.delete(cb);
    },
    () => pinnedIdent,
  );
}

function useNotes(): Notification[] {
  return useSyncExternalStore(subscribeNotes, getNotes);
}

/** 确认重要通知（level 2→1）：banner 关闭用，从 banner 消失但保留在通知中心 */
async function confirmNote(ident: string) {
  storeNotes = storeNotes.map((n) =>
    n.ident === ident ? { ...n, level: 1 as Notification['level'] } : n,
  );
  if (pinnedIdent === ident) pinnedIdent = null;
  bannerShown.delete(ident);
  storeListeners.forEach((l) => {
    l();
  });
  await readNotification(ident).catch(() => void reloadNotes('silent'));
}

/** 关闭/删除通知：不管 level 直接删（真实 API） */
async function removeNote(ident: string) {
  storeNotes = storeNotes.filter((n) => n.ident !== ident);
  if (pinnedIdent === ident) pinnedIdent = null;
  storeListeners.forEach((l) => {
    l();
  });
  await deleteNotification(ident).catch(() => void reloadNotes('silent'));
}

/* ===== 通知展示 =====
   class 决定 banner 背景色：danger=出错，warning=重要信息，success=一般提醒
   level：2=以 banner 形式展示（圆点跟随 class 色系），1=仅通知中心列表（灰点），无其他取值 */
type NoteClass = 'danger' | 'warning' | 'success';

/* 后端 class 字符串 → 前端样式键，未知值回退 success。
   定时任务三色（sched-green/sched-yellow/sched-red）与 danger/warning 语义对齐后统一着色。 */
const asNoteClass = (c: string): NoteClass => {
  if (c === 'danger' || c === 'sched-red') return 'danger';
  if (c === 'warning' || c === 'sched-yellow') return 'warning';
  return 'success';
};

/* 相对时间：created 为 unix 秒（UTC），转本地时间后展示 */
function parseCreated(sec: number): Date {
  return new Date(sec * 1000);
}

function relativeTime(d: Date): string {
  const now = new Date();
  const startOfDay = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const dayDiff = Math.round((startOfDay(now) - startOfDay(d)) / 86400000);
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  if (dayDiff <= 0) return hm;
  if (dayDiff === 1) return `昨天${d.getHours() < 12 ? '早上' : '下午'}${hm}`;
  return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
}

/* class → 样式：背景色承载语义，标题用同色系深色文字；无彩色边条 */
const classStyle: Record<NoteClass, string> = {
  danger:
    'bg-red-50 dark:bg-red-950/60 border-red-200 dark:border-red-900 [&_p]:text-red-800 dark:[&_p]:text-red-200',
  warning:
    'bg-amber-50 dark:bg-amber-950/60 border-amber-200 dark:border-amber-900 [&_p]:text-amber-800 dark:[&_p]:text-amber-200',
  success:
    'bg-green-50 dark:bg-green-950/60 border-green-200 dark:border-green-900 [&_p]:text-green-800 dark:[&_p]:text-green-200',
};

/* 列表圆点：level-1 灰色；level-2 跟随 class 色系 */
const dotClass = (n: Notification) => {
  if (n.level === 1) return 'bg-neutral-400 dark:bg-neutral-600';
  return { danger: 'bg-red-500', warning: 'bg-amber-500', success: 'bg-green-500' }[
    asNoteClass(n.class)
  ];
};

/* ===== 顶部横幅（mock v3 风格二：单条展示 + 左缘上下翻页 + 胶囊计数） ===== */
function BannerArrow({ dir }: { dir: 'up' | 'down' }) {
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      className="h-3.5 w-3.5"
    >
      <path
        d={dir === 'up' ? 'M4 10l4-4 4 4' : 'M4 6l4 4 4-4'}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

export function NotificationTopBanner() {
  const notes = useNotes();
  const pinned = usePinnedIdent();
  /* 进入 chat 页时手工拉取并直接展示 banner */
  useEffect(() => {
    pullAndShowBanner();
  }, []);
  /* 被点击的消息插队到队首；其余仅展示已由手工拉取标记过的 level-2 通知 */
  const pinnedNote = pinned ? notes.find((n) => n.ident === pinned) : undefined;
  const banners = pinnedNote
    ? [
        pinnedNote,
        ...notes.filter(
          (n) => n.level === 2 && n.ident !== pinnedNote.ident && bannerShown.has(n.ident),
        ),
      ]
    : notes.filter((n) => n.level === 2 && bannerShown.has(n.ident));
  const [idx, setIdx] = useState(0);
  /* 插队后从被点击那条开始显示 */
  useEffect(() => {
    setIdx(0);
  }, [pinned]);
  /* 无新 banner 时也要保持 WS 连接活着 */
  if (banners.length === 0) return <NotifyWSBridge />;
  const i = Math.min(idx, banners.length - 1);
  const note = banners[i];
  const many = banners.length > 1;
  const wrap = (d: number) => setIdx((i + d + banners.length) % banners.length);
  return (
    <div
      className={`relative flex items-stretch rounded-lg border shadow-sm ${classStyle[asNoteClass(note.class)]} py-2 pl-1 pr-3`}
    >
      {many && (
        <div className="absolute inset-y-0 left-0 flex w-6 flex-col overflow-hidden rounded-l-lg">
          <button
            type="button"
            aria-label="上一条"
            onClick={() => wrap(-1)}
            className="flex h-1/2 w-full items-center justify-center text-neutral-400 transition-colors hover:bg-black/5 hover:text-neutral-700 dark:hover:bg-white/10 dark:hover:text-neutral-200"
          >
            <BannerArrow dir="up" />
          </button>
          <button
            type="button"
            aria-label="下一条"
            onClick={() => wrap(1)}
            className="flex h-1/2 w-full items-center justify-center text-neutral-400 transition-colors hover:bg-black/5 hover:text-neutral-700 dark:hover:bg-white/10 dark:hover:text-neutral-200"
          >
            <BannerArrow dir="down" />
          </button>
        </div>
      )}
      <div className="min-w-0 flex-1 pl-8">
        <div className="flex items-center gap-2.5">
          {many && (
            <span className="shrink-0 rounded-full bg-black/[0.06] px-2.5 py-0.5 text-[10.5px] font-medium tabular-nums text-neutral-600 dark:bg-white/10 dark:text-neutral-300">
              {i + 1}/{banners.length}
            </span>
          )}
          <p className="min-w-0 flex-1 truncate font-semibold text-[13.5px]">{note.head}</p>
          <span className="shrink-0 text-[11px] text-neutral-400">
            {relativeTime(parseCreated(note.created))}
          </span>
          <button
            type="button"
            aria-label="关闭"
            onClick={() => void confirmNote(note.ident)}
            className="shrink-0 rounded p-1 text-neutral-400 hover:bg-black/5 hover:text-neutral-600 dark:hover:bg-white/10 dark:hover:text-neutral-300"
          >
            <svg
              viewBox="0 0 20 20"
              fill="none"
              className="h-3.5 w-3.5"
              stroke="currentColor"
              strokeWidth="1.5"
            >
              <path d="M5 5l10 10M15 5L5 15" strokeLinecap="round" />
            </svg>
          </button>
        </div>
        {note.body && (
          <p className="mt-1 text-[13px] leading-6 text-neutral-600 dark:text-neutral-400 whitespace-pre-wrap break-all">
            {note.body}
          </p>
        )}
      </div>
    </div>
  );
}

/* ===== 通知中心铃铛图标 ===== */
function BellIcon({ size = 18 }: { size?: number }) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      fill="currentColor"
      viewBox="0 0 16 16"
    >
      <path d="M8 16a2 2 0 0 0 2-2H6a2 2 0 0 0 2 2M8 1.918l-.797.161A4 4 0 0 0 4 6c0 .628-.134 2.197-.459 3.742-.16.767-.376 1.566-.663 2.258h10.244c-.287-.692-.502-1.49-.663-2.258C12.134 8.197 12 6.628 12 6a4 4 0 0 0-3.203-3.92zM14.22 12c.223.447.481.801.78 1H1c.299-.199.557-.553.78-1C2.68 10.2 3 6.88 3 6c0-2.42 1.72-4.44 4.005-4.901a1 1 0 1 1 1.99 0A5 5 0 0 1 13 6c0 .88.32 4.2 1.22 6" />
    </svg>
  );
}

/* ===== 工具栏铃铛 + 下拉面板（真实数据） ===== */
export function NotificationBell({ isMobile }: { isMobile?: boolean }) {
  const [open, setOpen] = useState(false);
  const notes = useNotes();
  const ref = useRef<HTMLDivElement>(null);
  useClickOutside(ref, () => setOpen(false), open);

  /* 打开面板时刷新一次列表（仅刷新 store，不改变 banner 展示状态） */
  useEffect(() => {
    if (!open) return;
    void reloadNotes('silent');
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  /* 全部已读：所有消息 level 置为 1（真实 API） */
  const markAllRead = async () => {
    await markAllNotificationsRead().catch(() => void reloadNotes());
    await reloadNotes();
  };
  const remove = (ident: string) => void removeNote(ident);

  /* 所有通知删除后铃铛不再展示 */
  if (notes.length === 0 && !open) return null;

  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        aria-label="通知中心"
        onClick={() => setOpen(!open)}
        className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded-lg text-amber-500 transition-colors hover:bg-neutral-100 dark:hover:bg-neutral-800 ${open ? 'bg-neutral-100 dark:bg-neutral-800 text-amber-600 dark:text-amber-400' : ''}`}
      >
        <BellIcon size={16} />
      </button>
      {open && (
        <div
          className={`${
            isMobile
              ? 'fixed left-2 right-2 top-12 max-h-[80vh]'
              : 'absolute right-0 top-full mt-2 w-[24rem] max-w-[90vw] max-h-[80vh]'
          } z-30 flex flex-col overflow-hidden rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 shadow-lg`}
        >
          <div className="flex items-center justify-between border-b border-neutral-200 dark:border-neutral-800 px-4 py-2.5">
            <span className="text-sm font-semibold">通知</span>
            <button
              type="button"
              onClick={() => void markAllRead()}
              className="text-xs text-neutral-500 hover:text-emerald-600 dark:hover:text-emerald-400"
            >
              全部已读
            </button>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">
            {notes.length === 0 ? (
              <p className="px-4 py-6 text-center text-[13px] text-neutral-400">暂无通知</p>
            ) : (
              notes.map((n) => (
                <div
                  key={n.ident}
                  onClick={() => {
                    pinNote(n.ident);
                    setOpen(false);
                  }}
                  className="flex cursor-pointer gap-2.5 border-b border-neutral-100 dark:border-neutral-800/60 px-4 py-2.5 transition-colors last:border-b-0 hover:bg-neutral-50 dark:hover:bg-neutral-800/40"
                >
                  <span className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dotClass(n)}`} />
                  <div className="min-w-0 flex-1">
                    <p className="text-[13px] font-bold">{n.head}</p>
                    {n.body && (
                      <p className="mt-0.5 line-clamp-2 text-xs font-normal text-neutral-500">
                        {n.body.split('\n')[0]}
                      </p>
                    )}
                    <p className="mt-1 text-[11px] text-neutral-400">
                      {relativeTime(parseCreated(n.created))}
                    </p>
                  </div>
                  <button
                    type="button"
                    aria-label="关闭"
                    onClick={(e) => {
                      e.stopPropagation();
                      remove(n.ident);
                    }}
                    className="shrink-0 self-start rounded p-1 text-neutral-400 hover:bg-neutral-100 dark:hover:bg-neutral-800"
                  >
                    <svg
                      viewBox="0 0 20 20"
                      fill="none"
                      className="h-3.5 w-3.5"
                      stroke="currentColor"
                      strokeWidth="1.5"
                    >
                      <path d="M5 5l10 10M15 5L5 15" strokeLinecap="round" />
                    </svg>
                  </button>
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
}

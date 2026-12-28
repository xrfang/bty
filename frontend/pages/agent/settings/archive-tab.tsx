// 会话归档管理（读取真实归档备份：只读浏览 / 标题搜索 / 按天下载 / 统计）
import { useQuery } from '@tanstack/react-query';
import { useMemo, useState } from 'react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import type { ArchiveSession } from '@/lib/api';
import {
  archiveDayDownloadUrl,
  getArchiveList,
  getArchiveSession,
  setArchiveRetention,
} from '@/lib/api';
import { copyToClipboard } from '@/lib/clipboard';
import { MessageBubble } from '@/pages/agent/chat/message-area';
import { toMessage } from '@/pages/agent/chat/types';

// 字节数格式化为 1 位小数（B/KB/MB/GB）
function formatBytes(n: number): { value: string; unit: string } {
  if (n < 1024) return { value: String(Math.round(n)), unit: 'B' };
  const units = ['KB', 'MB', 'GB'];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return { value: v.toFixed(1), unit: units[i] };
}

interface SessionDetailProps {
  session: ArchiveSession;
  date: string;
  onClose: () => void;
}

function SessionDetail({ session, date, onClose }: SessionDetailProps) {
  useEscape(onClose);
  const detailQuery = useQuery({
    queryKey: ['archive-session', date, session.id],
    queryFn: () => getArchiveSession(date, session.id),
  });
  const messages = useMemo(
    () => (detailQuery.data ?? []).map((hm) => toMessage(hm, session.id)),
    [detailQuery.data, session.id],
  );
  const meta: [string, string][] = [
    ['会话 ID', session.id],
    ['归档日期', date],
  ];
  return (
    <div className="fixed inset-0 z-[70] bg-black/45" onClick={onClose}>
      <div
        className="absolute top-0 right-0 h-full w-full md:w-[min(768px,94vw)] bg-white dark:bg-neutral-900 shadow-2xl flex flex-col"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-5 py-4 border-b border-neutral-200 dark:border-neutral-800 flex-shrink-0">
          <div className="flex items-start justify-between gap-3">
            <h3 className="text-base font-semibold break-all">{session.title || '（无标题）'}</h3>
            <Button
              variant="ghost"
              size="sm"
              onClick={onClose}
              aria-label="关闭"
              className="h-7! w-7! px-0! text-base!"
            >
              ×
            </Button>
          </div>
          <div className="mt-3 grid grid-cols-1 sm:grid-cols-2 gap-x-4 gap-y-1.5 text-xs text-neutral-500 dark:text-neutral-400">
            {meta.map(([k, v]) => (
              <div key={k}>
                {k}{' '}
                <span className="font-mono text-neutral-800 dark:text-neutral-200 break-all">
                  {v}
                </span>
              </div>
            ))}
          </div>
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto bg-neutral-50 dark:bg-neutral-950">
          {detailQuery.isPending ? (
            <div className="h-full flex items-center justify-center text-sm text-neutral-400">
              加载中…
            </div>
          ) : detailQuery.error ? (
            <div className="h-full flex items-center justify-center px-6 text-sm text-red-500">
              {(detailQuery.error as { mesg?: string }).mesg || '归档详情加载失败'}
            </div>
          ) : messages.length === 0 ? (
            <div className="h-full flex items-center justify-center text-sm text-neutral-400">
              暂无对话消息
            </div>
          ) : (
            <div className="max-w-3xl mx-auto p-4 space-y-4">
              {messages.map((message) => (
                <MessageBubble
                  key={message.id}
                  message={message}
                  streaming={false}
                  isLast={false}
                  canRevoke={false}
                  readOnly
                />
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

interface RetentionDialogProps {
  currentDays: number;
  onSave: (days: number) => Promise<void>;
  onClose: () => void;
}

function RetentionDialog({ currentDays, onSave, onClose }: RetentionDialogProps) {
  useEscape(onClose);
  const [value, setValue] = useState(String(currentDays));
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = value.trim();
    if (!/^\d+$/.test(trimmed)) {
      setError('请输入不小于 0 的整数天数');
      return;
    }
    const days = Number(trimmed);
    if (!Number.isSafeInteger(days)) {
      setError('天数过大，请输入有效的整数');
      return;
    }
    setSaving(true);
    setError('');
    try {
      await onSave(days);
      onClose();
    } catch (err) {
      setError((err as { mesg?: string }).mesg || '保存失败');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 bg-black/50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-4 sm:p-6 w-full max-w-sm sm:max-w-md mx-4"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-base sm:text-lg font-semibold mb-2 sm:mb-4">备份保留天数</h3>
        <form onSubmit={handleSubmit} className="space-y-2 sm:space-y-3">
          <div>
            <label htmlFor="archive-retention-days" className="sr-only">
              备份保留天数
            </label>
            <Input
              id="archive-retention-days"
              type="number"
              min={0}
              step={1}
              value={value}
              onChange={(e) => setValue(e.target.value)}
              autoFocus
              className="h-9! text-sm! w-36"
            />
            <p className="mt-1.5 text-xs text-neutral-500 dark:text-neutral-400">
              0=永久保留；超过N<span style={{ color: 'red' }}>+30</span>天的备份会被删除
            </p>
          </div>
          {error && <p className="text-sm text-red-500">{error}</p>}
          <div className="flex justify-end gap-2 pt-1">
            <Button
              type="button"
              variant="outline"
              onClick={onClose}
              disabled={saving}
              className="h-9!"
            >
              取消
            </Button>
            <Button type="submit" disabled={saving} className="h-9!">
              {saving ? '保存中...' : '保存'}
            </Button>
          </div>
        </form>
      </div>
    </div>
  );
}

interface ArchiveTabProps {
  isAdmin: boolean;
  workDir: string;
  login: string;
}

export function ArchiveTab({ isAdmin, workDir, login }: ArchiveTabProps) {
  const [query, setQuery] = useState('');
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [retentionDialogOpen, setRetentionDialogOpen] = useState(false);
  const [detail, setDetail] = useState<{
    session: ArchiveSession;
    packed: boolean;
    date: string;
  } | null>(null);

  const archiveQuery = useQuery({
    queryKey: ['archive', login],
    queryFn: getArchiveList,
    enabled: !!login,
    staleTime: 0,
  });
  const data = archiveQuery.data;
  const loading = archiveQuery.isPending;
  const loadErr = archiveQuery.error
    ? (archiveQuery.error as { mesg?: string }).mesg || '加载归档失败'
    : '';

  const backupDir =
    data?.dir || (workDir && login ? `${workDir}/archive/${login}` : 'archive/<login>');

  const searching = query.trim().length > 0;

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    return (data?.groups ?? [])
      .map((g) => ({
        ...g,
        sessions: q
          ? g.sessions.filter((s) => (s.title || '').toLowerCase().includes(q))
          : g.sessions,
      }))
      .filter((g) => g.sessions.length > 0);
  }, [data, query]);

  const handleCopyDir = async () => {
    const ok = await copyToClipboard(backupDir);
    showToast(ok ? '备份目录路径已复制' : '复制失败，请手动复制', ok ? 'success' : 'error');
  };

  const handleDownload = (date: string) => {
    const a = document.createElement('a');
    a.href = archiveDayDownloadUrl(date);
    a.download = '';
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  const statCard = (label: string, value: string, unit: string, sub: React.ReactNode) => (
    <div className="bg-white dark:bg-neutral-900 rounded-xl border border-neutral-200 dark:border-neutral-800 p-4 min-w-0">
      <div className="text-xs text-neutral-500 dark:text-neutral-400">{label}</div>
      <div className="text-2xl font-bold text-emerald-700 dark:text-emerald-500 mt-0.5 leading-tight">
        {value}
        <span className="text-sm font-normal text-neutral-500 dark:text-neutral-400 ml-0.5">
          {unit}
        </span>
      </div>
      <div className="text-xs text-neutral-500 dark:text-neutral-400 mt-2 flex items-center gap-1.5 flex-wrap">
        {sub}
      </div>
    </div>
  );

  const spanDays = data?.span_days ?? 0;
  const sessionCount = data?.sessions ?? 0;
  const bytes = data?.bytes ?? 0;
  const days = data?.days ?? 0;
  const retentionDays = data?.retention_days ?? 0;
  const retentionText = retentionDays === 0 ? '永久保留' : `${retentionDays} 天`;
  const retentionPrefix = retentionDays === 0 ? '备份数据' : '备份数据保留 ';
  const fmtBytes = formatBytes(bytes);
  const fmtAvg = sessionCount > 0 ? formatBytes(bytes / sessionCount) : null;

  const handleSaveRetention = async (nextDays: number) => {
    await setArchiveRetention(nextDays);
    await archiveQuery.refetch();
    showToast('备份数据保留策略已保存', 'success');
  };

  return (
    <div className="max-w-4xl">
      <div className="mb-4">
        <p className="text-sm text-neutral-500 dark:text-neutral-400">
          超过30天未活动的会话会自动归档（但定时任务的执行会话只清理，不备份）。这里只显示您个人的归档备份。
        </p>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-3 gap-3 mb-3">
        {statCard(
          '备份跨度',
          String(spanDays),
          '天',
          isAdmin ? (
            <>
              <span>{retentionPrefix}</span>
              <button
                type="button"
                onClick={() => setRetentionDialogOpen(true)}
                className="text-blue-600 dark:text-blue-400 hover:underline"
              >
                {retentionText}
              </button>
            </>
          ) : (
            <span>
              {retentionPrefix}
              {retentionText}（管理员可设置）
            </span>
          ),
        )}
        {statCard('备份会话', String(sessionCount), '个', <span>共 {days} 个归档日</span>)}
        {statCard(
          '备份体积',
          fmtBytes.value,
          fmtBytes.unit,
          <span>平均每会话 {fmtAvg ? `${fmtAvg.value} ${fmtAvg.unit}` : '—'}</span>,
        )}
      </div>

      <div className="flex items-center gap-2 flex-wrap bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-800 rounded-xl px-4 py-2.5 mb-4 text-xs text-neutral-500 dark:text-neutral-400">
        <span className="flex-shrink-0">备份目录</span>
        <span className="font-mono text-neutral-800 dark:text-neutral-200 break-all flex-1 min-w-[180px]">
          {backupDir}
        </span>
        <Button
          size="sm"
          variant="outline"
          onClick={handleCopyDir}
          className="h-7! text-xs! px-2.5! flex-shrink-0"
        >
          复制路径
        </Button>
      </div>

      <div className="bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-800 rounded-xl overflow-hidden">
        <div className="flex items-center justify-between gap-3 px-4 py-2.5 sm:py-3 border-b border-neutral-200 dark:border-neutral-800">
          <h2 className="text-sm font-semibold">备份浏览</h2>
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="搜索标题…"
            className="w-56 max-w-[52%] h-8! sm:h-9! text-sm"
          />
        </div>
        {loading ? (
          <div className="py-12 text-center text-sm text-neutral-400">加载中…</div>
        ) : loadErr ? (
          <div className="py-12 text-center text-sm text-red-600">{loadErr}</div>
        ) : groups.length === 0 ? (
          <div className="py-12 text-center text-sm text-neutral-400">
            {searching ? '没有匹配的归档会话' : '暂无归档会话'}
          </div>
        ) : (
          groups.map((g) => {
            const open = searching || !!expanded[g.date];
            return (
              <div
                key={g.date}
                className="border-b border-neutral-100 dark:border-neutral-800 last:border-b-0"
              >
                <div className="flex items-center gap-2.5 px-4 py-2.5 bg-neutral-50 dark:bg-neutral-950 hover:bg-neutral-100 dark:hover:bg-neutral-800">
                  <button
                    type="button"
                    onClick={() => setExpanded((prev) => ({ ...prev, [g.date]: !prev[g.date] }))}
                    className="flex items-center gap-2.5 flex-1 min-w-0 text-left"
                  >
                    <span
                      className={`text-xs text-neutral-400 transition-transform ${open ? '' : '-rotate-90'}`}
                    >
                      ▾
                    </span>
                    <span className="font-mono text-sm font-semibold">{g.date}</span>
                    <span className="text-xs text-neutral-500 dark:text-neutral-400">
                      {g.sessions.length} 个会话
                    </span>
                    <span className="text-xs text-neutral-400 ml-auto">
                      {g.packed ? '已打包' : '目录（未打包）'}
                    </span>
                  </button>
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => handleDownload(g.date)}
                    className="h-7! text-xs! px-2.5! flex-shrink-0"
                  >
                    下载
                  </Button>
                </div>
                {open && (
                  <div>
                    {g.sessions.map((s) => (
                      <div
                        key={s.id}
                        className="flex items-center gap-3 pl-4 pr-4 py-2.5 border-t border-neutral-100 dark:border-neutral-800 hover:bg-neutral-50 dark:hover:bg-neutral-800/50"
                      >
                        <div className="flex-1 min-w-0">
                          <div className="text-sm font-medium truncate">
                            {s.title || '（无标题）'}
                          </div>
                        </div>
                        <div className="flex gap-1.5 flex-shrink-0">
                          <Button
                            size="sm"
                            variant="outline"
                            onClick={() =>
                              setDetail({ session: s, packed: g.packed, date: g.date })
                            }
                            className="h-7! text-xs! px-2.5!"
                          >
                            查看
                          </Button>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>

      {detail && (
        <SessionDetail
          session={detail.session}
          date={detail.date}
          onClose={() => setDetail(null)}
        />
      )}
      {retentionDialogOpen && (
        <RetentionDialog
          currentDays={retentionDays}
          onSave={handleSaveRetention}
          onClose={() => setRetentionDialogOpen(false)}
        />
      )}
    </div>
  );
}

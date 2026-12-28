import { useCallback, useEffect, useState } from 'react';

import { Button } from '@/components/ui/button';
import { showToast } from '@/components/ui/toast';
import {
  fixHealth,
  getHealth,
  type PrepItem,
  type PrepReport,
  type PrepStatus,
} from '@/lib/api/health';

// 状态 pill 的文案与配色；status 由后端给出，未知值兜底按 skipped 显示。
const STATUS_STYLE: Record<PrepStatus, { label: string; cls: string }> = {
  ok: {
    label: '正常',
    cls: 'bg-emerald-100 text-emerald-700 dark:bg-emerald-950 dark:text-emerald-300',
  },
  missing: {
    label: '缺失',
    cls: 'bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-300',
  },
  blocked: {
    label: '受阻',
    cls: 'bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300',
  },
  degraded: {
    label: '异常',
    cls: 'bg-red-100 text-red-700 dark:bg-red-950 dark:text-red-300',
  },
  skipped: {
    label: '跳过',
    cls: 'bg-neutral-100 text-neutral-600 dark:bg-neutral-800 dark:text-neutral-400',
  },
};

// api() 抛出的是普通 ApiError 对象（非 Error 实例），错误信息在 mesg 字段。
function errMesg(e: unknown): string {
  return (e as { mesg?: string })?.mesg || String(e);
}

// 报告本身不带时间，这里记录本页最近一次拿到报告的本地时刻（首次进入 / 重新检测 / 修复完成）。
function fmtClock(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

export function HealthTab({ isAdmin = false }: { isAdmin?: boolean }) {
  const [report, setReport] = useState<PrepReport | null>(null);
  const [loading, setLoading] = useState(true);
  const [fixingKey, setFixingKey] = useState('');
  const [error, setError] = useState('');
  const [checkedAt, setCheckedAt] = useState('');

  // 拉取报告：refresh=false 读后端进程内缓存（本页首次进入时后端会真探测一次），
  // refresh=true 强制后端重探（浏览器冒烟可能要几秒）。
  const load = useCallback(async (refresh: boolean) => {
    setLoading(true);
    setError('');
    try {
      const rep = await getHealth(refresh);
      setReport(rep);
      setCheckedAt(fmtClock(new Date()));
    } catch (e) {
      setError(errMesg(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load(false);
  }, [load]);

  // 单项修复：后端修完会把最新报告一并返回，直接替换即可。
  // 注意部分修复（如安装浏览器）可能要数分钟，期间按钮保持「修复中」。
  const fix = async (item: PrepItem) => {
    setFixingKey(item.key);
    try {
      const rep = await fixHealth(item.key);
      setReport(rep);
      setCheckedAt(fmtClock(new Date()));
      showToast('已修复，下一轮对话起生效', 'success');
    } catch (e) {
      showToast(`修复失败：${errMesg(e)}`, 'error');
    } finally {
      setFixingKey('');
    }
  };

  const items = report?.items ?? [];

  return (
    <div className="max-w-3xl space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-3">
          <h2 className="text-base font-medium">系统状态</h2>
          {checkedAt && <span className="text-xs text-neutral-500">上次检查 {checkedAt}</span>}
        </div>
        <Button
          variant="outline"
          size="sm"
          onClick={() => void load(true)}
          disabled={loading || fixingKey !== ''}
        >
          {loading ? '检测中…' : '重新检测'}
        </Button>
      </div>

      {report && report.summary.needs_action === 0 && (
        <div className="rounded-lg border border-emerald-300 dark:border-emerald-800 bg-emerald-50 dark:bg-emerald-950/40 px-4 py-2 text-sm text-emerald-700 dark:text-emerald-300">
          环境正常
        </div>
      )}

      {error && <p className="text-sm text-red-600">{error}</p>}

      {!report && loading && <p className="text-sm text-neutral-500">正在检测系统环境…</p>}

      {fixingKey !== '' && (
        <p className="text-sm text-neutral-500">正在修复，部分步骤可能需要几分钟。</p>
      )}

      <div className="space-y-2">
        {items.map((item) => {
          const st = STATUS_STYLE[item.status] ?? STATUS_STYLE.skipped;
          const canFix = item.fixable && item.status !== 'ok';
          return (
            <div
              key={item.key}
              className="rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 px-4 py-3"
            >
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 space-y-1">
                  <div className="flex items-center gap-2">
                    <span className="text-sm font-mono font-medium">{item.key}</span>
                    <span className={`px-1.5 py-0.5 text-xs rounded ${st.cls}`}>{st.label}</span>
                  </div>
                  <p className="text-sm text-neutral-600 dark:text-neutral-400 break-words">
                    {item.detail}
                  </p>
                  {item.fix_hint && (
                    <p className="text-xs text-neutral-500 break-words">{item.fix_hint}</p>
                  )}
                </div>
                {canFix && (
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() => void fix(item)}
                    disabled={!isAdmin || fixingKey !== ''}
                    className="shrink-0"
                  >
                    {fixingKey === item.key ? '修复中…' : '修复'}
                  </Button>
                )}
              </div>
              {canFix && !isAdmin && (
                <p className="text-xs text-neutral-500 mt-2">需管理员权限才能执行修复</p>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

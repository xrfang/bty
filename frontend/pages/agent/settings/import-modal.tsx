'use client';

// 偏好/技能导入弹窗：选择文件 → 预览清单 → 汇总报告，三段式。
// 预览与执行均调用后端真实接口（POST /api/import/preview、POST /api/import）。
import { useState } from 'react';
import { HeartIcon, MagicIcon, UploadIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { useEscape } from '@/hooks/use-escape';
import { upload } from '@/lib/api';

type Stage = 'select' | 'preview' | 'report';
type ConflictMode = 'skip' | 'overwrite';
type ReportResult = 'success' | 'failed' | 'skipped';

// 预览条目，与后端 importEntry 对应：
// status: new（将导入）| conflict（落点已有同名项）| permission-denied（无写权限）| invalid（无法识别）
interface ImportItem {
  name: string;
  title?: string;
  type: string; // pref | skill | unknown
  target: string; // global | personal
  status: string;
  reason?: string;
  conflictTitle?: string;
  conflictUpdated?: string;
}

// 执行报告单条，与后端 importResult 对应
interface ReportRow {
  name: string;
  type: string;
  result: ReportResult;
  reason?: string;
}

function TypeIcon({ type }: { type: string }) {
  if (type === 'pref') return <HeartIcon size={15} className="shrink-0 text-red-500" />;
  if (type === 'skill') return <MagicIcon size={15} className="shrink-0 text-green-600" />;
  return null;
}

// 报告结果列的配色
const RESULT_META: Record<ReportResult, { cls: string; label: string }> = {
  success: { cls: 'text-green-600 dark:text-green-400', label: '成功' },
  failed: { cls: 'text-red-600 dark:text-red-400', label: '失败' },
  skipped: { cls: 'text-neutral-400 dark:text-neutral-500', label: '跳过' },
};

export function ImportModal({
  open,
  onClose,
  onImported,
}: {
  open: boolean;
  onClose: () => void;
  onImported?: () => void;
}) {
  const [stage, setStage] = useState<Stage>('select');
  // 选中的 zip 文件（预览与执行共用）
  const [file, setFile] = useState<File | null>(null);
  // 预览条目清单（来自 /api/import/preview）
  const [items, setItems] = useState<ImportItem[]>([]);
  // 冲突条目的处理方式，key 为条目名，默认跳过
  const [modes, setModes] = useState<Record<string, ConflictMode>>({});
  // 执行报告（来自 /api/import）
  const [report, setReport] = useState<ReportRow[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // 拖拽悬停高亮
  const [dragOver, setDragOver] = useState(false);

  useEscape(() => {
    if (open) onClose();
  });

  if (!open) return null;

  const setMode = (name: string, m: ConflictMode) => setModes((prev) => ({ ...prev, [name]: m }));

  // 预览汇总计数：权限不足/无效不计入冲突
  const willImport = items.filter(
    (it) =>
      it.status === 'new' ||
      (it.status === 'conflict' && (modes[it.name] ?? 'skip') === 'overwrite'),
  ).length;
  const conflictCount = items.filter((it) => it.status === 'conflict').length;
  const deniedCount = items.filter((it) => it.status === 'permission-denied').length;
  const invalidCount = items.filter((it) => it.status === 'invalid').length;

  const reset = () => {
    setStage('select');
    setFile(null);
    setItems([]);
    setModes({});
    setReport([]);
    setBusy(false);
    setError('');
    setDragOver(false);
  };

  const close = () => {
    onClose();
    reset();
  };

  // 选择/拖入 zip 后立即调预览接口；失败回到选择阶段并展示原因
  const pickFile = async (f: File) => {
    setFile(f);
    setBusy(true);
    setError('');
    try {
      const fd = new FormData();
      fd.append('file', f);
      const res = await upload<{ entries: ImportItem[] }>('/api/import/preview', fd);
      setItems(res.data?.entries ?? []);
      setModes({});
      setStage('preview');
    } catch (e: any) {
      setFile(null);
      setError(e?.mesg || e?.message || '解析 zip 失败');
    } finally {
      setBusy(false);
    }
  };

  // 确认导入：zip + 冲突处理决策一起提交，用返回报告渲染报告页
  const execute = async () => {
    if (!file) return;
    setBusy(true);
    setError('');
    try {
      const fd = new FormData();
      fd.append('file', file);
      // decisions：map[name]→skip|overwrite，仅冲突条目需要提交
      const decisions: Record<string, ConflictMode> = {};
      for (const it of items) {
        if (it.status === 'conflict') decisions[it.name] = modes[it.name] ?? 'skip';
      }
      fd.append('decisions', JSON.stringify(decisions));
      const res = await upload<{ report: ReportRow[] }>('/api/import', fd);
      setReport(res.data?.report ?? []);
      setStage('report');
      onImported?.();
    } catch (e: any) {
      setError(e?.mesg || e?.message || '导入执行失败');
    } finally {
      setBusy(false);
    }
  };

  const reportSummary = () => {
    const c = (r: ReportResult) => report.filter((x) => x.result === r).length;
    return `成功 ${c('success')} · 跳过 ${c('skipped')} · 失败 ${c('failed')}`;
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={close}
    >
      <div
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-2xl max-h-[85vh] overflow-y-auto"
        onClick={(e) => e.stopPropagation()}
      >
        {stage === 'select' && (
          <>
            <h3 className="text-lg font-semibold mb-4">导入偏好/技能</h3>
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                const input = document.createElement('input');
                input.type = 'file';
                input.accept = '.zip';
                input.onchange = () => {
                  const f = input.files?.[0];
                  if (f) pickFile(f);
                };
                input.click();
              }}
              onDragOver={(e) => {
                e.preventDefault();
                setDragOver(true);
              }}
              onDragLeave={() => setDragOver(false)}
              onDrop={(e) => {
                e.preventDefault();
                setDragOver(false);
                const f = e.dataTransfer.files?.[0];
                if (f) pickFile(f);
              }}
              className={`w-full border-2 border-dashed rounded-xl px-6 py-12 text-center cursor-pointer transition-colors ${
                dragOver
                  ? 'border-red-400 bg-red-50 dark:bg-red-900/30'
                  : 'border-neutral-300 dark:border-neutral-600 hover:border-neutral-400 dark:hover:border-neutral-500'
              }`}
            >
              <UploadIcon size={32} className="mx-auto text-neutral-400 dark:text-neutral-500" />
              <p className="mt-3 font-semibold text-neutral-900 dark:text-neutral-100">
                {busy ? '正在解析…' : '点击选择或拖拽 .zip 文件到此处'}
              </p>
              <p className="mt-1 text-sm text-neutral-500 dark:text-neutral-400">
                解压后按目录结构自动识别偏好与技能条目，导入前会先展示内容预览
              </p>
            </button>
            {error && <p className="mt-3 text-sm text-red-600 dark:text-red-400">{error}</p>}
            <div className="flex justify-end gap-2 pt-4">
              <Button variant="outline" onClick={close}>
                取消
              </Button>
            </div>
          </>
        )}

        {stage === 'preview' && (
          <>
            <h3 className="text-lg font-semibold mb-1">预览 — 条目清单</h3>
            <p className="text-sm text-neutral-500 dark:text-neutral-400 mb-4">
              冲突条目默认「跳过」，可切换为「覆盖」；权限不足与无法识别条目标红且不可操作。
            </p>
            <table className="w-full text-sm">
              <thead>
                <tr className="text-left text-neutral-500 dark:text-neutral-400 border-b-2 border-neutral-200 dark:border-neutral-700">
                  <th className="py-2 pr-2 font-medium">名称</th>
                  <th className="py-2 font-medium">处理方式</th>
                </tr>
              </thead>
              <tbody>
                {items.map((it) => {
                  if (it.status === 'permission-denied' || it.status === 'invalid') {
                    return (
                      <tr
                        key={it.name}
                        className="border-b border-neutral-100 dark:border-neutral-700 text-red-600 dark:text-red-400 bg-red-50 dark:bg-red-900/30 font-medium"
                      >
                        <td className="py-2 pr-2">
                          <span className="inline-flex items-center gap-1.5">
                            <TypeIcon type={it.type} />
                            {it.name}
                          </span>
                        </td>
                        <td className="py-2">
                          {it.status === 'permission-denied' ? '权限不足' : '无法识别'}
                          {it.reason && <div className="text-xs font-normal">{it.reason}</div>}
                        </td>
                      </tr>
                    );
                  }
                  if (it.status === 'conflict') {
                    const mode = modes[it.name] ?? 'skip';
                    return (
                      <tr
                        key={it.name}
                        className="border-b border-neutral-100 dark:border-neutral-700"
                      >
                        <td className="py-2 pr-2">
                          <span className="inline-flex items-center gap-1.5">
                            <TypeIcon type={it.type} />
                            {it.name}{' '}
                            <span className="text-xs text-amber-700 bg-amber-100 dark:text-amber-400 dark:bg-amber-900/40 rounded px-1.5 py-0.5">
                              冲突
                            </span>
                          </span>
                        </td>
                        <td className="py-2">
                          <label className="inline-flex items-center gap-1 cursor-pointer mr-3">
                            <input
                              type="radio"
                              name={`act-${it.name}`}
                              checked={mode === 'skip'}
                              onChange={() => setMode(it.name, 'skip')}
                            />
                            跳过
                          </label>
                          <label className="inline-flex items-center gap-1 cursor-pointer">
                            <input
                              type="radio"
                              name={`act-${it.name}`}
                              checked={mode === 'overwrite'}
                              onChange={() => setMode(it.name, 'overwrite')}
                            />
                            覆盖
                          </label>
                        </td>
                      </tr>
                    );
                  }
                  return (
                    <tr
                      key={it.name}
                      className="border-b border-neutral-100 dark:border-neutral-700"
                    >
                      <td className="py-2 pr-2">
                        <span className="inline-flex items-center gap-1.5">
                          <TypeIcon type={it.type} />
                          {it.name}
                        </span>
                      </td>
                      <td className="py-2 font-medium text-green-600 dark:text-green-400">
                        ✓ 将导入
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            <div className="mt-4 border-t border-neutral-200 dark:border-neutral-700 pt-3 text-sm text-neutral-500 dark:text-neutral-400">
              <span className="text-green-600 dark:text-green-400 font-medium">
                {willImport} 将导入
              </span>
              {' · '}
              <span className="text-amber-600 dark:text-amber-400 font-medium">
                {conflictCount} 冲突
              </span>
              {' · '}
              <span className="text-red-600 dark:text-red-400 font-medium">
                {deniedCount} 权限不足
              </span>
              {invalidCount > 0 && (
                <>
                  {' · '}
                  <span className="text-red-600 dark:text-red-400 font-medium">
                    {invalidCount} 无法识别
                  </span>
                </>
              )}
            </div>
            {error && <p className="mt-2 text-sm text-red-600 dark:text-red-400">{error}</p>}
            <div className="flex justify-end gap-2 pt-4">
              <Button variant="outline" onClick={close}>
                取消
              </Button>
              <Button onClick={execute} disabled={busy || willImport === 0}>
                {busy ? '导入中…' : '确认导入'}
              </Button>
            </div>
          </>
        )}

        {stage === 'report' && (
          <>
            <h3 className="text-lg font-semibold mb-1">导入完成 — 汇总报告</h3>
            <p className="text-sm text-neutral-500 dark:text-neutral-400 mb-4">{reportSummary()}</p>
            <table className="w-full text-sm">
              <thead>
                <tr className="text-left text-neutral-500 dark:text-neutral-400 border-b-2 border-neutral-200 dark:border-neutral-700">
                  <th className="py-2 pr-2 font-medium">条目</th>
                  <th className="py-2 font-medium">结果</th>
                </tr>
              </thead>
              <tbody>
                {report.map((r) => {
                  const meta = RESULT_META[r.result] ?? RESULT_META.failed;
                  return (
                    <tr
                      key={r.name}
                      className="border-b border-neutral-100 dark:border-neutral-700"
                    >
                      <td className="py-2 pr-2">
                        <span className="inline-flex items-center gap-1.5">
                          <TypeIcon type={r.type} />
                          {r.name}
                        </span>
                      </td>
                      <td className={`py-2 font-medium ${meta.cls}`}>
                        {meta.label}
                        {r.result === 'failed' && r.reason && (
                          <div className="text-xs font-normal text-red-600 dark:text-red-400">
                            {r.reason}
                          </div>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            <div className="flex justify-end gap-2 pt-4">
              <Button onClick={close}>完成</Button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

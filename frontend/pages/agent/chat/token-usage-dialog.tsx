import { useEffect, useState } from 'react';
import { CloseIcon, CoinIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';
import { useEscape } from '@/hooks/use-escape';
import { getSessionTokenUsage, type PricedModel, type TokenUsageRow } from '@/lib/api';

function fmt(n: number): string {
  return n.toLocaleString();
}

function fmtCost(cny: number): string {
  if (cny < 0.01) return `¥${cny.toFixed(4)}`;
  return `¥${cny.toFixed(2)}`;
}

function fmtTime(unixSecs: number): string {
  const d = new Date(unixSecs * 1000);
  return d.toLocaleString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
  });
}

function modelKey(m: PricedModel): string {
  return `${m.vendor} / ${m.model}`;
}

interface TokenUsageDialogProps {
  open: boolean;
  sessionId: string;
  sessionTitle?: string;
  onClose: () => void;
}

export function TokenUsageDialog({
  open,
  sessionId,
  sessionTitle,
  onClose,
}: TokenUsageDialogProps) {
  useEscape(onClose, open);
  const [rows, setRows] = useState<TokenUsageRow[]>([]);
  const [models, setModels] = useState<PricedModel[]>([]);
  const [selectedModel, setSelectedModel] = useState('');
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    if (!open || !sessionId) return;
    setLoading(true);
    getSessionTokenUsage(sessionId)
      .then((data) => {
        setRows(data.rows);
        setModels(data.models);
        setSelectedModel(data.models[0] ? modelKey(data.models[0]) : '');
      })
      .catch(() => {
        setRows([]);
        setModels([]);
        setSelectedModel('');
      })
      .finally(() => setLoading(false));
  }, [open, sessionId]);

  if (!open) return null;

  const totals = rows.reduce(
    (acc, r) => ({
      prompt: acc.prompt + r.prompt_tokens,
      cached: acc.cached + r.cached_tokens,
      completion: acc.completion + r.completion_tokens,
      reasoning: acc.reasoning + r.reasoning_tokens,
    }),
    { prompt: 0, cached: 0, completion: 0, reasoning: 0 },
  );

  const pricing = models.find((m) => modelKey(m) === selectedModel);
  // 任一单价为 0 视为未设置，显示 "--"；cached 包含在 prompt 中，按各自单价分别计
  const priceIncomplete =
    !pricing ||
    pricing.price_input === 0 ||
    pricing.price_cached === 0 ||
    pricing.price_output === 0;
  const cost =
    pricing && !priceIncomplete
      ? ((totals.prompt - totals.cached) * pricing.price_input +
          totals.cached * pricing.price_cached +
          totals.completion * pricing.price_output) /
        1_000_000
      : 0;

  return (
    <div
      className="fixed inset-0 z-[60] bg-black/50 flex items-center justify-center p-4"
      onClick={(e) => {
        e.stopPropagation();
        onClose();
      }}
    >
      <div
        className="bg-white dark:bg-neutral-900 rounded-2xl shadow-2xl w-full max-w-2xl flex flex-col max-h-[85vh] sm:max-h-[80vh]"
        onClick={(e) => e.stopPropagation()}
      >
        {/* 标题栏 */}
        <div className="px-5 py-3 border-b border-neutral-200 dark:border-neutral-700 flex items-center justify-between shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <CoinIcon size={18} className="text-amber-500 shrink-0 translate-y-px" />
            <h3 className="font-semibold truncate">
              词元消耗{sessionTitle ? `：${sessionTitle}` : ''}
            </h3>
          </div>
          <Button variant="ghost" size="sm" onClick={onClose} aria-label="关闭">
            <CloseIcon size={16} />
          </Button>
        </div>

        {/* 记录列表：PC 用表格，手机用卡片 */}
        <div className="px-4 sm:px-6 pt-3 flex-1 min-h-0 flex flex-col">
          <div className="overflow-auto scrollbar-gutter-stable flex-1 min-h-0 sm:max-h-[320px]">
            {loading ? (
              <div className="py-8 text-center text-neutral-400">加载中…</div>
            ) : rows.length === 0 ? (
              <div className="py-8 text-center text-neutral-400">暂无词元消耗记录</div>
            ) : (
              <>
                {/* 手机：卡片式 */}
                <ul className="sm:hidden space-y-2">
                  {rows.map((r) => (
                    <li
                      key={r.unix_secs}
                      className="rounded-lg bg-neutral-50 dark:bg-neutral-800 px-3 py-2"
                    >
                      <div className="flex items-baseline justify-between gap-2">
                        <span
                          className="text-[13px] text-neutral-700 dark:text-neutral-300 truncate min-w-0"
                          title={`${r.vendor} / ${r.model}`}
                        >
                          {r.model}
                        </span>
                        <span className="text-xs text-neutral-400 tabular-nums shrink-0">
                          {fmtTime(r.unix_secs)}
                        </span>
                      </div>
                      <div className="mt-1 grid grid-cols-4 gap-1 text-center">
                        <div>
                          <div className="text-[11px] text-neutral-400">输入</div>
                          <div className="text-[13px] tabular-nums text-neutral-700 dark:text-neutral-300">
                            {fmt(r.prompt_tokens)}
                          </div>
                        </div>
                        <div>
                          <div className="text-[11px] text-neutral-400">缓存</div>
                          <div className="text-[13px] tabular-nums text-neutral-500 dark:text-neutral-400">
                            {fmt(r.cached_tokens)}
                          </div>
                        </div>
                        <div>
                          <div className="text-[11px] text-neutral-400">输出</div>
                          <div className="text-[13px] tabular-nums text-neutral-700 dark:text-neutral-300">
                            {fmt(r.completion_tokens)}
                          </div>
                        </div>
                        <div>
                          <div className="text-[11px] text-neutral-400">推理</div>
                          <div className="text-[13px] tabular-nums text-neutral-500 dark:text-neutral-400">
                            {fmt(r.reasoning_tokens)}
                          </div>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
                {/* 手机：合计 */}
                <div className="sm:hidden sticky bottom-0 bg-white dark:bg-neutral-900 border-t border-neutral-200 dark:border-neutral-700 mt-2 pt-2 pb-1">
                  <div className="text-[12px] font-medium text-neutral-500 dark:text-neutral-400 mb-1">
                    合计
                  </div>
                  <div className="grid grid-cols-4 gap-1 text-center">
                    <div>
                      <div className="text-[11px] text-neutral-400">输入</div>
                      <div className="text-[13px] font-semibold tabular-nums">
                        {fmt(totals.prompt)}
                      </div>
                    </div>
                    <div>
                      <div className="text-[11px] text-neutral-400">缓存</div>
                      <div className="text-[13px] font-semibold tabular-nums text-neutral-500 dark:text-neutral-400">
                        {fmt(totals.cached)}
                      </div>
                    </div>
                    <div>
                      <div className="text-[11px] text-neutral-400">输出</div>
                      <div className="text-[13px] font-semibold tabular-nums">
                        {fmt(totals.completion)}
                      </div>
                    </div>
                    <div>
                      <div className="text-[11px] text-neutral-400">推理</div>
                      <div className="text-[13px] font-semibold tabular-nums text-neutral-500 dark:text-neutral-400">
                        {fmt(totals.reasoning)}
                      </div>
                    </div>
                  </div>
                </div>
                {/* PC：表格（原样） */}
                <table className="hidden sm:table w-full text-[15px]">
                  <thead>
                    <tr className="text-neutral-700 dark:text-neutral-300 text-[13px] border-b border-neutral-200 dark:border-neutral-700 sticky top-0 bg-white dark:bg-neutral-900 z-10">
                      <th className="text-left font-medium py-2 pr-3">时间</th>
                      <th className="text-left font-medium py-2 pr-3">供应商 / 模型</th>
                      <th className="text-right font-medium py-2 px-3">输入</th>
                      <th className="text-right font-medium py-2 px-3">缓存</th>
                      <th className="text-right font-medium py-2 px-3">输出</th>
                      <th className="text-right font-medium py-2 pl-3">推理</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r) => (
                      <tr
                        key={r.unix_secs}
                        className="border-b border-neutral-100 dark:border-neutral-800 text-neutral-700 dark:text-neutral-300"
                      >
                        <td className="py-2 pr-3 whitespace-nowrap text-[13px] text-neutral-400">
                          {fmtTime(r.unix_secs)}
                        </td>
                        <td className="py-2 pr-3 max-w-[240px]">
                          <div className="truncate" title={`${r.vendor} / ${r.model}`}>
                            <span className="text-neutral-500 dark:text-neutral-400">
                              {r.vendor}
                            </span>
                            {' / '}
                            {r.model}
                          </div>
                        </td>
                        <td className="py-2 px-3 text-right tabular-nums">
                          {fmt(r.prompt_tokens)}
                        </td>
                        <td className="py-2 px-3 text-right tabular-nums text-neutral-400">
                          {fmt(r.cached_tokens)}
                        </td>
                        <td className="py-2 px-3 text-right tabular-nums">
                          {fmt(r.completion_tokens)}
                        </td>
                        <td className="py-2 pl-3 text-right tabular-nums text-neutral-400">
                          {fmt(r.reasoning_tokens)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                  <tfoot>
                    <tr className="font-medium text-neutral-900 dark:text-neutral-100 sticky bottom-0 bg-white dark:bg-neutral-900">
                      <td className="py-2 pr-3" colSpan={2}>
                        合计
                      </td>
                      <td className="py-2 px-3 text-right tabular-nums">{fmt(totals.prompt)}</td>
                      <td className="py-2 px-3 text-right tabular-nums text-neutral-400">
                        {fmt(totals.cached)}
                      </td>
                      <td className="py-2 px-3 text-right tabular-nums">
                        {fmt(totals.completion)}
                      </td>
                      <td className="py-2 pl-3 text-right tabular-nums text-neutral-400">
                        {fmt(totals.reasoning)}
                      </td>
                    </tr>
                  </tfoot>
                </table>
              </>
            )}
          </div>
        </div>

        {/* 费用估算：没有词元计费模型时整体隐藏 */}
        {models.length > 0 && (
          <div className="p-4 sm:p-5 shrink-0">
            {/* 手机：标签一行，下拉+金额一行 */}
            <div className="sm:hidden rounded-lg bg-neutral-50 dark:bg-neutral-800 px-4 py-3">
              <div className="text-sm text-neutral-500 dark:text-neutral-400">费用估算</div>
              <div className="mt-2 flex items-center justify-between gap-3">
                <Select
                  value={selectedModel}
                  onChange={(e) => setSelectedModel(e.target.value)}
                  className="h-9! w-auto max-w-full min-w-0 flex-1 text-sm px-2! text-neutral-700 dark:text-neutral-300 focus-visible:ring-2 focus-visible:ring-primary"
                >
                  {models.map((m) => (
                    <option key={modelKey(m)} value={modelKey(m)}>
                      {modelKey(m)}
                    </option>
                  ))}
                </Select>
                <span className="text-lg font-semibold tabular-nums shrink-0">
                  {priceIncomplete ? '--' : fmtCost(cost)}
                </span>
              </div>
            </div>
            {/* PC：原始单行布局 */}
            <div className="hidden sm:flex items-center justify-between rounded-lg bg-neutral-50 dark:bg-neutral-800 px-4 py-3">
              <div className="flex items-center gap-2">
                <span className="text-sm text-neutral-500 dark:text-neutral-400">费用估算</span>
                <Select
                  value={selectedModel}
                  onChange={(e) => setSelectedModel(e.target.value)}
                  className="w-auto text-sm px-2! text-neutral-700 dark:text-neutral-300 focus-visible:ring-2 focus-visible:ring-primary"
                >
                  {models.map((m) => (
                    <option key={modelKey(m)} value={modelKey(m)}>
                      {modelKey(m)}
                    </option>
                  ))}
                </Select>
              </div>
              <span className="text-lg font-semibold tabular-nums">
                {priceIncomplete ? '--' : fmtCost(cost)}
              </span>
            </div>
          </div>
        )}

        {/* 底部：手机不显示关闭按钮（点遮罩/×即可关闭） */}
        <div className="hidden px-5 py-3 border-t border-neutral-200 dark:border-neutral-700 justify-end shrink-0 sm:flex">
          <Button variant="outline" onClick={onClose}>
            关闭
          </Button>
        </div>
      </div>
    </div>
  );
}

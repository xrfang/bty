import { useCallback, useEffect, useMemo, useState } from 'react';

import { Button } from '@/components/ui/button';
import { showToast } from '@/components/ui/toast';
import {
  fetchRecommend,
  type InstallCmdResp,
  postInstallCmd,
  type RecGroup,
  type RecItem,
  type RecommendResp,
} from '@/lib/api/recommend';

// 第一步默认勾上的套餐（与静态目录里的主推套餐一致）。
const DEFAULT_GROUPS = ['doc', 'data', 'av'];

// 与 chat 页共用同一个 localStorage 键：用户上次主动选择的模型。
const LAST_MODEL_KEY = 'chat.lastModel';

// api() 抛出的是普通 ApiError 对象（非 Error 实例），错误信息在 mesg 字段。
function errMesg(e: unknown): string {
  return (e as { mesg?: string })?.mesg || String(e);
}

// 读 chat 当前模型：读不到就不传，由后端走默认模型序列。
function readChatModel(): { vendor: string; name: string } | null {
  try {
    const raw = localStorage.getItem(LAST_MODEL_KEY);
    if (!raw) return null;
    const m = JSON.parse(raw) as { vendor?: unknown; name?: unknown };
    if (typeof m.vendor === 'string' && typeof m.name === 'string') {
      return { vendor: m.vendor, name: m.name };
    }
  } catch {
    // 数据损坏或 localStorage 不可用时按未选择处理
  }
  return null;
}

// 步骤指示器：当前步高亮，已走过的步骤打勾。
const STEPS = ['选套餐', '确认条目', '安装命令'];

function StepBar({ step }: { step: number }) {
  return (
    <div className="flex items-center gap-2">
      {STEPS.map((label, i) => {
        const n = i + 1;
        const on = n === step;
        const done = n < step;
        return (
          <div key={label} className="flex items-center gap-2 flex-1 last:flex-none">
            <span
              className={`flex items-center gap-1.5 text-xs ${
                on ? 'text-amber-700 dark:text-amber-400 font-semibold' : 'text-neutral-400'
              }`}
            >
              <i
                className={`w-5 h-5 rounded-full border flex items-center justify-center text-[11px] not-italic ${
                  on
                    ? 'border-amber-500 bg-amber-500 text-white'
                    : done
                      ? 'border-amber-300 bg-amber-50 text-amber-700 dark:bg-amber-950 dark:text-amber-300'
                      : 'border-neutral-300 dark:border-neutral-700'
                }`}
              >
                {done ? '✓' : n}
              </i>
              {label}
            </span>
            {i < STEPS.length - 1 && (
              <span className="flex-1 h-px bg-neutral-200 dark:bg-neutral-800" />
            )}
          </div>
        );
      })}
    </div>
  );
}

// 单选条目行：已装的灰显不可勾，未选的保持正常配色（仅复选框空着）。
function ItemRow({
  item,
  checked,
  onToggle,
}: {
  item: RecItem;
  checked: boolean;
  onToggle: (id: string) => void;
}) {
  const off = item.installed;
  return (
    <label
      className={`flex items-start gap-2.5 px-3 py-2.5 border-b border-neutral-100 dark:border-neutral-800 last:border-b-0 ${
        item.installed ? 'cursor-default' : 'cursor-pointer'
      }`}
    >
      <input
        type="checkbox"
        className="mt-0.5 accent-amber-500"
        checked={checked && !item.installed}
        disabled={item.installed}
        onChange={() => onToggle(item.id)}
      />
      <span className="flex-1 min-w-0">
        <span
          className={`text-sm font-medium block ${
            off ? 'text-neutral-400 font-normal' : 'text-neutral-700 dark:text-neutral-200'
          }`}
        >
          {item.name}
        </span>
        <span
          className={`block text-xs mt-0.5 ${off ? 'text-neutral-300 dark:text-neutral-600' : 'text-neutral-500'}`}
        >
          {item.desc}
        </span>
      </span>
      {item.installed ? (
        <span className="shrink-0 text-[11px] px-1.5 py-0.5 rounded-full bg-neutral-100 text-neutral-500 dark:bg-neutral-800 dark:text-neutral-400 whitespace-nowrap">
          已装
        </span>
      ) : (
        item.recommended && (
          <span className="shrink-0 text-[11px] px-1.5 py-0.5 rounded-full bg-amber-50 border border-amber-200 text-amber-700 dark:bg-amber-950 dark:text-amber-300 dark:border-amber-800 whitespace-nowrap">
            推荐
          </span>
        )
      )}
    </label>
  );
}

// 第二步的单个套餐分组：表头（类别/项数/已选/全选）+ 未装条目行 + 可折叠的已装条目。
function GroupBlock({
  group,
  picked,
  showInstalled,
  onToggle,
  onToggleAll,
  onToggleInstalled,
}: {
  group: RecGroup;
  picked: Record<string, boolean>;
  showInstalled: boolean;
  onToggle: (id: string) => void;
  onToggleAll: (group: RecGroup) => void;
  onToggleInstalled: (key: string) => void;
}) {
  const selectable = group.items.filter((it) => !it.installed);
  const installed = group.items.filter((it) => it.installed);
  const pickedCount = selectable.filter((it) => picked[it.id]).length;
  return (
    <div className="rounded-lg border border-neutral-200 dark:border-neutral-800 overflow-hidden mb-2.5">
      <div className="flex items-center gap-2 px-3 py-2 bg-neutral-50 dark:bg-neutral-900 border-b border-neutral-100 dark:border-neutral-800">
        <span className="text-sm font-semibold">{group.name}</span>
        <span className="text-xs text-neutral-400">{group.items.length} 项</span>
        <span className="ml-auto text-xs text-neutral-500">
          已选 {pickedCount}/{selectable.length}
        </span>
        <button
          type="button"
          className="text-xs text-amber-700 dark:text-amber-400 hover:underline disabled:opacity-40 disabled:no-underline"
          disabled={selectable.length === 0}
          onClick={() => onToggleAll(group)}
        >
          {pickedCount === selectable.length && selectable.length > 0 ? '全不选' : '全选'}
        </button>
      </div>
      <div>
        {selectable.map((it) => (
          <ItemRow key={it.id} item={it} checked={!!picked[it.id]} onToggle={onToggle} />
        ))}
        {selectable.length === 0 && (
          <span className="block px-3 py-2.5 text-xs text-neutral-400">这一类的软件都装好了</span>
        )}
        {installed.length > 0 && (
          <button
            type="button"
            className="w-full flex items-center gap-1 px-3 py-2 text-xs text-neutral-500 hover:text-neutral-700 dark:hover:text-neutral-300 border-t border-neutral-100 dark:border-neutral-800"
            onClick={() => onToggleInstalled(group.key)}
          >
            <span className="text-[10px]">{showInstalled ? '▼' : '▶'}</span>
            <span>已装 {installed.length} 项</span>
            <span className="text-neutral-400">{showInstalled ? '收起' : '展开'}</span>
          </button>
        )}
        {showInstalled &&
          installed.map((it) => (
            <ItemRow key={it.id} item={it} checked={!!picked[it.id]} onToggle={onToggle} />
          ))}
      </div>
    </div>
  );
}

// 终端块：命令整体来自后端，这里只做等宽展示与包名高亮。
function CommandBlock({ command }: { command: string }) {
  // "sudo apt install -y pkg1 pkg2" —— " -y " 之后的是包名，单独着色。
  const idx = command.indexOf(' -y ');
  const head = idx < 0 ? command : command.slice(0, idx + 4);
  const pkgs = idx < 0 ? '' : command.slice(idx + 4);
  return (
    <div className="rounded-lg bg-neutral-900 px-3.5 py-3 font-mono text-[13px] leading-7 text-neutral-200 break-all">
      <span className="text-emerald-300">$</span> <span className="text-neutral-100">{head}</span>
      {pkgs && <span className="text-amber-300">{pkgs}</span>}
    </div>
  );
}

// 降级时的手动安装提示：把条目名串成一句话，超过 4 项折成「等 N 项」。
function manualText(names: string[]): string {
  if (names.length === 0) return '';
  const head = names.slice(0, 4).join('、');
  return names.length > 4 ? `${head} 等 ${names.length} 项` : head;
}

export function RecommendTab() {
  const [data, setData] = useState<RecommendResp | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [step, setStep] = useState(1);
  // 第一步勾选的套餐 key；默认勾上主推套餐。
  const [groupsPicked, setGroupsPicked] = useState<Record<string, boolean>>({});
  // 第二步逐条勾选状态（键为条目 id）。
  const [picked, setPicked] = useState<Record<string, boolean>>({});
  // 第二步里已装条目默认收起，按组 key 记录是否展开。
  const [showInstalled, setShowInstalled] = useState<Record<string, boolean>>({});

  const [generating, setGenerating] = useState(false);
  const [result, setResult] = useState<InstallCmdResp | null>(null);
  // 剪贴板不可用时，用可选中的文本域兜底让用户手工复制。
  const [manualCopy, setManualCopy] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const resp = await fetchRecommend();
      setData(resp);
      // 初始勾选：套餐按默认列表；条目按「推荐且未安装」预勾上。
      const g: Record<string, boolean> = {};
      const p: Record<string, boolean> = {};
      for (const grp of resp.groups) {
        g[grp.key] = DEFAULT_GROUPS.includes(grp.key);
        for (const it of grp.items) {
          p[it.id] = it.recommended && !it.installed;
        }
      }
      setGroupsPicked(g);
      setPicked(p);
    } catch (e) {
      setError(errMesg(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const groups = data?.groups ?? [];
  const activeGroups = useMemo(
    () => groups.filter((g) => groupsPicked[g.key]),
    [groups, groupsPicked],
  );
  // 已选条目：只算第一步勾选了的套餐里的，未选套餐里的条目不参与计数也不发给后端。
  const pickedItems = useMemo(
    () => activeGroups.flatMap((g) => g.items.filter((it) => !it.installed && picked[it.id])),
    [activeGroups, picked],
  );
  const pickedCount = pickedItems.length;

  // 生成命令：带 chat 当前模型；读不到模型就只传 items，由后端走默认序列。
  const generate = useCallback(async () => {
    const ids = pickedItems.map((it) => it.id);
    const names = pickedItems.map((it) => it.name);
    setGenerating(true);
    setResult(null);
    setManualCopy(false);
    try {
      const m = readChatModel();
      const res = await postInstallCmd({
        items: ids,
        ...(m ? { vendor: m.vendor, model: m.name } : {}),
      });
      setResult(res);
    } catch (e) {
      // 请求本身失败（参数被拒/网络）也按降级展示，给出可手动装的名字。
      setResult({
        command: '',
        items: [],
        manual: names,
        cached: false,
        model: '',
        error: errMesg(e),
      });
    } finally {
      setGenerating(false);
    }
  }, [pickedItems]);

  const goStep = (n: number) => {
    setStep(n);
    if (n === 3) void generate();
  };

  const toggleGroup = (key: string) => setGroupsPicked((prev) => ({ ...prev, [key]: !prev[key] }));

  const toggleItem = (id: string) => setPicked((prev) => ({ ...prev, [id]: !prev[id] }));

  const toggleInstalled = (key: string) =>
    setShowInstalled((prev) => ({ ...prev, [key]: !prev[key] }));

  const toggleAll = (group: RecGroup) => {
    const selectable = group.items.filter((it) => !it.installed);
    const want = selectable.some((it) => !picked[it.id]);
    setPicked((prev) => {
      const next = { ...prev };
      for (const it of selectable) next[it.id] = want;
      return next;
    });
  };

  const copy = async () => {
    const cmd = result?.command ?? '';
    if (!cmd) return;
    try {
      await navigator.clipboard.writeText(cmd);
      showToast('命令已复制到剪贴板', 'success');
    } catch {
      // 剪贴板不可用（非安全上下文/权限被拒）：展开文本域让用户手动复制。
      setManualCopy(true);
    }
  };

  if (loading && !data) {
    return <p className="max-w-3xl text-sm text-neutral-500">正在读取可选软件清单…</p>;
  }

  if (error && !data) {
    return (
      <div className="max-w-3xl space-y-3">
        <p className="text-sm text-red-600">{error}</p>
        <Button variant="outline" size="sm" onClick={() => void load()}>
          重试
        </Button>
      </div>
    );
  }

  const prettyName = data?.system.pretty_name || '当前系统';
  const hasResult = !!result && !result.error && !!result.command;
  const copiedFallback = manualCopy && !!result?.command;

  return (
    <div className="max-w-3xl space-y-4">
      <StepBar step={step} />

      {step === 1 && (
        <div className="space-y-3">
          <div>
            <h2 className="text-base font-medium">你想让 bty 多会做哪些事？</h2>
            <p className="text-xs text-neutral-500 mt-1">
              先选大类，下一步能逐条增删。已经装好的不会重复安装。
            </p>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
            {groups.map((g) => {
              const on = !!groupsPicked[g.key];
              const must = g.items.filter((it) => it.recommended).length;
              const opt = g.items.length - must;
              return (
                <label
                  key={g.key}
                  className={`rounded-xl border p-3 transition-colors cursor-pointer ${
                    on
                      ? 'border-amber-500 bg-amber-50/60 dark:bg-amber-950/30'
                      : 'border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 hover:border-neutral-300 dark:hover:border-neutral-700'
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      className="accent-amber-500"
                      checked={on}
                      onChange={() => toggleGroup(g.key)}
                    />
                    <span className="text-sm font-medium">{g.name}</span>
                  </span>
                  <span className="block text-xs text-neutral-500 mt-1.5 leading-relaxed">
                    {g.desc}
                  </span>
                  <span className="block text-xs text-amber-700 dark:text-amber-400 mt-1.5">
                    {must} 项必装{opt > 0 ? ` + ${opt} 项可选` : ''}
                  </span>
                </label>
              );
            })}
          </div>
        </div>
      )}

      {step === 2 && (
        <div className="space-y-3">
          <div>
            <h2 className="text-base font-medium">确认要装的东西</h2>
            <p className="text-xs text-neutral-500 mt-1">
              标「推荐」的是套餐里默认勾上的，其余按需补。
            </p>
          </div>
          {activeGroups.length === 0 ? (
            <div className="rounded-lg border border-neutral-200 dark:border-neutral-800 px-3 py-3">
              <span className="text-sm text-neutral-400">没有选任何类别，回上一步</span>
            </div>
          ) : (
            activeGroups.map((g) => (
              <GroupBlock
                key={g.key}
                group={g}
                picked={picked}
                showInstalled={!!showInstalled[g.key]}
                onToggle={toggleItem}
                onToggleAll={toggleAll}
                onToggleInstalled={toggleInstalled}
              />
            ))
          )}
        </div>
      )}

      {step === 3 && (
        <div className="space-y-3">
          <div>
            <h2 className="text-base font-medium">在你的电脑上执行（{prettyName}）</h2>
            <p className="text-xs text-neutral-500 mt-1">
              这条命令是按你选的条目和当前系统生成的，在系统终端里跑（沙箱里没有管理员权限）。
            </p>
          </div>

          {generating && (
            <div className="flex items-center gap-2.5 text-sm text-neutral-500 bg-neutral-50 dark:bg-neutral-900 border border-dashed border-neutral-200 dark:border-neutral-800 rounded-lg px-3.5 py-3">
              <span className="w-3.5 h-3.5 rounded-full border-2 border-neutral-200 border-t-amber-500 animate-spin" />
              <span>正在为 {prettyName} 生成安装命令…</span>
            </div>
          )}

          {hasResult && (
            <>
              <CommandBlock command={result.command} />
              {copiedFallback && (
                <textarea
                  readOnly
                  value={result.command}
                  className="w-full h-20 rounded-lg border border-neutral-300 dark:border-neutral-700 bg-white dark:bg-neutral-900 px-3 py-2 font-mono text-xs"
                />
              )}
            </>
          )}

          {result?.error && (
            <div className="text-sm text-amber-800 dark:text-amber-300 bg-amber-50 dark:bg-amber-950/40 border border-amber-200 dark:border-amber-800 rounded-lg px-3 py-2.5 leading-relaxed">
              生成命令失败（{result.error}）。可以点「重试」，或手动安装：
              <span className="font-medium">{manualText(result.manual)}</span>
            </div>
          )}
        </div>
      )}

      <div className="flex items-center gap-2">
        <Button variant="ghost" size="sm" disabled={step === 1} onClick={() => setStep(step - 1)}>
          ← 上一步
        </Button>
        <span className="flex-1" />
        {step === 3 && result?.error && (
          <Button variant="outline" size="sm" disabled={generating} onClick={() => void generate()}>
            重试
          </Button>
        )}
        {step === 3 && hasResult && (
          <Button size="sm" onClick={() => void copy()}>
            复制命令
          </Button>
        )}
        {step < 3 && (
          <Button
            size="sm"
            disabled={step === 1 ? activeGroups.length === 0 : pickedCount === 0}
            onClick={() => goStep(step + 1)}
          >
            {step === 1 ? '下一步 →' : '生成命令 →'}
          </Button>
        )}
      </div>
    </div>
  );
}

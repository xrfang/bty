import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { showToast } from '@/components/ui/toast';
import { useTheme } from '@/hooks/useTheme';
import { getChatParams, setChatParams } from '@/lib/api';
import { REASONING_OPTIONS } from '@/lib/reasoning-labels';

// 聊天默认参数（config 表单行 JSON）；调参改配置行，无需改代码发版。
const DEFAULTS = { temperature: 0.5, max_tokens: 4096, max_rounds: 100, reasoning: 'low' };

const AUTOSAVE_MS = 800;

const TEMP_MIN = 0.1;
const TEMP_MAX = 1.5;

const TOKEN_PRESETS = [2048, 4096, 8192, 16384, 32768];
// 温度音量条填充：≤1 绿、>1 红，右侧浅灰为未达区间。
function volFill(val: number, dark: boolean): string {
  const green = dark ? '#34d399' : '#10b981';
  const red = dark ? '#f87171' : '#dc2626';
  const track = dark ? '#3f3f46' : '#e5e7eb';
  const pct = ((val - TEMP_MIN) / (TEMP_MAX - TEMP_MIN)) * 100;
  const hi = ((1 - TEMP_MIN) / (TEMP_MAX - TEMP_MIN)) * 100;
  const stops =
    pct <= hi
      ? `${green} 0%, ${green} ${pct}%, ${track} ${pct}%, ${track} 100%`
      : `${green} 0%, ${green} ${hi}%, ${red} ${hi}%, ${red} ${pct}%, ${track} ${pct}%, ${track} 100%`;
  return `linear-gradient(to right, ${stops})`;
}

const CARD =
  'rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-4 sm:p-5';

export function ChatParamsTab() {
  const { isDark } = useTheme();
  const [temperature, setTemperature] = useState(DEFAULTS.temperature);
  const [maxTokens, setMaxTokens] = useState(DEFAULTS.max_tokens);
  const [maxRounds, setMaxRounds] = useState(DEFAULTS.max_rounds);
  const [reasoning, setReasoning] = useState(DEFAULTS.reasoning);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const lastSavedRef = useRef('');

  const serialize = () =>
    JSON.stringify({ temperature, max_tokens: maxTokens, max_rounds: maxRounds, reasoning });

  useEffect(() => {
    let cancelled = false;
    getChatParams()
      .then((val) => {
        if (cancelled) return;
        if (val) {
          try {
            const v = JSON.parse(val);
            if (typeof v.temperature === 'number') setTemperature(v.temperature);
            if (typeof v.max_tokens === 'number') setMaxTokens(v.max_tokens);
            if (typeof v.max_rounds === 'number') setMaxRounds(v.max_rounds);
            if (typeof v.reasoning === 'string' && v.reasoning) setReasoning(v.reasoning);
            lastSavedRef.current = JSON.stringify(v);
          } catch {
            // 配置行非法时保留默认值
          }
        }
      })
      .catch((err: any) => {
        if (cancelled) return;
        setLoadError(err?.mesg || '加载失败');
      })
      .finally(() => {
        if (!cancelled) setLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 自动保存：参数变化后延迟写入
  useEffect(() => {
    if (!loaded) return;
    const next = serialize();
    if (next === lastSavedRef.current) return;
    const handle = setTimeout(() => {
      let cancelled = false;
      setSaving(true);
      setChatParams(next)
        .then((val) => {
          if (cancelled) return;
          lastSavedRef.current = val || next;
        })
        .catch((err: any) => {
          if (cancelled) return;
          showToast(err?.mesg || '保存失败', 'error');
        })
        .finally(() => {
          if (!cancelled) setSaving(false);
        });
      return () => {
        cancelled = true;
      };
    }, AUTOSAVE_MS);
    return () => clearTimeout(handle);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [temperature, maxTokens, maxRounds, reasoning, loaded]);

  // 重置：恢复默认参数（自动保存会落库）。
  const handleReset = () => {
    setTemperature(DEFAULTS.temperature);
    setMaxTokens(DEFAULTS.max_tokens);
    setMaxRounds(DEFAULTS.max_rounds);
    setReasoning(DEFAULTS.reasoning);
    showToast('已恢复默认参数', 'info');
  };

  if (!loaded) {
    return (
      <div className="max-w-3xl">
        <div className="py-8 text-center text-sm text-neutral-400">
          {loadError ? <span className="text-red-500">{loadError}</span> : '加载中…'}
        </div>
      </div>
    );
  }

  return (
    <div className="max-w-3xl">
      <div className="mb-5 flex items-center gap-3">
        <p className="text-sm text-neutral-600 dark:text-neutral-400">
          以下参数为所有会话的默认值，可被技能与个人偏好覆盖。
        </p>
        <div className="ml-auto flex items-center gap-2 whitespace-nowrap">
          {saving && <span className="text-xs text-neutral-400">保存中…</span>}
          <Button variant="outline" size="sm" onClick={handleReset}>
            恢复默认
          </Button>
        </div>
      </div>

      <div className="space-y-3">
        <div className={CARD}>
          <h3 className="font-medium mb-1">温度</h3>
          <p className="text-sm text-neutral-500 mb-3">
            控制回答的随机性与发散程度。数值越低越严谨，越高越有创造性。
          </p>
          {temperature > 1 && (
            <p className="text-xs text-red-500 dark:text-red-400 mb-3">
              ⚠ 并非所有模型支持温度大于 1，建议默认不超过 1。
            </p>
          )}
          <div className="flex items-center gap-3">
            <input
              type="range"
              className="vol-range flex-1"
              min={TEMP_MIN}
              max={TEMP_MAX}
              step={0.1}
              value={temperature}
              onChange={(e) => setTemperature(Number(e.target.value))}
              style={{ '--vol-fill': volFill(temperature, isDark) } as React.CSSProperties}
            />
            <span
              className={`w-12 text-right font-mono tabular-nums font-medium ${
                temperature > 1 ? 'text-red-500' : 'text-neutral-700 dark:text-neutral-300'
              }`}
            >
              {temperature.toFixed(1)}
            </span>
          </div>
        </div>

        <div className={CARD}>
          <h3 className="font-medium mb-1">最大输出 Token</h3>
          <p className="text-sm text-neutral-500 mb-3">
            单次回复允许生成的最大长度，达到上限即截断。
          </p>
          <div className="flex items-center gap-3 flex-wrap">
            <Input
              type="number"
              className="w-32"
              min={256}
              max={65536}
              step={256}
              value={maxTokens}
              onChange={(e) => setMaxTokens(Number(e.target.value))}
            />
            <div className="flex flex-wrap gap-1.5">
              {TOKEN_PRESETS.map((v) => (
                <button
                  key={v}
                  type="button"
                  onClick={() => setMaxTokens(v)}
                  className={`px-3 py-1 rounded-full text-xs border transition-colors ${
                    maxTokens === v
                      ? 'border-blue-500 bg-blue-50 text-blue-700 dark:bg-blue-950/40 dark:text-blue-300'
                      : 'border-neutral-200 dark:border-neutral-700 text-neutral-500 hover:border-neutral-400'
                  }`}
                >
                  {v / 1024}K
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className={CARD}>
          <h3 className="font-medium mb-1">最大工具轮数</h3>
          <p className="text-sm text-neutral-500 mb-3">
            单次会话中连续执行工具（读写文件、搜索等）的最大轮数，超过即熔断，防止死循环。
          </p>
          <Input
            type="number"
            className="w-32"
            min={1}
            max={200}
            step={1}
            value={maxRounds}
            onChange={(e) => setMaxRounds(Number(e.target.value))}
          />
        </div>

        <div className={CARD}>
          <h3 className="font-medium mb-1">推理强度</h3>
          <p className="text-sm text-neutral-500 mb-3">
            模型在作答前的深度思考程度，影响复杂任务表现与响应速度。
          </p>
          <div className="flex gap-2 flex-wrap">
            {REASONING_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                onClick={() => setReasoning(opt.value)}
                className={`flex-1 min-w-16 rounded-lg border px-3 py-2 text-sm transition-colors ${
                  reasoning === opt.value
                    ? 'border-blue-500 bg-blue-50 text-blue-700 dark:bg-blue-950/40 dark:text-blue-300 font-medium'
                    : 'border-neutral-200 dark:border-neutral-700 text-neutral-600 dark:text-neutral-400 hover:border-neutral-400'
                }`}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}

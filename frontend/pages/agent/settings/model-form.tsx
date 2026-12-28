import { useRef, useState } from 'react';
import { BrainIcon, CheckIcon, ImageIcon, QuestionCircleIcon } from '@/components/icons';
import { useConfirm } from '@/components/ui/confirm';
import { CONTROL_H } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useDirtyClose } from '@/hooks/use-dirty-close';
import type { Model, RemoteModelEntry } from '@/lib/api';
import { probeModel } from '@/lib/api';
import { FormLabel } from '@/pages/agent/settings/form-label';

export function isNonNegativeInteger(value: string): boolean {
  const v = value.trim();
  if (v === '') return true;
  const n = Number(v);
  return Number.isFinite(n) && Number.isInteger(n) && n >= 0;
}

export function isNonNegativeNumber(value: string): boolean {
  const v = value.trim();
  if (v === '') return true;
  const n = Number(v);
  return Number.isFinite(n) && n >= 0;
}

export function parseContextSize(raw: string): { value: string; unit: '千词元' | '百万词元' } {
  const n = Number(raw);
  if (!raw || raw === '0' || Number.isNaN(n) || n <= 0) {
    return { value: '', unit: '千词元' };
  }
  if (n % 1000000 === 0) {
    return { value: String(n / 1000000), unit: '百万词元' };
  }
  return { value: String(n / 1000), unit: '千词元' };
}

const REASONING_SOURCE_KEYS = ['none', 'low', 'medium', 'high', 'xhigh'] as const;

type ReasoningMap = Record<string, string>;

interface ReasoningDialectMapProps {
  value: ReasoningMap;
  onChange: (value: ReasoningMap) => void;
  disabled?: boolean;
}

function ReasoningDialectMap({ value, onChange, disabled }: ReasoningDialectMapProps) {
  const [expanded, setExpanded] = useState(false);
  const hasOverrides = Object.keys(value).length > 0;

  const handleChange = (key: string, target: string) => {
    onChange({ ...value, [key]: target });
  };

  return (
    <div className="rounded-lg border border-neutral-200 dark:border-neutral-700 overflow-hidden">
      <button
        type="button"
        onClick={() => setExpanded(!expanded)}
        disabled={disabled}
        className="w-full flex items-center justify-between px-3 py-2 bg-neutral-50 dark:bg-neutral-900 hover:bg-neutral-100 dark:hover:bg-neutral-800 transition-colors text-sm disabled:opacity-50"
      >
        <span className="font-medium text-neutral-700 dark:text-neutral-300">
          推理方言映射
          {hasOverrides && (
            <span className="ml-2 text-xs text-blue-600 dark:text-blue-400">已配置</span>
          )}
        </span>
        <span className="text-neutral-400">{expanded ? '▲' : '▼'}</span>
      </button>
      {expanded && (
        <div className="p-3 space-y-2">
          {REASONING_SOURCE_KEYS.map((key) => (
            <div key={key} className="grid grid-cols-2 items-center gap-2">
              <code className="text-sm text-neutral-700 dark:text-neutral-300">{key}</code>
              <div className="relative">
                <input
                  type="text"
                  autoComplete="off"
                  value={value[key] ?? ''}
                  placeholder={key}
                  onChange={(e) => handleChange(key, e.target.value)}
                  disabled={disabled}
                  className={`${CONTROL_H} w-full rounded border border-neutral-300 dark:border-neutral-700 bg-white dark:bg-neutral-900 px-2 pr-7 text-sm dark:text-white placeholder:text-neutral-400 focus:outline-none focus:ring-1 focus:ring-neutral-950 dark:focus:ring-neutral-300`}
                />
                {value[key] !== undefined && value[key] !== '' && (
                  <button
                    type="button"
                    onClick={() => {
                      const next = { ...value };
                      delete next[key];
                      onChange(next);
                    }}
                    disabled={disabled}
                    className="absolute right-1 top-1/2 -translate-y-1/2 p-0.5 text-neutral-400 hover:text-neutral-600 dark:hover:text-neutral-200 disabled:opacity-50"
                    aria-label="清除"
                  >
                    <svg
                      className="w-3.5 h-3.5"
                      fill="none"
                      stroke="currentColor"
                      viewBox="0 0 24 24"
                    >
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        strokeWidth={2}
                        d="M6 18L18 6M6 6l12 12"
                      />
                    </svg>
                  </button>
                )}
              </div>
            </div>
          ))}
          <p className="text-xs text-neutral-500 mt-2">
            填写
            <code className="text-xs bg-neutral-100 dark:bg-neutral-900 px-1 py-0.5 rounded">
              auto
            </code>
            表示不发送 reasoning 参数，使用模型默认值。
          </p>
        </div>
      )}
    </div>
  );
}

export interface ModelFormValues {
  name: string;
  image: boolean;
  thinking: boolean;
  priceInput: string;
  priceCached: string;
  priceOutput: string;
  contextSize: string;
  contextUnit: '千词元' | '百万词元';
  dialect: Model['dialect'];
}

// Add/Edit 模型弹窗共用的表单 state、脏检查关闭与校验
export function useModelForm(initial: ModelFormValues, onClose: () => void) {
  const [name, setName] = useState(initial.name);
  const [image, setImage] = useState(initial.image);
  const [thinking, setThinking] = useState(initial.thinking);
  const [priceInput, setPriceInput] = useState(initial.priceInput);
  const [priceCached, setPriceCached] = useState(initial.priceCached);
  const [priceOutput, setPriceOutput] = useState(initial.priceOutput);
  const [contextSize, setContextSize] = useState(initial.contextSize);
  const [contextUnit, setContextUnit] = useState(initial.contextUnit);
  const [dialect, setDialect] = useState(initial.dialect);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const initialRef = useRef(initial);
  const { confirm } = useConfirm();
  const { safeClose } = useDirtyClose(
    {
      name,
      image,
      thinking,
      priceInput,
      priceCached,
      priceOutput,
      contextSize,
      contextUnit,
      dialect,
    },
    initialRef.current,
    onClose,
    confirm,
  );
  const nameEmpty = !name.trim();
  const priceInputError = !isNonNegativeNumber(priceInput) ? '价格必须大于或等于 0' : '';
  const priceCachedError = !isNonNegativeNumber(priceCached) ? '价格必须大于或等于 0' : '';
  const priceOutputError = !isNonNegativeNumber(priceOutput) ? '价格必须大于或等于 0' : '';
  const contextSizeError = !isNonNegativeInteger(contextSize)
    ? '上下文大小必须大于或等于 0 的整数'
    : '';
  const canSubmit =
    !nameEmpty && !priceInputError && !priceCachedError && !priceOutputError && !contextSizeError;
  // 价格与上下文换算成入库字符串
  const toPayload = () => ({
    pi: Number(priceInput),
    pc: Number(priceCached),
    po: Number(priceOutput),
    cs:
      contextSize.trim() === ''
        ? 0
        : Math.floor(Number(contextSize) * (contextUnit === '百万词元' ? 1000000 : 1000)),
  });
  return {
    name,
    setName,
    image,
    setImage,
    thinking,
    setThinking,
    priceInput,
    setPriceInput,
    priceCached,
    setPriceCached,
    priceOutput,
    setPriceOutput,
    contextSize,
    setContextSize,
    contextUnit,
    setContextUnit,
    dialect,
    setDialect,
    loading,
    setLoading,
    error,
    setError,
    safeClose,
    priceInputError,
    priceCachedError,
    priceOutputError,
    contextSizeError,
    canSubmit,
    toPayload,
  };
}

export type ModelForm = ReturnType<typeof useModelForm>;

export interface ModelVerifyState {
  verifyOnSave: boolean;
  setVerifyOnSave: (v: boolean) => void;
  verifying: boolean;
  verifyMsg: string;
  verifyOk: boolean;
  /** 失败时的上游原始错误信息（悬停展示，可能很长） */
  verifyDetail: string;
  /** 保存前校验：勾选且填了模型名才探测；返回 true=跳过/通过，false=失败（原因见 verifyMsg） */
  runVerify: (name: string) => Promise<boolean>;
}

// Add/Edit 模型弹窗共用的「保存前验证模型可用性」状态：chat 探测在 submit 时触发
export function useModelVerify(vendorId: string | undefined): ModelVerifyState {
  const [verifyOnSave, setVerifyOnSave] = useState(true);
  const [verifying, setVerifying] = useState(false);
  const [verifyMsg, setVerifyMsg] = useState('');
  const [verifyOk, setVerifyOk] = useState(false);
  const [verifyDetail, setVerifyDetail] = useState('');

  const runVerify = async (name: string): Promise<boolean> => {
    if (!vendorId || !verifyOnSave || !name) return true;
    setVerifying(true);
    setVerifyMsg('');
    setVerifyDetail('');
    try {
      await probeModel({ vendor_id: vendorId, model: name });
      setVerifyOk(true);
      setVerifyMsg('验证通过');
      return true;
    } catch (err: any) {
      setVerifyOk(false);
      // 上游错误形如「模型 X 不可用: <英文原因>」：拆成简短文案与悬停详情
      const mesg = err?.mesg || '验证失败';
      const sep = mesg.indexOf(': ');
      setVerifyMsg(sep > 0 ? mesg.slice(0, sep) : mesg);
      setVerifyDetail(sep > 0 ? mesg.slice(sep + 2) : mesg);
      return false;
    } finally {
      setVerifying(false);
    }
  };
  return { verifyOnSave, setVerifyOnSave, verifying, verifyMsg, verifyOk, verifyDetail, runVerify };
}

interface VerifyHintProps {
  ok: boolean;
  msg: string;
}

// 保存前验证通过时在勾选框旁打勾；失败原因改由表单内展示（见 ModelFormFields）
export function VerifyHint({ ok, msg }: VerifyHintProps) {
  if (!ok || !msg) return null;
  return (
    <span className="text-xs text-green-600 dark:text-green-400 inline-flex items-center gap-1">
      <CheckIcon size={12} />
      {msg}
    </span>
  );
}

interface ModelFormFieldsProps {
  form: ModelForm;
  remoteModels: RemoteModelEntry[];
  listId: string;
  priceHint?: string;
  /** 保存前验证失败：简短文案 + hover 展示的上游错误详情 */
  verifyFail?: { msg: string; detail: string };
}

// Add/Edit 模型弹窗共用的表单字段
export function ModelFormFields({
  form,
  remoteModels,
  listId,
  priceHint,
  verifyFail,
}: ModelFormFieldsProps) {
  // 点击错误图标复制详细错误到剪贴板（与 vendor-form 一致）；短暂提示“已复制”后恢复 tooltip 原内容。
  const [copied, setCopied] = useState(false);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const copyErrDetail = () => {
    if (!verifyFail?.detail) return;
    navigator.clipboard?.writeText(verifyFail.detail).then(
      () => {
        setCopied(true);
        if (copyTimer.current) clearTimeout(copyTimer.current);
        copyTimer.current = setTimeout(() => setCopied(false), 1500);
      },
      () => {},
    );
  };
  return (
    <>
      <div>
        <FormLabel required htmlFor="model-name">
          模型名称
        </FormLabel>
        <Input
          id="model-name"
          value={form.name}
          onChange={(e) => form.setName(e.target.value)}
          placeholder="例如：deepseek-v4-pro"
          list={listId}
        />
        <datalist id={listId}>
          {remoteModels.map((m) => (
            <option key={m.id} value={m.id}>
              {m.owned_by ? `${m.id} — ${m.owned_by}` : m.id}
            </option>
          ))}
        </datalist>
      </div>
      <div>
        <FormLabel>能力</FormLabel>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={() => form.setThinking(!form.thinking)}
            className={`flex-1 px-3 py-2 text-sm rounded border inline-flex items-center justify-center gap-1 ${form.thinking ? 'border-blue-500 bg-blue-50 dark:bg-blue-950 text-blue-700 dark:text-blue-300' : 'border-neutral-300 dark:border-neutral-700 text-neutral-600 dark:text-neutral-400'}`}
          >
            <BrainIcon size={14} /> 支持推理{form.thinking && ' ✓'}
          </button>
          <button
            type="button"
            onClick={() => form.setImage(!form.image)}
            className={`flex-1 px-3 py-2 text-sm rounded border inline-flex items-center justify-center gap-1 ${form.image ? 'border-blue-500 bg-blue-50 dark:bg-blue-950 text-blue-700 dark:text-blue-300' : 'border-neutral-300 dark:border-neutral-700 text-neutral-600 dark:text-neutral-400'}`}
          >
            <ImageIcon size={14} /> 多模态{form.image && ' ✓'}
          </button>
        </div>
      </div>
      {form.thinking && (
        <ReasoningDialectMap
          value={form.dialect?.reasoning ?? {}}
          onChange={(reasoning) => form.setDialect({ ...form.dialect, reasoning })}
          disabled={form.loading}
        />
      )}
      <div>
        <FormLabel htmlFor="model-price-input">价格（元 / 百万词元）</FormLabel>
        <div className="grid grid-cols-3 gap-2">
          <div>
            <Input
              id="model-price-input"
              type="text"
              inputMode="decimal"
              value={form.priceInput}
              onChange={(e) => form.setPriceInput(e.target.value)}
              placeholder="输入"
              title="输入"
              className={
                form.priceInputError
                  ? 'border-red-500 focus-visible:ring-red-500 dark:border-red-700'
                  : ''
              }
            />
            {form.priceInputError && (
              <p className="text-xs text-red-500 mt-1">{form.priceInputError}</p>
            )}
          </div>
          <div>
            <Input
              id="model-price-cached"
              type="text"
              inputMode="decimal"
              value={form.priceCached}
              onChange={(e) => form.setPriceCached(e.target.value)}
              placeholder="缓存命中"
              title="缓存命中"
              className={
                form.priceCachedError
                  ? 'border-red-500 focus-visible:ring-red-500 dark:border-red-700'
                  : ''
              }
            />
            {form.priceCachedError && (
              <p className="text-xs text-red-500 mt-1">{form.priceCachedError}</p>
            )}
          </div>
          <div>
            <Input
              id="model-price-output"
              type="text"
              inputMode="decimal"
              value={form.priceOutput}
              onChange={(e) => form.setPriceOutput(e.target.value)}
              placeholder="输出"
              title="输出"
              className={
                form.priceOutputError
                  ? 'border-red-500 focus-visible:ring-red-500 dark:border-red-700'
                  : ''
              }
            />
            {form.priceOutputError && (
              <p className="text-xs text-red-500 mt-1">{form.priceOutputError}</p>
            )}
          </div>
        </div>
        {priceHint && <p className="text-xs text-neutral-500 mt-1">{priceHint}</p>}
      </div>
      <div>
        <FormLabel htmlFor="model-context-size">上下文大小</FormLabel>
        <div className="grid grid-cols-2 gap-2">
          <div>
            <Input
              id="model-context-size"
              type="text"
              inputMode="numeric"
              value={form.contextSize}
              onChange={(e) => form.setContextSize(e.target.value)}
              placeholder="例如 128"
              className={
                form.contextSizeError
                  ? 'border-red-500 focus-visible:ring-red-500 dark:border-red-700'
                  : ''
              }
            />
            {form.contextSizeError && (
              <p className="text-xs text-red-500 mt-1">{form.contextSizeError}</p>
            )}
          </div>
          <Select
            value={form.contextUnit}
            onChange={(e) => form.setContextUnit(e.target.value as '千词元' | '百万词元')}
            className="w-full rounded-md px-2! text-sm shadow-sm focus-visible:ring-1 dark:border-neutral-800 dark:bg-neutral-900"
          >
            <option value="千词元">千词元</option>
            <option value="百万词元">百万词元</option>
          </Select>
        </div>
        <p className="text-xs text-neutral-500 mt-1">留空或填 0 表示未知</p>
        {verifyFail && (
          // -mb-1 抵消 space-y-4 的部分间距，避免红字与勾选框行之间空档过大
          <p className="text-xs text-red-500 mt-3 -mb-1 flex items-center gap-1">
            {verifyFail.msg}
            <span
              role="img"
              aria-label="模型不可用，点击复制上游返回的错误"
              title={copied ? '已复制到剪贴板' : verifyFail.detail}
              onClick={copyErrDetail}
              className="inline-flex items-center cursor-pointer"
            >
              <QuestionCircleIcon size={12} />
            </span>
          </p>
        )}
      </div>
    </>
  );
}

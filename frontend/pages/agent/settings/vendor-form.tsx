import { useRef, useState } from 'react';
import { ClockIcon, CoinIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm';
import { CONTROL_H } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { useDirtyClose } from '@/hooks/use-dirty-close';
import { probeModel } from '@/lib/api';
import { FormLabel } from '@/pages/agent/settings/form-label';
import { Tooltip } from '@/pages/agent/settings/tooltip';
import { useVendorTestFlow } from '@/pages/agent/settings/use-vendor-test-flow';

function InfoIcon({
  size = 12,
  className,
  onClick,
}: {
  size?: number;
  className?: string;
  onClick?: () => void;
}) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      fill="currentColor"
      viewBox="0 0 16 16"
      aria-hidden="true"
      className={className}
      onClick={onClick}
    >
      <path d="M8 15A7 7 0 1 1 8 1a7 7 0 0 1 0 14m0 1A8 8 0 1 0 8 0a8 8 0 0 0 0 16" />
      <path d="m8.93 6.588-2.29.287-.082.38.45.083c.294.07.352.176.288.469l-.738 3.468c-.194.897.105 1.319.808 1.319.545 0 1.178-.252 1.465-.598l.088-.416c-.2.176-.492.246-.686.246-.275 0-.375-.193-.304-.533l1.003-4.703zM8 5.5a1 1 0 1 0 0-2 1 1 0 0 0 0 2" />
    </svg>
  );
}

// 每行：header 名 input + 值 input + 删除按钮；底部"+ 添加 header"按钮。
// mobile：key+× 一行、value 一行；desktop：三列 grid 同排。
// 内部用 Array<[string, string]> 保留用户插入顺序；空 key 行会被丢弃。
interface ExtraHeadersEditorProps {
  value: Record<string, string>;
  onChange: (value: Record<string, string>) => void;
  disabled?: boolean;
}

type ExtraHeaderRow = { id: string; key: string; value: string };

// HTTP header 字段名校验（RFC 7230 token）：可见 ASCII + token chars
const HEADER_NAME_RE = /^[!#$%&'*+\-.^_`|~A-Za-z0-9]+$/;
// HTTP header 字段值校验：可见 ASCII + 空格/Tab + 扩展 ASCII；不含控制字符
const HEADER_VALUE_RE = /^[\t\x20-\x7E\x80-\xFF]*$/;

export function validateExtraHeaders(headers: Record<string, string>): string | null {
  for (const [k, v] of Object.entries(headers)) {
    if (!HEADER_NAME_RE.test(k)) {
      return `Header 名 "${k}" 不符合 HTTP 规范（仅允许字母、数字和 !#$%&'*+-.^_\`|~）`;
    }
    if (!HEADER_VALUE_RE.test(v)) {
      return `Header "${k}" 的值包含非法字符（不允许控制字符 / 换行）`;
    }
  }
  return null;
}

function ExtraHeadersEditor({ value, onChange, disabled }: ExtraHeadersEditorProps) {
  const [rows, setRows] = useState<ExtraHeaderRow[]>(() =>
    Object.entries(value).map(([k, v]) => ({ id: crypto.randomUUID(), key: k, value: v })),
  );
  const [expanded, setExpanded] = useState(false);
  const validCount = rows.filter((r) => r.key !== '' && r.value !== '').length;

  const sync = (next: ExtraHeaderRow[]) => {
    setRows(next);
    const obj: Record<string, string> = {};
    for (const { key, value: v } of next) {
      if (key !== '') obj[key] = v;
    }
    onChange(obj);
  };

  const handleChange = (id: string, patch: Partial<ExtraHeaderRow>) => {
    sync(rows.map((row) => (row.id === id ? { ...row, ...patch } : row)));
  };

  const handleRemove = (id: string) => {
    sync(rows.filter((row) => row.id !== id));
  };

  const handleAdd = () => {
    sync([...rows, { id: crypto.randomUUID(), key: '', value: '' }]);
    setExpanded(true);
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
          自定义 HTTP Header
          {validCount > 0 && (
            <span className="ml-2 text-xs text-blue-600 dark:text-blue-400">已配置</span>
          )}
        </span>
        <span className="text-neutral-400">{expanded ? '▲' : '▼'}</span>
      </button>
      {expanded && (
        <div className="divide-y divide-neutral-200 dark:divide-neutral-700">
          {rows.map((row) => (
            <div key={row.id} className="px-3 py-2">
              <div className="flex flex-col sm:flex-row sm:items-center gap-2">
                <div className="flex items-center gap-2 flex-1 min-w-0">
                  <input
                    type="text"
                    autoComplete="off"
                    value={row.key}
                    placeholder="Header 名"
                    title={row.key}
                    onChange={(e) => handleChange(row.id, { key: e.target.value })}
                    disabled={disabled}
                    className={`flex-1 min-w-0 ${CONTROL_H} px-2 text-sm font-mono border border-neutral-300 dark:border-neutral-700 rounded bg-white dark:bg-neutral-900 focus:outline-none focus:ring-1 focus:ring-blue-500 disabled:opacity-50`}
                  />
                  <button
                    type="button"
                    onClick={() => handleRemove(row.id)}
                    disabled={disabled}
                    className="sm:hidden p-1.5 text-neutral-400 hover:text-red-600 dark:hover:text-red-400 disabled:opacity-50 flex-shrink-0"
                    aria-label="删除行"
                    title="删除此行"
                  >
                    <svg className="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                      <path
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        strokeWidth={2}
                        d="M6 18L18 6M6 6l12 12"
                      />
                    </svg>
                  </button>
                </div>
                <input
                  type="text"
                  autoComplete="off"
                  value={row.value}
                  placeholder="值"
                  title={row.value}
                  onChange={(e) => handleChange(row.id, { value: e.target.value })}
                  disabled={disabled}
                  className={`w-full sm:flex-1 sm:min-w-0 ${CONTROL_H} px-2 text-sm font-mono border border-neutral-300 dark:border-neutral-700 rounded bg-white dark:bg-neutral-900 focus:outline-none focus:ring-1 focus:ring-blue-500 disabled:opacity-50`}
                />
                <button
                  type="button"
                  onClick={() => handleRemove(row.id)}
                  disabled={disabled}
                  className="hidden sm:block p-1 text-neutral-400 hover:text-red-600 dark:hover:text-red-400 disabled:opacity-50 flex-shrink-0"
                  aria-label="删除行"
                  title="删除此行"
                >
                  <svg className="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                    <path
                      strokeLinecap="round"
                      strokeLinejoin="round"
                      strokeWidth={2}
                      d="M6 18L18 6M6 6l12 12"
                    />
                  </svg>
                </button>
              </div>
            </div>
          ))}
          <div className="px-3 py-2 bg-neutral-50 dark:bg-neutral-900">
            <button
              type="button"
              onClick={handleAdd}
              disabled={disabled}
              className="text-sm text-blue-600 dark:text-blue-400 hover:underline disabled:opacity-50"
            >
              + 添加 header
            </button>
          </div>
          <p className="text-xs text-neutral-500 dark:text-neutral-400 mt-2 leading-relaxed px-3 pb-3">
            可使用
            <code className="text-xs bg-neutral-100 dark:bg-neutral-800 px-1 py-0.5 rounded mx-1 font-mono">
              {'{session}'}
            </code>
            占位符，运行时会替换为当前会话 ID。
          </p>
        </div>
      )}
    </div>
  );
}

async function testVendorConnection(
  baseUrl: string,
  apiKey: string,
  vendorId?: string,
  extraHeaders?: Record<string, string>,
): Promise<{ ok: boolean; msg: string; detail?: string }> {
  try {
    // 连接测试走 /api/probe（openai.Probe 端点判定），不依赖上游 /models 端点；
    // vendorId 有 → 编辑模式（api_key 留空时由服务端从 db 取）；无 → 创建模式必显式带 apikey，
    // 且把表单里配的自定义 header 一并传给服务端，保证探测请求形态与真实链路一致。
    const trimmedKey = apiKey.trim();
    const ehPairs = Object.entries(extraHeaders ?? {}).filter(([k, v]) => k.trim() && v.trim());
    await probeModel({
      ...(vendorId ? { vendor_id: String(vendorId) } : {}),
      endpoint: baseUrl,
      ...(trimmedKey ? { apikey: trimmedKey } : {}),
      ...(ehPairs.length > 0 ? { extra_hdr: JSON.stringify(Object.fromEntries(ehPairs)) } : {}),
    });
    return { ok: true, msg: '连接成功' };
  } catch (err: any) {
    // probe 失败：红字只展示按 code 归类的简短提示，上游详细错误（含 request_id）放 tooltip。
    const rawMesg =
      err?.mesg && err.mesg !== '未知错误' && err.mesg !== `HTTP ${err?.code}` ? err.mesg : '';
    const brief =
      err?.code === 403
        ? 'APIKEY 无效'
        : err?.code === 501
          ? '服务端点错误'
          : err?.code === 503
            ? '服务端点不可达'
            : '';
    return {
      ok: false,
      msg:
        brief ||
        rawMesg ||
        (typeof err?.code === 'number' ? `HTTP ${err.code}` : '无法连接后端服务'),
      detail: rawMesg,
    };
  }
}

export interface VendorFormInitial {
  name: string;
  baseUrl: string;
  apiKey: string;
  chargeBy: 'token' | 'quota';
  extraHeaders: Record<string, string>;
}

// Create/Edit 供应商弹窗共用的表单 state、脏检查关闭与连接测试流程
export function useVendorForm(initial: VendorFormInitial, onClose: () => void) {
  const [name, setName] = useState(initial.name);
  const [baseUrl, setBaseUrl] = useState(initial.baseUrl);
  const [apiKey, setApiKey] = useState(initial.apiKey);
  const [chargeBy, setChargeBy] = useState(initial.chargeBy);
  const [extraHeaders, setExtraHeaders] = useState(initial.extraHeaders);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const initialRef = useRef(initial);
  const { confirm } = useConfirm();
  const { safeClose } = useDirtyClose(
    { name, baseUrl, apiKey, chargeBy, extraHeaders },
    initialRef.current,
    onClose,
    confirm,
  );
  const { phase, setPhase, testError, setTestError, testErrDetail, setTestErrDetail, isTesting } =
    useVendorTestFlow(baseUrl, apiKey);
  const isBusy = loading || isTesting;
  return {
    name,
    setName,
    baseUrl,
    setBaseUrl,
    apiKey,
    setApiKey,
    chargeBy,
    setChargeBy,
    extraHeaders,
    setExtraHeaders,
    loading,
    setLoading,
    error,
    setError,
    safeClose,
    phase,
    setPhase,
    testError,
    setTestError,
    testErrDetail,
    setTestErrDetail,
    isTesting,
    isBusy,
    onClose,
  };
}

export type VendorForm = ReturnType<typeof useVendorForm>;

// 提交公共流程：校验 headers → 可选连接测试 → 保存 → 成功才关闭
export async function submitVendorForm(
  form: VendorForm,
  vendorId: string | undefined,
  save: () => unknown,
  showToast: (msg: string, type: 'error') => void,
  testOnSave: boolean,
) {
  form.setError('');
  // 校验 extra headers（空 key 已在 sync 时滤除；这里只校验合规性）
  const headerError = validateExtraHeaders(form.extraHeaders);
  if (headerError) {
    showToast(headerError, 'error');
    return;
  }
  if (testOnSave) {
    form.setPhase('testing');
    let res: Awaited<ReturnType<typeof testVendorConnection>>;
    try {
      res = await testVendorConnection(
        form.baseUrl.trim(),
        form.apiKey.trim(),
        vendorId,
        form.extraHeaders,
      );
    } catch (err: any) {
      form.setPhase('testFailed');
      form.setTestError(err.mesg || '测试失败');
      form.setTestErrDetail('');
      return;
    }
    if (!res.ok) {
      form.setPhase('testFailed');
      form.setTestError(res.msg);
      form.setTestErrDetail(res.detail ?? '');
      return;
    }
    // 测试通过才继续保存
    void res;
  }
  form.setLoading(true);
  try {
    await save();
    form.onClose(); // 成功才关闭 dialog；失败留给 toast，dialog 保持开启供重试
  } catch {
    // mutation 错误由 toast 处理；loading/state 复位
  }
  form.setLoading(false);
  form.setPhase('idle');
}

// 注：不再提供“强制保存”。勾选了测试且测试失败时，保存按钮不可用；
// 用户只能修复问题重测，或取消勾选「测试服务可用性」后走不测试的普通保存。

interface VendorFormFieldsProps {
  form: VendorForm;
  onSubmit: (e: React.FormEvent) => void;
  canSubmit: boolean;
  apiKeyRequired?: boolean;
  apiKeyPlaceholder: string;
  onApiKeyChange?: (value: string) => void;
  testOnSave: boolean;
  onTestOnSaveChange: (checked: boolean) => void;
  submitLabel: string;
  loadingLabel: string;
}

// Create/Edit 供应商弹窗共用的表单字段与底部操作区
export function VendorFormFields({
  form,
  onSubmit,
  canSubmit,
  apiKeyRequired,
  apiKeyPlaceholder,
  onApiKeyChange,
  testOnSave,
  onTestOnSaveChange,
  submitLabel,
  loadingLabel,
}: VendorFormFieldsProps) {
  // 点击错误图标复制详细错误到剪贴板；短暂提示“已复制”后恢复 tooltip 原内容。
  const [copied, setCopied] = useState(false);
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const copyErrDetail = () => {
    if (!form.testErrDetail) return;
    navigator.clipboard?.writeText(form.testErrDetail).then(
      () => {
        setCopied(true);
        if (copyTimer.current) clearTimeout(copyTimer.current);
        copyTimer.current = setTimeout(() => setCopied(false), 1500);
      },
      () => {},
    );
  };
  return (
    <form onSubmit={onSubmit} className="space-y-4">
      <div>
        <FormLabel required htmlFor="vendor-name">
          名称
        </FormLabel>
        <Input
          id="vendor-name"
          value={form.name}
          onChange={(e) => form.setName(e.target.value)}
          placeholder="例如：DeepSeek"
        />
      </div>
      <div>
        <FormLabel required htmlFor="vendor-base-url">
          Base URL
        </FormLabel>
        <Input
          id="vendor-base-url"
          value={form.baseUrl}
          onChange={(e) => form.setBaseUrl(e.target.value)}
          placeholder="https://api.deepseek.com"
        />
      </div>
      <div>
        <FormLabel required={apiKeyRequired} htmlFor="vendor-api-key">
          API Key
        </FormLabel>
        <Input
          id="vendor-api-key"
          value={form.apiKey}
          onChange={(e) => (onApiKeyChange ?? form.setApiKey)(e.target.value)}
          placeholder={apiKeyPlaceholder}
        />
      </div>
      <div>
        <FormLabel required htmlFor="vendor-charge-by">
          计费方式
        </FormLabel>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={() => form.setChargeBy('token')}
            className={`flex-1 px-3 py-2 text-sm rounded border inline-flex items-center justify-center gap-1 ${form.chargeBy === 'token' ? 'border-blue-500 bg-blue-50 dark:bg-blue-950 text-blue-700 dark:text-blue-300' : 'border-neutral-300 dark:border-neutral-700 text-neutral-600 dark:text-neutral-400'}`}
          >
            <CoinIcon size={14} /> 词元计费
          </button>
          <button
            type="button"
            onClick={() => form.setChargeBy('quota')}
            className={`flex-1 px-3 py-2 text-sm rounded border inline-flex items-center justify-center gap-1 ${form.chargeBy === 'quota' ? 'border-blue-500 bg-blue-50 dark:bg-blue-950 text-blue-700 dark:text-blue-300' : 'border-neutral-300 dark:border-neutral-700 text-neutral-600 dark:text-neutral-400'}`}
          >
            <ClockIcon size={14} /> 时段固定额度
          </button>
        </div>
      </div>
      <ExtraHeadersEditor
        value={form.extraHeaders}
        onChange={form.setExtraHeaders}
        disabled={form.isBusy}
      />
      {form.error && <p className="text-sm text-red-500">{form.error}</p>}
      {form.phase === 'testFailed' && (
        <p className="text-sm text-red-500 inline-flex items-center gap-1">
          <span>测试失败：{form.testError}</span>
          {form.testErrDetail && (
            <Tooltip content={copied ? '已复制到剪贴板' : form.testErrDetail}>
              <InfoIcon size={12} className="text-red-500 cursor-pointer" onClick={copyErrDetail} />
            </Tooltip>
          )}
        </p>
      )}
      <div className="flex justify-between items-center gap-2 pt-2">
        {form.phase === 'testFailed' ? (
          <>
            <label className="flex items-center gap-1.5 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer">
              <input
                type="checkbox"
                checked={testOnSave}
                onChange={(e) => {
                  onTestOnSaveChange(e.target.checked);
                  // 失败后取消勾选 = 放弃测试直接保存：回到正常按钮区
                  if (!e.target.checked) form.setPhase('idle');
                }}
                disabled={form.loading}
                className="rounded"
              />
              测试服务可用性
            </label>
            <div className="flex gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={form.safeClose}
                disabled={form.loading}
              >
                取消
              </Button>
              {/* 勾选测试且测试失败：按钮保持可点，但点击无效——必须修复问题重测，
                  或取消勾选「测试服务可用性」回 idle 后才能保存 */}
              <Button type="button" onClick={() => {}}>
                保存
              </Button>
            </div>
          </>
        ) : (
          <>
            <label className="flex items-center gap-1.5 text-sm text-neutral-700 dark:text-neutral-300 cursor-pointer">
              <input
                type="checkbox"
                checked={testOnSave}
                onChange={(e) => onTestOnSaveChange(e.target.checked)}
                disabled={form.isBusy}
                className="rounded"
              />
              测试服务可用性
            </label>
            <div className="flex gap-2">
              <Button
                type="button"
                variant="outline"
                onClick={form.safeClose}
                disabled={form.isBusy}
              >
                取消
              </Button>
              <Button type="submit" disabled={form.isBusy || !canSubmit}>
                {form.phase === 'testing' ? '测试中...' : form.loading ? loadingLabel : submitLabel}
              </Button>
            </div>
          </>
        )}
      </div>
    </form>
  );
}

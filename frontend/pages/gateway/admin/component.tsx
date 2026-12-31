import { useCallback, useEffect, useRef, useState } from 'react';
import { ThreeDotsIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm';
import { CONTROL_ICON } from '@/components/ui/control';
import { Input } from '@/components/ui/input';
import { showToast, useToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import {
  type ArtifactInfo,
  deleteArtifact,
  installArtifact,
  listArtifacts,
  type ManualUpgrade,
  uploadArtifact,
} from '@/lib/api';
import { versionRank } from '@/lib/api/updates';
import { type AdminAgent, adminApi, isOk } from './api';

/* ===== 工具 ===== */
const fmt = (s: number) =>
  `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`;

const card =
  'rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-5 shadow-sm';

/* ===== OTP 六格输入 ===== */
function OtpBoxes({
  onFilled,
  error,
  onErrorClear,
}: {
  onFilled: (code: string) => void;
  error: string;
  onErrorClear: () => void;
}) {
  const refs = useRef<(HTMLInputElement | null)[]>([]);
  const { dismiss } = useToast();
  const errToastId = useRef(-1);

  const clear = useCallback(() => {
    refs.current.forEach((x) => {
      if (x) x.value = '';
    });
    refs.current[0]?.focus();
  }, []);

  useEffect(() => {
    refs.current[0]?.focus();
  }, []);

  // 出错：红色 toast 提示，焦点保持在最后一格便于 Backspace 修改
  useEffect(() => {
    if (!error) return;
    errToastId.current = showToast(error, 'error');
    refs.current[5]?.focus();
  }, [error]);

  // 登录视图可见时：任意按键先关掉错误 toast，Esc 额外清空六格；
  // 焦点不在格子内时敲数字键聚焦到第一个空格子
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (errToastId.current >= 0) {
        dismiss(errToastId.current);
        errToastId.current = -1;
        // 同步清空 error 状态，保证同样的错误再次发生时 toast 能重新弹出
        onErrorClear();
      }
      if (e.key === 'Escape') clear();
      if (!/^[0-9]$/.test(e.key)) return;
      const active = document.activeElement;
      if (refs.current.includes(active as HTMLInputElement)) return;
      const first = refs.current.find((x) => !x?.value) ?? refs.current[5];
      first?.focus();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [dismiss, clear, onErrorClear]);

  const handleInput = (i: number, v: string) => {
    if (v && refs.current[i + 1]) refs.current[i + 1]!.focus();
    const code = refs.current.map((x) => x?.value ?? '').join('');
    if (code.length === 6) onFilled(code);
  };

  return (
    <div className="flex justify-center gap-2.5 my-6">
      {[0, 1, 2, 3, 4, 5].map((i) => (
        <Input
          key={i}
          ref={(el) => {
            refs.current[i] = el;
          }}
          maxLength={1}
          inputMode="numeric"
          className="w-[52px]! h-[60px]! rounded-xl! text-center font-mono text-[26px]! px-0!"
          onPaste={(e) => {
            // 粘贴整段验证码：拆分填入各格并自动提交
            const digits = e.clipboardData.getData('text').replace(/\D/g, '').slice(0, 6);
            if (!digits) return;
            e.preventDefault();
            digits.split('').forEach((d, j) => {
              const el = refs.current[j];
              if (el) el.value = d;
            });
            refs.current[Math.min(digits.length, 5)]?.focus();
            if (digits.length === 6) onFilled(digits);
          }}
          onChange={(e) => handleInput(i, e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Backspace' && !e.currentTarget.value && refs.current[i - 1])
              refs.current[i - 1]!.focus();
          }}
        />
      ))}
    </div>
  );
}

/* ===== 视图：OTP 登录 ===== */
function LoginView({
  onFilled,
  onOtpSetup,
  error,
  onErrorClear,
}: {
  onFilled: (code: string) => void;
  onOtpSetup: () => void;
  error: string;
  onErrorClear: () => void;
}) {
  return (
    <div className="min-h-[100dvh] flex items-center justify-center px-4 bg-neutral-50 dark:bg-neutral-950">
      <div className={`${card} text-center w-full max-w-[420px] -translate-y-[8vh]`}>
        <p className="text-base mt-1 mb-8">输入动态验证码登录</p>
        <OtpBoxes onFilled={onFilled} error={error} onErrorClear={onErrorClear} />
        <div className="mt-8 flex justify-center items-center gap-4">
          <button
            type="button"
            onClick={onOtpSetup}
            className="text-sm text-green-600 dark:text-green-500 hover:underline"
          >
            OTP设置
          </button>
          <a href="/gw" className="text-sm text-neutral-500 underline underline-offset-2">
            ← 返回
          </a>
        </div>
      </div>
    </div>
  );
}

function OtpSetupView({ onBack }: { onBack: () => void }) {
  const [tab, setTab] = useState<'qr' | 'sync'>('qr');
  const [instance, setInstance] = useState('');
  const [qrError, setQrError] = useState('');
  const [source, setSource] = useState('');
  const tokenRef = useRef<HTMLInputElement>(null);
  const [token, setToken] = useState('');
  const [syncMsg, setSyncMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [syncBusy, setSyncBusy] = useState(false);

  const openQrPage = () => {
    const id = instance.trim();
    if (!id) {
      setQrError('请先粘贴实例 ID');
      return;
    }
    setQrError('');
    window.open(`/api/otp/${encodeURIComponent(id)}?uuid=${encodeURIComponent(id)}`, '_blank');
  };

  const handleSync = async () => {
    const src = source.trim();
    const tok = token.trim();
    if (!src || !tok) {
      setSyncMsg({ ok: false, text: '请填写源 Gateway 地址和同步口令' });
      return;
    }
    setSyncMsg(null);
    setSyncBusy(true);
    try {
      const b = await adminApi.otpSync(src, tok);
      if (isOk(b)) setSyncMsg({ ok: true, text: b.help || '同步成功，请返回并刷新节点列表' });
      else setSyncMsg({ ok: false, text: b.mesg || b.help || '同步失败' });
    } catch {
      setSyncMsg({ ok: false, text: '网络错误，请重试' });
    }
  };

  return (
    <div className="min-h-[100dvh] flex items-center justify-center px-4 bg-neutral-50 dark:bg-neutral-950">
      <div className="bg-white dark:bg-neutral-900 rounded-2xl shadow-xl shadow-emerald-900/5 ring-1 ring-neutral-200/60 dark:ring-neutral-800 px-9 py-9 w-full max-w-[480px] -translate-y-[8vh]">
        <h3 className="text-center font-semibold">Gateway OTP 设置</h3>
        <p className="text-center text-sm text-neutral-500 mt-1 mb-5">
          完成授权后即可管理本Gateway
        </p>
        <div className="flex rounded-xl bg-emerald-50/70 dark:bg-emerald-900/20 ring-1 ring-emerald-100 dark:ring-emerald-900 p-1 mb-5">
          {(
            [
              ['qr', '扫码授权'],
              ['sync', '同步已有 Gateway'],
            ] as const
          ).map(([k, label]) => (
            <button
              key={k}
              type="button"
              onClick={() => setTab(k)}
              className={`flex-1 rounded-lg py-1.5 text-sm transition-colors ${
                tab === k
                  ? 'bg-white dark:bg-neutral-900 font-semibold shadow-sm text-emerald-700 dark:text-emerald-400'
                  : 'text-neutral-500'
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        {tab === 'qr' ? (
          <div className="text-sm leading-7">
            <p>第 1 步：登录 gateway 所在服务器，执行：</p>
            <code className="block rounded-lg bg-neutral-800 text-green-300 px-3 py-2 font-mono text-xs break-all my-3">
              cat /var/lib/botany/gateway_info
            </code>
            <p>
              第 2 步：把输出中的{' '}
              <code className="rounded-md bg-emerald-50 dark:bg-emerald-900/40 ring-1 ring-emerald-200 dark:ring-emerald-800 px-1.5 py-0.5 text-emerald-700 dark:text-emerald-400">
                key
              </code>
              值粘贴到下面：
            </p>
            <Input
              placeholder="实例 ID（key 字段）"
              className="mt-3"
              value={instance}
              onChange={(e) => setInstance(e.target.value)}
            />
            {qrError && <p className="text-red-600 dark:text-red-400 text-sm mt-2">{qrError}</p>}
            <Button
              className="w-full mt-4 bg-emerald-600 hover:bg-emerald-700 shadow-md shadow-emerald-600/25"
              onClick={openQrPage}
            >
              打开二维码页面
            </Button>
          </div>
        ) : (
          <div className="text-sm leading-7">
            <p>输入一台已完成授权的 Gateway 地址与一次性同步口令，直接复用其 OTP 配置。</p>
            <Input
              placeholder="源 Gateway 地址（如 https://host:port）"
              className="mt-3"
              value={source}
              onChange={(e) => setSource(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') tokenRef.current?.focus();
              }}
            />
            <Input
              ref={tokenRef}
              placeholder="同步口令"
              className="mt-3"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              onKeyDown={(e) => {
                if (e.key !== 'Enter') return;
                if (!source.trim() || !token.trim()) {
                  showToast('请填写源 Gateway 地址和同步口令', 'error');
                  return;
                }
                handleSync();
              }}
            />
            {syncMsg && (
              <p className={`text-sm mt-2 ${syncMsg.ok ? 'text-green-600' : 'text-red-600'}`}>
                {syncMsg.text}
              </p>
            )}
            <Button className="w-full mt-4" disabled={syncBusy} onClick={handleSync}>
              同步
            </Button>
          </div>
        )}
        <button
          type="button"
          onClick={onBack}
          className="block mx-auto mt-4 text-sm text-neutral-500 underline underline-offset-2 hover:text-emerald-600 transition-colors"
        >
          ← 返回
        </button>
      </div>
    </div>
  );
}

/* ===== agent 卡片（与用户管理同款 panel） ===== */
function AgentCard({
  agent,
  onRegen,
  onRekey,
  onDel,
}: {
  agent: AdminAgent;
  onRegen: (name: string) => void;
  onRekey: (name: string) => void;
  onDel: (name: string) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  useClickOutside(menuRef, () => setMenuOpen(false), menuOpen);
  const ext = agent.external;

  return (
    <div
      className={`relative overflow-hidden rounded-lg shadow p-4 pl-5 ${
        ext
          ? 'bg-white dark:bg-neutral-900 border border-dashed border-indigo-400 dark:border-indigo-600'
          : 'bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-800'
      }`}
    >
      {/* 左侧色条：emerald=内部，indigo=外部 */}
      <div
        className={`absolute left-0 top-0 bottom-0 w-1.5 ${ext ? 'bg-indigo-500' : 'bg-emerald-500'}`}
      />
      <div className="absolute top-2 right-2" ref={menuRef} onClick={(e) => e.stopPropagation()}>
        <button
          type="button"
          onClick={() => setMenuOpen(!menuOpen)}
          className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 text-neutral-500`}
          aria-label="操作菜单"
        >
          <ThreeDotsIcon />
        </button>
        {menuOpen && (
          <div className="absolute right-0 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10 w-40">
            {ext ? (
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onRekey(agent.name);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                重置密钥
              </button>
            ) : (
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onRegen(agent.name);
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
              >
                获取注册码
              </button>
            )}
            <button
              type="button"
              onClick={() => {
                setMenuOpen(false);
                onDel(agent.name);
              }}
              className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400"
            >
              删除
            </button>
          </div>
        )}
      </div>
      <div className="flex items-start gap-3">
        <div
          className={`w-12 h-12 rounded-full flex items-center justify-center text-xl font-bold flex-shrink-0 ${
            ext
              ? 'bg-indigo-100 dark:bg-indigo-900/40 text-indigo-600 dark:text-indigo-400'
              : agent.online
                ? 'bg-green-100 dark:bg-green-900/40 text-green-600 dark:text-green-400'
                : 'bg-neutral-100 dark:bg-neutral-800 text-neutral-500'
          }`}
        >
          {ext ? '⇄' : agent.name[0]}
        </div>
        <div className="flex-1 min-w-0 pr-6">
          <div className="flex items-center gap-2 flex-wrap">
            <span className="font-medium truncate" title={agent.name}>
              {agent.name}
            </span>
            {ext ? (
              <span className="px-1.5 py-0.5 text-xs rounded-full bg-indigo-100 text-indigo-700 dark:bg-indigo-900/40 dark:text-indigo-400">
                外部
              </span>
            ) : (
              <span
                className={`px-1.5 py-0.5 text-xs rounded-full ${
                  agent.online
                    ? 'bg-green-100 text-green-700 dark:bg-green-900/40 dark:text-green-400'
                    : 'bg-neutral-100 text-neutral-500 dark:bg-neutral-800'
                }`}
              >
                {agent.online ? '在线' : '离线'}
              </span>
            )}
          </div>
          <div
            className={`text-sm text-neutral-500 truncate ${ext ? '' : 'font-mono'}`}
            title={agent.version}
          >
            {agent.version || '—'}
          </div>
        </div>
      </div>
    </div>
  );
}

/* ===== 制品卡片：版本 badge + ... 操作菜单（安装/删除） ===== */
function ArtifactCard({
  artifact: a,
  self,
  selfArch,
  canInstall,
  installing,
  onInstall,
  onDelete,
}: {
  artifact: ArtifactInfo;
  self: string;
  selfArch: string;
  canInstall: boolean;
  installing: boolean;
  onInstall: () => void;
  onDelete: () => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);
  useClickOutside(menuRef, () => setMenuOpen(false), menuOpen);

  // 架构不匹配的制品不参与版本比较，不打标签
  const rank = a.arch === selfArch ? versionRank(a.version) : versionRank(self);
  const selfRank = versionRank(self);
  const badge =
    a.arch !== selfArch
      ? null
      : rank === selfRank
        ? { text: '当前版本', cls: 'bg-blue-100 dark:bg-blue-900 text-blue-700 dark:text-blue-300' }
        : rank > selfRank
          ? {
              text: '新版',
              cls: 'bg-green-100 dark:bg-green-900 text-green-700 dark:text-green-300',
            }
          : {
              text: '旧版',
              cls: 'bg-neutral-100 dark:bg-neutral-800 text-neutral-500 dark:text-neutral-400',
            };

  return (
    <div className={card}>
      <div className="flex justify-between items-start">
        <div>
          <p className="font-semibold flex items-center gap-2">
            {a.version}
            {badge && (
              <span className={`px-1.5 py-0.5 text-xs rounded font-normal ${badge.cls}`}>
                {badge.text}
              </span>
            )}
          </p>
          <p className="text-[13px] text-neutral-500">{a.arch}</p>
        </div>
        <div className="relative" ref={menuRef}>
          <button
            type="button"
            onClick={() => setMenuOpen(!menuOpen)}
            className={`inline-flex ${CONTROL_ICON} items-center justify-center rounded hover:bg-neutral-100 dark:hover:bg-neutral-800 text-neutral-500`}
            aria-label="操作菜单"
          >
            <ThreeDotsIcon />
          </button>
          {menuOpen && (
            <div className="absolute right-0 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-10 w-36">
              {canInstall && !installing && (
                <button
                  type="button"
                  onClick={() => {
                    setMenuOpen(false);
                    onInstall();
                  }}
                  className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700"
                >
                  安装
                </button>
              )}
              <button
                type="button"
                onClick={() => {
                  setMenuOpen(false);
                  onDelete();
                }}
                className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400"
              >
                删除
              </button>
            </div>
          )}
        </div>
      </div>
      <dl className="mt-3 text-[13px] space-y-1">
        <div className="flex gap-2">
          <dt className="text-neutral-500 w-[64px] shrink-0">大小</dt>
          <dd>{(a.size / 1024 / 1024).toFixed(1)} MB</dd>
        </div>
        <div className="flex gap-2">
          <dt className="text-neutral-500 w-[64px] shrink-0">上传于</dt>
          <dd>{new Date(a.created * 1000).toLocaleString()}</dd>
        </div>
      </dl>
    </div>
  );
}

/* ===== 视图：管理主界面 ===== */
function MainView(props: {
  agents: AdminAgent[];
  onLogout: () => void;
  onAddAgent: () => void;
  onRegen: (name: string) => void;
  onRekey: (name: string) => void;
  onDelAgent: (name: string) => void;
  askShortThen: (action: () => void) => void;
}) {
  const { agents, askShortThen } = props;
  const { confirm } = useConfirm();
  const gatewayName =
    document.querySelector('meta[name="gateway-name"]')?.getAttribute('content') || 'gateway';
  const [tab, setTab] = useState<'agents' | 'artifacts'>('agents');
  const [artifacts, setArtifacts] = useState<ArtifactInfo[]>([]);
  const [self, setSelf] = useState('');
  const [gwArch, setGwArch] = useState('');
  const [uploadErrMsg, setUploadErrMsg] = useState('');
  const [uploading, setUploading] = useState(false);
  // 升级等待态：目标版本、30 秒超时标记、重开轮询计数
  const [restarting, setRestarting] = useState('');
  const [pollFailed, setPollFailed] = useState(false);
  const [pollNonce, setPollNonce] = useState(0);
  // 数据库结构差异：非空时在顶部 banner 列出待人工处理的表名
  const [schemaTables, setSchemaTables] = useState<string[] | null>(null);
  // 人工升级指引：非空表示目标版本需人工迁移库结构，尚未安装
  const [manual, setManual] = useState<ManualUpgrade | null>(null);
  // 用户手动关闭人工升级提示后不再显示（刷新页面会重新出现）
  const [manualDismissed, setManualDismissed] = useState(false);

  const fileInputRef = useRef<HTMLInputElement>(null);
  // 挂载时读一次结构差异；gateway 只提醒不升级，故不轮询
  useEffect(() => {
    adminApi
      .schema()
      .then((b) => {
        if (!isOk(b)) return;
        const d = b.data as { required?: boolean; tables?: string[] } | undefined;
        setSchemaTables(d?.required ? (d.tables ?? []) : null);
      })
      .catch(() => {});
  }, []);

  const loadArtifacts = useCallback(
    () =>
      listArtifacts()
        .then((r) => {
          setArtifacts(r.artifacts);
          setSelf(r.self);
          setGwArch(r.arch);
        })
        .catch((e: { mesg?: string }) => showToast(e.mesg || '加载制品列表失败', 'error')),
    [],
  );
  // 升级重启后轮询自身版本：请求成功即视为重启完成，提示成功并重载；30 秒未变则置失败
  useEffect(() => {
    if (!restarting || pollFailed) return;
    const started = Date.now();
    const timer = setInterval(async () => {
      try {
        const r = await listArtifacts();
        clearInterval(timer);
        showToast(`升级成功，已更新到 ${r.self}`, 'success');
        window.location.reload();
        return;
      } catch {
        // 服务重启瞬间请求失败属正常，继续下一轮
      }
      if (Date.now() - started > 30000) {
        clearInterval(timer);
        setPollFailed(true);
        showToast('升级可能未完成，请查看服务日志确认', 'error', 6000);
      }
    }, 2000);
    return () => clearInterval(timer);
  }, [restarting, pollFailed, pollNonce]);

  // 安装制品到 gateway 自身：确认后走短授权，成功后进入阻塞等待升级完成
  const install = (a: ArtifactInfo) => {
    askShortThen(async () => {
      const ok = await confirm({
        title: '安装制品',
        message: `确定安装 ${a.version} 吗（gateway升级过程中当前活跃的agent连接会中断，但与大模型的会话不受影响）？`,
        confirmText: '安装',
      });
      if (!ok) return;
      try {
        const needManual = await installArtifact(a.version, a.arch);
        setManual(needManual);
        if (needManual) return;
        setPollFailed(false);
        setPollNonce((n) => n + 1);
        setRestarting(a.version);
      } catch (e) {
        showToast((e as { mesg?: string }).mesg || '安装失败', 'error');
      }
    });
  };

  // 切到制品 tab 时加载列表
  useEffect(() => {
    if (tab === 'artifacts') loadArtifacts();
  }, [tab, loadArtifacts]);

  // 选文件即上传 → 服务端解析入库 → 刷新列表；失败显示服务端拒绝原因
  const onFileChange = (f: File | null) => {
    setUploadErrMsg('');
    if (!f) return;
    setUploading(true);
    uploadArtifact(f)
      .then(() => {
        showToast('上传成功，已入库', 'success');
        return loadArtifacts();
      })
      .catch((e: { mesg?: string }) => {
        setUploadErrMsg(e.mesg || '解析失败，已拒绝');
      })
      .finally(() => setUploading(false));
  };

  return (
    <div className="min-h-screen">
      {/* 顶部导航：品牌 + 三个 tab + 退出 */}
      <nav className="flex items-center gap-1 px-3 sm:px-6 h-14 border-b border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900">
        <span className="flex items-center gap-2 font-bold text-[16px] mr-2 sm:mr-5 whitespace-nowrap">
          <svg width="22" height="22" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="M12 21c0-6 0-9 0-9" stroke="#2e9e4f" strokeWidth="2" strokeLinecap="round" />
            <path d="M12 12C12 7 8 4 3 4c0 5 3 9 9 8z" fill="#2e9e4f" />
            <path d="M12 12c0-4 3-7 8-7 0 4-2.5 7.5-8 7z" fill="#57c26a" />
          </svg>
          {gatewayName}
        </span>
        {(
          [
            ['agents', 'Agent'],
            ['artifacts', '制品'],
          ] as const
        ).map(([k, label]) => (
          <button
            key={k}
            type="button"
            onClick={() => setTab(k)}
            className={`h-14 px-2.5 sm:px-4 text-[15px] whitespace-nowrap transition-colors ${
              tab === k
                ? 'text-emerald-600 dark:text-emerald-400 font-semibold border-b-[3px] border-emerald-600 dark:border-emerald-400'
                : 'text-neutral-500 hover:text-neutral-900 dark:hover:text-neutral-100 border-b-[3px] border-transparent'
            }`}
          >
            {label}
          </button>
        ))}
        <span className="flex-1" />
        <Button variant="outline" size="sm" onClick={props.onLogout}>
          退出
        </Button>
      </nav>
      {/* 数据库结构差异 banner：列出发生变化的表，由管理员人工处理 */}
      {schemaTables && (
        <div className="bg-amber-50 dark:bg-amber-900/30 border-b border-amber-300 dark:border-amber-700 px-3 sm:px-6 py-2.5 text-[13px] text-amber-700 dark:text-amber-400">
          数据库需要升级，以下表存在结构差异，请人工处理：{schemaTables.join('、')}
        </div>
      )}

      <div className="max-w-[960px] mx-auto px-3 sm:px-5 py-6 sm:py-10">
        {tab === 'agents' && (
          <>
            <div className="flex justify-between items-center">
              <h1 className="text-[22px] font-semibold">已注册agents</h1>
              <Button onClick={props.onAddAgent}>+ 添加 agent</Button>
            </div>
            <div className="mt-3 flex items-center gap-4 text-[13px] text-neutral-500">
              <span className="flex items-center gap-1.5">
                <span className="inline-block w-1.5 h-3.5 rounded-sm bg-emerald-500" />
                内部 agent
              </span>
              <span className="flex items-center gap-1.5">
                <span className="inline-block w-1.5 h-3.5 rounded-sm bg-indigo-500" />
                外部 agent
              </span>
            </div>
            <div className="mt-8 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
              {agents.map((a) => (
                <AgentCard
                  key={a.name}
                  agent={a}
                  onRegen={props.onRegen}
                  onRekey={props.onRekey}
                  onDel={props.onDelAgent}
                />
              ))}
            </div>
          </>
        )}
        {tab === 'artifacts' && (
          <>
            <div className="flex justify-between items-center mb-5">
              <h1 className="text-[22px] font-semibold">制品</h1>
              <label className="cursor-pointer">
                <input
                  ref={fileInputRef}
                  type="file"
                  className="hidden"
                  disabled={uploading || !!restarting}
                  onChange={(e) => {
                    onFileChange(e.target.files?.[0] ?? null);
                    e.target.value = '';
                  }}
                />
                <Button
                  disabled={uploading || !!restarting}
                  onClick={(e) => {
                    e.preventDefault();
                    // 上传是敏感操作，先走短授权（OTP）再打开文件选择器
                    askShortThen(() => fileInputRef.current?.click());
                  }}
                >
                  {uploading ? '上传中…' : '+ 上传制品'}
                </Button>
              </label>
            </div>
            {/* 人工升级指引：该版本会变更库结构，gateway 不自动迁移，已写出说明目录 */}
            {manual && !manualDismissed && (
              <div className="relative mb-5 rounded-[10px] border border-amber-300 bg-amber-50 dark:bg-amber-900/30 dark:border-amber-700 px-4 py-3">
                <button
                  type="button"
                  aria-label="关闭提示"
                  className="absolute right-2 top-2 rounded p-1 text-amber-600 hover:bg-amber-100 hover:text-amber-800 dark:text-amber-400 dark:hover:bg-amber-900/50 dark:hover:text-amber-200"
                  onClick={() => setManualDismissed(true)}
                >
                  <svg
                    viewBox="0 0 20 20"
                    fill="none"
                    className="h-4 w-4"
                    stroke="currentColor"
                    strokeWidth="1.5"
                  >
                    <path d="M5 5l10 10M15 5L5 15" strokeLinecap="round" />
                  </svg>
                </button>
                <p className="text-[13px] font-semibold text-amber-800 dark:text-amber-300">
                  {manual.version} 需要人工升级数据库
                </p>
                <p className="mt-1 text-[13px] text-amber-700 dark:text-amber-400">
                  该版本会变更数据库结构，gateway 不做自动迁移，所以尚未安装。
                </p>
                <dl className="mt-3 text-[13px] space-y-2">
                  <div className="flex gap-2">
                    <dt className="w-[64px] shrink-0 text-amber-800 dark:text-amber-300">
                      说明目录
                    </dt>
                    <dd className="font-mono break-all select-all text-amber-900 dark:text-amber-200">
                      {manual.dir}
                    </dd>
                  </div>
                  <div className="flex gap-2">
                    <dt className="w-[64px] shrink-0 text-amber-800 dark:text-amber-300">文件</dt>
                    <dd className="space-y-1">
                      {Object.entries(manual.files).map(([name, desc]) => (
                        <div key={name} className="flex gap-3 break-all">
                          <span className="w-[110px] shrink-0 font-mono text-amber-900 dark:text-amber-200">
                            {name}
                          </span>
                          <span className="text-neutral-600 dark:text-neutral-400">{desc}</span>
                        </div>
                      ))}
                    </dd>
                  </div>
                </dl>
                <p className="mt-3 text-[13px] text-amber-700 dark:text-amber-400">{manual.hint}</p>
              </div>
            )}

            {restarting && (
              <div className="mb-5 rounded-[10px] border border-emerald-300 bg-emerald-50 dark:bg-emerald-900/30 dark:border-emerald-700 px-4 py-3 flex items-center gap-3">
                {!pollFailed && (
                  <span className="h-4 w-4 shrink-0 animate-spin rounded-full border-2 border-neutral-300 border-t-emerald-600" />
                )}
                <p className="text-[13px] text-emerald-700 dark:text-emerald-400">
                  {pollFailed
                    ? `升级到 ${restarting} 可能未完成，请查看服务日志确认。`
                    : `正在升级到 ${restarting}，请稍候…`}
                </p>
                {pollFailed && (
                  <Button
                    size="sm"
                    variant="outline"
                    className="ml-auto shrink-0"
                    onClick={() => {
                      setPollFailed(false);
                      setPollNonce((n) => n + 1);
                    }}
                  >
                    继续等待
                  </Button>
                )}
              </div>
            )}

            <p className="text-sm text-neutral-500 mt-1 mb-5">
              选择文件即上传，服务端校验通过后自动入库
            </p>
            {uploadErrMsg && (
              <div className="mb-5 rounded-[10px] border border-amber-300 bg-amber-50 dark:bg-amber-900/30 dark:border-amber-700 px-4 py-3 text-[13px] text-amber-700 dark:text-amber-400">
                上传失败：{uploadErrMsg}
              </div>
            )}
            {artifacts.length === 0 ? (
              <p className="text-sm text-neutral-500">暂无制品</p>
            ) : (
              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
                {artifacts.map((a) => (
                  <ArtifactCard
                    key={`${a.version}/${a.arch}`}
                    artifact={a}
                    self={self}
                    selfArch={gwArch}
                    canInstall={a.arch === gwArch}
                    installing={!!restarting}
                    onInstall={() => install(a)}
                    onDelete={async () => {
                      const ok = await confirm({
                        title: '删除制品',
                        message: `确定删除 ${a.arch} ${a.version} 的制品吗？此操作不可恢复。`,
                        confirmText: '删除',
                        destructive: true,
                      });
                      if (!ok) return;
                      try {
                        await deleteArtifact(a.version, a.arch);
                        showToast('已删除', 'success');
                        loadArtifacts();
                      } catch (e) {
                        showToast((e as { mesg?: string }).mesg || '删除失败', 'error');
                      }
                    }}
                  />
                ))}
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}

/* ===== 弹窗：添加 agent ===== */
function AddAgentModal(props: {
  open: boolean;
  onSubmit: (name: string, memo: string, external: boolean) => void;
  onClose: () => void;
}) {
  const [type, setType] = useState<'internal' | 'external'>('internal');
  const [name, setName] = useState('');
  const [memo, setMemo] = useState('');
  if (!props.open) return null;
  const ext = type === 'external';
  const canSubmit = name.trim() !== '';
  const submit = () => {
    if (!canSubmit) return;
    props.onSubmit(name.trim(), memo.trim(), ext);
    setName('');
    setMemo('');
    setType('internal');
  };
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/45"
      tabIndex={-1}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          props.onClose();
        } else if (e.key === 'Enter') {
          e.preventDefault();
          submit();
        }
      }}
    >
      <div className="rounded-[14px] border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-7 w-[440px] max-w-[92vw] shadow-xl">
        <h3 className="font-semibold mb-3">添加 agent</h3>
        {/* 分段控件：内部 / 外部 */}
        <div className="flex rounded-xl bg-neutral-100 dark:bg-neutral-800 p-1 mb-4">
          {(
            [
              ['internal', '内部 Agent'],
              ['external', '外部 Agent'],
            ] as const
          ).map(([k, label]) => (
            <button
              key={k}
              type="button"
              onClick={() => setType(k)}
              className={`flex-1 rounded-lg py-1.5 text-sm transition-colors ${
                type === k
                  ? `bg-white dark:bg-neutral-900 font-semibold shadow-sm ${
                      k === 'external'
                        ? 'text-indigo-700 dark:text-indigo-400'
                        : 'text-emerald-700 dark:text-emerald-400'
                    }`
                  : 'text-neutral-500'
              }`}
            >
              {label}
            </button>
          ))}
        </div>
        <p className="text-[13px] text-neutral-500 mb-3.5">
          {ext
            ? '为新外部 agent 指定名称与备注，生成 API Key 前需要授权。API Key 仅展示一次。'
            : '为新 agent 指定名称，生成注册码前需要授权。'}
        </p>
        <Input
          autoFocus
          placeholder="agent 名称"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        {ext && (
          <Input
            placeholder="备注（memo，可选）"
            className="mt-3"
            value={memo}
            onChange={(e) => setMemo(e.target.value)}
          />
        )}
        <div className="flex justify-end gap-2.5 mt-4.5">
          <Button variant="outline" onClick={props.onClose}>
            取消
          </Button>
          <Button disabled={!canSubmit} onClick={submit}>
            {ext ? '生成 API Key' : '获取注册码'}
          </Button>
        </div>
      </div>
    </div>
  );
}

/* ===== 弹窗：短授权 OTP ===== */
function ShortAuthModal(props: {
  open: boolean;
  onVerify: (otp: string) => void;
  onClose: () => void;
}) {
  const [otp, setOtp] = useState('');
  if (!props.open) return null;
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/45"
      tabIndex={-1}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          props.onClose();
        } else if (e.key === 'Enter') {
          e.preventDefault();
          props.onVerify(otp.trim());
          setOtp('');
        }
      }}
    >
      <div className="rounded-[14px] border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-7 w-[440px] max-w-[92vw] shadow-xl">
        <h3 className="font-semibold">需要授权</h3>
        <p className="text-[13px] text-neutral-500">该操作属于敏感操作，请输入 OTP</p>
        <Input
          autoFocus
          maxLength={6}
          inputMode="numeric"
          className="font-mono text-xl text-center tracking-[8px] my-3.5"
          value={otp}
          onChange={(e) => setOtp(e.target.value)}
        />
        <div className="flex justify-end gap-2.5">
          <Button variant="outline" onClick={props.onClose}>
            取消
          </Button>
          <Button
            onClick={() => {
              props.onVerify(otp.trim());
              setOtp('');
            }}
          >
            验证
          </Button>
        </div>
      </div>
    </div>
  );
}

/* ===== 弹窗：注册码展示 ===== */
function RegCodeModal(props: {
  open: boolean;
  code: string;
  left: number;
  onCopy: () => void;
  onClose: () => void;
}) {
  if (!props.open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/45">
      <div className="rounded-[14px] border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-7 w-[440px] max-w-[92vw] shadow-xl">
        <h3 className="font-semibold mb-3">注册码</h3>
        <p className="text-[13px] text-neutral-500">
          发给 agent 使用者，整串粘贴即可完成注册（有效期 5 分钟）
        </p>
        <div className="font-mono text-xl tracking-wide rounded-[10px] border border-dashed border-blue-500 bg-neutral-100 dark:bg-neutral-800 px-3.5 py-3.5 text-center break-all my-3.5">
          {props.code}
        </div>
        <div className="flex justify-between items-center">
          <span className="font-mono text-amber-600">{fmt(props.left)}</span>
          <div className="flex gap-2.5">
            <Button variant="outline" onClick={props.onCopy}>
              复制
            </Button>
            <Button onClick={props.onClose}>完成</Button>
          </div>
        </div>
        <div className="mt-3.5 rounded-[10px] border border-amber-300 bg-amber-50 dark:bg-amber-900/30 dark:border-amber-700 px-4 py-3 text-[13px] text-amber-700 dark:text-amber-400">
          关闭本窗口后注册码不再展示（未消费的码到期自动作废）
        </div>
      </div>
    </div>
  );
}

/* ===== 弹窗：外部 agent API Key 展示（仅展示一次） ===== */
function ApiKeyModal(props: {
  open: boolean;
  apikey: string;
  mode: 'create' | 'rekey';
  onCopy: () => void;
  onClose: () => void;
}) {
  if (!props.open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/45">
      <div className="rounded-[14px] border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 p-7 w-[440px] max-w-[92vw] shadow-xl">
        <h3 className="font-semibold mb-3">
          {props.mode === 'create' ? '外部 Agent API Key' : '新的 API Key'}
        </h3>
        <p className="text-[13px] text-neutral-500">
          请立即复制并妥善保存，外部 agent 使用该 Key 以 Bearer 方式接入聊天室
        </p>
        <div className="font-mono text-base tracking-wide rounded-[10px] border border-dashed border-indigo-500 bg-neutral-100 dark:bg-neutral-800 px-3.5 py-3.5 text-center break-all my-3.5">
          {props.apikey}
        </div>
        <div className="flex justify-end gap-2.5">
          <Button variant="outline" onClick={props.onCopy}>
            复制
          </Button>
          <Button onClick={props.onClose}>完成</Button>
        </div>
        <div className="mt-3.5 rounded-[10px] border border-amber-300 bg-amber-50 dark:bg-amber-900/30 dark:border-amber-700 px-4 py-3 text-[13px] text-amber-700 dark:text-amber-400">
          关闭本窗口后 API Key 不再展示（服务端只保存其哈希）；如遗失请重置密钥
        </div>
      </div>
    </div>
  );
}

/* ===== 根组件 ===== */
export default function AdminPage() {
  const { confirm } = useConfirm();
  const [view, setView] = useState<'boot' | 'login' | 'otp' | 'main'>('boot');
  const [agents, setAgents] = useState<AdminAgent[]>([]);
  const [shortLeft, setShortLeft] = useState(0);
  const [addOpen, setAddOpen] = useState(false);
  const [shortOpen, setShortOpen] = useState(false);
  const [codeOpen, setCodeOpen] = useState(false);
  const [otpError, setOtpError] = useState('');
  const [code, setCode] = useState('');
  const [codeLeft, setCodeLeft] = useState(5 * 60);
  // 外部 agent API Key 展示（仅展示一次）：null 表示弹窗关闭
  const [apiKeyInfo, setApiKeyInfo] = useState<{
    apikey: string;
    mode: 'create' | 'rekey';
  } | null>(null);
  const pendingAction = useRef<(() => void) | null>(null);
  const addNameRef = useRef('');
  // 拉取 agent 列表（长授权）
  const fetchAgents = useCallback(async () => {
    try {
      const b = await adminApi.agents();
      if (isOk(b)) {
        const d = b.data as { agents?: AdminAgent[] } | undefined;
        setAgents(d?.agents ?? []);
      } else if (b.code === 401) {
        // 长授权过期，踢回登录视图
        setView('login');
      } else {
        showToast(b.help || b.mesg || '拉取 agent 列表失败', 'error');
      }
    } catch {
      showToast('拉取 agent 列表失败', 'error');
    }
  }, []);

  // 启动探测：有效管理员 cookie 直接进入，否则显示登录页
  useEffect(() => {
    (async () => {
      try {
        const b = await adminApi.status();
        if (b.data?.authenticated) {
          setView('main');
          fetchAgents();
          return;
        }
      } catch {
        /* 探测失败按未登录处理 */
      }
      setView('login');
    })();
  }, [fetchAgents]);
  // agents 在线状态定时刷新
  useEffect(() => {
    if (view !== 'main') return;
    const t = setInterval(fetchAgents, 10000);
    return () => clearInterval(t);
  }, [view, fetchAgents]);

  // 授权倒计时（纯客户端）
  // 授权倒计时（纯客户端）
  useEffect(() => {
    if (view !== 'main') return;
    const t = setInterval(() => {
      setShortLeft((v) => Math.max(v - 1, 0));
    }, 1000);
    return () => clearInterval(t);
  }, [view]);

  // 注册码倒计时
  useEffect(() => {
    if (!codeOpen) return;
    const t = setInterval(() => {
      setCodeLeft((v) => {
        if (v <= 1) {
          setCodeOpen(false);
          showToast('注册码已过期作废');
          return 0;
        }
        return v - 1;
      });
    }, 1000);
    return () => clearInterval(t);
  }, [codeOpen]);

  const submitOtp = useCallback(
    async (token: string) => {
      try {
        const b = await adminApi.login(token);
        if (isOk(b)) {
          setOtpError('');
          setShortLeft(3 * 60);
          setView('main');
          fetchAgents();
        } else {
          setOtpError(b.mesg || b.help || 'OTP 校验失败');
        }
      } catch {
        setOtpError('网络错误，请重试');
      }
    },
    [fetchAgents],
  );
  // 注销后返回公开首页
  const logout = async () => {
    try {
      await adminApi.logout();
    } catch {
      /* 忽略 */
    }
    window.location.href = '/gw';
  };

  // 两级授权：短授权有效直接放行，否则弹短授权框
  const askShortThen = (action: () => void) => {
    if (shortLeft > 0) {
      action();
      return;
    }
    pendingAction.current = action;
    setShortOpen(true);
  };

  // 短授权：验 OTP，成功后 cookie 由服务端下发，本地仅维护倒计时展示
  const grantShort = async (otp: string) => {
    if (otp.length !== 6) {
      showToast('请输入 6 位 OTP', 'error');
      return;
    }
    try {
      const b = await adminApi.shortauth(otp);
      if (isOk(b)) {
        setShortLeft(3 * 60);
        setShortOpen(false);
        const act = pendingAction.current;
        pendingAction.current = null;
        act?.();
      } else {
        showToast(b.mesg || b.help || 'OTP 校验失败', 'error');
      }
    } catch {
      showToast('网络错误，请重试', 'error');
    }
  };

  // 签发注册码：短授权后调用，倒计时按服务器返回的过期时间起算
  const openRegCode = async () => {
    const name = addNameRef.current;
    try {
      const b = await adminApi.regcode(name);
      if (isOk(b)) {
        const d = b.data as { regcode?: string; expires?: number } | undefined;
        if (d?.regcode && d.expires) {
          setCode(d.regcode);
          setCodeLeft(Math.max(0, Math.round(d.expires - Date.now() / 1000)));
          setCodeOpen(true);
          fetchAgents();
          return;
        }
      }
      showToast(b.mesg || b.help || '签发注册码失败', 'error');
    } catch {
      showToast('网络错误，请重试', 'error');
    }
  };

  const delAgent = (name: string) => {
    const ext = agents.find((a) => a.name === name)?.external ?? false;
    askShortThen(async () => {
      const ok = await confirm({
        title: ext ? '删除外部 agent' : '删除 agent',
        message: ext
          ? `确认删除外部 agent「${name}」？其 API Key 将立即失效，使用该 Key 的接入方将无法继续访问聊天室。`
          : `确认删除 agent「${name}」？`,
        confirmText: '删除',
        destructive: true,
      });
      if (!ok) return;
      try {
        const b = await adminApi.delAgent(name);
        if (isOk(b)) {
          showToast('已删除', 'success');
          fetchAgents();
        } else {
          showToast(b.mesg || b.help || '删除失败', 'error');
        }
      } catch {
        showToast('网络错误，请重试', 'error');
      }
    });
  };

  // 重置外部 agent 密钥：短授权后调用，新 API Key 通过 ApiKeyModal 仅展示一次
  const rekeyAgent = (name: string) => {
    askShortThen(async () => {
      try {
        const b = await adminApi.rekeyExternalAgent(name);
        if (isOk(b)) {
          const d = b.data as { apikey?: string } | undefined;
          setApiKeyInfo({ apikey: d?.apikey ?? '', mode: 'rekey' });
          fetchAgents();
        } else {
          showToast(b.mesg || b.help || '重置密钥失败', 'error');
        }
      } catch {
        showToast('网络错误，请重试', 'error');
      }
    });
  };

  if (view === 'boot') return null;

  if (view === 'login')
    return (
      <LoginView
        onFilled={submitOtp}
        onOtpSetup={() => setView('otp')}
        error={otpError}
        onErrorClear={() => setOtpError('')}
      />
    );
  if (view === 'otp') return <OtpSetupView onBack={() => setView('login')} />;
  return (
    <>
      <MainView
        agents={agents}
        onLogout={logout}
        onAddAgent={() => setAddOpen(true)}
        onRegen={(name) => {
          addNameRef.current = name;
          askShortThen(openRegCode);
        }}
        onRekey={rekeyAgent}
        onDelAgent={delAgent}
        askShortThen={askShortThen}
      />
      <AddAgentModal
        open={addOpen}
        onClose={() => setAddOpen(false)}
        onSubmit={(name, memo, external) => {
          setAddOpen(false);
          if (external) {
            askShortThen(async () => {
              try {
                const b = await adminApi.createExternalAgent(name, memo);
                if (isOk(b)) {
                  const d = b.data as { apikey?: string } | undefined;
                  setApiKeyInfo({ apikey: d?.apikey ?? '', mode: 'create' });
                  fetchAgents();
                } else {
                  showToast(b.mesg || b.help || '创建外部 agent 失败', 'error');
                }
              } catch {
                showToast('网络错误，请重试', 'error');
              }
            });
            return;
          }
          addNameRef.current = name;
          askShortThen(openRegCode);
        }}
      />
      <ShortAuthModal open={shortOpen} onVerify={grantShort} onClose={() => setShortOpen(false)} />
      <RegCodeModal
        open={codeOpen}
        code={code}
        left={codeLeft}
        onCopy={() => {
          navigator.clipboard?.writeText(code);
          showToast('已复制', 'success');
        }}
        onClose={() => setCodeOpen(false)}
      />
      <ApiKeyModal
        open={!!apiKeyInfo}
        apikey={apiKeyInfo?.apikey ?? ''}
        mode={apiKeyInfo?.mode ?? 'create'}
        onCopy={() => {
          navigator.clipboard?.writeText(apiKeyInfo?.apikey ?? '');
          showToast('已复制', 'success');
        }}
        onClose={() => setApiKeyInfo(null)}
      />
    </>
  );
}

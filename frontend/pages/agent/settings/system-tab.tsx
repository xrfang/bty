import { useEffect, useRef, useState } from 'react';

import { Button } from '@/components/ui/button';
import { showToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import { useUpgradePoll } from '@/hooks/use-upgrade-poll';
import { type GwConnStatus, getGwConn, registerGateway } from '@/lib/api/status';
import {
  applyUpdate,
  checkUpdate,
  getUpdateState,
  type UpdateState,
  versionRank,
} from '@/lib/api/updates';

// ============ 升级信息（mock，待接后端） ============

// ============ 注册区块 ============

function RegisterSection() {
  const [status, setStatus] = useState<GwConnStatus | null>(null);
  const [dialogOpen, setDialogOpen] = useState(false);
  const [keyInput, setKeyInput] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEscape(() => setDialogOpen(false), dialogOpen);
  const keyRef = useRef<HTMLTextAreaElement | null>(null);

  // 弹窗打开时聚焦注册码输入框一次，避免每次渲染重复抢焦点
  useEffect(() => {
    if (dialogOpen) keyRef.current?.focus();
  }, [dialogOpen]);

  // 轮询连接状态：断连由 gateway 侧删注册等外部动作触发，只在挂载时读一次
  // 会一直显示过期状态，必须切 tab 重挂载才能刷新。
  useEffect(() => {
    const poll = () => {
      getGwConn()
        .then(setStatus)
        .catch(() => {});
    };
    poll();
    const timer = setInterval(poll, 5000);
    return () => clearInterval(timer);
  }, []);

  const registered = !!status?.gateway_url;

  const openDialog = () => {
    setKeyInput('');
    setError('');
    setDialogOpen(true);
  };

  const confirm = async () => {
    if (!keyInput.trim()) {
      setError('注册码不能为空');
      return;
    }
    setBusy(true);
    setError('');
    try {
      await registerGateway(keyInput.trim());
      setDialogOpen(false);
      setStatus(await getGwConn());
    } catch (e) {
      // api() 抛出的是普通 ApiError 对象（非 Error 实例），错误信息在 mesg 字段
      setError((e as { mesg?: string })?.mesg || String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900">
      <div className="px-5 py-4 border-b border-neutral-200 dark:border-neutral-800">
        <h2 className="text-sm font-medium">注册</h2>
      </div>
      {!registered ? (
        <div className="px-5 py-5 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <p className="text-sm">尚未注册</p>
            <p className="text-sm text-neutral-500 mt-1">
              注册后即可通过指定的gateway远程访问本agent
            </p>
          </div>
          <Button onClick={openDialog} className="self-start shrink-0 sm:self-auto">
            注册
          </Button>
        </div>
      ) : (
        <div className="px-5 py-5 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div className="min-w-0">
            <p className="text-sm flex items-center gap-2">
              <span
                className={`inline-block w-2 h-2 rounded-full ${
                  status?.connected ? 'bg-emerald-500' : 'bg-amber-500'
                }`}
              />
              已注册到{' '}
              <span className="font-medium font-mono break-all">{status?.gateway_url}</span>
            </p>
            <p className="text-sm text-neutral-500 mt-1">
              Agent：{status?.agent_name} ·{' '}
              {status?.connected
                ? '已连接'
                : status?.last_error
                  ? `连接失败：${status.last_error}`
                  : '连接中…'}
            </p>
          </div>
          <Button
            variant="outline"
            onClick={openDialog}
            className="self-start shrink-0 sm:self-auto"
          >
            更换注册码
          </Button>
        </div>
      )}

      {dialogOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center">
          <div className="absolute inset-0 bg-black/40" onClick={() => setDialogOpen(false)} />
          <div className="relative bg-white dark:bg-neutral-900 rounded-lg shadow-xl w-full max-w-md mx-4 border border-neutral-200 dark:border-neutral-800">
            <div className="px-5 py-4 border-b border-neutral-200 dark:border-neutral-800">
              <h3 className="text-sm font-medium">粘贴注册码</h3>
            </div>
            <div className="px-5 py-4">
              <p className="text-sm text-neutral-500 mb-3">
                注册码由 gateway 管理员生成，内含 gateway 地址，粘贴后确认完成注册。
              </p>
              <textarea
                rows={3}
                ref={keyRef}
                onChange={(e) => {
                  setKeyInput(e.target.value);
                  setError('');
                }}
                placeholder="粘贴注册码…"
                className="w-full font-mono text-sm px-3 py-2 rounded-md border border-neutral-300 dark:border-neutral-700 bg-transparent focus:outline-none focus:ring-2 focus:ring-emerald-600 resize-none"
              />
              {error && <p className="text-sm text-red-600 mt-2">{error}</p>}
            </div>
            <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-800 flex justify-end gap-2">
              <Button variant="outline" onClick={() => setDialogOpen(false)}>
                取消
              </Button>
              <Button onClick={confirm} disabled={busy}>
                {busy ? '注册中…' : '确认注册'}
              </Button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}

// ============ 升级区块 ============

function UpdateSection() {
  const [state, setState] = useState<UpdateState | null>(null);
  const [checking, setChecking] = useState(false);
  const [installing, setInstalling] = useState('');
  const [error, setError] = useState('');
  const [confirmVer, setConfirmVer] = useState('');
  const [restarting, setRestarting] = useState('');
  useEscape(() => setConfirmVer(''), !!confirmVer);
  // 库结构有变更时后端返回的迁移任务，此时新版本尚未安装、备份也未生成
  const [upgradeRequired, setUpgradeRequired] = useState<{
    taskId: string;
    version: string;
  } | null>(null);
  // 升级重启后轮询运行版本：达到目标版本即提示成功并跳首页；30 秒未变则提示失败
  const poll = useUpgradePoll(!!restarting, (self) => {
    showToast(`升级成功，已更新到 ${self}，备份与回退说明已生成`, 'success');
    window.location.href = '/chat';
  });
  useEffect(() => {
    if (poll.failed) showToast('升级可能未完成，请查看服务日志确认', 'error', 6000);
  }, [poll.failed]);
  // 挂载时读一次检查结果；后台每小时自动检查，此处只读
  useEffect(() => {
    getUpdateState()
      .then(setState)
      .catch(() => {});
  }, []);

  // 手工触发一次检查，完成后重新拉取状态
  const startCheck = async () => {
    setChecking(true);
    setError('');
    try {
      await checkUpdate();
      setState(await getUpdateState());
    } catch (e) {
      // api() 抛出的是普通 ApiError 对象（非 Error 实例），错误信息在 mesg 字段
      setError((e as { mesg?: string })?.mesg || String(e));
    } finally {
      setChecking(false);
    }
  };

  const startInstall = async (version: string) => {
    setInstalling(version);
    setError('');
    try {
      const r = await applyUpdate(version);
      if ('upgrade_required' in r) {
        // 库结构有变更：后端已生成迁移任务，此处不进入重启轮询
        setUpgradeRequired({
          taskId: r.task_id,
          version: r.pending_version,
        });
        return;
      }
      setRestarting(version);
    } catch (e) {
      setError((e as { mesg?: string })?.mesg || String(e));
    } finally {
      setInstalling('');
    }
  };

  const fmtSize = (size: number) => (size > 0 ? ` · ${(size / 1024 / 1024).toFixed(1)} MB` : '');

  // 后端异常时 versions 可能为 null，兜底为空数组避免整页崩溃
  const versions = state?.versions ?? [];

  return (
    <section className="rounded-xl border border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900">
      <div className="px-5 py-4 border-b border-neutral-200 dark:border-neutral-800 flex items-center justify-between">
        <h2 className="text-sm font-medium">软件更新</h2>
        <Button variant="outline" size="sm" onClick={startCheck} disabled={checking}>
          {checking ? '检查中…' : '检查'}
        </Button>
      </div>

      <div className="px-5 py-5">
        {restarting ? (
          <div className="flex flex-wrap items-center gap-3">
            {!poll.failed && (
              <span className="h-4 w-4 animate-spin rounded-full border-2 border-neutral-300 border-t-blue-600" />
            )}
            <p className="text-sm text-emerald-600 dark:text-emerald-400">
              {poll.failed
                ? `升级到 ${restarting} 可能未完成，请查看服务日志确认。`
                : `正在升级到 ${restarting}，请稍候…`}
            </p>
            {poll.failed && (
              <Button size="sm" variant="outline" onClick={poll.retry}>
                继续等待
              </Button>
            )}
          </div>
        ) : upgradeRequired ? (
          <div className="rounded-lg border border-amber-300 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/40 px-4 py-3">
            <p className="text-sm font-medium">数据库需先升级</p>
            <p className="text-sm text-neutral-600 dark:text-neutral-400 mt-1">
              {upgradeRequired.version}{' '}
              的数据结构与当前版本不一致，需先在对话页执行迁移任务。备份在升级安装并重启成功后生成，届时可在对话页查看备份与回退指导。
            </p>
            <Button
              size="sm"
              className="mt-3"
              onClick={() => {
                window.location.href = `/chat?upgrade=${encodeURIComponent(
                  upgradeRequired.taskId,
                )}&ver=${encodeURIComponent(upgradeRequired.version)}`;
              }}
            >
              前往对话页执行
            </Button>
          </div>
        ) : !state ? (
          <p className="text-sm text-neutral-500">尚未检查</p>
        ) : versions.length === 0 ? (
          <p className="text-sm text-neutral-500">没有可用版本</p>
        ) : (
          <div>
            {versions.map((v) => {
              const badge = (() => {
                const rank = versionRank(v.version);
                const selfRank = versionRank(state.self);
                if (rank === selfRank)
                  return {
                    text: '当前版本',
                    cls: 'bg-blue-100 dark:bg-blue-900 text-blue-700 dark:text-blue-300',
                  };
                if (rank > selfRank)
                  return {
                    text: '新版',
                    cls: 'bg-green-100 dark:bg-green-900 text-green-700 dark:text-green-300',
                  };
                return {
                  text: '旧版',
                  cls: 'bg-neutral-100 dark:bg-neutral-800 text-neutral-500 dark:text-neutral-400',
                };
              })();
              return (
                <div
                  key={v.version}
                  className="flex flex-col gap-3 py-2 sm:flex-row sm:items-center sm:justify-between"
                >
                  <p className="text-sm flex items-center gap-2 min-w-0">
                    <span className="font-mono font-medium">{v.version}</span>
                    <span className={`px-1.5 py-0.5 text-xs rounded ${badge.cls}`}>
                      {badge.text}
                    </span>
                    <span className="text-neutral-500">{fmtSize(v.size)}</span>
                  </p>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={installing !== ''}
                    onClick={() => setConfirmVer(v.version)}
                    className="self-start sm:self-auto"
                  >
                    {installing === v.version ? '下载并安装中…' : '安装'}
                  </Button>
                </div>
              );
            })}
            {error && <p className="text-sm text-red-600 mt-3">{error}</p>}
          </div>
        )}
      </div>
      {confirmVer && (
        <div className="fixed inset-0 z-50 flex items-center justify-center">
          <div className="absolute inset-0 bg-black/40" onClick={() => setConfirmVer('')} />
          <div className="relative bg-white dark:bg-neutral-900 rounded-lg shadow-xl w-full max-w-md mx-4 border border-neutral-200 dark:border-neutral-800">
            <div className="px-5 py-4 border-b border-neutral-200 dark:border-neutral-800">
              <h3 className="text-sm font-medium">确认安装 {confirmVer}</h3>
            </div>
            <div className="px-5 py-4">
              <p className="text-sm text-neutral-500">
                安装期间 agent 将短暂离线（约 30 秒），正在处理的任务会自动恢复。
              </p>
            </div>
            <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-800 flex justify-end gap-2">
              <Button variant="outline" onClick={() => setConfirmVer('')}>
                取消
              </Button>
              <Button
                onClick={() => {
                  const ver = confirmVer;
                  setConfirmVer('');
                  startInstall(ver);
                }}
              >
                执行
              </Button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}

// ============ 页面 ============

export function SystemTab() {
  return (
    <div className="max-w-3xl space-y-6">
      <RegisterSection />
      <UpdateSection />
    </div>
  );
}

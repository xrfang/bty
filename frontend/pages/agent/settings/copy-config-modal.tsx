import { useEffect, useRef, useState } from 'react';
import { EyeIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_H } from '@/components/ui/control';
import { Select } from '@/components/ui/select';
import { useToast } from '@/components/ui/toast';
import { useEscape } from '@/hooks/use-escape';
import { useModalFocus } from '@/hooks/use-modal-focus';
import { copyConfigFrom, listCopySources } from '@/lib/api';

interface CopyConfigModalProps {
  onImported: () => void;
  onClose: () => void;
}

// 从其他 agent 复制 vendor/model 配置：选源 → 确认 → 导入并回报统计
export function CopyConfigModal({ onImported, onClose }: CopyConfigModalProps) {
  const { showToast } = useToast();
  const { modalRef } = useModalFocus();
  const [sources, setSources] = useState<string[]>([]);
  const [loadingSources, setLoadingSources] = useState(true);
  const [selected, setSelected] = useState('');
  const [login, setLogin] = useState('');
  const [passwd, setPasswd] = useState('');
  const [importing, setImporting] = useState(false);
  const [showPasswd, setShowPasswd] = useState(false);
  const loginRef = useRef<HTMLInputElement>(null);
  const passwdRef = useRef<HTMLInputElement>(null);

  useEscape(onClose);

  useEffect(() => {
    let cancelled = false;
    listCopySources()
      .then((agents) => {
        if (cancelled) return;
        setSources(agents);
      })
      .catch((err: any) => {
        if (!cancelled) {
          showToast(err.mesg || '获取源 agent 列表失败', 'error');
          onClose();
        }
      })
      .finally(() => {
        if (!cancelled) setLoadingSources(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleImport = async () => {
    if (!selected) return;
    setImporting(true);
    try {
      const s = await copyConfigFrom(selected, login.trim(), passwd);
      showToast(
        `已从 ${selected} 导入：供应商 新增 ${s.vendors_inserted} / 更新 ${s.vendors_updated}，` +
          `模型 新增 ${s.models_inserted} / 更新 ${s.models_updated}` +
          (s.models_skipped > 0 ? `（跳过异常模型 ${s.models_skipped}）` : ''),
        'success',
      );
      onImported();
      onClose();
    } catch (err: any) {
      showToast(err.mesg || '复制配置失败', 'error');
    } finally {
      setImporting(false);
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 z-50 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        ref={modalRef}
        className="bg-white dark:bg-neutral-800 rounded-lg shadow-xl p-6 w-full max-w-md"
        onClick={(e) => e.stopPropagation()}
      >
        <h3 className="text-lg font-semibold mb-4">从其他 agent 复制配置</h3>
        {loadingSources ? (
          <p className="text-sm text-neutral-500 py-4 text-center">正在获取源 agent 列表…</p>
        ) : sources.length === 0 ? (
          <p className="text-sm text-neutral-500 py-4 text-center">
            当前没有其他在线 agent 可供复制
          </p>
        ) : (
          <div className="space-y-4">
            <div>
              <Select
                id="copy-source"
                value={selected}
                onChange={(e) => setSelected(e.target.value)}
                className={`w-full ${CONTROL_H} rounded-md border border-neutral-200 bg-transparent px-2! text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 dark:border-neutral-800 dark:bg-neutral-900 dark:focus-visible:ring-neutral-300`}
              >
                <option value="" disabled>
                  请选择来源 agent…
                </option>
                {sources.map((a) => (
                  <option key={a} value={a}>
                    {a}
                  </option>
                ))}
              </Select>
            </div>
            {selected && (
              <div className="space-y-2">
                <input
                  id="copy-source-login"
                  ref={loginRef}
                  type="text"
                  placeholder="来源 agent 用户名"
                  value={login}
                  onChange={(e) => setLogin(e.target.value)}
                  onKeyDown={(e) => {
                    // 回车跳到密码框并全选已有内容
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      const el = passwdRef.current;
                      if (el) {
                        el.focus();
                        el.select();
                      }
                    }
                  }}
                  className={`w-full ${CONTROL_H} rounded-md border border-neutral-200 bg-transparent px-2 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 dark:border-neutral-800 dark:bg-neutral-900 dark:focus-visible:ring-neutral-300`}
                />
                <div className="relative">
                  <input
                    id="copy-source-passwd"
                    ref={passwdRef}
                    type={showPasswd ? 'text' : 'password'}
                    placeholder="来源 agent 密码"
                    value={passwd}
                    onChange={(e) => setPasswd(e.target.value)}
                    onKeyDown={(e) => {
                      // 回车等同点击「开始复制」
                      if (e.key === 'Enter' && selected && login.trim() && passwd && !importing) {
                        e.preventDefault();
                        handleImport();
                      }
                    }}
                    className={`w-full ${CONTROL_H} rounded-md border border-neutral-200 bg-transparent px-2 pr-8 text-sm shadow-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-neutral-950 dark:border-neutral-800 dark:bg-neutral-900 dark:focus-visible:ring-neutral-300`}
                  />
                  <button
                    type="button"
                    onClick={() => setShowPasswd((v) => !v)}
                    aria-label={showPasswd ? '隐藏密码' : '显示密码'}
                    className="absolute right-2 top-1/2 -translate-y-1/2 text-neutral-500 hover:text-neutral-900 dark:hover:text-neutral-100"
                  >
                    <EyeIcon size={16} />
                  </button>
                </div>
              </div>
            )}
            <p className="text-sm text-neutral-500">
              复制该 agent 的全部供应商与模型，本机已存在同名项会被覆盖。
            </p>
          </div>
        )}
        <div className="flex justify-end gap-2 pt-4">
          <Button variant="outline" onClick={onClose} disabled={importing}>
            取消
          </Button>
          <Button
            onClick={handleImport}
            disabled={!selected || !login.trim() || !passwd || importing}
          >
            {importing ? '导入中…' : '开始复制'}
          </Button>
        </div>
      </div>
    </div>
  );
}

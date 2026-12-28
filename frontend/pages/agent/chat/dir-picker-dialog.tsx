import { useCallback, useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { FileTextIcon, FolderIcon, FolderPlusIcon, ServerIcon } from '@/components/icons';
import { Button } from '@/components/ui/button';
import { CONTROL_H } from '@/components/ui/control';
import { useEscape } from '@/hooks/use-escape';
import { useModalFocus } from '@/hooks/use-modal-focus';
import { addPath, joinSub, listPathEntries, type PathListEntry } from '@/lib/api';

interface DirPickerDialogProps {
  open: boolean;
  sid: string; // 当前 session id
  mode: 'browse' | 'view'; // browse=添加授权（仅目录）；view=查看抽屉（目录+文件）
  initialPid: number; // 0=根；>0=session_paths.id（仅 view 模式有意义）
  title?: string; // 自定义标题；不传时按 mode 默认
  zIndex?: number; // 遮罩层级，默认 50；被更高层级面板（如设置面板 z-[70]）复用时需传更大值
  onClose: () => void;
  // 两种 mode 回调不同：browse 传要加入抽屉的完整路径；view 传点击的文件名。
  // opts.create=true 表示 caller 应使用 create=true 调 addPath（picker 内"创建并加入"按钮触发）。
  onPick?: (path: string, opts?: { create?: boolean }) => void;
  onOpenFile?: (fileName: string) => void;
}

// 状态用 (pid, dir, root) 三元组；FS 全路径由服务端拼好后回传，前端只在 UI 展示。
// - pid > 0：抽屉条目浏览，root 与 dir 都被后端忽略（pid 锁死条目路径）
// - pid = 0：FS 浏览，root 是当前选定的"根"路径；undefined 时后端走推荐目录。
type Loc = { pid: number; dir: string; root?: string };

export function DirPickerDialog({
  open,
  sid,
  mode,
  initialPid,
  title: titleProp,
  zIndex = 50,
  onClose,
  onPick,
  onOpenFile,
}: DirPickerDialogProps) {
  const { modalRef } = useModalFocus();
  const [loc, setLoc] = useState<Loc>({ pid: initialPid, dir: '' });
  const [currentPath, setCurrentPath] = useState('');
  const [entries, setEntries] = useState<PathListEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [showHidden, setShowHidden] = useState(false);
  /** "新建子目录" 名称输入弹窗状态；null=关闭 */
  const [creating, setCreating] = useState<{
    name: string;
    submitting: boolean;
    error: string | null;
  } | null>(null);

  // 重置到初始锚点：open 时清空到 initialPid/空 dir 那一层（root 不传 → 后端走推荐目录）
  useEffect(() => {
    if (open) {
      setLoc({ pid: initialPid, dir: '' });
    }
  }, [open, initialPid]);

  // 拉指定 (pid, dir) 的内容
  const fetchAt = useCallback(
    async (p: Loc) => {
      setLoading(true);
      setError(null);
      try {
        const r = await listPathEntries(sid, p.pid, p.dir, showHidden, p.root);
        setCurrentPath(r.path);
        setEntries(r.entries);
        // 把后端回读的 root 写回 loc，让后续 drillInto 自动带上当前根。
        // 不写的话 loc.root 永远是 undefined（初始值），后端 dir!='' 时会 fallback 到 /，
        // 把基于推荐根的 dir 当作相对 / 拼，导致 /bty 这类不存在路径 → 400。
        // if 守门：root 没变就别 set，避免 useEffect 依赖 loc 触发无意义重拉。
        if (r.root !== p.root) {
          setLoc((l) => ({ ...l, root: r.root }));
        }
      } catch (err: any) {
        // 错误独立存放，不污染 entries/currentPath——主区域能区分错误/空/有内容
        // 不弹 toast：对话框本身就是遮罩内的焦点，错误区已经能看见；
        // 再 toast 反而被遮罩压住/截屏不到。
        setError(err?.mesg || '读取目录失败');
      } finally {
        setLoading(false);
      }
    },
    [sid, showHidden],
  );

  // loc 变化时重拉
  useEffect(() => {
    if (open) fetchAt(loc);
  }, [open, loc, showHidden, fetchAt]);
  // ESC 关闭 picker（=取消）：open 时启用；"新建子目录"弹窗打开时让位给其 ESC（只关子弹窗），避免一键同时关两层。
  useEscape(onClose, open && creating === null);
  // ESC 关闭"新建子目录"子弹窗（=取消）：creating 非空时启用，只关子弹窗不关 picker。
  // 用 useEscape（window 级监听）而非仅靠 input.onKeyDown，确保焦点不在输入框时也能响应。
  useEscape(
    () => {
      if (!creating?.submitting) setCreating(null);
    },
    open && creating !== null,
  );

  // 校验 basename：拒绝含 "/"、空、纯 "." 或 ".."。"newdir/sub" 这类应让用户分开两次创建。
  const validateBasename = (name: string): string | null => {
    const t = name.trim();
    if (!t) return '目录名不能为空';
    if (t.includes('/')) return '目录名不能包含 "/"（多级请逐级创建）';
    if (t === '.' || t === '..') return '目录名不能是 "." 或 ".."';
    return null;
  };

  // 在 currentPath 下创建新子目录。
  // Picker 自己调 addPath({create:true})：错误（如"目录已存在"）必须留住弹窗内显示，
  // 让用户改名字重新提交；不能乐观关闭 + 把错误甩给 caller 的 toast。
  // 成功后：调 onPick(target) 让 caller 走 reload + 清 selectedLoc。
  //   caller 的 addDirToSession 会二次 addPath——UNIQUE(session_id,path) 冲突时
  //   INSERT OR IGNORE 静默 no-op，无副作用，仅触发 reload + 清 selectedLoc 是预期收益。
  const handleCreateSubdir = async (name: string) => {
    const trimmed = name.trim();
    const vErr = validateBasename(trimmed);
    if (vErr) {
      setCreating((c) => (c ? { ...c, error: vErr } : c));
      return;
    }
    setCreating((c) => (c ? { ...c, submitting: true, error: null } : c));
    try {
      const target = joinSub(currentPath, trimmed);
      await addPath(sid, target, { create: true });
      // 成功：关弹窗 + 让 caller 后续做 reload + 清 selectedLoc
      // （不传 {create: true}，因为 caller 二次 addPath 是幂等的，不需要再走 create 分支）
      setCreating(null);
      if (onPick) onPick(target);
      onClose();
    } catch (err: any) {
      // 失败：留住弹窗、把服务端错误显示给用户（最常见："目录已存在：..."）
      setCreating((c) => (c ? { ...c, submitting: false, error: err?.mesg || '创建失败' } : c));
    }
  };

  if (!open) return null;

  const drillInto = (name: string) => {
    setLoc((l) => ({ pid: l.pid, dir: joinSub(l.dir, name), root: l.root }));
  };

  const handleEntryClick = (e: PathListEntry) => {
    if (e.kind === 'dir') {
      drillInto(e.name);
    } else if (mode === 'view' && onOpenFile) {
      // view 模式下文件可点开
      onOpenFile(e.name);
    }
  };

  const confirmPick = () => {
    if (mode !== 'browse' || !onPick) return;
    onPick(currentPath);
    onClose();
  };

  // 视图模式下面板标题固定；browse 模式下底部有"添加"按钮
  const isBrowse = mode === 'browse';
  const title = titleProp ?? (isBrowse ? '添加目录授权' : '查看目录内容');

  // breadcrumb：用 currentPath 拆段显示，根保留 "/"，其余前缀补 "/"
  // segments/atRoot 仍被下方"添加"按钮 disabled 判断 + 空态文案复用。
  const segments = currentPath ? currentPath.split('/').filter(Boolean) : [];
  const atRoot = segments.length === 0;

  return createPortal(
    <div
      className={`fixed inset-0 bg-black/40 flex items-center justify-center p-4`}
      style={{ zIndex }}
      onClick={onClose}
    >
      <div
        ref={modalRef}
        onClick={(e) => e.stopPropagation()}
        className="relative bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-700 rounded-2xl shadow-2xl w-full max-w-2xl max-h-[80vh] flex flex-col"
      >
        {/* 标题 + 模式提示 */}
        <div className="flex items-center justify-between px-5 py-3 border-b border-neutral-200 dark:border-neutral-700 flex-shrink-0">
          <h2 className="text-base font-semibold">{title}</h2>
          <Button variant="ghost" size="sm" onClick={onClose} aria-label="关闭">
            ×
          </Button>
        </div>

        {/* 路径面包屑：左 breadcrumb 占主，右"新建子目录"按钮右对齐；仅 browse 模式展示创建按钮 */}
        <div
          className="px-5 py-2 border-b border-neutral-200 dark:border-neutral-700 text-sm flex-shrink-0 flex items-center gap-2"
          title={currentPath}
        >
          <div className="flex-1 min-w-0">
            <Breadcrumb
              path={currentPath}
              onPickRoot={(r) => setLoc({ pid: 0, dir: '', root: r })}
            />
          </div>
          {isBrowse && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setCreating({ name: '', submitting: false, error: null })}
              title="在当前目录下新建子目录并加入抽屉"
              aria-label="新建子目录"
              className="flex-shrink-0"
            >
              <FolderPlusIcon size={16} />
            </Button>
          )}
        </div>

        {/* 当前目录内容 */}
        <div className="flex-1 overflow-y-auto py-1 min-h-0">
          {loading ? (
            <div className="px-5 py-8 text-center text-sm text-neutral-400">加载中…</div>
          ) : error ? (
            <div className="px-5 py-8 text-sm text-center text-red-600 dark:text-red-400">
              {error}
            </div>
          ) : entries.length === 0 ? (
            <div className="px-5 py-8 text-center text-sm text-neutral-400">
              {atRoot ? '当前不允许访问的根' : '无子目录（该目录下没有可进入的子目录）'}
            </div>
          ) : (
            entries.map((it) => {
              if (it.name === 'ERROR：文件数量超过256') {
                return (
                  <div key={it.name} className="px-5 py-2 text-sm text-red-600 dark:text-red-400">
                    {it.name}
                  </div>
                );
              }
              return (
                <div
                  key={it.name}
                  onClick={() => handleEntryClick(it)}
                  className="flex items-center gap-3 px-5 py-2 text-sm cursor-pointer hover:bg-neutral-50 dark:hover:bg-neutral-800"
                >
                  <span className="w-5 h-5 flex items-center justify-center text-neutral-500 flex-shrink-0">
                    {it.kind === 'dir' ? <FolderIcon size={18} /> : <FileTextIcon size={18} />}
                  </span>
                  <span className="truncate flex-1" title={joinSub(currentPath, it.name)}>
                    {it.name}
                  </span>
                </div>
              );
            })
          )}
        </div>

        {/* "新建子目录"名称输入弹窗：浮在 picker 中央的小框；creating 非空才显示 */}
        {creating && (
          <div
            className="absolute inset-0 z-10 bg-black/30 flex items-center justify-center rounded-2xl"
            onClick={() => !creating.submitting && setCreating(null)}
          >
            <div
              onClick={(e) => e.stopPropagation()}
              className="bg-white dark:bg-neutral-900 border border-neutral-200 dark:border-neutral-700 rounded-xl shadow-xl px-5 py-4 w-80"
            >
              <div className="text-sm font-medium mb-1">在当前目录下新建子目录</div>
              <div className="text-xs text-neutral-500 mb-3 truncate" title={currentPath}>
                {currentPath}
              </div>
              <input
                type="text"
                autoComplete="off"
                value={creating.name}
                onChange={(e) =>
                  setCreating({ name: e.target.value, submitting: false, error: null })
                }
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !creating.submitting) handleCreateSubdir(creating.name);
                  if (e.key === 'Escape' && !creating.submitting) setCreating(null);
                }}
                placeholder="目录名"
                disabled={creating.submitting}
                className={`w-full ${CONTROL_H} px-3 border border-neutral-300 dark:border-neutral-600 rounded text-sm bg-white dark:bg-neutral-800 focus:outline-none focus:ring-1 focus:ring-blue-500`}
              />
              {creating.error && (
                <div className="mt-2 text-xs text-red-600 dark:text-red-400">{creating.error}</div>
              )}
              <div className="mt-3 flex items-center justify-end gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() => setCreating(null)}
                  disabled={creating.submitting}
                >
                  取消
                </Button>
                <Button
                  size="sm"
                  onClick={() => handleCreateSubdir(creating.name)}
                  disabled={creating.submitting || !creating.name.trim()}
                >
                  {creating.submitting ? '创建中…' : '创建并加入'}
                </Button>
              </div>
            </div>
          </div>
        )}

        {/* 操作栏：browse 模式显示"添加"，view 模式不带底部按钮 */}
        {isBrowse && (
          <div className="px-5 py-3 border-t border-neutral-200 dark:border-neutral-700 flex items-center justify-between gap-3 flex-shrink-0">
            <label className="flex items-center gap-2 text-sm text-neutral-600 dark:text-neutral-400 cursor-pointer select-none">
              <input
                type="checkbox"
                checked={showHidden}
                onChange={(e) => setShowHidden(e.target.checked)}
                className="rounded border-neutral-300 dark:border-neutral-600"
              />
              <span>显示隐藏目录</span>
            </label>
            <div className="flex items-center gap-2 flex-shrink-0">
              <Button variant="ghost" onClick={onClose}>
                取消
              </Button>
              <Button onClick={confirmPick} disabled={atRoot}>
                添加
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>,
    document.body,
  );
}

/**
 * 路径面包屑：把 currentPath 拆段，每段渲染成可点击 button（最后一段不可点）。
 * 点击某段 → onPickRoot(累积路径)，把该路径作为新的 root。
 */
function Breadcrumb({ path, onPickRoot }: { path: string; onPickRoot: (root: string) => void }) {
  const segs = path ? path.split('/').filter(Boolean) : [];

  if (segs.length === 0) {
    return (
      <span
        className="font-mono truncate text-neutral-700 dark:text-neutral-200 flex-1"
        title={path || '/'}
      >
        /
      </span>
    );
  }
  return (
    <div className="font-mono truncate flex flex-wrap items-center gap-y-1 min-w-0" title={path}>
      {/* 根目录：用 ServerIcon（服务器图标）表示文件系统根。 */}
      <button
        type="button"
        onClick={() => onPickRoot('/')}
        className="inline-flex items-center justify-center text-neutral-600 dark:text-neutral-400 bg-neutral-100 hover:bg-neutral-200 dark:bg-neutral-800 dark:hover:bg-neutral-700 rounded px-1.5 py-1 flex-shrink-0 transition-colors"
        title="切换到根目录 /"
      >
        <ServerIcon size={18} />
      </button>
      {segs.map((seg, i) => {
        const isLast = i === segs.length - 1;
        const cumulative = `/${segs.slice(0, i + 1).join('/')}`;
        return (
          <span key={cumulative} className="flex items-center min-w-0">
            {/* 每段前面都跟 "/" 分隔符；mx-1.5 给两侧各 6px 空白 */}
            <span className="text-neutral-400 flex-shrink-0 select-none mx-1.5">/</span>
            {isLast ? (
              <span className="text-neutral-700 dark:text-neutral-200 truncate" title={cumulative}>
                {seg}
              </span>
            ) : (
              <button
                type="button"
                onClick={() => onPickRoot(cumulative)}
                className="text-neutral-600 dark:text-neutral-400 bg-neutral-100 hover:bg-neutral-200 dark:bg-neutral-800 dark:hover:bg-neutral-700 rounded px-1.5 py-1 truncate min-w-0 transition-colors"
                title={`切换到 ${cumulative}`}
              >
                {seg}
              </button>
            )}
          </span>
        );
      })}
    </div>
  );
}

import { useEffect, useRef, useState } from 'react';
import {
  ChevronLeftIcon,
  FileTextIcon,
  FolderAddIcon,
  FolderIcon,
  HistIcon,
  HomeIcon,
  type IconProps,
  LockIcon,
  LockOpenIcon,
  RefreshIcon,
  ThreeDotsIcon,
  TrashIcon,
  UploadsIcon,
  WorkdirIcon,
} from '@/components/icons';
import { Button } from '@/components/ui/button';
import { showToast } from '@/components/ui/toast';
import { useClickOutside } from '@/hooks/use-click-outside';
import { joinSub, listPathEntries, type PathListEntry } from '@/lib/api';
import { copyToClipboard } from '@/lib/clipboard';
import type { FileDir } from './types';

/** 文件名 git_status → 文字颜色 class。untracked → 橙色（视觉上与 red/green 平级但提示"未纳入管控"）。 */
function statusColorClass(s: PathListEntry['git_status']): string {
  if (s === 'unstaged') return 'text-red-600 dark:text-red-400';
  if (s === 'untracked') return 'text-orange-600 dark:text-orange-400';
  if (s === 'staged') return 'text-green-600 dark:text-green-400';
  return '';
}

/** 文件名 git_status → title 后缀标识。 */
function statusTitleSuffix(s: PathListEntry['git_status']): string {
  if (s === 'unstaged') return '未暂存修改';
  if (s === 'untracked') return '未跟踪';
  if (s === 'staged') return '已暂存修改';
  return '';
}

/** 把 Unix 秒时间戳格式化为相对时间（刚刚 / N 分钟前 / N 小时前 / N 天前）。无效输入返回空串。 */
function formatRelativeTime(ts?: number): string {
  if (ts === undefined || ts === null || !Number.isFinite(ts) || ts <= 0) return '';
  const diff = Math.max(0, Date.now() / 1000 - ts);
  if (diff < 60) return '刚刚';
  if (diff < 3600) return `${Math.floor(diff / 60)} 分钟前`;
  if (diff < 86400) return `${Math.floor(diff / 3600)} 小时前`;
  return `${Math.floor(diff / 86400)} 天前`;
}

/** 把字节数格式化为人类可读尺寸（B / KB / MB / GB，1024 进制）。undefined/0 输入返回空串。 */
function formatSize(n?: number): string {
  if (n === undefined || n === null || !Number.isFinite(n) || n <= 0) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

/** 把路径复制到剪贴板并 toast 通知。封装后避免每个调用点都重复写 try/await/toast。 */
async function copyPathWithToast(path: string) {
  const ok = await copyToClipboard(path);
  if (ok) {
    showToast('已复制文件路径', 'success');
  } else {
    showToast('复制失败，请手动复制', 'error');
  }
}

/** 共用的"复制路径"图标按钮样式：和原图标 span 视觉一致，但作为 button 可聚焦/可点击。 */
const ICON_BTN_CLASS =
  'w-6 h-6 flex items-center justify-center text-neutral-500 flex-shrink-0 rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 hover:text-neutral-700 dark:hover:text-neutral-200 cursor-pointer';

/** 顶级抽屉条目图标按钮样式：writable 为 true 时渲染为绿色。 */
function topDirIconClass(writable?: boolean): string {
  return `w-6 h-6 flex items-center justify-center ${writable ? 'text-green-600 dark:text-green-400' : 'text-neutral-500'} flex-shrink-0 rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 hover:text-neutral-700 dark:hover:text-neutral-200 cursor-pointer`;
}

/** role → 图标组件 */
function TopDirIcon({ role, ...rest }: { role: FileDir['role'] } & IconProps) {
  // 区分角色：home=用户HOME（房子） hist=会话历史（带文字气泡） proj=项目目录（workdir） uploads=上传目录（图片堆叠）。
  if (role === 'home') return <HomeIcon {...rest} />;
  if (role === 'hist') return <HistIcon {...rest} />;
  if (role === 'proj') return <WorkdirIcon {...rest} />;
  if (role === 'uploads') return <UploadsIcon {...rest} />;
  return <FolderIcon {...rest} />;
}

// 抽屉内部位置：(根抽屉条目 pid, 相对该根的子路径)
export type DrawerLoc = { pid: number; dir: string };

interface FileDrawerContentProps {
  sid: string;
  topDirs: FileDir[]; // 顶级抽屉条目
  loc: DrawerLoc | null; // null = 在顶级列表
  /**
   * 当前抽屉的错误信息（如远程未配置 503）。
   * 非空时抽屉区域显示错误卡片（带配置提示）替代空状态，并禁用"添加目录"按钮。
   */
  error?: string | null;
  /** 外部刷新信号（上传成功等）：递增时重新拉取当前目录列表 */
  refreshSignal?: number;
  onDrillIn: (loc: DrawerLoc) => void; // 进入子目录
  onGoUp: () => void; // 返回上级（dir=空 → 回顶级）
  onAddDir: () => void; // 打开 picker 添加
  onRemoveDir?: (pid: number) => void; // 删除顶级抽屉条目（按 pid 定位，重复路径不再删错目标）
  /** 设为项目目录（「…」菜单触发；后端原子换绑 is_home） */
  onSetHome?: (path: string) => void;
  /** 切换顶级条目的写权限（locked/被上级覆盖的条目不会触发） */
  onToggleWritable?: (pid: number, next: boolean) => void;
  /** 正在切换写权限的 pid（按钮防重入） */
  pendingWritablePid?: number | null;
  /**
   * 文件项点击 → 打开 file tab。
   * gitStatus 用于决定 file tab 内的默认 view：
   *   - 'staged' / 'unstaged' → 默认进对应 diff 视图
   *   - 其他（含 undefined / 'untracked'） → 默认 preview
   */
  onOpenFile?: (pid: number, relpath: string, gitStatus: PathListEntry['git_status']) => void;
}

export function FileDrawerContent({
  sid,
  topDirs,
  loc,
  error,
  onDrillIn,
  onGoUp,
  onAddDir,
  onRemoveDir,
  onSetHome,
  onToggleWritable,
  pendingWritablePid,
  onOpenFile,
  refreshSignal = 0,
}: FileDrawerContentProps) {
  // ── 顶级列表 vs 进入子目录 ──
  // loc=null 显示顶级；否则显示 loc.pid 对应条目内、loc.dir 路径下
  const currentTop = loc ? topDirs.find((d) => d.pid === loc.pid) : null;

  // loc.pid 在 topDirs 不存在 → 视为顶级（防御性 fallback）
  const atRoot = loc === null || currentTop === undefined;

  const displayPath = atRoot
    ? ''
    : loc!.dir
      ? joinSub(currentTop!.path, loc!.dir)
      : currentTop!.path;
  const canGoUp = !atRoot;
  // ── 进入子目录时拉 entries ──
  const [entries, setEntries] = useState<PathListEntry[]>([]);
  const [loading, setLoading] = useState(false);
  const [entriesError, setEntriesError] = useState<string | null>(null);
  // 与 picker 一致：是否把 . 开头的隐含文件/目录也列出来。默认隐藏。
  const [showHidden, setShowHidden] = useState(false);
  // 手动刷新计数：递增时强制 useEffect 重跑一次（在 loc/showHidden 不变的情况下）
  const [refreshTick, setRefreshTick] = useState(0);
  // 排序模式：name=目录在前文件在后按名称（后端默认序）；time=目录文件混排按 mtime 降序。
  // 个人偏好持久化到 localStorage，非法值回退 name。
  const [sortMode, setSortMode] = useState<'name' | 'time'>(() => {
    const saved = localStorage.getItem('fileDrawer.sortMode');
    return saved === 'time' ? 'time' : 'name';
  });
  useEffect(() => {
    localStorage.setItem('fileDrawer.sortMode', sortMode);
  }, [sortMode]);
  const reqIdRef = useRef(0);
  // 「…」菜单：当前打开的顶级条目 pid（null=全部关闭）；点击外部自动关闭
  const menuRootRef = useRef<HTMLDivElement>(null);
  const [menuPid, setMenuPid] = useState<number | null>(null);
  useClickOutside(menuRootRef, () => setMenuPid(null), menuPid !== null);

  useEffect(() => {
    if (atRoot) {
      setEntries([]);
      setEntriesError(null);
      setLoading(false);
      return;
    }
    const reqId = ++reqIdRef.current;
    setLoading(true);
    setEntriesError(null);
    listPathEntries(sid, loc!.pid, loc!.dir, showHidden)
      .then((r) => {
        if (reqId !== reqIdRef.current) return; // 过期请求，丢弃
        setEntries(r.entries);
        setLoading(false);
      })
      .catch((err: any) => {
        if (reqId !== reqIdRef.current) return;
        setEntriesError(err?.mesg || '读取目录失败');
        setLoading(false);
      });
  }, [sid, loc?.pid, loc?.dir, atRoot, showHidden, refreshTick, refreshSignal]);

  const handleGoUp = () => {
    if (!canGoUp) return;
    onGoUp();
  };

  const handleDrillIn = (name: string) => {
    if (!loc) return;
    onDrillIn({ pid: loc.pid, dir: joinSub(loc.dir, name) });
  };

  // 手动刷新当前目录列表：保持 loc/showHidden 不变，仅触发重新拉取
  const handleRefresh = () => {
    if (atRoot || loading) return;
    setRefreshTick((n) => n + 1);
  };

  // error 状态：禁用"添加目录"按钮（无法添加）
  const hasError = !!error;

  // 展示用条目列表：time 模式下混排按 mtime 降序；name 模式直接用后端序。
  // 「ERROR：文件数量超过256」特殊条目不参与排序，始终显示在最后。
  const ERROR_MARKER = 'ERROR：文件数量超过256';
  const sortedEntries =
    sortMode === 'time'
      ? [
          ...entries
            .filter((e) => e.name !== ERROR_MARKER)
            .sort((a, b) => (b.mtime ?? 0) - (a.mtime ?? 0)),
          ...entries.filter((e) => e.name === ERROR_MARKER),
        ]
      : entries;

  // ── 渲染 ──
  return (
    <>
      {/* title 区 */}
      <div className="h-12 flex items-center gap-2 px-3 border-b border-neutral-200 dark:border-neutral-700 flex-shrink-0">
        <Button
          variant="ghost"
          size="sm"
          onClick={handleGoUp}
          disabled={!canGoUp}
          title={canGoUp ? '上级' : '已在最顶层'}
          aria-label="上级"
          className="flex-shrink-0 bg-neutral-100 hover:bg-neutral-200 dark:bg-neutral-800 dark:hover:bg-neutral-700"
        >
          <ChevronLeftIcon size={16} />
        </Button>
        <span
          className={
            atRoot
              ? 'text-sm font-medium text-neutral-700 dark:text-neutral-200 truncate flex-1'
              : 'text-sm text-neutral-600 dark:text-neutral-300 truncate font-mono flex-1'
          }
          title={atRoot ? '文件夹授权' : displayPath}
        >
          {atRoot ? '文件夹授权' : displayPath}
        </span>
        {/* 错误状态下禁用"添加目录"按钮（用户无法修复后端配置，仅提示） */}
        <Button
          variant="ghost"
          size="sm"
          onClick={onAddDir}
          disabled={hasError}
          title={hasError ? '文件抽屉不可用，无法添加' : '添加目录授权'}
          aria-label="添加目录授权"
          className="flex-shrink-0 disabled:opacity-40 disabled:cursor-not-allowed"
        >
          <FolderAddIcon size={20} />
        </Button>
      </div>
      {/* 内容区 */}
      <div ref={menuRootRef} className="flex-1 overflow-y-auto py-1">
        {atRoot && hasError ? (
          <div className="px-4 py-8 text-sm text-red-600 dark:text-red-400">{error}</div>
        ) : atRoot ? (
          topDirs.length === 0 ? (
            <div className="px-4 py-8 text-sm text-neutral-400">尚未授权任何目录</div>
          ) : (
            topDirs.map((dir) => (
              <div
                key={dir.pid}
                className="group flex items-center gap-3 px-4 py-3 hover:bg-neutral-50 dark:hover:bg-neutral-800 text-base cursor-pointer"
                onClick={() => onDrillIn({ pid: dir.pid, dir: '' })}
              >
                {/* 图标：独立 button，点击复制整路径；stopPropagation 阻止冒泡触发整行 drillIn */}
                <button
                  type="button"
                  className={topDirIconClass(dir.effectiveWritable ?? dir.writable)}
                  title={`复制路径：${dir.role === 'home' ? '/root' : dir.path}`}
                  aria-label={`复制路径 ${dir.role === 'home' ? '/root' : dir.path}`}
                  onClick={(e) => {
                    e.stopPropagation();
                    copyPathWithToast(dir.role === 'home' ? '/root' : dir.path);
                  }}
                >
                  <TopDirIcon role={dir.role} size={22} />
                </button>
                <span
                  className="truncate flex-1"
                  title={
                    dir.role === 'hist' ? '会话历史' : dir.role === 'home' ? '/root' : dir.path
                  }
                >
                  {dir.role === 'hist'
                    ? '会话历史'
                    : dir.role === 'home'
                      ? '/root'
                      : dir.role === 'uploads'
                        ? '上传文件'
                        : dir.label}
                </span>
                {/* 被上级目录决定实际权限时给出可见提示（写权限开关在「…」菜单里） */}
                {dir.effectiveWritable !== undefined && dir.effectiveWritable !== dir.writable && (
                  <span
                    className="text-xs text-amber-600 dark:text-amber-400 flex-shrink-0 select-none"
                    title={`自身设定为${dir.writable ? '可写' : '仅可读'}，已被上级目录覆盖；需调整上级目录`}
                  >
                    继承{dir.effectiveWritable ? '可写' : '只读'}
                  </span>
                )}
                {/* 「…」菜单仅普通授权目录（非项目目录）提供：设为项目目录 / 写权限开关 / 删除 */}
                {dir.role === '' && (
                  <div className="relative flex-shrink-0">
                    <button
                      type="button"
                      onClick={(e) => {
                        e.stopPropagation();
                        setMenuPid(menuPid === dir.pid ? null : dir.pid);
                      }}
                      className="w-7 h-7 rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 flex items-center justify-center text-neutral-500 opacity-0 group-hover:opacity-100 focus:opacity-100 cursor-pointer"
                      aria-label="更多操作"
                      title="更多操作"
                    >
                      <ThreeDotsIcon size={15} />
                    </button>
                    {menuPid === dir.pid && (
                      <div className="absolute right-0 top-full mt-1 bg-white dark:bg-neutral-800 border border-neutral-200 dark:border-neutral-700 rounded-lg shadow-lg py-1 z-20 min-w-[140px]">
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            onSetHome?.(dir.path);
                            setMenuPid(null);
                          }}
                          className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2"
                        >
                          <WorkdirIcon size={14} />
                          <span>设为项目目录</span>
                        </button>
                        <button
                          type="button"
                          onClick={(e) => {
                            e.stopPropagation();
                            onToggleWritable?.(dir.pid, !dir.writable);
                            setMenuPid(null);
                          }}
                          disabled={pendingWritablePid === dir.pid}
                          className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-neutral-700 dark:text-neutral-200 flex items-center gap-2 disabled:opacity-40 disabled:cursor-not-allowed"
                        >
                          {dir.writable ? <LockIcon size={14} /> : <LockOpenIcon size={14} />}
                          <span>{dir.writable ? '设为只读' : '设为可写'}</span>
                        </button>
                        {onRemoveDir && (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              onRemoveDir(dir.pid);
                              setMenuPid(null);
                            }}
                            className="w-full text-left px-4 py-2 text-sm hover:bg-neutral-100 dark:hover:bg-neutral-700 text-red-600 dark:text-red-400 flex items-center gap-2"
                          >
                            <TrashIcon size={14} />
                            <span>删除</span>
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                )}
              </div>
            ))
          )
        ) : loading ? (
          <div className="px-4 py-8 text-sm text-neutral-400">加载中…</div>
        ) : entriesError ? (
          <div className="px-4 py-8 text-sm text-red-500 dark:text-red-400">
            读取失败：{entriesError}
          </div>
        ) : entries.length === 0 ? (
          <div className="px-4 py-8 text-sm text-neutral-400">该目录下没有内容</div>
        ) : (
          sortedEntries.map((entry) => {
            // 目录条目溢出标记：后端在条目数超过 256 时返回的特殊 entry
            if (entry.name === ERROR_MARKER) {
              return (
                <div key={entry.name} className="px-4 py-2 text-sm text-red-600 dark:text-red-400">
                  {entry.name}
                </div>
              );
            }
            const entryFullPath = joinSub(displayPath, entry.name);
            return (
              <div
                key={entry.name}
                className="group flex items-center gap-3 px-4 py-2.5 hover:bg-neutral-50 dark:hover:bg-neutral-800 text-base"
              >
                {(() => {
                  if (entry.kind === 'dir') {
                    return (
                      <>
                        {/* 左：复制路径按钮（独立 button，stopPropagation 阻止冒泡到下面的 drillIn） */}
                        <button
                          type="button"
                          className={ICON_BTN_CLASS}
                          title={`复制路径：${entryFullPath}`}
                          aria-label={`复制路径 ${entryFullPath}`}
                          onClick={(e) => {
                            e.stopPropagation();
                            copyPathWithToast(entryFullPath);
                          }}
                        >
                          <FolderIcon size={22} />
                        </button>
                        {/* 右：原 drillIn 行为 */}
                        <button
                          type="button"
                          onClick={() => handleDrillIn(entry.name)}
                          className="flex items-center gap-3 flex-1 min-w-0 text-left cursor-pointer"
                          title={entryFullPath}
                        >
                          <span
                            className={
                              entry.git_status
                                ? `truncate ${statusColorClass(entry.git_status)}`
                                : 'truncate'
                            }
                          >
                            {entry.name}
                          </span>
                        </button>
                      </>
                    );
                  }
                  // file 行：左侧文件名点击 → 预览；右侧 diff 按钮 → diff 视图
                  const relpath = joinSub(loc!.dir, entry.name);
                  return (
                    <>
                      {/* 左：复制路径按钮 */}
                      <button
                        type="button"
                        className={ICON_BTN_CLASS}
                        title={`复制路径：${entryFullPath}`}
                        aria-label={`复制路径 ${entryFullPath}`}
                        onClick={(e) => {
                          e.stopPropagation();
                          copyPathWithToast(entryFullPath);
                        }}
                      >
                        <FileTextIcon size={22} />
                      </button>
                      {/* 中：原 openFile 行为 */}
                      <button
                        type="button"
                        onClick={() => onOpenFile?.(loc!.pid, relpath, entry.git_status)}
                        className="flex items-center gap-3 flex-1 min-w-0 text-left cursor-pointer"
                        title={entryFullPath}
                      >
                        <span
                          className={
                            entry.git_status
                              ? `truncate ${statusColorClass(entry.git_status)}`
                              : 'truncate'
                          }
                          title={
                            entry.git_status
                              ? `${entryFullPath} (${statusTitleSuffix(entry.git_status)})`
                              : entryFullPath
                          }
                        >
                          {entry.name}
                        </span>
                      </button>
                      {/* 右：文件 size；时间排序模式下显示相对时间 */}
                      <span
                        className="flex-shrink-0 text-xs font-mono tabular-nums text-neutral-500 dark:text-neutral-400 select-none"
                        title={
                          sortMode === 'time'
                            ? entry.mtime
                              ? new Date(entry.mtime * 1000).toLocaleString()
                              : undefined
                            : entry.size !== undefined
                              ? `${entry.size} bytes`
                              : undefined
                        }
                      >
                        {sortMode === 'time'
                          ? formatRelativeTime(entry.mtime)
                          : formatSize(entry.size)}
                      </span>
                    </>
                  );
                })()}
              </div>
            );
          })
        )}
      </div>
      {/* 底部操作栏：与 picker 一致的"显示隐藏文件"勾选 + 手动刷新按钮。仅浏览子目录时启用（顶级无隐含概念，且 topDirs 由 prop 注入不在此处刷新）。 */}
      {!atRoot && (
        <div className="px-4 py-2 border-t border-neutral-200 dark:border-neutral-700 flex-shrink-0 flex items-center justify-between">
          <label
            className="flex items-center gap-2 text-sm text-neutral-600 dark:text-neutral-400 cursor-pointer select-none"
            title="是否显示以 . 开头的隐藏文件/目录"
          >
            <input
              type="checkbox"
              checked={showHidden}
              onChange={(e) => setShowHidden(e.target.checked)}
              className="rounded border-neutral-300 dark:border-neutral-600"
              aria-label="显示隐藏文件"
            />
            <span className="relative -top-px">显示隐藏文件</span>
          </label>
          {/* 右侧操作组：排序切换 + 手动刷新，靠右排列 */}
          <div className="flex items-center gap-1 flex-shrink-0">
            <button
              type="button"
              onClick={() => setSortMode(sortMode === 'name' ? 'time' : 'name')}
              title={
                sortMode === 'name'
                  ? '当前按名称排序（目录在前），点击切换为按时间排序（最新在上）'
                  : '当前按时间排序（最新在上），点击切换为按名称排序（目录在前）'
              }
              aria-label={`切换排序方式，当前${sortMode === 'name' ? '按名称' : '按时间'}`}
              className="h-7 px-2 flex items-center gap-1 text-xs rounded text-neutral-500 hover:bg-neutral-200 dark:hover:bg-neutral-700 hover:text-neutral-700 dark:hover:text-neutral-200 flex-shrink-0"
            >
              {sortMode === 'name' ? (
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                  <rect x="4" y="4" width="6" height="4" rx="1.5" fill="currentColor" />
                  <rect x="4" y="10" width="11" height="4" rx="1.5" fill="currentColor" />
                  <rect x="4" y="16" width="16" height="4" rx="1.5" fill="currentColor" />
                </svg>
              ) : (
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
                  <rect x="4" y="4" width="16" height="4" rx="1.5" fill="currentColor" />
                  <rect x="4" y="10" width="11" height="4" rx="1.5" fill="currentColor" />
                  <rect x="4" y="16" width="6" height="4" rx="1.5" fill="currentColor" />
                </svg>
              )}
              <span>{sortMode === 'name' ? '名称' : '时间'}</span>
            </button>
            {/* 手动刷新：复用 useEffect 的请求链路，保持 loc/showHidden 不变，仅触发重新拉取。
              loading 时禁用避免重复点击；reqIdRef 仍负责过期请求丢弃。 */}
            <button
              type="button"
              onClick={handleRefresh}
              disabled={loading}
              title="刷新列表"
              aria-label="刷新列表"
              className="w-7 h-7 flex items-center justify-center text-neutral-500 rounded hover:bg-neutral-200 dark:hover:bg-neutral-700 hover:text-neutral-700 dark:hover:text-neutral-200 disabled:opacity-50 disabled:cursor-not-allowed disabled:hover:bg-transparent flex-shrink-0"
            >
              <RefreshIcon size={14} />
            </button>
          </div>
        </div>
      )}
    </>
  );
}

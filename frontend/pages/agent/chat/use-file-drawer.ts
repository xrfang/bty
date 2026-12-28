// useFileDrawer 封装文件抽屉 + 目录选择器的状态与操作。
//
// 从 component.tsx 抽出的状态域：
//   - drawerOpen / drawerWidth / isDrawerResizing
//   - selectedLoc / sessionFiles / drawerTopDirs
//   - sessionErrors / drawerError：每个 sid 一条错误信息（远程未配 503 等），独立于 sessionFiles
//   - pickerOpen / pickerMode / pickerInitialPid
//   - loadSessionPaths / handleAddDir / handlePickDir / handleRemoveDir / handleToggleWritable
//   - handleDrillIn / handleGoUp
import { useCallback, useEffect, useRef, useState } from 'react';
import { showToast } from '@/components/ui/toast';
import { addPath, deletePath, dirnameSub, listPaths, setPathWritable } from '@/lib/api';
import {
  DRAWER_DEFAULT_WIDTH,
  DRAWER_MAX_WIDTH,
  DRAWER_MIN_WIDTH,
  DRAWER_WIDTH_KEY,
} from '@/lib/layout';
import type { DrawerLoc } from './file-drawer';
import type { FileDir } from './types';

interface UseFileDrawerOpts {
  /** 当前 session id（用于 loadSessionPaths 等需要 sid 的操作） */
  currentSessionId: string | null;
  /** 当前 session 的 fallback 目录（来自 session.files.dirs，新 session 为空） */
  fallbackDirs?: FileDir[];
  /** toast 错误（如删除失败） */
  onError?: (message: string) => void;
}

interface UseFileDrawerResult {
  drawerOpen: boolean;
  drawerWidth: number;
  isDrawerResizing: boolean;
  selectedLoc: DrawerLoc | null;
  setSelectedLoc: (loc: DrawerLoc | null) => void;
  sessionFiles: Record<string, FileDir[]>;
  drawerTopDirs: FileDir[];
  /**
   * 当前 sid 的抽屉错误信息（如后端错误）。
   * 非空时抽屉区域显示错误 UI 替代空状态。无错误 = null。
   */
  drawerError: string | null;
  drawerSid: string;
  pickerOpen: boolean;
  setPickerOpen: (open: boolean) => void;
  pickerMode: 'browse' | 'view';
  setPickerMode: (mode: 'browse' | 'view') => void;
  pickerInitialPid: number;
  setPickerInitialPid: (pid: number) => void;
  /** 外部事件（上传成功等）触发抽屉目录列表刷新的信号计数，供 FileDrawerContent 监听 */
  refreshSignal: number;
  /** 递增 refreshSignal，通知抽屉重新拉取当前目录列表 */
  bumpRefresh: () => void;
  loadSessionPaths: (sid: string) => Promise<void>;
  startDrawerResize: (e: React.MouseEvent) => void;
  setDrawerOpen: (open: boolean) => void;
  toggleDrawer: () => void;
  handleAddDir: () => void;
  handlePickDir: (picked: string) => Promise<void>;
  /** 给指定 sid 加目录（用于"先建 session 再加目录"流程） */
  addDirToSession: (sid: string, picked: string) => Promise<void>;
  handleRemoveDir: (pid: number) => Promise<void>;
  /** 切换某一授权目录的写权限（以服务端返回为准重拉抽屉） */
  handleToggleWritable: (pid: number, next: boolean) => Promise<void>;
  /** 正在切换写权限的 pid（用于按钮防重入） */
  pendingWritablePid: number | null;
  handleDrillIn: (loc: DrawerLoc) => void;
  handleGoUp: () => void;
}

export function useFileDrawer(opts: UseFileDrawerOpts): UseFileDrawerResult {
  const { currentSessionId, fallbackDirs, onError } = opts;

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerWidth, setDrawerWidth] = useState(() => {
    const saved = localStorage.getItem(DRAWER_WIDTH_KEY);
    return saved ? parseInt(saved, 10) : DRAWER_DEFAULT_WIDTH;
  });
  /** 递增信号：外部事件（上传成功）触发抽屉刷新当前目录 */
  const [refreshSignal, setRefreshSignal] = useState(0);
  const [isDrawerResizing, setIsDrawerResizing] = useState(false);
  const [selectedLoc, setSelectedLoc] = useState<DrawerLoc | null>(null);
  const [sessionFiles, setSessionFiles] = useState<Record<string, FileDir[]>>({});
  /** 按 sid 记录最后一次 loadSessionPaths 的错误信息；空串 = 无错误 */
  const [sessionErrors, setSessionErrors] = useState<Record<string, string>>({});

  const [pickerOpen, setPickerOpen] = useState(false);
  const [pickerMode, setPickerMode] = useState<'browse' | 'view'>('browse');
  const [pickerInitialPid, setPickerInitialPid] = useState(0);

  // 抽屉宽度持久化
  useEffect(() => {
    localStorage.setItem(DRAWER_WIDTH_KEY, drawerWidth.toString());
  }, [drawerWidth]);

  const drawerTopDirs: FileDir[] = currentSessionId ? (sessionFiles[currentSessionId] ?? []) : [];
  // 当前 sid 的错误信息：无 key / 空串 → null（正常显示抽屉）
  const drawerError: string | null = currentSessionId
    ? sessionErrors[currentSessionId] || null
    : null;

  const drawerSid = currentSessionId ?? '';

  const startDrawerResize = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setIsDrawerResizing(true);
  }, []);

  useEffect(() => {
    if (!isDrawerResizing) return;
    const mm = (e: MouseEvent) =>
      setDrawerWidth(
        Math.min(DRAWER_MAX_WIDTH, Math.max(DRAWER_MIN_WIDTH, window.innerWidth - e.clientX)),
      );
    const mu = () => setIsDrawerResizing(false);
    document.addEventListener('mousemove', mm);
    document.addEventListener('mouseup', mu);
    return () => {
      document.removeEventListener('mousemove', mm);
      document.removeEventListener('mouseup', mu);
    };
  }, [isDrawerResizing]);

  const bumpRefresh = useCallback(() => setRefreshSignal((n) => n + 1), []);

  const loadSessionPaths = useCallback((sid: string): Promise<void> => {
    return listPaths(sid)
      .then((data) => {
        const rows = data.entries;
        const dirs: FileDir[] = rows.map((r) => ({
          pid: r.id,
          path: r.path,
          label: r.path === '/' ? '/' : r.path.split('/').filter(Boolean).pop() || r.path,
          source: 'authorized',
          role: (r.role as FileDir['role']) || '',
          writable: r.writable ?? false,
          effectiveWritable: r.effective_writable ?? false,
          locked: r.locked ?? false,
          entries: [],
        }));
        setSessionFiles((m) => ({ ...m, [sid]: dirs }));
        // 加载成功：清掉该 sid 的错误
        setSessionErrors((m) => ({ ...m, [sid]: '' }));
      })
      .catch((err: any) => {
        // 加载失败：把错误信息存到 sessionErrors，抽屉区域会渲染错误 UI
        const mesg = err?.mesg || err?.message || '加载抽屉失败';
        setSessionErrors((m) => ({ ...m, [sid]: mesg }));
      });
  }, []);

  const handleAddDir = useCallback(() => {
    if (!currentSessionId) return;
    setPickerMode('browse');
    setPickerInitialPid(0);
    setPickerOpen(true);
  }, [currentSessionId]);

  /**
   * 给指定 sid 加目录。两种调用方：
   *  - handlePickDir（已有 session 时）
   *  - 编程入口 handlePickDirForCode：先建 session 拿到 sid，再调 addDirToSession，
   *    此时 sid 由调用方传入，不依赖 currentSessionId（state 还没传播到本 hook）。
   *
   * 成功后：从后端权威数据 reload 抽屉（不再手工 push，避免本地 state 与 DB 漂移），
   * 并清掉抽屉的"深入子目录"状态，让用户立即看到最新授权列表。
   */
  const addDirToSession = useCallback(
    async (sid: string, picked: string, opts?: { create?: boolean }) => {
      try {
        await addPath(sid, picked, opts);
        // Reload 权威数据（代替手工 push；保证 role 字段、后端规范化等都最新）
        await loadSessionPaths(sid);
        // 添加完成后回到抽屉根目录层，让用户看到所有授权条目
        // （不论之前 selectedLoc 是不是在同一 pid 子目录，都统一回到根）
        setSelectedLoc(null);
        showToast('已添加目录', 'success');
      } catch (err: any) {
        // 错误统一走 onError（调用方注册为 showToast），此处不再直接弹，避免双 toast
        onError?.(err?.mesg || '添加失败');
      }
    },
    [loadSessionPaths, onError],
  );

  const handlePickDir = useCallback(
    async (picked: string, opts?: { create?: boolean }) => {
      if (!currentSessionId) return;
      await addDirToSession(currentSessionId, picked, opts);
    },
    [currentSessionId, addDirToSession],
  );

  const handleRemoveDir = useCallback(
    async (pid: number) => {
      if (!currentSessionId) return;
      const sid = currentSessionId;
      const dirs = sessionFiles[sid] ?? fallbackDirs ?? [];
      try {
        await deletePath(sid, pid);
        setSessionFiles((m) => ({
          ...m,
          [sid]: (m[sid] ?? dirs).filter((d) => d.pid !== pid),
        }));
        if (selectedLoc && selectedLoc.pid === pid) {
          setSelectedLoc(null);
        }
        showToast('已移除目录', 'info');
      } catch (err: any) {
        // 错误统一走 onError（调用方注册为 showToast），此处不再直接弹，避免双 toast
        onError?.(err?.mesg || '删除失败');
      }
    },
    [currentSessionId, sessionFiles, fallbackDirs, selectedLoc, onError],
  );

  /** 写权限切换防重入：同一时刻只允许一个请求，避免重复点击与重拉乱序 */
  const pendingWritableRef = useRef<number | null>(null);
  const [pendingWritablePid, setPendingWritablePid] = useState<number | null>(null);

  /**
   * 切换某条授权目录的写权限。成功后从后端重拉，信任服务端归一化/拒绝结果，
   * 不在本地改 state；失败沿用 onError toast。
   */
  const handleToggleWritable = useCallback(
    async (pid: number, next: boolean) => {
      if (!currentSessionId || pendingWritableRef.current !== null) return;
      const sid = currentSessionId;
      pendingWritableRef.current = pid;
      setPendingWritablePid(pid);
      try {
        await setPathWritable(sid, pid, next);
        await loadSessionPaths(sid);
      } catch (err: any) {
        onError?.(err?.mesg || err?.message || '修改写权限失败');
      } finally {
        pendingWritableRef.current = null;
        setPendingWritablePid(null);
      }
    },
    [currentSessionId, loadSessionPaths, onError],
  );

  const handleDrillIn = useCallback((loc: DrawerLoc) => setSelectedLoc(loc), []);
  const handleGoUp = useCallback(() => {
    setSelectedLoc((cur) => {
      if (!cur) return cur;
      if (cur.dir === '') return null;
      return { pid: cur.pid, dir: dirnameSub(cur.dir) };
    });
  }, []);

  const toggleDrawer = useCallback(() => setDrawerOpen((o) => !o), []);

  return {
    drawerOpen,
    drawerWidth,
    refreshSignal,
    bumpRefresh,
    isDrawerResizing,
    selectedLoc,
    setSelectedLoc,
    sessionFiles,
    drawerTopDirs,
    drawerError,
    drawerSid,
    /** 给指定 sid 加目录（用于"先建 session 再加目录"流程） */
    addDirToSession,
    pickerOpen,
    setPickerOpen,
    pickerMode,
    setPickerMode,
    pickerInitialPid,
    setPickerInitialPid,
    loadSessionPaths,
    startDrawerResize,
    setDrawerOpen,
    toggleDrawer,
    handleAddDir,
    handlePickDir,
    handleRemoveDir,
    handleToggleWritable,
    pendingWritablePid,
    handleDrillIn,
    handleGoUp,
  };
}

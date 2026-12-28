// useSidebarResize 封装侧栏宽度 + 移动端检测 + 侧栏 ref。
//
// 从 component.tsx 抽出的状态域：
//   - sidebarOpen / sidebarWidth / isResizing / isMobile / sidebarRef
//   - startResize（拖拽手柄）
import { useCallback, useEffect, useRef, useState } from 'react';
import {
  DEFAULT_WIDTH,
  MAX_WIDTH,
  MIN_WIDTH,
  MOBILE_BREAKPOINT,
  SIDEBAR_WIDTH_KEY,
  TABLET_BREAKPOINT,
} from '@/lib/layout';

interface UseSidebarResizeResult {
  sidebarOpen: boolean;
  setSidebarOpen: (open: boolean) => void;
  toggleSidebar: () => void;
  sidebarWidth: number;
  isResizing: boolean;
  isMobile: boolean;
  sidebarRef: React.RefObject<HTMLDivElement | null>;
  startResize: (e: React.MouseEvent) => void;
}

export function useSidebarResize(): UseSidebarResizeResult {
  const [sidebarOpen, setSidebarOpen] = useState(() => {
    if (typeof window === 'undefined') return false;
    return window.innerWidth >= TABLET_BREAKPOINT;
  });
  const [sidebarWidth, setSidebarWidth] = useState(() => {
    const saved = localStorage.getItem(SIDEBAR_WIDTH_KEY);
    return saved ? parseInt(saved, 10) : DEFAULT_WIDTH;
  });
  const [isResizing, setIsResizing] = useState(false);
  const [isMobile, setIsMobile] = useState(false);
  const sidebarRef = useRef<HTMLDivElement | null>(null);

  // 宽度持久化
  useEffect(() => {
    localStorage.setItem(SIDEBAR_WIDTH_KEY, sidebarWidth.toString());
  }, [sidebarWidth]);

  // 移动端断点检测
  useEffect(() => {
    const checkMobile = () => setIsMobile(window.innerWidth < MOBILE_BREAKPOINT);
    checkMobile();
    window.addEventListener('resize', checkMobile);
    return () => window.removeEventListener('resize', checkMobile);
  }, []);

  const startResize = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setIsResizing(true);
  }, []);

  useEffect(() => {
    if (!isResizing) return;
    const mm = (e: MouseEvent) =>
      setSidebarWidth(Math.min(MAX_WIDTH, Math.max(MIN_WIDTH, e.clientX)));
    const mu = () => setIsResizing(false);
    document.addEventListener('mousemove', mm);
    document.addEventListener('mouseup', mu);
    return () => {
      document.removeEventListener('mousemove', mm);
      document.removeEventListener('mouseup', mu);
    };
  }, [isResizing]);

  // 移动端：点击 chat-area 关闭侧栏（用 capture 阶段监听 mousedown，
  // 但具体委托给 useClickOutside 调用方处理；这里只暴露 toggle/set）
  const toggleSidebar = useCallback(() => setSidebarOpen((o) => !o), []);

  return {
    sidebarOpen,
    setSidebarOpen,
    toggleSidebar,
    sidebarWidth,
    isResizing,
    isMobile,
    sidebarRef,
    startResize,
  };
}

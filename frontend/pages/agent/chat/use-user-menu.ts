// useUserMenu 封装用户菜单 + 当前用户信息 + LLM 状态 + 工作目录。
//
// 从 component.tsx 抽出的状态域：
//   - userMenuOpen / openMenuId / userMenuRef
//   - user / llmStatus
//   - handleLogout
import { useCallback, useRef, useState } from 'react';
import { useCurrentUser, useLlmStatus } from '@/hooks/api-queries';
import type { LlmStatus, User } from '@/lib/api';

interface UseUserMenuResult {
  userMenuOpen: boolean;
  setUserMenuOpen: (open: boolean) => void;
  openMenuId: string | null;
  setOpenMenuId: (id: string | null) => void;
  userMenuRef: React.RefObject<HTMLDivElement | null>;
  user: User | null;
  /** 后端 --workdir 数据根；空串表示 /api/user 未返回，sidebar 复制时回退 session.id */
  workDir: string;
  llmStatus: LlmStatus | null;
  handleLogout: () => Promise<void>;
}

export function useUserMenu(): UseUserMenuResult {
  const [userMenuOpen, setUserMenuOpen] = useState(false);
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);
  const userMenuRef = useRef<HTMLDivElement | null>(null);

  // 用户信息与 LLM 状态走 query 缓存（与其它页面共享）
  const { data: userInfo } = useCurrentUser();
  const user = userInfo?.user ?? null;
  const workDir = userInfo?.workDir ?? '';
  const { data: llmStatusData } = useLlmStatus();
  // 失败降级为未就绪（与原样板一致）
  const llmStatus: LlmStatus = llmStatusData ?? { status: 1 };

  const handleLogout = useCallback(async () => {
    await fetch('/api/logout');
    // 登出只影响 agent 侧（删本 agent 的 device 行 + 清 device cookie），
    // gateway 侧登录态独立，不受影响。登出后统一回登录页。
    window.location.href = '/login';
  }, []);
  return {
    userMenuOpen,
    setUserMenuOpen,
    openMenuId,
    setOpenMenuId,
    userMenuRef,
    user,
    workDir,
    llmStatus,
    handleLogout,
  };
}

// TanStack Query 基础设施：全局唯一 QueryClient + Provider 包装。
// 服务端状态（HTTP 拉取 + WS 推送回写）统一走这里的缓存。
import { QueryClient, QueryClientProvider, useQueryClient } from '@tanstack/react-query';
import type { ReactNode } from 'react';

// 全局默认：查询数据视为新鲜 15s（避免同 key 重复挂载时重复请求）；
// 失败不自动重试（原样板均为静默 catch，行为保持一致）。
export function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        retry: false,
        refetchOnWindowFocus: false,
      },
    },
  });
}

export const queryClient = createQueryClient();

export function QueryProvider({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

// 便捷导出：组件内拿 queryClient 做回写/失效
export { useQueryClient };

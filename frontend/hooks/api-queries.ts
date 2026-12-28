// 共享服务端状态的 query hooks：HTTP 拉取 + 缓存共享。
// WS 推送的数据（sessions 列表）在 chat 页通过 queryClient.setQueryData 回写同一缓存。
import { useQuery } from '@tanstack/react-query';
import { get, listModels, listVendors, type Model, type User, type Vendor } from '@/lib/api';
import {
  type GwConnStatus,
  getGwConn,
  getLlmStatus,
  getMode,
  type LlmStatus,
  type RunMode,
} from '@/lib/api/status';
import type { ModelOption } from '@/pages/agent/chat/types';

// 当前用户 + 工作目录（/api/user）
export function useCurrentUser() {
  return useQuery({
    queryKey: ['user'],
    queryFn: () => get<{ user: User; work_dir?: string; users?: User[] }>('/api/user'),
    select: (res) => ({
      user: (res.data?.user ?? null) as User | null,
      workDir: res.data?.work_dir ?? '',
      users: res.data?.users,
    }),
  });
}

// LLM 就绪状态；失败时降级为未就绪（与原样板一致）
export function useLlmStatus() {
  return useQuery({
    queryKey: ['llm-status'],
    queryFn: getLlmStatus,
    // 状态可能随时变化，不设长新鲜期
    staleTime: 0,
  });
}

// 运行模式（HITL / AUTO）
export function useChatMode() {
  return useQuery({
    queryKey: ['mode'],
    queryFn: getMode,
  });
}

// Gateway 连接状态：5s 轮询（原 setInterval 样板等价迁移）
export function useGwConn() {
  return useQuery({
    queryKey: ['gwconn'],
    queryFn: getGwConn,
    refetchInterval: 5000,
    staleTime: 0,
  });
}

// active 模型全集：vendors + models + 用户白名单 → ModelOption[]
// 供 chat 页解析会话模型与 MessageArea 模型菜单；settings 模型选择页单独拉全量。
export function useActiveModels() {
  return useQuery({
    queryKey: ['active-models'],
    queryFn: async (): Promise<ModelOption[]> => {
      const [vendors, models, userRes] = await Promise.all([
        listVendors() as Promise<Vendor[]>,
        listModels() as Promise<Model[]>,
        get<{ user: User }>('/api/user'),
      ]);
      const vendorMap = new Map<string, Vendor>();
      vendors.forEach((v) => {
        vendorMap.set(v.id, v);
      });
      // 当前用户的可用模型限制：空 = 不限制
      let allowed: number[] | null = null;
      try {
        const arr = JSON.parse(userRes.data.user?.models || '[]');
        if (Array.isArray(arr) && arr.length)
          allowed = arr.map(Number).filter((n) => Number.isFinite(n));
      } catch {
        /* 非法 JSON 视为不限制 */
      }
      return models
        .filter(
          (m: Model) =>
            m.is_active === '1' &&
            vendorMap.get(m.vendor_id)?.is_active === '1' &&
            // 白名单只约束全局模型；个人模型不受 users.models 限制（与后端使用视图一致）
            (!allowed || Number(m.owner_uid ?? 0) !== 0 || allowed.includes(Number(m.id))),
        )
        .map(
          (m: Model): ModelOption => ({
            vendor: vendorMap.get(m.vendor_id)!.name,
            // 供应商 id 一并带出：lastModel 里可能存的是 id 而非展示名（历史遗留写法），
            // 模型匹配需要靠它把两种写法归一到同一供应商。
            vendor_id: m.vendor_id,
            charge_by: vendorMap.get(m.vendor_id)!.charge_by,
            name: m.name,
            image: m.image,
            thinking: m.thinking,
            context_size: m.context_size,
            // 归属继承自 vendor：owner_uid=0 为全局配置
            owner: Number(m.owner_uid ?? 0) === 0 ? 'global' : 'personal',
          }),
        )
        .sort((a, b) => {
          const vc = a.vendor.localeCompare(b.vendor);
          return vc !== 0 ? vc : a.name.localeCompare(b.name);
        });
    },
    staleTime: 60_000,
  });
}

// gwconn 初始占位（轮询首帧前 UI 不闪）
export const GW_CONN_PLACEHOLDER: GwConnStatus = {
  connected: false,
  gateway_url: '',
  since: 0,
  last_error: '',
};

export type { GwConnStatus, LlmStatus, RunMode };

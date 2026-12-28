import { get, post } from './core';

// ============ 系统状态自检（bty prepare） ============

/** 单个自检步骤的状态；与后端 prepStatus 一一对应。 */
export type PrepStatus = 'ok' | 'missing' | 'blocked' | 'degraded' | 'skipped';

/** 单个自检步骤的结果。 */
export interface PrepItem {
  /** 步骤标识（用于 POST fix 指定修复哪一项）。 */
  key: string;
  status: PrepStatus;
  /** 人读说明。 */
  detail: string;
  /** 未通过时给出的修复提示（全部通过时后端省略）。 */
  fix_hint?: string;
  /** 是否支持界面上「修复」按钮一键修复。 */
  fixable: boolean;
}

/** 自检报告（与 `bty prepare --json` 同结构）。 */
export interface PrepReport {
  items: PrepItem[];
  summary: {
    total: number;
    ok: number;
    needs_action: number;
  };
}

/**
 * 查询系统状态自检报告。
 *
 * 后端在 serve 进程内缓存探测结果，默认读缓存不重新探测；
 * refresh=true 时强制重探（浏览器冒烟可能要几秒）。
 */
export async function getHealth(refresh = false): Promise<PrepReport> {
  const path = refresh ? '/api/system/health?refresh=1' : '/api/system/health';
  return get<PrepReport>(path).then((r) => r.data);
}

/**
 * 执行指定步骤的修复，返回刷新后的完整报告。
 *
 * 需 admin 权限。浏览器相关修复可能要数分钟，调用方不要设短超时。
 */
export async function fixHealth(key: string): Promise<PrepReport> {
  return post<PrepReport>('/api/system/health/fix', { key }).then((r) => r.data);
}

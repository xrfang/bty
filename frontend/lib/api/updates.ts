import { get, post } from './core';

/** 清单中单个可用版本的信息 */
export interface UpdVersion {
  version: string;
  sha256: string;
  size: number;
}

export interface UpdateState {
  /** 本架构可用版本（降序，最多3条） */
  versions: UpdVersion[];
  /** 上次检查的 unix 时间戳；0 表示尚未检查过 */
  checked_at: number;
  /** 当前运行版本 */
  self: string;
  /** 最近一次升级的备份目录；空表示暂无 */
  backup_dir: string;
  /** 备份目录中的回退说明文档（rollback.md）路径 */
  rollback_doc: string;
  /** 备份目录的修改时间（unix 秒）；0 表示暂无备份 */
  backup_at: number;
}

// 解析版本号为可比较的序数值，与后端 internal.VersionRank 语义一致。
// 新格式三段 semver "MAJOR.MINOR.PATCH"（忽略 +hash）；兼容旧格式 "V<num>.<hash>"。
export function versionRank(v: string): number {
  if (v.startsWith('V')) {
    const m = /^V(\d+)\./.exec(v);
    return m ? parseInt(m[1], 10) : 0;
  }
  const core = v.split('+')[0];
  const parts = core.split('.');
  if (parts.length !== 3) return 0;
  const nums = parts.map((p) => (/^\d+$/.test(p) ? parseInt(p, 10) : NaN));
  if (nums.some((n) => Number.isNaN(n))) return 0;
  return nums[0] * 1000000 + nums[1] * 1000 + nums[2];
}

/** 查询 agent 升级检查状态（后台每小时自动检查，此处只读结果）。 */
export async function getUpdateState(): Promise<UpdateState> {
  return get<UpdateState>('/api/updates').then((r) => r.data);
}

/** 立即发起一次升级检查（手工触发）。 */
export async function checkUpdate(): Promise<void> {
  await post('/api/updates/check', {});
}

/** 无需迁移数据库：已替换二进制并进入重启。 */
export interface ApplyRestarting {
  restarting: true;
  version: string;
}

/** 库结构有变更：未安装二进制，已建备份目录并生成迁移任务。 */
export interface ApplyUpgradeRequired {
  upgrade_required: true;
  task_id: string;
  pending_version: string;
  /** 升级备份目录（绝对路径） */
  backup_dir: string;
}

export type ApplyResult = ApplyRestarting | ApplyUpgradeRequired;

/**
 * 执行升级：后端下载制品、sha256 校验、原子替换后延迟重启服务。
 * 返回 restarting 时服务会在约 1 秒后重启，前端应提示短暂中断；
 * 返回 upgrade_required 时尚未安装，须先执行返回的迁移任务。
 */
export async function applyUpdate(version: string): Promise<ApplyResult> {
  return post<ApplyResult>(`/api/updates/apply?version=${encodeURIComponent(version)}`, {}).then(
    (r) => r.data,
  );
}

import { get, post } from './core';

// ============ 推荐软件套餐（可选增强软件） ============

/** 单个推荐条目；id 即系统包名。 */
export interface RecItem {
  id: string;
  name: string;
  /** 面向非技术用户的一句话说明。 */
  desc: string;
  /** 套餐里默认勾上的推荐项。 */
  recommended: boolean;
  /** 当前系统已安装（已装的不进安装命令）。 */
  installed: boolean;
}

/** 一个套餐分组。 */
export interface RecGroup {
  key: string;
  name: string;
  desc: string;
  items: RecItem[];
}

/** 当前系统指纹（生成安装命令时后端据此挑选包管理器）。 */
export interface RecSystem {
  distro_id: string;
  distro_id_like: string;
  distro_version: string;
  pretty_name: string;
  manager: string;
  python_path: string;
  python_prefix: string;
  python_version: string;
  has_pip: boolean;
}

/** GET /api/system/recommend 响应。 */
export interface RecommendResp {
  system: RecSystem;
  groups: RecGroup[];
}

/** POST /api/system/install-command 请求。 */
export interface InstallCmdReq {
  items: string[];
  /** 当前会话使用的供应商名（可选；缺省由后端按默认序列挑模型）。 */
  vendor?: string;
  model?: string;
}

/** POST /api/system/install-command 响应；error 非空表示已降级，按 manual 提示手动安装。 */
export interface InstallCmdResp {
  command: string;
  items: string[];
  manual: string[];
  cached: boolean;
  model: string;
  error: string;
}

/** 查询推荐套餐目录与当前系统指纹。 */
export async function fetchRecommend(): Promise<RecommendResp> {
  return get<RecommendResp>('/api/system/recommend').then((r) => r.data);
}

/** 按勾选条目生成一条整合式系统包安装命令。 */
export async function postInstallCmd(body: InstallCmdReq): Promise<InstallCmdResp> {
  return post<InstallCmdResp>('/api/system/install-command', body).then((r) => r.data);
}

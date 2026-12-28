import type { HapResponse } from './core';
import { del, get, post } from './core';
// ============ 用户相关 API ============
export interface User {
  id: string;
  login: string;
  name: string;
  admin: string;
  /** 可用模型 id 的 JSON 数组（如 "[1,3]"）；空串 = 不限制 */
  models: string;
  created: number;
  updated: number;
}

// file-local：仅 getUser 内部使用。调用方读 res.data.user 字段，无需显式引用。
interface UserResponse {
  user: User;
  /** 后端 --workdir 指定的全局数据根（绝对路径）。前端用此拼出 session 目录的完整路径。 */
  work_dir?: string;
  users?: User[];
}

/**
 * 获取用户信息（无参数返回当前用户，admin 附加用户列表）
 */
export async function getUser(): Promise<HapResponse<UserResponse>> {
  return get<UserResponse>('/api/user');
}

/**
 * 创建用户
 */
export async function createUser(data: {
  login: string;
  name?: string;
  passwd: string;
  admin?: string;
}): Promise<HapResponse<{ user: User }>> {
  return post('/api/user', data);
}

/**
 * 更新用户
 */
export async function updateUser(
  id: string,
  data: { name?: string; passwd?: string; oldpass?: string; admin?: string; models?: string },
): Promise<HapResponse<{ user?: User; password?: string }>> {
  return post(`/api/user/${id}`, data);
}

/**
 * 删除用户
 */
export async function deleteUser(id: string): Promise<HapResponse<void>> {
  return del(`/api/user/${id}`);
}

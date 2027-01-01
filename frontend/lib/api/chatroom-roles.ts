// 聊天室角色配置 API（serve /api/chatroom-roles）。
// 字段镜像后端 serve/aux_chatroom_roles.go 的 chatRoleItem / chatRoleInput。
import type { ReasoningKey } from '../reasoning-labels';
import { del, get, post } from './core';

/** 角色：对应聊天室里的一个参与者，Agent 在后台以该身份收发消息。 */
export interface ChatRole {
  id: string;
  nickname: string;
  description: string;
  // 模型：必须显式指定（没有“默认模型”这回事）。
  model: { vendor: string; name: string } | null;
  temperature: number;
  reasoning: ReasoningKey;
  prompt: string;
  owner: string;
  mine: boolean;
  enabled: boolean;
}

/** 新建/编辑表单字段（模型拆成 vendor/name 两个平铺字段）。 */
export interface ChatRoleInput {
  nickname: string;
  description: string;
  model_vendor: string;
  model_name: string;
  temperature: number;
  reasoning: string;
  prompt: string;
}

/** 列出当前用户可见的角色（管理员看全部，非管理员只看自己的）。 */
export async function listChatRoles(): Promise<ChatRole[]> {
  return get<{ roles: ChatRole[] }>('/api/chatroom-roles').then((r) => r.data?.roles ?? []);
}

/** 新建角色，返回创建后的完整角色（含真实 id 与 owner/mine）。 */
export async function createChatRole(input: ChatRoleInput): Promise<ChatRole> {
  return post<{ role: ChatRole }>('/api/chatroom-roles', input).then((r) => r.data.role);
}

/** 更新角色内容（仅创建者本人）。 */
export async function updateChatRole(id: string, input: ChatRoleInput): Promise<ChatRole> {
  return post<{ role: ChatRole }>(
    `/api/chatroom-roles/${encodeURIComponent(id)}/update`,
    input,
  ).then((r) => r.data.role);
}

/** 启用/停用角色（仅创建者本人）。 */
export async function setChatRoleEnabled(id: string, enabled: boolean): Promise<void> {
  await post(`/api/chatroom-roles/${encodeURIComponent(id)}/enabled`, { enabled });
}

/** 删除角色（仅创建者本人）。 */
export async function deleteChatRole(id: string): Promise<void> {
  await del(`/api/chatroom-roles/${encodeURIComponent(id)}`);
}

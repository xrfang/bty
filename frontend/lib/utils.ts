import { type ClassValue, clsx } from 'clsx';

export function cn(...inputs: ClassValue[]) {
  return clsx(inputs);
}

// HTTP 环境（非 secure context）下 crypto.randomUUID 不可用，
// 用 getRandomValues 拼 UUID v4 作为兜底。
export function randomUUID(): string {
  if (typeof crypto !== 'undefined' && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  bytes[6] = (bytes[6] & 0x0f) | 0x40; // 版本 4
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

// 任务/步骤/文档 ID 的短引用：去掉类型前缀后取头部 8 字符，完整 ID 由 tooltip/展开区展示
export function shortId(id: string): string {
  const bare = id.replace(/^(task|step|doc)-/, '');
  return bare.slice(0, 8);
}

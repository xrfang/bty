// Agent 视觉身份：为每个 agent 名字生成稳定、高区分度的颜色与头像。
//
// 设计目标：
//   - 同一份 agent 名字永远得到同一种视觉标识（稳定哈希）。
//   - 颜色在亮/暗主题下都有足够对比度，且彼此容易区分。
//   - 不依赖后端维护颜色表，前端纯本地计算。

import { get } from '@/lib/api';

/** Tailwind 颜色对 + 品牌 Logo 可直接使用的 hex 色值。 */
const AGENT_PALETTE: {
  text: string;
  bg: string;
  /** 柔和填充按钮（浅底 + 深字，暗色自动反转）的 Tailwind class。 */
  soft: string;
  /** 亮色模式下 Logo 小苗颜色。 */
  hex: string;
  /** 暗色模式下 Logo 小苗颜色。 */
  darkHex: string;
}[] = [
  {
    text: 'text-blue-700 dark:text-blue-400',
    bg: 'bg-blue-600 dark:bg-blue-500',
    soft: 'bg-blue-600/10 text-blue-700 hover:bg-blue-600/20 dark:bg-blue-500/15 dark:text-blue-400 dark:hover:bg-blue-500/25',
    hex: '#2563eb',
    darkHex: '#60a5fa',
  },
  {
    text: 'text-red-700 dark:text-red-400',
    bg: 'bg-red-600 dark:bg-red-500',
    soft: 'bg-red-600/10 text-red-700 hover:bg-red-600/20 dark:bg-red-500/15 dark:text-red-400 dark:hover:bg-red-500/25',
    hex: '#dc2626',
    darkHex: '#f87171',
  },
  {
    text: 'text-emerald-700 dark:text-emerald-400',
    bg: 'bg-emerald-600 dark:bg-emerald-500',
    soft: 'bg-emerald-600/10 text-emerald-700 hover:bg-emerald-600/20 dark:bg-emerald-500/15 dark:text-emerald-400 dark:hover:bg-emerald-500/25',
    hex: '#059669',
    darkHex: '#34d399',
  },
  {
    text: 'text-violet-700 dark:text-violet-400',
    bg: 'bg-violet-600 dark:bg-violet-500',
    soft: 'bg-violet-600/10 text-violet-700 hover:bg-violet-600/20 dark:bg-violet-500/15 dark:text-violet-400 dark:hover:bg-violet-500/25',
    hex: '#7c3aed',
    darkHex: '#a78bfa',
  },
  {
    text: 'text-orange-700 dark:text-orange-400',
    bg: 'bg-orange-600 dark:bg-orange-500',
    soft: 'bg-orange-600/10 text-orange-700 hover:bg-orange-600/20 dark:bg-orange-500/15 dark:text-orange-400 dark:hover:bg-orange-500/25',
    hex: '#ea580c',
    darkHex: '#fb923c',
  },
  {
    text: 'text-cyan-700 dark:text-cyan-400',
    bg: 'bg-cyan-600 dark:bg-cyan-500',
    soft: 'bg-cyan-600/10 text-cyan-700 hover:bg-cyan-600/20 dark:bg-cyan-500/15 dark:text-cyan-400 dark:hover:bg-cyan-500/25',
    hex: '#0891b2',
    darkHex: '#22d3ee',
  },
  {
    text: 'text-pink-700 dark:text-pink-400',
    bg: 'bg-pink-600 dark:bg-pink-500',
    soft: 'bg-pink-600/10 text-pink-700 hover:bg-pink-600/20 dark:bg-pink-500/15 dark:text-pink-400 dark:hover:bg-pink-500/25',
    hex: '#db2777',
    darkHex: '#f472b6',
  },
  {
    text: 'text-lime-800 dark:text-lime-400',
    bg: 'bg-lime-600 dark:bg-lime-500',
    soft: 'bg-lime-600/10 text-lime-800 hover:bg-lime-600/20 dark:bg-lime-500/15 dark:text-lime-400 dark:hover:bg-lime-500/25',
    hex: '#65a30d',
    darkHex: '#a3e635',
  },
  {
    text: 'text-indigo-700 dark:text-indigo-400',
    bg: 'bg-indigo-600 dark:bg-indigo-500',
    soft: 'bg-indigo-600/10 text-indigo-700 hover:bg-indigo-600/20 dark:bg-indigo-500/15 dark:text-indigo-400 dark:hover:bg-indigo-500/25',
    hex: '#4f46e5',
    darkHex: '#818cf8',
  },
  {
    text: 'text-yellow-700 dark:text-yellow-400',
    bg: 'bg-yellow-600 dark:bg-yellow-500',
    soft: 'bg-yellow-600/10 text-yellow-700 hover:bg-yellow-600/20 dark:bg-yellow-500/15 dark:text-yellow-400 dark:hover:bg-yellow-500/25',
    hex: '#ca8a04',
    darkHex: '#facc15',
  },
];

/** 把字符串转成 32 位无符号整数哈希。 */
function hashString(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

export interface AgentVisual {
  /** 用于文本/名字的 Tailwind 颜色 class。 */
  colorClass: string;
  /** 用于圆形 badge 背景的 Tailwind 颜色 class。 */
  bgClass: string;
  /** 柔和填充按钮（浅底 + 深字）的 Tailwind class，跟随 agent 主题色。 */
  softClass: string;
  /** 亮色模式下 Logo 小苗的 hex 颜色。 */
  hex: string;
  /** 暗色模式下 Logo 小苗的 hex 颜色。 */
  darkHex: string;
  /** 显示用的首字母（小写）。 */
  initial: string;
  /** 颜色在 palette 中的索引。 */
  index: number;
}

/** 根据 agent 名字生成稳定的视觉身份。 */
export function getAgentVisual(name: string): AgentVisual {
  const safe = name?.trim() || '?';
  const h = hashString(safe.toLowerCase());
  const idx = h % AGENT_PALETTE.length;
  const p = AGENT_PALETTE[idx];
  return {
    colorClass: p.text,
    bgClass: p.bg,
    softClass: p.soft,
    hex: p.hex,
    darkHex: p.darkHex,
    initial: safe.charAt(0).toLowerCase(),
    index: idx,
  };
}

/** 从后端 /api/whoami 获取当前 serve 进程对应的 agent 名字。
 *  后端权威：名字由 serve 启动时加载的 selfAgentName 决定，与请求来源无关。
 *  未注册到 gateway 时返回空串。 */
export async function fetchCurrentAgentName(): Promise<string> {
  try {
    const res = await get<{ name: string }>('/api/whoami');
    return res.data?.name ?? '';
  } catch {
    return '';
  }
}

/** 判断用户当前是否从 gateway 进来（直连本机则否）。
 *  访问入口是浏览器视角的信息：hostname 来自地址栏，不受 RemoteAddr / NAT 污染影响。
 *  依据：agent 只监听 127.0.0.1（serve/cmd_serve.go），非 loopback 访问必经 gateway 转发。
 *  覆盖 IPv6 字面量（window.location.hostname 对 [::1] 带括号）。 */
export function isViaGateway(): boolean {
  if (typeof window === 'undefined') return false;
  const h = window.location.hostname.toLowerCase().replace(/^\[|\]$/g, '');
  return h !== '127.0.0.1' && h !== 'localhost' && h !== '::1';
}

/** 经 gateway 访问时在页面标题的 Bot.any 前加 [agent 名]，保留品牌并便于区分页签。
 *  本机访问或 agent 未注册（名字为空）时不做任何修改。 */
export async function applyAgentTitle(): Promise<void> {
  if (typeof document === 'undefined' || !isViaGateway()) return;
  const name = await fetchCurrentAgentName();
  if (!name) return;
  document.title = document.title.replace(/Bot\.any/g, `[${name}] Bot.any`);
}

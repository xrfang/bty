// finish=retry 的 handler 状态复位（纯逻辑，独立成模块便于 vitest 直接测）。
//
// 失败轮的 partial 不落盘（SDK 只保留重试后的输出）；实时 UI 若把它与重试输出
// 拼在一起，重载历史后内容会与实时看到的不一致。故收到 finish=retry 时清空本轮
// 已聚合的 segments / think 缓冲 / 工具索引，复用同一个 assistantId 气泡继续输出。
import { ThinkTagSplitter } from '@/lib/thinkParser';
import type { MessageSegment } from './types';

export interface RetryResetTarget {
  segments: MessageSegment[];
  thinkSplitter: ThinkTagSplitter;
  toolIndexById: Map<string, number>;
}

export function resetHandlerForRetry(h: RetryResetTarget): void {
  h.segments = [];
  h.thinkSplitter = new ThinkTagSplitter();
  h.toolIndexById.clear();
}

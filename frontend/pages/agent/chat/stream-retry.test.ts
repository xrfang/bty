import { describe, expect, it } from 'vitest';
import { ThinkTagSplitter } from '@/lib/thinkParser';
import { resetHandlerForRetry } from './stream-retry';

// R2 回归：finish=retry 时必须清空本轮已聚合状态，否则失败轮 partial 会与
// 重试输出拼接，实时 UI 与重载历史不一致。
describe('resetHandlerForRetry', () => {
  it('清空 segments / toolIndexById 并换掉 thinkSplitter', () => {
    const thinkSplitter = new ThinkTagSplitter();
    thinkSplitter.push('半截思考'); // 让 splitter 累积内部状态
    const toolIndexById = new Map<string, number>([
      ['call-1', 0],
      ['call-2', 3],
    ]);
    const h = {
      segments: [
        { type: 'reasoning', text: '失败轮的思考' } as const,
        { type: 'text', text: '失败轮输出' } as const,
      ],
      thinkSplitter,
      toolIndexById,
    };

    resetHandlerForRetry(h);

    expect(h.segments).toEqual([]);
    expect(h.toolIndexById.size).toBe(0);
    expect(h.thinkSplitter).not.toBe(thinkSplitter);
  });

  it('换新 splitter 后不延续失败轮的缓冲状态', () => {
    const h = {
      segments: [],
      thinkSplitter: new ThinkTagSplitter(),
      toolIndexById: new Map<string, number>(),
    };
    h.thinkSplitter.push('未闭合的思考');
    resetHandlerForRetry(h);
    // 新 splitter 从干净缓冲开始：同样文本应被当作正文，不带上失败轮残留
    expect(h.thinkSplitter.push('重试后的正文')).toEqual([{ type: 'text', text: '重试后的正文' }]);
  });
});

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionRow } from '@/lib/api';
import {
  dateGroupKey,
  formatMessageTime,
  groupSessionsByDate,
  type Session,
  toMessage,
  toSession,
} from './types';

// 固定 now：2026-06-17（周三）12:00 本地时间，避免真实时间漂移
const NOW = new Date(2026, 5, 17, 12, 0, 0);
const ts = (y: number, m: number, d: number, h: number, mi: number) =>
  new Date(y, m - 1, d, h, mi).getTime();
// unix 秒（后端时间字段口径）
const sec = (y: number, m: number, d: number, h: number, mi: number) => ts(y, m, d, h, mi) / 1000;

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(NOW);
});

afterEach(() => {
  vi.useRealTimers();
});

describe('toSession', () => {
  it('字段映射 + streaming 字符串转布尔 + title 缺省', () => {
    const s = toSession({
      id: 's1',
      title: '',
      unread: 2,
      streaming: '1',
      created: sec(2026, 6, 17, 9, 0),
      updated: sec(2026, 6, 17, 10, 30),
      proj: '/home/x/git/bty',
      pinned: '0',
    });
    expect(s).toEqual({
      id: 's1',
      title: '无标题',
      unread: 2,
      streaming: true,
      messages: [],
      files: { dirs: [] },
      updatedAt: '10:30',
      timestamp: ts(2026, 6, 17, 10, 30),
      proj: '/home/x/git/bty',
      pinned: false,
    });
  });

  it('streaming "0" → false', () => {
    const s = toSession({
      id: 's2',
      title: '会话',
      unread: 0,
      streaming: '0',
      created: sec(2026, 6, 17, 9, 0),
      updated: sec(2026, 6, 17, 10, 30),
    } as SessionRow);
    expect(s.streaming).toBe(false);
  });
});

describe('toMessage', () => {
  it('reasoning 独立段 + content 内 think 拆分 + tool_calls 映射 + images→refs', () => {
    const m = toMessage(
      {
        id: 'm1',
        role: 'assistant',
        content: '正文<think>嵌</think>尾',
        reasoning: '独立',
        time: 1718600000,
        images: ['data:img1'],
        tool_calls: [
          {
            id: 'tc1',
            name: 'fs_write',
            summary: '写入文件',
            status: 'success',
            args_len: 10,
            result_len: 20,
          },
        ],
      },
      'sess',
    );
    expect(m).toEqual({
      id: 'm1',
      sessionId: 'sess',
      role: 'assistant',
      content: '正文<think>嵌</think>尾',
      time: formatMessageTime(1718600000),
      reasoning: '独立',
      tool_calls: [
        {
          id: 'tc1',
          name: 'fs_write',
          sessionId: 'sess',
          summary: '写入文件',
          status: 'success',
          error: undefined,
          argsLen: 10,
          resultLen: 20,
        },
      ],
      vendor: undefined,
      model: undefined,
      segments: [
        { type: 'reasoning', text: '独立' },
        { type: 'text', text: '正文' },
        { type: 'reasoning', text: '嵌' },
        { type: 'text', text: '尾' },
        {
          type: 'tool',
          tool: {
            id: 'tc1',
            name: 'fs_write',
            sessionId: 'sess',
            summary: '写入文件',
            status: 'success',
            error: undefined,
            argsLen: 10,
            resultLen: 20,
          },
        },
      ],
      refs: ['data:img1'],
    });
  });

  it('id 缺省回退 role-time 组合，无 tool_calls 时 tools 空数组', () => {
    const m = toMessage({ id: '', role: 'user', content: 'hi', time: 123456 }, 'sess');
    expect(m.id).toBe(`user-${123456}`);
    expect(m.tool_calls).toEqual([]);
    expect(m.segments).toEqual([{ type: 'text', text: 'hi' }]);
    expect(m.refs).toBeUndefined();
  });
});

describe('formatMessageTime', () => {
  it('当天 → HH:MM', () => {
    expect(formatMessageTime(sec(2026, 6, 17, 10, 30))).toBe('10:30');
  });

  it('昨天 → 昨天 HH:MM', () => {
    expect(formatMessageTime(sec(2026, 6, 16, 10, 30))).toBe('昨天 10:30');
  });

  it('前天 → 前天 HH:MM', () => {
    expect(formatMessageTime(sec(2026, 6, 15, 10, 30))).toBe('前天 10:30');
  });

  it('今年更早 → M/D HH:MM', () => {
    expect(formatMessageTime(sec(2026, 3, 5, 10, 30))).toBe('3/5 10:30');
  });

  it('往年 → YYYY/M/D HH:MM', () => {
    expect(formatMessageTime(sec(2025, 12, 31, 10, 30))).toBe('2025/12/31 10:30');
  });
});

describe('groupSessionsByDate', () => {
  const mk = (id: string, t: number): Session => ({
    id,
    title: id,
    unread: 0,
    streaming: false,
    messages: [],
    updatedAt: '',
    timestamp: t,
    files: { dirs: [] },
  });

  it('按今天/昨天/本周/30天内分组，超过 30 天被过滤，组内降序', () => {
    const today10 = mk('t1', ts(2026, 6, 17, 10, 0));
    const today9 = mk('t2', ts(2026, 6, 17, 9, 0));
    const yest = mk('y1', ts(2026, 6, 16, 10, 0));
    const week = mk('w1', ts(2026, 6, 15, 10, 0));
    const month = mk('m1', ts(2026, 6, 10, 10, 0));
    const old = mk('o1', ts(2026, 5, 1, 10, 0));

    const groups = groupSessionsByDate([old, month, week, yest, today9, today10]);
    expect(groups.map((g) => g.label)).toEqual(['今天', '昨天', '本周', '30 天内']);
    expect(groups.map((g) => g.key)).toEqual(['today', 'yesterday', 'week', 'older']);
    expect(groups[0].items.map((s) => s.id)).toEqual(['t1', 't2']); // 降序
    expect(groups[1].items.map((s) => s.id)).toEqual(['y1']);
    expect(groups[2].items.map((s) => s.id)).toEqual(['w1']);
    expect(groups[3].items.map((s) => s.id)).toEqual(['m1']);
  });

  it('空数组返回空', () => {
    expect(groupSessionsByDate([])).toEqual([]);
  });

  it('dateGroupKey：今天/昨天/本周/30 天内', () => {
    expect(dateGroupKey(ts(2026, 6, 17, 0, 0))).toBe('today');
    expect(dateGroupKey(ts(2026, 6, 16, 23, 59))).toBe('yesterday');
    expect(dateGroupKey(ts(2026, 6, 15, 10, 0))).toBe('week'); // 本周一
    expect(dateGroupKey(ts(2026, 6, 10, 10, 0))).toBe('older');
    expect(dateGroupKey(ts(2026, 5, 1, 10, 0))).toBe('older');
  });
});

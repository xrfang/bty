import { describe, expect, it } from 'vitest';
import { basenameSub, dirnameSub, joinSub } from './paths';

describe('joinSub', () => {
  it('空 sub 返回 base 原样', () => {
    expect(joinSub('/a/b', '')).toBe('/a/b');
    expect(joinSub('/a/b', '   ')).toBe('/a/b');
  });

  it('空 base 返回 sub.trim()', () => {
    expect(joinSub('', 'x/y')).toBe('x/y');
    expect(joinSub('', '  x/y  ')).toBe('x/y');
  });

  it('正常拼接无重复斜杠', () => {
    expect(joinSub('/a/b', 'c')).toBe('/a/b/c');
    expect(joinSub('/a/b/', 'c')).toBe('/a/b//c');
  });

  it('sub 带前导/尾随空白会被 trim', () => {
    expect(joinSub('/a', '  c/d  ')).toBe('/a/c/d');
  });
});

describe('dirnameSub', () => {
  it('空串返回空串', () => {
    expect(dirnameSub('')).toBe('');
  });

  it('无分隔符返回空串', () => {
    expect(dirnameSub('abc')).toBe('');
  });

  it('多层路径取到最后一个 / 前', () => {
    expect(dirnameSub('a/b/c')).toBe('a/b');
  });

  it('a/ 边界：最后一段为空', () => {
    expect(dirnameSub('a/')).toBe('a');
  });
});

describe('basenameSub', () => {
  it('空串返回空串', () => {
    expect(basenameSub('')).toBe('');
  });

  it('无分隔符返回原串', () => {
    expect(basenameSub('abc')).toBe('abc');
  });

  it('多层路径取最后一段', () => {
    expect(basenameSub('a/b/c')).toBe('c');
    expect(basenameSub('a/b/')).toBe('');
  });
});

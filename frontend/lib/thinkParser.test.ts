import { describe, expect, it } from 'vitest';
import { splitThinkTags, ThinkTagSplitter } from './thinkParser';

describe('splitThinkTags', () => {
  it('无标签原样返回 text', () => {
    expect(splitThinkTags('hello world')).toEqual([{ type: 'text', text: 'hello world' }]);
    expect(splitThinkTags('')).toEqual([]);
  });

  it('完整 think 块拆出 reasoning + text', () => {
    expect(splitThinkTags('<think>思考</think>答案')).toEqual([
      { type: 'reasoning', text: '思考' },
      { type: 'text', text: '答案' },
    ]);
  });

  it('content 前后都有文本', () => {
    expect(splitThinkTags('前<think>中</think>后')).toEqual([
      { type: 'text', text: '前' },
      { type: 'reasoning', text: '中' },
      { type: 'text', text: '后' },
    ]);
  });

  it('多重 think 按顺序出现（相邻 reasoning 合并）', () => {
    expect(splitThinkTags('<think>一</think><think>二</think>')).toEqual([
      { type: 'reasoning', text: '一二' },
    ]);
  });

  it('未闭合 think 归 reasoning（end 兜底）', () => {
    expect(splitThinkTags('<think>abc')).toEqual([{ type: 'reasoning', text: 'abc' }]);
  });

  it('空 think 不产生空段', () => {
    expect(splitThinkTags('<think></think>')).toEqual([]);
  });

  it('非 think 尖括号标签当普通文本', () => {
    expect(splitThinkTags('<div>x</div>')).toEqual([{ type: 'text', text: '<div>x</div>' }]);
  });
});

describe('ThinkTagSplitter 流式', () => {
  it('标签跨 chunk 分段 push 不丢', () => {
    const s = new ThinkTagSplitter();
    expect(s.push('<thi')).toEqual([]);
    expect(s.push('nk>foo</th')).toEqual([{ type: 'reasoning', text: 'foo' }]);
    expect(s.push('ink>')).toEqual([]);
    expect(s.end()).toEqual([]);
  });

  it('无标签正文逐 chunk 流式返回', () => {
    const s = new ThinkTagSplitter();
    expect(s.push('第一段')).toEqual([{ type: 'text', text: '第一段' }]);
    expect(s.push('第二段')).toEqual([{ type: 'text', text: '第二段' }]);
    expect(s.end()).toEqual([]);
  });

  it('正文尾部疑似标签前缀跨 chunk 不丢失', () => {
    const s = new ThinkTagSplitter();
    expect(s.push('a<')).toEqual([{ type: 'text', text: 'a' }]);
    expect(s.push('b>')).toEqual([{ type: 'text', text: '<b>' }]);
    expect(s.end()).toEqual([]);
  });

  it('end() 兜底未闭合 think', () => {
    const s = new ThinkTagSplitter();
    expect(s.push('<think>abc')).toEqual([{ type: 'reasoning', text: 'abc' }]);
    expect(s.end()).toEqual([]);
  });
});

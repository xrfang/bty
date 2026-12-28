import { describe, expect, it } from 'vitest';
import { parseUnits, type Unit } from './streaming-markdown';

const cb = (startLine: number, endLine: number): Unit => ({
  kind: 'codeblock',
  startLine,
  endLine,
});
const tb = (startLine: number, endLine: number): Unit => ({
  kind: 'table',
  startLine,
  endLine,
});
const bl = (startLine: number, endLine: number): Unit => ({
  kind: 'block',
  startLine,
  endLine,
});

describe('parseUnits', () => {
  describe('空内容', () => {
    it('空字符串 streaming=true 返回空结果', () => {
      expect(parseUnits('', true)).toEqual({ complete: [], pending: null });
    });

    it('空字符串 streaming=false 返回空结果', () => {
      expect(parseUnits('', false)).toEqual({ complete: [], pending: null });
    });

    it('单换行内容不产生 unit', () => {
      expect(parseUnits('\n', true)).toEqual({ complete: [], pending: null });
    });
  });

  describe('codeblock', () => {
    it('闭合 codeblock 无尾换行 streaming=false：进 complete，无 pending', () => {
      expect(parseUnits('```js\nfoo\n```', false)).toEqual({
        complete: [cb(0, 3)],
        pending: null,
      });
    });

    it('闭合 codeblock 无尾换行 streaming=true：豁免进 pending（bug 修复点）', () => {
      expect(parseUnits('```js\nfoo\n```', true)).toEqual({
        complete: [cb(0, 3)],
        pending: null,
      });
    });

    it('闭合 codeblock 有尾换行：进 complete，无 pending', () => {
      expect(parseUnits('```js\nfoo\n```\n', true)).toEqual({
        complete: [cb(0, 3)],
        pending: null,
      });
    });

    it('闭合 codeblock + 后续文本无尾换行 streaming=true：codeblock complete，文本 pending', () => {
      expect(parseUnits('```js\nfoo\n```\nafter', true)).toEqual({
        complete: [cb(0, 3)],
        pending: bl(3, 4),
      });
    });

    it('两个闭合 codeblock 无尾换行 streaming=true：都进 complete，无 pending（bug 修复点）', () => {
      expect(parseUnits('```js\nfoo\n```\n\n```py\nbar\n```', true)).toEqual({
        complete: [cb(0, 3), cb(4, 7)],
        pending: null,
      });
    });

    it('未闭合 codeblock streaming=true：进 pending', () => {
      expect(parseUnits('```js\nfoo', true)).toEqual({
        complete: [],
        pending: cb(0, 2),
      });
    });

    it('闭合 + 未闭合 codeblock 无尾换行 streaming=true：闭合进 complete，未闭合进 pending', () => {
      expect(parseUnits('```js\nfoo\n```\n```py\nbar', true)).toEqual({
        complete: [cb(0, 3)],
        pending: cb(3, 5),
      });
    });
  });

  describe('block', () => {
    it('单行 block 无尾换行 streaming=true：进 pending', () => {
      expect(parseUnits('para1', true)).toEqual({
        complete: [],
        pending: bl(0, 1),
      });
    });

    it('单行 block 有尾换行：进 complete，无 pending', () => {
      expect(parseUnits('para1\n', true)).toEqual({
        complete: [bl(0, 1)],
        pending: null,
      });
    });

    it('两段 block 无尾换行 streaming=true：第一段 complete，最后一段 pending', () => {
      expect(parseUnits('para1\n\npara2', true)).toEqual({
        complete: [bl(0, 1)],
        pending: bl(2, 3),
      });
    });

    it('两段 block 有尾换行：都进 complete，无 pending', () => {
      expect(parseUnits('para1\n\npara2\n', true)).toEqual({
        complete: [bl(0, 1), bl(2, 3)],
        pending: null,
      });
    });
  });

  describe('table', () => {
    it('闭合 table 无尾换行 streaming=true：进 pending（与 complete 同走 Markdown，无视觉差异）', () => {
      expect(parseUnits('| a | b |\n|---|---|\n| 1 | 2 |', true)).toEqual({
        complete: [],
        pending: tb(0, 3),
      });
    });

    it('闭合 table 有尾换行：进 complete，无 pending', () => {
      expect(parseUnits('| a | b |\n|---|---|\n| 1 | 2 |\n', true)).toEqual({
        complete: [tb(0, 3)],
        pending: null,
      });
    });
  });
});

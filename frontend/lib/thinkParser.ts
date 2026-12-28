/**
 * <think>...</think> 标签解析器。
 *
 * 用途：把 assistant content 里的 `<think>...</think>` 块拆成独立的
 * reasoning 段与正文段，便于前端做样式区分渲染。
 *
 * 两种调用方式：
 *  - 流式：new ThinkTagSplitter() → splitter.push(chunk) 持续返回新切出的段
 *  - 完整：splitThinkTags(text) 直接返回整段切分结果（用于历史消息）
 *
 * 边界处理：
 *  - 跨 chunk 的 `<think>` / `</think>` 会被 buffer 住，不丢失
 *  - 形如 `<div>` 的其他尖括号不当作 think 标签
 *  - 流未结束时未闭合的 `<think>`：把内容视作 reasoning 段
 *  - 多重 `<think>`（罕见）：按出现顺序逐段切分
 */

type ThinkSplitSegment = { type: 'reasoning'; text: string } | { type: 'text'; text: string };

const OPEN_TAG = '<think>';
const CLOSE_TAG = '</think>';
const MAX_BUF = CLOSE_TAG.length; // 8

export class ThinkTagSplitter {
  private inThink = false;
  private buf = '';
  private reasonBuf = '';
  private textBuf = '';

  /**
   * 推入一段 chunk，返回此 chunk 内新切出的段（可能为空）。
   */
  push(chunk: string): ThinkSplitSegment[] {
    if (!chunk) return [];
    const out: ThinkSplitSegment[] = [];
    for (const ch of chunk) {
      if (this.inThink) {
        this.buf += ch;
        if (this.buf === CLOSE_TAG) {
          // 切出 think：先 flush 累积的 reasoning，再切回 text 模式
          this.flushReasoning(out);
          this.inThink = false;
          this.buf = '';
        } else if (CLOSE_TAG.startsWith(this.buf)) {
          // 还在匹配 </think> 前缀中
        } else {
          // 此前累积的 buf 是 think 内部文本的一部分
          this.reasonBuf += this.buf;
          this.buf = '';
        }
        continue;
      }

      this.buf += ch;
      if (this.buf === OPEN_TAG) {
        // 切进 think：先 flush 累积的 text
        this.flushText(out);
        this.inThink = true;
        this.buf = '';
      } else if (OPEN_TAG.startsWith(this.buf)) {
        // 还在匹配 <think> 前缀中
        if (this.buf.length >= MAX_BUF) {
          this.flushText(out);
          this.buf = '';
        }
      } else {
        // buf 不再匹配 <think> 任何前缀：把它当 text 字符回填
        this.textBuf += this.buf;
        this.buf = '';
      }
    }
    // 单次 push 结束即 flush：buf 中暂存的只是标签前缀候选（≤7 字符），留在 buf
    // 等下个 chunk 续匹配；其余内容立即吐出，保证正文逐 chunk 流式到达前端。
    this.flushText(out);
    this.flushReasoning(out);
    return out;
  }

  /**
   * 强制 flush 所有残余。流结束时调用。
   * 未闭合的 <think>：buf + reasonBuf 视作 reasoning。
   */
  end(): ThinkSplitSegment[] {
    const out: ThinkSplitSegment[] = [];
    if (this.inThink) {
      this.reasonBuf += this.buf;
      this.buf = '';
      this.inThink = false;
      this.flushReasoning(out);
      this.flushText(out);
    } else {
      this.textBuf += this.buf;
      this.buf = '';
      this.flushText(out);
      this.flushReasoning(out);
    }
    return out;
  }

  private flushReasoning(out: ThinkSplitSegment[]) {
    if (this.reasonBuf) {
      out.push({ type: 'reasoning', text: this.reasonBuf });
      this.reasonBuf = '';
    }
  }

  private flushText(out: ThinkSplitSegment[]) {
    if (this.textBuf) {
      out.push({ type: 'text', text: this.textBuf });
      this.textBuf = '';
    }
  }
}

export function splitThinkTags(text: string): ThinkSplitSegment[] {
  if (!text) return [];
  const splitter = new ThinkTagSplitter();
  const out = splitter.push(text);
  const tail = splitter.end();
  return mergeAdjacent([...out, ...tail]);
}

function mergeAdjacent(segs: ThinkSplitSegment[]): ThinkSplitSegment[] {
  const out: ThinkSplitSegment[] = [];
  for (const s of segs) {
    if (!s.text) continue;
    const last = out[out.length - 1];
    if (last && last.type === s.type) {
      last.text += s.text;
    } else {
      out.push({ type: s.type, text: s.text });
    }
  }
  return out;
}

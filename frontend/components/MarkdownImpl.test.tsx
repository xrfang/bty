import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { ThemeProvider } from '@/hooks/useTheme';
import { Markdown } from './MarkdownImpl';

function render(content: string, math = true): string {
  return renderToStaticMarkup(
    <ThemeProvider>
      <Markdown content={content} math={math} />
    </ThemeProvider>,
  );
}

describe('Markdown CJK 加粗', () => {
  it('中文标点紧邻开标记时渲染出 strong', () => {
    const html = render('请你回复**"执行"**，我立即动手。');
    expect(html).toContain('<strong>&quot;执行&quot;</strong>');
  });

  it('闭合侧紧邻 CJK 标点时渲染出 strong', () => {
    const html = render('它**没有出现在「可用 skill / pref 清单」**里');
    expect(html).toContain('<strong>没有出现在「可用 skill / pref 清单」</strong>');
  });

  it('CJK 斜体同样生效', () => {
    const html = render('这是*"斜体"*测试。');
    expect(html).toContain('<em>&quot;斜体&quot;</em>');
  });

  it('math=false 管线同样生效', () => {
    const html = render('请你回复**"执行"**，我立即动手。', false);
    expect(html).toContain('<strong>&quot;执行&quot;</strong>');
  });

  it('GFM 删除线在 CJK 标点旁生效', () => {
    const html = render('这是~~"删除"~~内容。');
    expect(html).toContain('<del>&quot;删除&quot;</del>');
  });
});

describe('Markdown 非 CJK 回归', () => {
  it('英文标点旁的加粗保持 CommonMark 输出', () => {
    const html = render('reply **"hello"**, now.');
    expect(html).toContain('<strong>&quot;hello&quot;</strong>');
    expect(html).not.toContain('**');
  });

  it('常规加粗不受影响', () => {
    expect(render('a **bold** b')).toContain('<strong>bold</strong>');
  });

  it('无闭合的 ** 保持字面量', () => {
    const html = render('a ** b');
    expect(html).not.toContain('<strong>');
    expect(html).toContain('**');
  });
});

describe('Markdown 代码中的字面量', () => {
  it('行内代码中的 ** 不被解析为加粗', () => {
    const html = render('使用 `**not bold**` 写法');
    expect(html).toContain('<code class="inline-code">**not bold**</code>');
    expect(html).not.toContain('<strong>');
  });

  it('围栏代码块中的 ** 不被解析为加粗', () => {
    const html = render('```\n**not bold**\n```');
    expect(html).not.toContain('<strong>');
    expect(html).toContain('**not bold**');
  });
});

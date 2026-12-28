import { Markdown } from '@/components/Markdown';

/**
 * 推理段渲染（样式区分式）。
 *
 * 设计原则：
 *  - 纯样式：不要折叠按钮，不要高度限制，不要 scroll 容器。
 *  - 视觉上弱化于正文（颜色、字号、左边线），让用户一眼能区分。
 *  - Markdown 仍走通用 Markdown 渲染管线（思考里也有代码块、列表等）。
 *
 * 样式细节都在 styles.css 的 `.reasoning` 系列 class 里，组件不写 inline。
 */
export function ThinkingBlock({ text }: { text: string }) {
  if (!text) return null;
  return (
    <div className="reasoning">
      <div className="reasoning-label">Thinking</div>
      <div className="reasoning-body">
        <Markdown content={text} math={false} />
      </div>
    </div>
  );
}

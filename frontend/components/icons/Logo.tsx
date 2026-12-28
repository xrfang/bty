import type { CSSProperties } from 'react';

interface LogoProps {
  /** 图标边长 px，整组 Logo 的尺寸锚点。 */
  size: number;
  /** 是否显示 'Bot.any' 文字。默认 true。 */
  showText?: boolean;
  /** 小苗图标颜色。默认品牌绿 #4CAF50。 */
  iconColor?: string;
  /** 文字颜色。默认 currentColor（继承父级文字色）。 */
  textColor?: string;
  /**
   * 字号比 = 文字 px / 图标 px。
   * 默认 0.8（图标略大于文字，适合品牌 lockup）。
   */
  ratio?: number;
  /** 整体容器 className，用于响应式等外部样式（不控制内部图标/文字尺寸）。 */
  className?: string;
  style?: CSSProperties;
}

const DEFAULT_RATIO = 0.8;
const DEFAULT_ICON_COLOR = '#4CAF50';

/**
 * 品牌 lockup 组件：复用 favicon.svg 的小苗图形，配合可选的 'Bot.any' 文字。
 * 用 size 整体控制，无需外部 className 控制内部尺寸。
 */
export function Logo({
  size,
  showText = true,
  iconColor,
  textColor,
  ratio = DEFAULT_RATIO,
  className,
  style,
}: LogoProps) {
  const fontSize = size * ratio;
  const gap = size * 0.2;
  const textStyleColor = textColor ?? 'currentColor';
  const svgFill = iconColor ?? DEFAULT_ICON_COLOR;
  return (
    <span
      className={`inline-flex items-center${className ? ` ${className}` : ''}`}
      style={{ gap: `${gap}px`, ...style }}
      role={showText ? 'img' : undefined}
      {...(showText ? { 'aria-label': 'Bot.any' } : {})}
    >
      <svg
        xmlns="http://www.w3.org/2000/svg"
        viewBox="0 0 1024 1024"
        width={size}
        height={size}
        fill={svgFill}
        aria-hidden="true"
        style={{ flexShrink: 0 }}
      >
        <path d="M936.32 300.629333v105.685334a275.328 275.328 0 0 1-275.84 274.816h-106.069333v211.413333h-84.864v-295.978667l0.810666-42.282666a275.456 275.456 0 0 1 275.029334-253.696zM257.365333 131.498667a297.130667 297.130667 0 0 1 281.898667 202.368 315.733333 315.733333 0 0 0-111.488 220.458666h-43.093333a296.490667 296.490667 0 0 1-297.045334-295.978666V131.498667z" />
      </svg>
      {showText && (
        <span
          style={{
            color: textStyleColor,
            fontSize: `${fontSize}px`,
            fontWeight: 700,
            lineHeight: 'normal',
            whiteSpace: 'nowrap',
          }}
        >
          Bot.any
        </span>
      )}
    </span>
  );
}

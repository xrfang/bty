import type { IconProps } from './IconBase';

/**
 * 跳动音柱 spinner：四根小柱像音频波形一样起伏，
 * 用 animation-delay 错开形成"波纹"。
 * 纯 SVG + CSS keyframes，无图片、无第三方库。
 *
 * 用法：直接 <BarsSpinnerIcon className="text-neutral-400" />
 * 颜色由 currentColor 继承父级，方便跟随主题。
 */
export function BarsSpinnerIcon({ size = 22, className, ...rest }: IconProps) {
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      viewBox="0 0 32 16"
      fill="currentColor"
      className={className}
      aria-label="等待回复"
      {...rest}
    >
      <rect className="spinner-bar b1" x="2" y="5" width="3" height="6" rx="1.5" />
      <rect className="spinner-bar b2" x="10" y="5" width="3" height="6" rx="1.5" />
      <rect className="spinner-bar b3" x="18" y="5" width="3" height="6" rx="1.5" />
      <rect className="spinner-bar b4" x="26" y="5" width="3" height="6" rx="1.5" />
    </svg>
  );
}

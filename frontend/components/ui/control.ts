/**
 * 控件高度的唯一出处：手机 44px / PC 36px。
 * 调用点不要再写 h-* / min-h-*，否则会与这里的高度叠加出参差。
 */
export const CONTROL_H = 'h-11 sm:h-9';

/** 纯图标按钮：与 CONTROL_H 同高，PC 端为正方形 */
export const CONTROL_ICON = 'h-11 w-11 sm:h-9 sm:w-9 p-0';

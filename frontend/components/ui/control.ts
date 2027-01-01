/**
 * 控件高度的唯一出处：36px（手机与 PC 一致）。
 * 调用点不要再写 h-* / min-h-*，否则会与这里的高度叠加出参差。
 * 手机端不放大控件：44px（h-11）在手机工具条里显得臃肿，已多次被否。
 */
export const CONTROL_H = 'h-9';

/** 纯图标按钮：与 CONTROL_H 同高，正方形 */
export const CONTROL_ICON = 'h-9 w-9 p-0';

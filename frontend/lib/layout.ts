// 布局常量 — chat 和 settings 共享
// 单一来源，避免 magic number 在多个文件里出现

// 侧栏宽度
export const SIDEBAR_WIDTH_KEY = 'bty_sidebar_width';
export const MIN_WIDTH = 200;
export const MAX_WIDTH = 400;
export const DEFAULT_WIDTH = 288;

// 抽屉宽度
export const DRAWER_WIDTH_KEY = 'bty_drawer_width';
export const DRAWER_MIN_WIDTH = 240;
export const DRAWER_MAX_WIDTH = 480;
export const DRAWER_DEFAULT_WIDTH = 384;

// 响应式断点
export const MOBILE_BREAKPOINT = 768;
export const TABLET_BREAKPOINT = 1024;

// 输入区
export const MAX_TEXTAREA_ROWS = 8;

// 拖拽手柄样式
export const RESIZE_HANDLE_CLASS =
  'w-1 cursor-col-resize hover:bg-primary transition-colors flex-shrink-0';

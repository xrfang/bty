// 同步防 FOUC 主题初始化脚本：在所有 MPA 页面的 <head> 最前面加载。
//
// - 必须以经典脚本（非 module）形式加载，这样浏览器会阻塞解析并立即执行，
//   避免出现"先白后暗"的闪烁。
// - 与 hooks/useTheme.ts 的 initTheme() 保持同样的算法，但用纯 ES5 写法，
//   避免任何依赖、未压缩对早期浏览器也更友好。
//
// 当 React 模块脚本随后挂载并调用 initTheme() / useTheme() 时，会再次应用
// 同样的类，幂等无副作用；二者职责分工：
//   - 本脚本：仅负责首屏防闪烁（一次性同步执行）
//   - useTheme hook：负责系统主题变化监听、响应用户切换写入 localStorage
(() => {
  var stored = localStorage.getItem('bty_theme');
  var t = stored === 'light' || stored === 'dark' || stored === 'system' ? stored : 'system';
  var resolved =
    t === 'system'
      ? window.matchMedia?.('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
      : t;
  var el = document.documentElement;
  try {
    el.classList.remove('light', 'dark');
    el.classList.add(resolved);
  } catch (_e) {
    // DOM 不可用时静默跳过
  }
})();

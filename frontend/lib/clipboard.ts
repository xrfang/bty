/**
 * 把文本写入系统剪贴板。
 * 优先使用现代 Clipboard API（navigator.clipboard.writeText），
 * 在不安全上下文（如 http）或老浏览器上失败时，回退到 textarea + execCommand('copy')。
 *
 * @returns 是否成功写入剪贴板
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  // 1. 现代 API
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // 权限被拒或非安全上下文 → 落到 fallback
    }
  }
  // 2. Fallback：临时 textarea + execCommand
  if (typeof document === 'undefined') return false;
  const ta = document.createElement('textarea');
  ta.value = text;
  // 移出视口避免页面跳动，但仍要可被 select
  ta.setAttribute('readonly', '');
  ta.style.position = 'fixed';
  ta.style.top = '0';
  ta.style.left = '0';
  ta.style.width = '1px';
  ta.style.height = '1px';
  ta.style.padding = '0';
  ta.style.border = 'none';
  ta.style.outline = 'none';
  ta.style.boxShadow = 'none';
  ta.style.background = 'transparent';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.focus();
  ta.select();
  ta.setSelectionRange(0, text.length);
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  document.body.removeChild(ta);
  return ok;
}

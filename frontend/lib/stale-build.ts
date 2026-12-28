/// <reference types="vite/client" />

const BANNER_ID = 'bty-stale-banner';
const STYLE_ID = 'bty-stale-style';
const CHUNK_ERROR_PATTERNS = ['Failed to fetch dynamically imported module', 'ChunkLoadError'];

let stale = false;
let chunkHandlerInstalled = false;
let autoRefreshGuard: (() => boolean) | null = null;

// 返回 true 表示存在未保存内容，自动刷新必须让位给用户手动操作。
export function setAutoRefreshGuard(fn: (() => boolean) | null): void {
  autoRefreshGuard = fn;
}

export function isDev(): boolean {
  return import.meta.env.DEV;
}

export function readPageVersion(): string {
  const content = document
    .querySelector<HTMLMetaElement>('meta[name="bty-version"]')
    ?.content.trim();
  if (!content || content === '{{VERSION}}') return '';
  return content;
}

export function isStale(): boolean {
  return stale;
}

function ensurePulseStyle(): void {
  if (document.getElementById(STYLE_ID)) return;
  const style = document.createElement('style');
  style.id = STYLE_ID;
  style.textContent = '@keyframes bty-stale-pulse{50%{box-shadow:0 0 0 6px rgba(255,255,255,.35)}}';
  document.head.appendChild(style);
}

export function showStaleBanner(options?: { autoRefresh?: boolean }): void {
  if (document.getElementById(BANNER_ID)) return;

  const banner = document.createElement('div');
  banner.id = BANNER_ID;
  banner.setAttribute('role', 'status');
  banner.setAttribute('aria-live', 'polite');
  banner.style.cssText = [
    'position:fixed',
    'top:0',
    'left:0',
    'right:0',
    'z-index:2147483000',
    'display:flex',
    'align-items:center',
    'justify-content:center',
    'flex-wrap:wrap',
    'gap:12px',
    'padding:10px 16px',
    'background:linear-gradient(90deg,#f57c00,#ffb300)',
    'color:#fff',
    'font:600 14px/1.5 system-ui,sans-serif',
    'box-shadow:0 2px 10px rgba(245,124,0,.35)',
  ].join(';');

  const icon = document.createElement('span');
  icon.setAttribute('aria-hidden', 'true');
  icon.textContent = '⚠';

  const message = document.createElement('span');
  message.textContent = '系统已更新，请刷新页面以继续使用';

  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = '立即刷新';
  button.style.cssText = [
    'border:0',
    'border-radius:6px',
    'background:#fff',
    'color:#e65100',
    'font:inherit',
    'font-weight:700',
    'padding:5px 14px',
    'cursor:pointer',
    'animation:bty-stale-pulse 1.6s ease-in-out infinite',
  ].join(';');
  button.addEventListener('click', () => location.reload());

  banner.append(icon, message, button);
  document.body.appendChild(banner);
  ensurePulseStyle();

  if (options?.autoRefresh !== true) return;

  // 倒计时期间每秒复检一次未保存内容，存在则退化为纯横幅。
  let remaining = 6;
  message.textContent = '系统已更新，';
  const countdown = document.createElement('span');
  countdown.setAttribute('aria-hidden', 'true');
  const tail = document.createElement('span');
  tail.setAttribute('aria-hidden', 'true');
  tail.textContent = ' 秒后自动刷新';
  message.append(countdown, tail);

  const cancel = document.createElement('button');
  cancel.type = 'button';
  cancel.textContent = '取消';
  cancel.style.cssText = [
    'border:1px solid #fff',
    'border-radius:6px',
    'background:transparent',
    'color:#fff',
    'font:inherit',
    'padding:5px 14px',
    'cursor:pointer',
  ].join(';');

  const render = () => {
    countdown.textContent = String(remaining);
  };
  render();

  let timer = 0;
  const stop = () => {
    window.clearInterval(timer);
    countdown.remove();
    tail.remove();
    cancel.remove();
  };

  cancel.addEventListener('click', () => {
    stop();
    message.textContent = '系统已更新，请刷新页面以继续使用';
  });

  timer = window.setInterval(() => {
    if (autoRefreshGuard?.()) {
      stop();
      message.textContent = '检测到未保存的内容，已暂停自动刷新';
      return;
    }
    remaining -= 1;
    if (remaining <= 0) {
      window.clearInterval(timer);
      location.reload();
      return;
    }
    render();
  }, 1000);

  banner.insertBefore(cancel, button);
}

export function markStale(): void {
  if (stale) return;
  stale = true;
  showStaleBanner({ autoRefresh: true });
}

export async function checkVersion(): Promise<void> {
  if (isDev() || stale) return;
  const pageVersion = readPageVersion();
  if (!pageVersion) return;

  try {
    const response = await fetch('/api/version', {
      credentials: 'same-origin',
    });
    if (!response.ok) return;
    const payload = await response.json();
    const serverVersion =
      typeof payload?.data?.version === 'string' ? payload.data.version.trim() : '';
    if (serverVersion && serverVersion !== pageVersion) markStale();
  } catch {
    // 网络抖动或响应解析失败不应被误判为版本失配。
  }
}

function isChunkError(reason: unknown): boolean {
  const message =
    typeof reason === 'string' ? reason : reason instanceof Error ? reason.message : '';
  return CHUNK_ERROR_PATTERNS.some((pattern) => message.includes(pattern));
}

export function installChunkErrorHandler(): void {
  if (chunkHandlerInstalled) return;
  chunkHandlerInstalled = true;

  window.addEventListener('error', (event) => {
    if (isChunkError(event.message)) showStaleBanner();
  });
  window.addEventListener('unhandledrejection', (event) => {
    if (isChunkError(event.reason)) showStaleBanner();
  });
}

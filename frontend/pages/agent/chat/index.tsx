import React from 'react';
import ReactDOM from 'react-dom/client';
import { ConfirmProvider } from '@/components/ui/confirm';
import { ToastProvider } from '@/components/ui/toast';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import ChatPage from './component';
import '@/styles.css';
import { applyAgentTitle } from '@/lib/agent-identity';

// 后端在响应 chat/index.html 时会把 {{VERSION}} 替换为真实版本号（如 2612.0.1）。
// 在 dev 模式（`npm run dev`，没有后端注入）下，title 里仍会带占位符字样，
// 这里把它清掉，避免页签显示 "{{VERSION}}"。
if (typeof document !== 'undefined' && document.title.includes('{{VERSION}}')) {
  document.title = document.title.replace(/\s*\{\{VERSION\}\}/, '');
}

applyAgentTitle();

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ToastProvider>
        <QueryProvider>
          <ConfirmProvider>
            <ChatPage />
          </ConfirmProvider>
        </QueryProvider>
      </ToastProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

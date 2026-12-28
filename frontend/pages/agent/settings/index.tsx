import React from 'react';
import ReactDOM from 'react-dom/client';
import { ConfirmProvider } from '@/components/ui/confirm';
import { ToastProvider } from '@/components/ui/toast';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import SettingsPage from './component';
import '@/styles.css';
import { applyAgentTitle } from '@/lib/agent-identity';

applyAgentTitle();

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ToastProvider>
        <QueryProvider>
          <ConfirmProvider>
            <SettingsPage />
          </ConfirmProvider>
        </QueryProvider>
      </ToastProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

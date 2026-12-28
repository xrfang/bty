import React from 'react';
import ReactDOM from 'react-dom/client';
import { ConfirmProvider } from '@/components/ui/confirm';
import { ToastProvider } from '@/components/ui/toast';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import AdminPage from './component';
import '@/styles.css';

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ToastProvider>
        <QueryProvider>
          <ConfirmProvider>
            <AdminPage />
          </ConfirmProvider>
        </QueryProvider>
      </ToastProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

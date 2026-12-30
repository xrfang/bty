import React from 'react';
import ReactDOM from 'react-dom/client';
import { ToastProvider } from '@/components/ui/toast';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import ChatroomPage from './component';
import '@/styles.css';

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ToastProvider>
        <QueryProvider>
          <ChatroomPage />
        </QueryProvider>
      </ToastProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

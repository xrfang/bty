import React from 'react';
import ReactDOM from 'react-dom/client';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import GatewayPage from './component';
import '@/styles.css';

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <QueryProvider>
        <GatewayPage />
      </QueryProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

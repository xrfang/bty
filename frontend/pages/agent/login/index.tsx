import React from 'react';
import ReactDOM from 'react-dom/client';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import LoginPage from './component';
import '@/styles.css';

import { applyAgentTitle } from '@/lib/agent-identity';

applyAgentTitle();

initTheme();

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <QueryProvider>
        <LoginPage />
      </QueryProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

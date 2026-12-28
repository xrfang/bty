import React from 'react';
import ReactDOM from 'react-dom/client';
import { ChevronLeftIcon, CloseIcon } from '@/components/icons';
import { ThemeToggle } from '@/components/ThemeToggle';
import { Button } from '@/components/ui/button';
import { ConfirmProvider } from '@/components/ui/confirm';
import { CONTROL_H } from '@/components/ui/control';
import { ToastProvider } from '@/components/ui/toast';
import { initTheme, ThemeProvider } from '@/hooks/useTheme';
import { QueryProvider } from '@/lib/query';
import { ScheduledTasksTab } from '../settings/scheduled-tasks-tab';
import '@/styles.css';
import { applyAgentTitle } from '@/lib/agent-identity';

applyAgentTitle();
initTheme();

function ScheduledTasksPage() {
  return (
    <div className="flex flex-col h-screen bg-neutral-50 dark:bg-neutral-950">
      <div className="grid grid-cols-[auto_1fr_auto] sm:grid-cols-3 items-center h-14 px-2 sm:px-4 border-b border-neutral-200 dark:border-neutral-800 bg-white dark:bg-neutral-900 flex-shrink-0">
        <div className="flex items-center">
          <Button
            variant="ghost"
            size="sm"
            onClick={() => (window.location.href = '/chat')}
            className={`hidden md:flex items-center gap-1 ${CONTROL_H} px-2! rounded-md text-base font-medium hover:bg-neutral-100 hover:text-neutral-900 dark:hover:bg-neutral-800 dark:hover:text-neutral-50 transition-colors`}
          >
            <ChevronLeftIcon size={16} />
            <span className="self-center">返回</span>
          </Button>
        </div>
        <div className="col-start-2 flex items-center justify-center min-w-0">
          <span className="text-lg font-semibold whitespace-nowrap sm:flex-none sm:text-left sm:truncate">
            定时任务
          </span>
        </div>
        <div className="flex items-center justify-end gap-1">
          <ThemeToggle />
          <Button
            variant="ghost"
            size="sm"
            onClick={() => (window.location.href = '/chat')}
            className="md:hidden"
            aria-label="关闭"
          >
            <CloseIcon size={20} />
          </Button>
        </div>
      </div>
      <div className="flex-1 min-w-0 overflow-auto p-4 sm:p-6">
        <ScheduledTasksTab />
      </div>
    </div>
  );
}

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <ThemeProvider>
      <ToastProvider>
        <QueryProvider>
          <ConfirmProvider>
            <ScheduledTasksPage />
          </ConfirmProvider>
        </QueryProvider>
      </ToastProvider>
    </ThemeProvider>
  </React.StrictMode>,
);

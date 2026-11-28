import React from 'react';
import { createRoot } from 'react-dom/client';
import App from './App';
import AppProviders from './app/providers/AppProviders';
import AuthGate from './app/web/AuthGate';
import WebLicensePage from './app/web/WebLicensePage';
import WorkspaceDatabaseGate from './app/WorkspaceDatabaseGate';
import DeveloperTokenStatsWindow from './features/developer/pages/DeveloperTokenStatsWindow';
import PiAgentMonitorWindow from './features/developer/pages/PiAgentMonitorWindow';
import WebAgentMonitorWindow from './features/developer/pages/WebAgentMonitorWindow';
import { useCanManageWorkspace } from './shared/bridge/webSession';
import './styles.css';

const windowMode = new URLSearchParams(window.location.search).get('window');

function Workspace({ children }: { children?: React.ReactNode }) {
  const canManageWorkspace = useCanManageWorkspace();
  if (children && canManageWorkspace) return <>{children}</>;
  return (
    <AppProviders>
      <WorkspaceDatabaseGate>
        <App />
      </WorkspaceDatabaseGate>
    </AppProviders>
  );
}

if (windowMode === 'dual-layer-pdf-worker') {
  // 批量转双层 PDF 的隐藏工作窗口：没有界面，只按需加载处理脚本。
  void import('./features/dual-layer-pdf/worker/workerMain');
} else {
  createRoot(document.getElementById('root') as HTMLElement).render(
    <React.StrictMode>
      {windowMode === 'token-stats' ? (
        window.yibiao?.platform === 'web' ? (
          <AuthGate>
            <Workspace><DeveloperTokenStatsWindow /></Workspace>
          </AuthGate>
        ) : <DeveloperTokenStatsWindow />
      ) : windowMode === 'agent-monitor' ? (
        window.yibiao?.platform === 'web' ? (
          <AuthGate>
            <Workspace><WebAgentMonitorWindow /></Workspace>
          </AuthGate>
        ) : <PiAgentMonitorWindow />
      ) : windowMode === 'license' && window.yibiao?.platform === 'web' ? (
        <AuthGate>
          <WebLicensePage />
        </AuthGate>
      ) : (
        <AuthGate>
          <Workspace />
        </AuthGate>
      )}
    </React.StrictMode>
  );
}

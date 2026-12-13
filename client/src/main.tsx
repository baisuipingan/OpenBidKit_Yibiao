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

createRoot(document.getElementById('root') as HTMLElement).render(
  <React.StrictMode>
    {windowMode === 'token-stats' ? (
      window.milobid?.platform === 'web' ? (
        <AuthGate>
          <Workspace><DeveloperTokenStatsWindow /></Workspace>
        </AuthGate>
      ) : <DeveloperTokenStatsWindow />
    ) : windowMode === 'agent-monitor' ? (
      window.milobid?.platform === 'web' ? (
        <AuthGate>
          <Workspace><WebAgentMonitorWindow /></Workspace>
        </AuthGate>
      ) : <PiAgentMonitorWindow />
    ) : windowMode === 'license' && window.milobid?.platform === 'web' ? (
      <AuthGate>
        <Workspace><WebLicensePage /></Workspace>
      </AuthGate>
    ) : (
      <AuthGate>
        <Workspace />
      </AuthGate>
    )}
  </React.StrictMode>
);

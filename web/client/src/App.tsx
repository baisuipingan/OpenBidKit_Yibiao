import { useEffect, useRef, useState } from 'react';
import AppRouter from './app/AppRouter';
import GpuHardwareAccelerationPrompt from './app/GpuHardwareAccelerationPrompt';
import LicenseStatusPrompt from './app/LicenseStatusPrompt';
import RequiredOnlineServicesPrompt from './app/RequiredOnlineServicesPrompt';
import UpdateNotifier from './app/UpdateNotifier';
import { useTextModelSetupRedirect } from './app/useTextModelSetupRedirect';
import AppShell from './components/AppShell';
import { trackAppOpen, trackConfigUsage, trackPageView } from './shared/analytics/analytics';
import { loadWorkspaceRuntime } from './shared/bridge/web';
import { useCanManageWorkspace } from './shared/bridge/webSession';
import type { SectionId } from './shared/types/navigation';

function isDeveloperSection(section: SectionId) {
  return section.startsWith('developer-');
}

function isManagedWorkbenchSection(section: SectionId) {
  return section === 'technical-plan' || section === 'feasibility-report';
}

function App() {
  const web = window.yibiao.platform === 'web';
  const canManageWorkspace = useCanManageWorkspace();
  const [activeSection, setActiveSection] = useState<SectionId>('bid-generation');
  const [developerMode, setDeveloperMode] = useState(false);
  const leaveGuardRef = useRef<((nextSection?: string) => Promise<boolean>) | null>(null);

  useEffect(() => {
    trackAppOpen();

    void loadWorkspaceRuntime()
      .then((config) => {
        setDeveloperMode(Boolean(config?.developer_mode));
        trackConfigUsage({}, config);
      })
      .catch((error) => console.warn('读取开发者模式失败', error));
  }, []);

  useEffect(() => {
    trackPageView(activeSection);
    if (isManagedWorkbenchSection(activeSection)) return;
    void window.yibiao?.ui?.setCurrentView({ section: activeSection });
  }, [activeSection]);

  const allowDeveloperTools = canManageWorkspace && developerMode;

  useEffect(() => {
    if (!allowDeveloperTools && isDeveloperSection(activeSection)) {
      setActiveSection('bid-generation');
    }
  }, [activeSection, allowDeveloperTools]);

  const requestSectionChange = async (section: SectionId) => {
    if ((!canManageWorkspace && section === 'settings') || (!allowDeveloperTools && isDeveloperSection(section))) {
      return false;
    }
    if (section === activeSection) {
      return true;
    }
    const allowed = await (leaveGuardRef.current?.(section) ?? Promise.resolve(true));
    if (allowed) {
      setActiveSection(section);
    }
    return allowed;
  };
  const { settingsRequest, clearSettingsRequest } = useTextModelSetupRedirect(requestSectionChange);

  return (
    <>
      {!web && (
        <>
          <GpuHardwareAccelerationPrompt />
          <RequiredOnlineServicesPrompt />
          <UpdateNotifier noticeEnabled />
          <LicenseStatusPrompt />
        </>
      )}
      <AppShell
        activeSection={activeSection}
        developerMode={allowDeveloperTools}
        onSectionChange={(section) => { void requestSectionChange(section); }}
      >
        <AppRouter
          activeSection={activeSection}
          developerMode={allowDeveloperTools}
          onDeveloperModeChange={setDeveloperMode}
          onSectionChange={(section) => { void requestSectionChange(section); }}
          registerLeaveGuard={(guard) => {
            leaveGuardRef.current = guard;
          }}
          settingsRequest={settingsRequest}
          onSettingsRequestHandled={clearSettingsRequest}
        />
      </AppShell>
    </>
  );
}

export default App;

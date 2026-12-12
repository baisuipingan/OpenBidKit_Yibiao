import { useEffect, useRef, useState } from 'react';
import AppRouter from './app/AppRouter';
import GpuHardwareAccelerationPrompt from './app/GpuHardwareAccelerationPrompt';
import LicenseStatusPrompt from './app/LicenseStatusPrompt';
import RequiredOnlineServicesPrompt from './app/RequiredOnlineServicesPrompt';
import UpdateNotifier from './app/UpdateNotifier';
import { useTextModelSetupRedirect } from './app/useTextModelSetupRedirect';
import AppShell from './components/AppShell';
import { trackAppOpen, trackConfigUsage, trackPageView } from './shared/analytics/analytics';
import { getDocumentId, getProjectId, loadWorkspaceRuntime } from './shared/bridge/web';
import { useCanManageWorkspace } from './shared/bridge/webSession';
import type { SectionId } from './shared/types/navigation';

function isDeveloperSection(section: SectionId) {
  return section.startsWith('developer-');
}

function isManagedWorkbenchSection(section: SectionId) {
  return section === 'technical-plan' || section === 'feasibility-report';
}

function App() {
  const web = window.milobid.platform === 'web';
  const canManageWorkspace = useCanManageWorkspace();
  const [activeSection, setActiveSection] = useState<SectionId>('dashboard');
  const [dashboardTab, setDashboardTab] = useState<'workspace' | 'projects'>('workspace');
  const [developerMode, setDeveloperMode] = useState(false);
  const [membershipOpen, setMembershipOpen] = useState(false);
  const [engineerAssistOpen, setEngineerAssistOpen] = useState(false);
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
    void window.milobid?.ui?.setCurrentView({ section: activeSection });
  }, [activeSection]);

  const allowDeveloperTools = canManageWorkspace && developerMode;

  useEffect(() => {
    if (!allowDeveloperTools && isDeveloperSection(activeSection)) {
      setActiveSection('dashboard');
    }
  }, [activeSection, allowDeveloperTools]);

  const requestSectionChange = async (requested: SectionId) => {
    const noProject = !getProjectId();
    const needsProject = isManagedWorkbenchSection(requested) || requested === 'ai-evaluation';
    const needsDocument = requested === 'technical-plan' && !getDocumentId();
    const section = web && ((needsProject && noProject) || needsDocument) ? 'dashboard' : requested;
    if (section !== requested) setDashboardTab('workspace');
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

  const openDashboardTab = (tab: 'workspace' | 'projects') => {
    setDashboardTab(tab);
    void requestSectionChange('dashboard');
  };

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
        dashboardTab={dashboardTab}
        developerMode={allowDeveloperTools}
        onSectionChange={(section) => { void requestSectionChange(section); }}
        onOpenDashboardWorkspace={() => openDashboardTab('workspace')}
        onManageAllProjects={() => openDashboardTab('projects')}
        membershipOpen={membershipOpen}
        onMembershipOpenChange={setMembershipOpen}
        engineerAssistOpen={engineerAssistOpen}
        onEngineerAssistOpenChange={setEngineerAssistOpen}
      >
        <AppRouter
          activeSection={activeSection}
          dashboardTab={dashboardTab}
          onDashboardTabChange={setDashboardTab}
          developerMode={allowDeveloperTools}
          onDeveloperModeChange={setDeveloperMode}
          onSectionChange={(section) => { void requestSectionChange(section); }}
          onOpenMembership={() => setMembershipOpen(true)}
          onOpenEngineerAssist={() => setEngineerAssistOpen(true)}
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

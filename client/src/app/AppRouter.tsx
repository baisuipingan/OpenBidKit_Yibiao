import { useSyncExternalStore } from 'react';
import type { SectionId } from '../shared/types/navigation';
import { getDocumentId, getProjectId, onWebDocumentChange, onWebProjectChange } from '../shared/bridge/web';
import { useCanManageWorkspace } from '../shared/bridge/webSession';
import type { SettingsPageRequest } from '../features/settings/types';
import { getAppMenuItemById } from './menuConfig';
import DashboardPage from '../features/dashboard/pages/DashboardPage';
import AiEvaluationPage from '../features/ai-evaluation/pages/AiEvaluationPage';
import ContentExpansionReplaceTestPage from '../features/developer/pages/ContentExpansionReplaceTestPage';
import ContentLayoutBudgetTestPage from '../features/developer/pages/ContentLayoutBudgetTestPage';
import DeveloperDemoPage, { isDeveloperDemoSection } from '../features/developer/pages/DeveloperDemoPage';
import DeveloperMultimodalTestPage from '../features/developer/pages/DeveloperMultimodalTestPage';
import AgentTestPage from '../features/developer/pages/AgentTestPage';
import DeveloperTestPage from '../features/developer/pages/DeveloperTestPage';
import MyTemplatesPage from '../features/export-format/pages/MyTemplatesPage';
import DuplicateCheckPage from '../features/duplicate-check/pages/DuplicateCheckPage';
import CredentialLibraryPage from '../features/credential-library/pages/CredentialLibraryPage';
import KnowledgeBasePage from '../features/knowledge-base/pages/KnowledgeBasePage';
import RejectionCheckPage from '../features/rejection-check/pages/RejectionCheckPage';
import BlindCheckPage from '../features/blind-check/pages/BlindCheckPage';
import PluginsPage from '../features/plugins/pages/PluginsPage';
import SettingsPage from '../features/settings/pages/SettingsPage';
import TechnicalPlanHome from '../features/technical-plan/pages/TechnicalPlanHome';
import FeasibilityReportHome from '../features/feasibility-report/pages/FeasibilityReportHome';
import SecondaryMenuPage from '../shared/ui/SecondaryMenuPage';

interface AppRouterProps {
  activeSection: SectionId;
  dashboardTab?: 'workspace' | 'projects';
  onDashboardTabChange?: (tab: 'workspace' | 'projects') => void;
  developerMode: boolean;
  onDeveloperModeChange: (developerMode: boolean) => void;
  onSectionChange: (section: SectionId) => void;
  onOpenMembership: () => void;
  onOpenEngineerAssist: () => void;
  registerLeaveGuard?: (guard: ((nextSection?: string) => Promise<boolean>) | null) => void;
  settingsRequest?: SettingsPageRequest | null;
  onSettingsRequestHandled?: () => void;
}

function AppRouter({
  activeSection,
  dashboardTab,
  onDashboardTabChange,
  developerMode,
  onDeveloperModeChange,
  onSectionChange,
  onOpenMembership,
  onOpenEngineerAssist,
  registerLeaveGuard,
  settingsRequest,
  onSettingsRequestHandled,
}: AppRouterProps) {
  const canManageWorkspace = useCanManageWorkspace();
  const projectId = useSyncExternalStore(onWebProjectChange, getProjectId);
  const documentId = useSyncExternalStore(onWebDocumentChange, () => getDocumentId(projectId));
  const projectKey = projectId || 'default';
  const docScopeKey = `${projectKey}:${documentId || 'default'}`;

  if ((activeSection === 'settings' && !canManageWorkspace) || (activeSection.startsWith('developer-') && !developerMode)) {
    return (
      <DashboardPage
        key={projectKey}
        activeTab={dashboardTab}
        onTabChange={onDashboardTabChange}
        onSectionChange={onSectionChange}
        onOpenMembership={onOpenMembership}
        onOpenEngineerAssist={onOpenEngineerAssist}
      />
    );
  }

  if (activeSection === 'dashboard' || activeSection === 'bid-generation'
    || (activeSection === 'technical-plan' && (!projectId || !documentId))) {
    return (
      <DashboardPage
        key={projectKey}
        activeTab={dashboardTab}
        onTabChange={onDashboardTabChange}
        onSectionChange={onSectionChange}
        onOpenMembership={onOpenMembership}
        onOpenEngineerAssist={onOpenEngineerAssist}
      />
    );
  }

  const activeMenuItem = getAppMenuItemById(activeSection, developerMode);
  if (activeMenuItem?.children?.length) {
    return <SecondaryMenuPage menuItem={activeMenuItem} onNavigate={onSectionChange} />;
  }

  if (isDeveloperDemoSection(activeSection)) {
    return <DeveloperDemoPage sectionId={activeSection} />;
  }

  switch (activeSection) {
    case 'technical-plan':
      return (
        <TechnicalPlanHome
          key={docScopeKey}
          registerLeaveGuard={registerLeaveGuard}
          onNavigateSection={section => {
            if (section === 'dashboard') onDashboardTabChange?.('workspace');
            onSectionChange(section);
          }}
          onOpenMembership={onOpenMembership}
          onOpenEngineerAssist={onOpenEngineerAssist}
        />
      );
    case 'ai-evaluation':
      return (
        <AiEvaluationPage
          key={projectKey}
          onOpenWorkbench={() => onSectionChange('technical-plan')}
          onOpenEngineerAssist={onOpenEngineerAssist}
        />
      );
    case 'feasibility-report':
      return <FeasibilityReportHome key={projectKey} registerLeaveGuard={registerLeaveGuard} />;
    case 'document-knowledge-base':
      return <KnowledgeBasePage />;
    case 'credential-library':
      return <CredentialLibraryPage developerMode={developerMode} />;
    case 'plugin-manager':
      return <PluginsPage onOpenWorkbench={() => onSectionChange('technical-plan')} />;
    case 'duplicate-check':
      return <DuplicateCheckPage key={projectKey} />;
    case 'rejection-check':
      return <RejectionCheckPage key={docScopeKey} />;
    case 'blind-check':
      return <BlindCheckPage key={docScopeKey} />;
    case 'template-settings':
      return <MyTemplatesPage />;
    case 'developer-test':
      return null;
    case 'developer-json-test':
      return <DeveloperTestPage />;
    case 'developer-multimodal-test':
      return <DeveloperMultimodalTestPage />;
    case 'developer-expansion-replace-test':
      return <ContentExpansionReplaceTestPage />;
    case 'developer-layout-budget-test':
      return <ContentLayoutBudgetTestPage />;
    case 'developer-agent-test':
      return <AgentTestPage />;
    case 'settings':
      return (
        <SettingsPage
          onDeveloperModeChange={onDeveloperModeChange}
          request={settingsRequest}
          onRequestHandled={onSettingsRequestHandled}
          registerLeaveGuard={registerLeaveGuard}
        />
      );
    default:
      return (
        <DashboardPage
          activeTab={dashboardTab}
          onTabChange={onDashboardTabChange}
          onSectionChange={onSectionChange}
          onOpenMembership={onOpenMembership}
          onOpenEngineerAssist={onOpenEngineerAssist}
        />
      );
  }
}

export default AppRouter;

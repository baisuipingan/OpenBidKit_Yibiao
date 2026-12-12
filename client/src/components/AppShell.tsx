import * as Tooltip from '@radix-ui/react-tooltip';
import { useCallback, useEffect, useState, useSyncExternalStore, type ReactNode } from 'react';
import AgentRuntimeStatusBar from '../app/AgentRuntimeStatusBar';
import { PROJECTS_LABEL } from '../app/menuConfig';
import {
  getDocumentId,
  getProjectId,
  onWebDocumentChange,
  onWebProjectChange,
  setDocumentId,
} from '../shared/bridge/web';
import type { ActivateBidDocumentResponse, BidDocumentSummary } from '../shared/types';
import type { SectionId } from '../shared/types/navigation';
import { AppSelect, useToast } from '../shared/ui';
import CreateDocumentDialog, { getDocTypeShortLabel } from '../features/dashboard/components/CreateDocumentDialog';
import { EngineerAssistDialog, MembershipDialog } from './CommercialDialogs';
import Sidebar from './Sidebar';

interface AppShellProps {
  activeSection: SectionId;
  dashboardTab?: 'workspace' | 'projects';
  children: ReactNode;
  developerMode: boolean;
  onSectionChange: (section: SectionId) => void;
  onOpenDashboardWorkspace?: () => void;
  onManageAllProjects?: () => void;
  membershipOpen: boolean;
  onMembershipOpenChange: (open: boolean) => void;
  engineerAssistOpen: boolean;
  onEngineerAssistOpenChange: (open: boolean) => void;
}

const SECTION_TITLES: Partial<Record<SectionId, string>> = {
  dashboard: PROJECTS_LABEL,
  'bid-generation': PROJECTS_LABEL,
  'technical-plan': '标书编制向导',
  'document-knowledge-base': '文档知识库',
  'credential-library': '企业资信库',
  'template-settings': '排版模板中心',
  'ai-evaluation': 'AI 模拟评标与多方案择优',
  'duplicate-check': '标书查重',
  'rejection-check': '废标项检查',
  'blind-check': '暗标合规检查',
  'feasibility-report': '可行性研究报告',
  'plugin-manager': '插件管理',
  settings: '系统设置',
};

const SHOW_DOC_SWITCHER_SECTIONS = new Set<SectionId>([
  'technical-plan',
  'feasibility-report',
  'ai-evaluation',
  'duplicate-check',
  'rejection-check',
  'blind-check',
]);

function AppShell({
  activeSection,
  dashboardTab = 'workspace',
  children,
  developerMode,
  onSectionChange,
  onOpenDashboardWorkspace,
  onManageAllProjects,
  membershipOpen,
  onMembershipOpenChange,
  engineerAssistOpen,
  onEngineerAssistOpenChange,
}: AppShellProps) {
  const isMac = navigator.platform.toLowerCase().includes('mac');
  const projectId = useSyncExternalStore(onWebProjectChange, getProjectId);
  const documentId = useSyncExternalStore(onWebDocumentChange, () => getDocumentId(projectId));
  const [projectName, setProjectName] = useState('');
  const [documents, setDocuments] = useState<BidDocumentSummary[]>([]);
  const [activeDocId, setActiveDocId] = useState('');
  const [switchingDoc, setSwitchingDoc] = useState(false);
  const [createDocOpen, setCreateDocOpen] = useState(false);
  const { showToast } = useToast();

  const loadContext = useCallback(async () => {
    try {
      const requestedProject = getProjectId();
      const proj = await window.milobid.projects.current({});
      if (getProjectId() !== requestedProject) return;
      setProjectName(proj?.name || '');
      if (!proj || !requestedProject) {
        setDocuments([]);
        setActiveDocId('');
        return;
      }
      const docRes = await window.milobid.documents?.list();
      if (getProjectId() !== requestedProject || !docRes?.items) return;
      setDocuments(docRes.items);
      const resolvedId = docRes.activeDocumentId || '';
      setActiveDocId(resolvedId);
      if (resolvedId !== getDocumentId(proj.id)) {
        setDocumentId(resolvedId, proj.id);
      }
    } catch {
      // 忽略静默拉取异常
    }
  }, []);

  useEffect(() => {
    void loadContext();
  }, [projectId, documentId, loadContext]);

  const handleTopbarSwitchDoc = async (nextDocId: string) => {
    if (!nextDocId || switchingDoc || !window.milobid?.documents?.activate) return;
    if (nextDocId === '__create__') {
      setCreateDocOpen(true);
      return;
    }
    try {
      setSwitchingDoc(true);
      const res = await window.milobid.documents.activate(nextDocId);
      setActiveDocId(res.document.id);
      showToast(`已切换至「${res.document.name}」`, 'success');
      if (res.targetSection === 'feasibility-report') {
        onSectionChange('feasibility-report');
      } else if (activeSection === 'feasibility-report') {
        onSectionChange('technical-plan');
      }
    } catch (error) {
      showToast(error instanceof Error ? error.message : '切换方案失败', 'error');
    } finally {
      setSwitchingDoc(false);
    }
  };

  const handleDocCreated = (res: ActivateBidDocumentResponse) => {
    setActiveDocId(res.document.id);
    void loadContext();
    if (res.targetSection === 'feasibility-report') {
      onSectionChange('feasibility-report');
    } else {
      onSectionChange('technical-plan');
    }
  };

  const currentTitle = SECTION_TITLES[activeSection] || 'MiloBid';
  useEffect(() => {
    if (currentTitle !== PROJECTS_LABEL) return;
    const previousTitle = document.title;
    document.title = `${PROJECTS_LABEL} | MiloBid`;
    return () => { document.title = previousTitle; };
  }, [currentTitle]);

  const showDocSwitcher = SHOW_DOC_SWITCHER_SECTIONS.has(activeSection) && documents.length > 0;
  const selectedDocId = activeSection === 'feasibility-report'
    ? (documents.find((d) => d.docType === 'feasibility_report')?.id || activeDocId)
    : activeDocId;

  return (
    <Tooltip.Provider delayDuration={120} skipDelayDuration={80}>
      <div className={`app-shell mb-app-shell${isMac ? ' is-mac' : ''}`}>
        <Sidebar
          activeSection={activeSection}
          developerMode={developerMode}
          onSectionChange={onSectionChange}
          onOpenDashboardWorkspace={onOpenDashboardWorkspace}
          onManageAllProjects={onManageAllProjects}
          onOpenMembership={() => onMembershipOpenChange(true)}
          onOpenEngineerAssist={() => onEngineerAssistOpenChange(true)}
        />

        <main className="main-area mb-main-area">
          <header className="mb-topbar">
            <div className="mb-topbar-left">
              <strong className="mb-topbar-crumb">{currentTitle}</strong>
              {activeSection === 'dashboard' && dashboardTab === 'projects' ? (
                <>
                  <span className="mb-topbar-sep" aria-hidden="true">/</span>
                  <span className="mb-topbar-project">全部工程项目</span>
                </>
              ) : projectName ? (
                <>
                  <span className="mb-topbar-sep" aria-hidden="true">/</span>
                  <button
                    type="button"
                    className="mb-topbar-project-btn"
                    onClick={() => {
                      if (onOpenDashboardWorkspace) {
                        onOpenDashboardWorkspace();
                      } else {
                        onSectionChange('dashboard');
                      }
                    }}
                    title={`返回工程「${projectName}」工作台`}
                  >
                    {projectName}
                  </button>
                </>
              ) : null}

              {showDocSwitcher ? (
                <>
                  <span className="mb-topbar-sep" aria-hidden="true">/</span>
                  <AppSelect
                    size="sm"
                    variant="accent"
                    className="mb-topbar-doc-select"
                    aria-label="切换当前项目内的方案或文本"
                    value={selectedDocId}
                    disabled={switchingDoc}
                    onValueChange={(val) => void handleTopbarSwitchDoc(val)}
                  >
                    {documents.map((doc) => (
                      <option key={doc.id} value={doc.id}>
                        [{getDocTypeShortLabel(doc.docType)}] {doc.name}
                        {doc.isPrimary ? ' ★' : ''}
                      </option>
                    ))}
                    <option value="__create__">+ 在本项目内新建方案/文本…</option>
                  </AppSelect>
                </>
              ) : null}
            </div>
            {window.milobid.platform === 'web' && projectName && <button type="button" className="text-button qc-center" onClick={() => window.dispatchEvent(new Event('milobid-task-center'))}>任务中心</button>}
          </header>

          <AgentRuntimeStatusBar onSectionChange={onSectionChange} />

          <section className="content-shell mb-content-shell" aria-label="主内容">
            {children}
          </section>
        </main>

        <MembershipDialog
          open={membershipOpen}
          onOpenChange={onMembershipOpenChange}
        />

        <EngineerAssistDialog
          open={engineerAssistOpen}
          onOpenChange={onEngineerAssistOpenChange}
          defaultProjectName={projectName}
        />

        <CreateDocumentDialog
          open={createDocOpen}
          onOpenChange={setCreateDocOpen}
          projectName={projectName}
          existingDocs={documents}
          initialMode="clone"
          initialSourceDocId={activeDocId}
          onCreated={handleDocCreated}
        />
      </div>
    </Tooltip.Provider>
  );
}

export default AppShell;

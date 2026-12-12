import * as Popover from '@radix-ui/react-popover';
import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  clearProject,
  getDocumentId,
  getProjectId,
  notifyProjectUpdated,
  onWebDocumentChange,
  onWebProjectChange,
  setDocumentId,
  setProjectId,
} from '../../../shared/bridge/web';
import type {
  ActivateBidDocumentResponse,
  BidDocumentStatus,
  BidDocumentSummary,
  BidDocumentType,
  BidEvaluationSummary,
  ProjectItem,
} from '../../../shared/types/ipc';
import type { SectionId } from '../../../shared/types/navigation';
import type { TechnicalPlanStep, ProjectFoundation } from '../../technical-plan/types';
import { estimatePagesFromWords, formatWanWords } from '../../technical-plan/services/milobidV2Helpers';
import { AppDialog, AppInput, AppSelect, useToast } from '../../../shared/ui';
import CreateDocumentDialog, {
  DOC_TYPE_OPTIONS,
  getDocTypeShortLabel,
} from '../components/CreateDocumentDialog';

import ProjectFoundationPanel from '../components/ProjectFoundationPanel';

export type DashboardTab = 'workspace' | 'projects';

interface DashboardPageProps {
  activeTab?: DashboardTab;
  onTabChange?: (tab: DashboardTab) => void;
  onSectionChange: (section: SectionId) => void;
  onOpenMembership: () => void;
  onOpenEngineerAssist: () => void;
}

const DOC_STATUS_META: Record<BidDocumentStatus, { label: string; tone: string }> = {
  draft: { label: '草稿', tone: 'idle' },
  generating: { label: '生成中', tone: 'active' },
  candidate: { label: '候选方案', tone: 'active' },
  final: { label: '已定稿', tone: 'done' },
  archived: { label: '已归档', tone: 'idle' },
};

function formatDate(value?: string) {
  if (!value) return '刚刚';
  const ts = Date.parse(value);
  if (!Number.isFinite(ts)) return value;
  return new Date(ts).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

function resolveDocumentProgress(doc: BidDocumentSummary) {
  const aiTotal = doc.aiSectionCount > 0 ? doc.aiSectionCount : doc.outlineNodeCount;
  const aiCompleted = aiTotal > 0 ? Math.min(aiTotal, doc.contentCount) : 0;
  const percent =
    aiTotal > 0
      ? Math.min(100, Math.round((aiCompleted / aiTotal) * 100))
      : doc.step === 'outline-generation'
        ? 15
        : 0;
  const estimatedPages = doc.estimatedPages || estimatePagesFromWords(doc.totalWords || 0);
  return { aiTotal, aiCompleted, percent, estimatedPages };
}

function resolveProjectPercent(project: ProjectItem): { percent: number; label: string; tone: string } {
  const aiTotal = project.aiSectionCount && project.aiSectionCount > 0 ? project.aiSectionCount : project.outlineNodeCount;
  const aiCompleted = aiTotal > 0 ? Math.min(aiTotal, project.contentCount) : 0;
  if (aiTotal > 0 && aiCompleted >= aiTotal) {
    return {
      percent: project.hasExportedWord || !project.consistencyIssueCount ? 100 : 95,
      label: project.hasExportedWord ? '已完稿 · 已导出' : '已完稿',
      tone: 'done',
    };
  }
  if (aiCompleted > 0 && aiTotal > 0) {
    return {
      percent: Math.min(92, Math.round(45 + (aiCompleted / aiTotal) * 45)),
      label: `正文 ${aiCompleted}/${aiTotal} 节`,
      tone: 'active',
    };
  }
  if (aiTotal > 0) return { percent: 45, label: '大纲已生成', tone: 'active' };
  if (project.bidAnalysisDoneCount) return { percent: 30, label: '评分已解析', tone: 'active' };
  if (project.tenderFileCount || project.tenderFileName) return { percent: 15, label: '资料已上传', tone: 'active' };
  return { percent: 0, label: '待上传招标资料', tone: 'idle' };
}

export default function DashboardPage({
  activeTab: controlledTab,
  onTabChange,
  onSectionChange,
}: DashboardPageProps) {
  const [localTab, setLocalTab] = useState<DashboardTab>('workspace');
  const activeTab = controlledTab ?? localTab;
  const setActiveTab = useCallback(
    (next: DashboardTab) => {
      setLocalTab(next);
      onTabChange?.(next);
    },
    [onTabChange],
  );

  const [projects, setProjects] = useState<ProjectItem[]>([]);
  const [currentProject, setCurrentProject] = useState<ProjectItem | null>(null);
  const [documents, setDocuments] = useState<BidDocumentSummary[]>([]);
  const [docTypeFilter, setDocTypeFilter] = useState<BidDocumentType | 'all'>('all');
  const [projectSearch, setProjectSearch] = useState('');
  const [latestEval, setLatestEval] = useState<BidEvaluationSummary | null>(null);
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [foundationReady, setFoundationReady] = useState(false);
  const loadSequence = useRef(0);
  const [busyId, setBusyId] = useState('');

  // 新建工程项目弹窗
  const [createProjectOpen, setCreateProjectOpen] = useState(false);
  const [newProjectName, setNewProjectName] = useState('');

  // 重命名工程项目弹窗
  const [renameProjectTarget, setRenameProjectTarget] = useState<ProjectItem | null>(null);
  const [renameProjectValue, setRenameProjectValue] = useState('');

  // 新建 / 克隆项目内方案弹窗
  const [createDocOpen, setCreateDocOpen] = useState(false);
  const [createDocMode, setCreateDocMode] = useState<'blank' | 'clone'>('blank');
  const [createDocSourceId, setCreateDocSourceId] = useState('');

  // 编辑方案/文本弹窗
  const [editDocTarget, setEditDocTarget] = useState<BidDocumentSummary | null>(null);
  const [editDocName, setEditDocName] = useState('');
  const [editDocStatus, setEditDocStatus] = useState<BidDocumentStatus>('draft');
  const [editDocFormat, setEditDocFormat] = useState<'open' | 'blind'>('open');
  const [editDocNote, setEditDocNote] = useState('');

  const { showToast } = useToast();

  const loadDashboard = useCallback(async (silent = false) => {
    const sequence = ++loadSequence.current;
    try {
      if (!silent) setLoading(true);
      const [cur, listRes] = await Promise.all([
        window.milobid.projects.current({}),
        window.milobid.projects.list(),
      ]);
      if (sequence !== loadSequence.current) return;
      const projectId = cur?.id || '';
      if (projectId !== getProjectId()) {
        if (projectId) setProjectId(projectId);
        else clearProject();
        return;
      }

      const [docRes, evalRes] = projectId ? await Promise.all([
        window.milobid.documents?.list(),
        window.milobid.evaluation?.list?.().catch(() => undefined),
      ]) : [undefined, undefined];
      if (sequence !== loadSequence.current || getProjectId() !== projectId) return;

      setCurrentProject(cur);
      setProjects(listRes?.items || []);
      setDocuments(docRes?.items || []);
      const documentId = docRes?.activeDocumentId || '';
      if (projectId && documentId !== getDocumentId(projectId)) {
        setDocumentId(documentId, projectId);
      }
      const evaluations = evalRes?.evaluations || [];
      setLatestEval(evaluations.find(item => item.status === 'completed') || evaluations[0] || null);
      setLoadError(false);
    } catch {
      if (sequence === loadSequence.current) setLoadError(true);
    } finally {
      if (sequence === loadSequence.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadDashboard();
  }, [loadDashboard]);

  useEffect(() => {
    const offProj = onWebProjectChange(() => void loadDashboard(true));
    const offDoc = onWebDocumentChange(() => void loadDashboard(true));
    return () => {
      loadSequence.current += 1;
      offProj();
      offDoc();
    };
  }, [loadDashboard]);

  const activeProject = useMemo(
    () => projects.find((item) => item.id === currentProject?.id) || currentProject || projects[0] || null,
    [currentProject, projects],
  );

  const filteredDocuments = useMemo(() => {
    if (docTypeFilter === 'all') return documents;
    return documents.filter((d) => d.docType === docTypeFilter);
  }, [documents, docTypeFilter]);

  const filteredProjects = useMemo(() => {
    const kw = projectSearch.trim().toLowerCase();
    if (!kw) return projects;
    return projects.filter(
      (p) =>
        p.name.toLowerCase().includes(kw) ||
        (p.tenderFileName || '').toLowerCase().includes(kw),
    );
  }, [projects, projectSearch]);

  const docCountsByType = useMemo(() => {
    const map: Record<string, number> = {};
    for (const d of documents) {
      map[d.docType] = (map[d.docType] || 0) + 1;
    }
    return map;
  }, [documents]);

  // --- 工程项目级操作 ---

  const openCreateProjectModal = () => {
    setNewProjectName('');
    setCreateProjectOpen(true);
  };

  const handleCreateProject = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = newProjectName.trim();
    if (!trimmed) {
      showToast('请输入工程项目名称', 'info');
      return;
    }
    try {
      setBusyId('__create_project__');
      const created = await window.milobid.projects.create({ name: trimmed });
      setProjectId(created.id);
      setCreateProjectOpen(false);
      setNewProjectName('');
      setActiveTab('workspace');
      showToast(`已创建并进入工程「${created.name}」`, 'success');
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '创建工程失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const handleSwitchProject = async (project: ProjectItem) => {
    if (busyId) return;
    if (project.id === activeProject?.id) {
      setActiveTab('workspace');
      return;
    }
    try {
      setBusyId(project.id);
      await window.milobid.projects.select({ projectId: project.id });
      setProjectId(project.id);
      setCurrentProject(project);
      setActiveTab('workspace');
      showToast(`已切换至工程「${project.name}」`, 'success');
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '切换工程失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const openRenameProject = (project: ProjectItem) => {
    setOpenMenuId(null);
    setRenameProjectTarget(project);
    setRenameProjectValue(project.name);
  };

  const handleRenameProject = async (event: FormEvent) => {
    event.preventDefault();
    if (!renameProjectTarget) return;
    const trimmed = renameProjectValue.trim();
    if (!trimmed) {
      showToast('工程名称不能为空', 'info');
      return;
    }
    try {
      setBusyId(`rename-${renameProjectTarget.id}`);
      await window.milobid.projects.rename({ projectId: renameProjectTarget.id, name: trimmed });
      showToast('已重命名工程项目', 'success');
      setRenameProjectTarget(null);
      notifyProjectUpdated();
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '重命名失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const handleDeleteProject = async (project: ProjectItem) => {
    setOpenMenuId(null);
    if (projects.length <= 1) {
      showToast('至少需要保留 1 个工程项目', 'error');
      return;
    }
    const docTip =
      project.documentCount && project.documentCount > 0
        ? `以及项目内 ${project.documentCount} 份方案/文本`
        : '';
    if (!window.confirm(`确定删除工程「${project.name}」？\n\n该工程的招标资料${docTip}与导出成品都会一并移除。`)) {
      return;
    }
    try {
      setBusyId(`del-${project.id}`);
      await window.milobid.projects.remove({ projectId: project.id });
      showToast(`已删除工程「${project.name}」`, 'success');
      if (project.id === activeProject?.id) {
        const next = projects.find((p) => p.id !== project.id);
        if (next) {
          await window.milobid.projects.select({ projectId: next.id });
          setProjectId(next.id);
        }
      } else {
        notifyProjectUpdated();
      }
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '删除工程失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  // --- 项目内方案/文本级操作 ---

  const handleOpenDocument = async (doc: BidDocumentSummary, targetStep?: TechnicalPlanStep) => {
    if (busyId) return;
    try {
      setBusyId(`doc-${doc.id}`);
      if (window.milobid?.documents?.activate) {
        const res = await window.milobid.documents.activate(doc.id);
        if (res.targetSection === 'feasibility-report') {
          onSectionChange('feasibility-report');
          return;
        }
      }
      if (targetStep && window.milobid?.technicalPlan?.updateStep) {
        await window.milobid.technicalPlan.updateStep(targetStep).catch(() => undefined);
      }
      onSectionChange('technical-plan');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '进入方案失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const handleDocumentCreated = (res: ActivateBidDocumentResponse) => {
    void loadDashboard(true);
    if (res.targetSection === 'feasibility-report') {
      onSectionChange('feasibility-report');
    } else {
      onSectionChange('technical-plan');
    }
  };

  const openCreateDocModal = (mode: 'blank' | 'clone' = 'blank', sourceId = '') => {
    setOpenMenuId(null);
    setCreateDocMode(mode);
    setCreateDocSourceId(sourceId);
    setCreateDocOpen(true);
  };

  const openEditDocModal = (doc: BidDocumentSummary) => {
    setOpenMenuId(null);
    setEditDocTarget(doc);
    setEditDocName(doc.name);
    setEditDocStatus(doc.status);
    setEditDocFormat(doc.bidFormatMode);
    setEditDocNote(doc.strategyNote || '');
  };

  const handleSaveDocEdit = async (event: FormEvent) => {
    event.preventDefault();
    if (!editDocTarget || !window.milobid?.documents?.update) return;
    const trimmed = editDocName.trim();
    if (!trimmed) {
      showToast('方案名称不能为空', 'info');
      return;
    }
    try {
      setBusyId(`edit-doc-${editDocTarget.id}`);
      await window.milobid.documents.update(editDocTarget.id, {
        name: trimmed,
        status: editDocStatus,
        bidFormatMode: editDocTarget.docType === 'technical_plan' ? undefined : editDocFormat,
        strategyNote: editDocNote.trim(),
      });
      showToast('已更新方案信息', 'success');
      setEditDocTarget(null);
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '更新方案失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const handleSetPrimaryDoc = async (doc: BidDocumentSummary) => {
    setOpenMenuId(null);
    if (!window.milobid?.documents?.setPrimary || busyId) return;
    try {
      setBusyId(`primary-${doc.id}`);
      await window.milobid.documents.setPrimary(doc.id);
      showToast(`已将「${doc.name}」设为主投标版本`, 'success');
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '设置主方案失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const handleDeleteDocument = async (doc: BidDocumentSummary) => {
    setOpenMenuId(null);
    if (!window.milobid?.documents?.delete || busyId) return;
    if (documents.length <= 1) {
      showToast('项目内至少保留 1 份方案或文本；如需删除整个工程请切换到「全部工程项目」', 'info');
      return;
    }
    if (!window.confirm(`确定删除方案「${doc.name}」？\n\n项目共享的招标文件、评分细则与全局工程事实不会被删除。`)) {
      return;
    }
    try {
      setBusyId(`del-doc-${doc.id}`);
      await window.milobid.documents.delete(doc.id);
      showToast(`已删除「${doc.name}」`, 'success');
      await loadDashboard(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '删除方案失败', 'error');
    } finally {
      setBusyId('');
    }
  };

  const documentWithProgress = (doc: BidDocumentSummary) =>
    doc.outlineNodeCount > 0 || doc.contentCount > 0 || doc.hasExportedWord || doc.runningTasks > 0;
  const hasSavedWork = documents.some(documentWithProgress);
  const findTechnical = (f: ProjectFoundation) => {
    const candidates = documents.filter(doc => doc.docType === 'technical_plan' && doc.status !== 'archived'
      && (doc.bidSectionId || '') === f.sectionId && (doc.bidSectionTitle || '') === f.sectionTitle);
    return candidates.find(doc => doc.isActive) || candidates.find(doc => doc.isPrimary) || candidates[0];
  };
  const startWriting = async (f: ProjectFoundation) => {
    if (busyId) return;
    const doc = findTechnical(f);
    if (doc) return handleOpenDocument(doc);
    setBusyId('__technical__');
    try {
      if (!window.milobid.documents) throw new Error("项目文稿服务不可用");
      const created = await window.milobid.documents.create({
        name: (f.sectionTitle ? f.sectionTitle + ' · 技术标' : '技术标主方案').slice(0, 100),
        mode: 'blank', docType: 'technical_plan', bidSectionId: f.sectionId, bidSectionTitle: f.sectionTitle,
        bidFormatMode: f.rules?.format || 'open', targetPages: f.rules?.pageLimit || 0, activate: true,
      });
      handleDocumentCreated(created);
    } catch (e) {
      showToast(e instanceof Error ? e.message : '新建技术标失败', 'error');
      void loadDashboard(true);
    } finally { setBusyId(''); }
  };

  const tenderFiles = activeProject?.tenderFileCount || (activeProject?.tenderFileName ? 1 : 0);

  return (
    <div className="mb-dashboard mb-dashboard-v2">
      {projects.length > 0 && <header className="mb-dash-header mb-dash-header-tabs">
        <div className="mb-dash-tab-bar" role="tablist" aria-label="工程项目视图切换">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'workspace'}
            className={`mb-dash-tab${activeTab === 'workspace' ? ' is-active' : ''}`}
            onClick={() => setActiveTab('workspace')}
          >
            当前工程工作台
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'projects'}
            className={`mb-dash-tab${activeTab === 'projects' ? ' is-active' : ''}`}
            onClick={() => setActiveTab('projects')}
          >
            全部工程项目
            <span className="mb-dash-tab-count">{projects.length}</span>
          </button>
        </div>
      </header>}

      {loading ? (
        <div className="mb-dash-loading">正在加载工程项目与方案工作台...</div>
      ) : loadError ? (
        <section className="mb-dash-panel mb-project-onboarding">
          <h1>工程项目读取失败</h1>
          <button type="button" className="primary-action" onClick={() => void loadDashboard()}>重新加载</button>
        </section>
      ) : !activeProject ? (
        <section className="mb-dash-panel mb-project-onboarding" aria-label="首次创建工程">
          <h1>新建你的第一个工程项目</h1>
          <p>创建后上传主招标文件，核对本标段招标要求，再开始编制标书。</p>
          <button type="button" className="primary-action" onClick={openCreateProjectModal}>新建工程项目</button>
        </section>
      ) : activeTab === 'workspace' ? (
        <>
          {/* 轻量化当前工程页头（去掉冗余横幅卡片与重复按钮） */}
          <section className="mb-project-header" aria-label="当前工程概况">
            <div className="mb-project-header-title-row">
              <h1>{activeProject.name}</h1>
              <button
                type="button"
                className="mb-icon-ghost-btn"
                onClick={() => openRenameProject(activeProject)}
                title="重命名当前工程"
                aria-label="重命名当前工程"
              >
                <PencilIcon />
              </button>
              {latestEval?.status === 'completed' ? (
                <span className="mb-pill is-stage-done">
                  最新模拟评标 {latestEval.normalizedScore.toFixed(1)} 分
                </span>
              ) : null}
            </div>
            <p className="mb-project-header-meta">
              <span>{documents.length} 份方案 / 文本</span>
              <span aria-hidden="true">·</span>
              <span>
                {activeProject.tenderFileName
                  ? `共享招标资料：${activeProject.tenderFileName}${tenderFiles > 1 ? ` 等 ${tenderFiles} 份` : ''}`
                  : '尚未上传招标文件'}
              </span>
              <span aria-hidden="true">·</span>
              <span>更新于 {formatDate(activeProject.updatedAt)}</span>
            </p>
          </section>

          <ProjectFoundationPanel
            key={activeProject.id}
            onMaterialsChanged={() => void loadDashboard(true)}
            onReadyChange={setFoundationReady}
            onStartWriting={startWriting}
            startLabel={f => { const doc = findTechnical(f); return doc ? '继续技术标 · ' + doc.name : '开始编制技术标'; }}
            busy={Boolean(busyId)}
          />

          {(hasSavedWork || foundationReady) && (
          <section className="mb-dash-panel" aria-label="本项目方案与文本">
            <div className="mb-panel-head mb-doc-matrix-head">
              <div>
                <h2>本项目方案与文本</h2>
                <span>
                  技术标可复制为多个方案，商务、专项等文稿按需创建
                  {documents.length >= 2 ? (
                    <>
                      {' · '}
                      <button
                        type="button"
                        className="mb-inline-text-link"
                        onClick={() => onSectionChange('ai-evaluation')}
                      >
                        多方案评标对比 →
                      </button>
                    </>
                  ) : null}
                </span>
              </div>
              {foundationReady && <div className="mb-doc-matrix-actions">
                <button
                  type="button"
                  className="secondary-action"
                  onClick={() => openCreateDocModal('blank')}
                >
                  ＋ 其他文稿或新方案
                </button>
              </div>}
            </div>

            {/* 6 类文档筛选条 */}
            <div className="mb-doc-filter-bar" role="tablist" aria-label="按文档类型筛选">
              <button
                type="button"
                className={`mb-filter-chip${docTypeFilter === 'all' ? ' is-active' : ''}`}
                onClick={() => setDocTypeFilter('all')}
              >
                全部 ({documents.length})
              </button>
              {DOC_TYPE_OPTIONS.map((opt) => {
                const cnt = docCountsByType[opt.value] || 0;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    className={`mb-filter-chip${docTypeFilter === opt.value ? ' is-active' : ''}`}
                    onClick={() => setDocTypeFilter(opt.value)}
                  >
                    {opt.shortLabel}
                    {cnt > 0 ? ` (${cnt})` : ''}
                  </button>
                );
              })}
            </div>

            {/* 方案与文本卡片网格 */}
            {filteredDocuments.length > 0 ? (
              <div className="mb-doc-grid">
                {filteredDocuments.map((doc) => {
                  const prog = resolveDocumentProgress(doc);
                  const statusMeta = DOC_STATUS_META[doc.status] || DOC_STATUS_META.draft;
                  const isFeas = doc.docType === 'feasibility_report';
                  const menuKey = `doc-${doc.id}`;
                  return (
                    <article
                      key={doc.id}
                      className={`mb-doc-card${doc.isActive ? ' is-active' : ''}${doc.isPrimary ? ' is-primary' : ''}`}
                    >
                      <div className="mb-doc-card-top">
                        <div className="mb-doc-meta-lead">
                          <span className="mb-doc-type-eyebrow">
                            {getDocTypeShortLabel(doc.docType)}
                            {!isFeas ? ` · ${doc.bidFormatMode === 'blind' ? '暗标' : '明标'}` : ''}
                          </span>
                          {doc.isPrimary ? <span className="mb-pill is-gold">主投标版</span> : null}
                          {doc.isActive && !isFeas ? <span className="mb-pill is-accent">当前编辑</span> : null}
                          <span className={`mb-doc-status-dot is-${statusMeta.tone}`}>{statusMeta.label}</span>
                        </div>

                        <Popover.Root
                          open={openMenuId === menuKey}
                          onOpenChange={(nextOpen) => setOpenMenuId(nextOpen ? menuKey : null)}
                        >
                          <Popover.Trigger asChild>
                            <button
                              type="button"
                              className="mb-card-more-btn"
                              aria-label={`更多操作：${doc.name}`}
                              title="更多操作"
                            >
                              <MoreDotsIcon />
                            </button>
                          </Popover.Trigger>
                          <Popover.Portal>
                            <Popover.Content
                              className="mb-card-menu-popover"
                              side="bottom"
                              align="end"
                              sideOffset={4}
                              collisionPadding={12}
                            >
                              <button
                                type="button"
                                className="mb-card-menu-item"
                                onClick={() => openEditDocModal(doc)}
                              >
                                编辑方案信息
                              </button>
                              {!isFeas ? (
                                <button
                                  type="button"
                                  className="mb-card-menu-item"
                                  onClick={() => openCreateDocModal('clone', doc.id)}
                                >
                                  克隆派生新方案
                                </button>
                              ) : null}
                              {!doc.isPrimary ? (
                                <button
                                  type="button"
                                  className="mb-card-menu-item"
                                  disabled={Boolean(busyId)}
                                  onClick={() => void handleSetPrimaryDoc(doc)}
                                >
                                  设为主投标版
                                </button>
                              ) : null}
                              {documents.length > 1 ? (
                                <>
                                  <div className="mb-card-menu-sep" />
                                  <button
                                    type="button"
                                    className="mb-card-menu-item is-danger"
                                    disabled={Boolean(busyId)}
                                    onClick={() => void handleDeleteDocument(doc)}
                                  >
                                    删除方案
                                  </button>
                                </>
                              ) : null}
                            </Popover.Content>
                          </Popover.Portal>
                        </Popover.Root>
                      </div>

                      <div className="mb-doc-card-body">
                        <h3 title={doc.name}>{doc.name}</h3>
                        <p className="mb-doc-strategy">
                          {doc.strategyNote || (isFeas ? '项目可行性研究报告编制文稿' : '复用项目招标资料与评分细则独立编制')}
                        </p>

                        <div className="mb-project-progress">
                          <div className="mb-project-progress-row">
                            <span>
                              {prog.aiTotal > 0
                                ? `${prog.aiCompleted} / ${prog.aiTotal} 节已成文`
                                : '待生成大纲'}
                            </span>
                            <span>
                              {prog.estimatedPages > 0
                                ? `约 ${prog.estimatedPages} 页 · ${formatWanWords(doc.totalWords)} 万字`
                                : doc.targetPages > 0
                                  ? `目标 ${doc.targetPages} 页`
                                  : ''}
                            </span>
                          </div>
                          <div className="mb-progress-track">
                            <span style={{ width: `${prog.percent}%` }} />
                          </div>
                        </div>
                      </div>

                      <div className="mb-doc-card-foot">
                        <div className="mb-doc-metrics">
                          {typeof doc.latestScore === 'number' ? (
                            <span className="mb-doc-metric is-score">{doc.latestScore.toFixed(1)} 分</span>
                          ) : null}
                          {doc.hasExportedWord ? (
                            <span className="mb-doc-metric is-ok">已导出 Word</span>
                          ) : null}
                          {doc.consistencyIssueCount > 0 ? (
                            <span className="mb-doc-metric is-warn">{doc.consistencyIssueCount} 项待核对</span>
                          ) : null}
                          <span className="mb-doc-metric-time">更新于 {formatDate(doc.updatedAt)}</span>
                        </div>

                        <button
                          type="button"
                          className={`mb-card-enter-btn${doc.isActive ? ' is-current' : ''}`}
                          disabled={Boolean(busyId) || (!foundationReady && !documentWithProgress(doc))}
                          onClick={() => void handleOpenDocument(doc)}
                        >
                          {busyId === `doc-${doc.id}` ? '切换中...' : doc.isActive ? '继续编制 →' : '进入编制 →'}
                        </button>
                      </div>
                    </article>
                  );
                })}
              </div>
            ) : (
              <div className="mb-dash-empty-box">
                <p>当前分类下暂无方案或文本</p>
                <div className="mb-dash-empty-actions">
                  {docTypeFilter !== 'all' ? (
                    <button
                      type="button"
                      className="secondary-action"
                      onClick={() => setDocTypeFilter('all')}
                    >
                      查看全部分类
                    </button>
                  ) : null}
                </div>
              </div>
            )}
          </section>
          )}
        </>
      ) : (
        /* Tab 2：全部工程项目管理页（新建独立工程项目唯一主入口归口于此） */
        <section className="mb-dash-panel" aria-label="全部工程项目列表">
          <div className="mb-panel-head mb-projects-mgr-head">
            <div>
              <h2>全部工程项目</h2>
              <span>每个工程项目的招标资料、评分解析、全局事实与方案集合完全隔离；可在此切换、改名或删除</span>
            </div>
            <div className="mb-projects-mgr-tools">
              <input
                type="search"
                className="mb-search-input"
                value={projectSearch}
                onChange={(e) => setProjectSearch(e.target.value)}
                placeholder="搜索工程名称或招标文件名..."
              />
              <button
                type="button"
                className="primary-action"
                onClick={openCreateProjectModal}
              >
                + 新建工程项目
              </button>
            </div>
          </div>

          {filteredProjects.length > 0 ? (
            <div className="mb-project-manage-grid">
              {filteredProjects.map((project) => {
                const isCurrent = project.id === activeProject?.id;
                const prog = resolveProjectPercent(project);
                const menuKey = `proj-${project.id}`;
                return (
                  <article
                    key={project.id}
                    className={`mb-project-card${isCurrent ? ' is-current' : ''}`}
                  >
                    <div className="mb-project-card-top">
                      <h3 title={project.name}>{project.name}</h3>
                      <div className="mb-project-card-top-right">
                        <span className={`mb-pill is-stage-${prog.tone}`}>{prog.percent}%</span>
                        <Popover.Root
                          open={openMenuId === menuKey}
                          onOpenChange={(nextOpen) => setOpenMenuId(nextOpen ? menuKey : null)}
                        >
                          <Popover.Trigger asChild>
                            <button
                              type="button"
                              className="mb-card-more-btn"
                              aria-label={`更多操作：${project.name}`}
                              title="更多操作"
                            >
                              <MoreDotsIcon />
                            </button>
                          </Popover.Trigger>
                          <Popover.Portal>
                            <Popover.Content
                              className="mb-card-menu-popover"
                              side="bottom"
                              align="end"
                              sideOffset={4}
                              collisionPadding={12}
                            >
                              <button
                                type="button"
                                className="mb-card-menu-item"
                                onClick={() => openRenameProject(project)}
                              >
                                重命名工程
                              </button>
                              {projects.length > 1 ? (
                                <>
                                  <div className="mb-card-menu-sep" />
                                  <button
                                    type="button"
                                    className="mb-card-menu-item is-danger"
                                    disabled={Boolean(busyId)}
                                    onClick={() => void handleDeleteProject(project)}
                                  >
                                    删除工程项目
                                  </button>
                                </>
                              ) : null}
                            </Popover.Content>
                          </Popover.Portal>
                        </Popover.Root>
                      </div>
                    </div>

                    <div className="mb-project-tags">
                      {isCurrent ? <span className="mb-pill is-accent">当前工作区</span> : null}
                      <span className="mb-pill is-neutral">
                        {project.documentCount || 1} 份方案/文本
                      </span>
                      <span className="mb-pill is-neutral">{prog.label}</span>
                    </div>

                    <div className="mb-project-file" title={project.tenderFileName || '尚未导入招标文件'}>
                      {project.tenderFileName ? `招标文件：${project.tenderFileName}` : '尚未导入招标文件'}
                    </div>

                    <div className="mb-progress-track">
                      <span style={{ width: `${prog.percent}%` }} />
                    </div>

                    <div className="mb-project-card-foot mb-project-manage-foot">
                      <span className="mb-doc-metric-time is-left">更新于 {formatDate(project.updatedAt)}</span>
                      <button
                        type="button"
                        className={`mb-card-enter-btn${isCurrent ? ' is-current' : ''}`}
                        disabled={Boolean(busyId)}
                        onClick={() => void handleSwitchProject(project)}
                      >
                        {busyId === project.id ? '切换中...' : isCurrent ? '进入工作台 →' : '切换并进入 →'}
                      </button>
                    </div>
                  </article>
                );
              })}
            </div>
          ) : (
            <div className="mb-dash-empty-box">
              <p>未找到匹配的工程项目</p>
              <button
                type="button"
                className="secondary-action"
                onClick={() => setProjectSearch('')}
              >
                清除搜索条件
              </button>
            </div>
          )}
        </section>
      )}

      {/* 弹窗 1：新建独立工程项目 */}
      <AppDialog
        open={createProjectOpen}
        onOpenChange={setCreateProjectOpen}
        title="新建工程项目"
        description="填写工程名称，创建后进入招标资料上传。"
        preventClose={busyId === '__create_project__'}
        actions={
          <>
            <button type="button" className="secondary-action" onClick={() => setCreateProjectOpen(false)} disabled={busyId === '__create_project__'}>
              取消
            </button>
            <button
              type="submit"
              form="mb-create-project-form"
              className="primary-action"
              disabled={busyId === '__create_project__'}
            >
              {busyId === '__create_project__' ? '创建中...' : '创建并上传资料'}
            </button>
          </>
        }
      >
        <form id="mb-create-project-form" onSubmit={(e) => void handleCreateProject(e)}>
          <label className="mb-form-field">
            <span>工程项目名称 *</span>
            <AppInput
              type="text"
              maxLength={100}
              value={newProjectName}
              onChange={(e) => setNewProjectName(e.target.value)}
              placeholder="例如：合肥高新区市政道路升级改造工程"
              autoFocus
              required
            />
          </label>
        </form>
      </AppDialog>

      {/* 弹窗 2：重命名工程项目 */}
      <AppDialog
        open={Boolean(renameProjectTarget)}
        onOpenChange={(open) => {
          if (!open) setRenameProjectTarget(null);
        }}
        kicker="工程管理"
        title="重命名工程项目"
        description="保存后，侧边栏、面包屑和工程项目页将显示新名称。"
        actions={
          <>
            <button type="button" className="secondary-action" onClick={() => setRenameProjectTarget(null)}>
              取消
            </button>
            <button
              type="submit"
              form="mb-rename-project-form"
              className="primary-action"
              disabled={Boolean(busyId)}
            >
              保存名称
            </button>
          </>
        }
      >
        <form id="mb-rename-project-form" onSubmit={(e) => void handleRenameProject(e)}>
          <label className="mb-form-field">
            <span>新工程名称 *</span>
            <input
              type="text"
              value={renameProjectValue}
              onChange={(e) => setRenameProjectValue(e.target.value)}
              autoFocus
              required
            />
          </label>
        </form>
      </AppDialog>

      {/* 弹窗 3：在本项目内新建/克隆方案与文本 */}
      <CreateDocumentDialog
        open={createDocOpen}
        onOpenChange={setCreateDocOpen}
        projectName={activeProject?.name || ''}
        existingDocs={documents}
        initialMode={createDocMode}
        initialSourceDocId={createDocSourceId}
        onCreated={handleDocumentCreated}
      />

      {/* 弹窗 4：编辑方案/文本元信息 */}
      <AppDialog
        open={Boolean(editDocTarget)}
        onOpenChange={(open) => {
          if (!open) setEditDocTarget(null);
        }}
        kicker="方案与文本设置"
        title="编辑方案信息"
        description="管理名称、状态与备注。技术标请在检查与交付页定稿。"
        actions={
          <>
            <button type="button" className="secondary-action" onClick={() => setEditDocTarget(null)}>
              取消
            </button>
            <button
              type="submit"
              form="mb-edit-doc-form"
              className="primary-action"
              disabled={Boolean(busyId)}
            >
              保存修改
            </button>
          </>
        }
      >
        <form id="mb-edit-doc-form" className="mb-doc-create-form" onSubmit={(e) => void handleSaveDocEdit(e)}>
          <label className="mb-form-field">
            <span>方案 / 文本名称 *</span>
            <input
              type="text"
              value={editDocName}
              onChange={(e) => setEditDocName(e.target.value)}
              autoFocus
              required
            />
          </label>

          <div className="mb-doc-row-2">
            <label className="mb-form-field">
              <span>当前状态</span>
              <AppSelect
                value={editDocStatus}
                onValueChange={(val) => setEditDocStatus(val as BidDocumentStatus)}
                aria-label="当前状态"
                options={[
                  { value: 'draft', label: '草稿' },
                  { value: 'candidate', label: '候选方案' },
                  { value: 'final', label: '已定稿', disabled: editDocTarget?.docType === 'technical_plan' },
                  { value: 'archived', label: '已归档' },
                ]}
              />
            </label>

            {editDocTarget?.docType !== 'feasibility_report' && editDocTarget?.docType !== 'technical_plan' ? (
              <div className="mb-form-field">
                <span>版式模式</span>
                <div className="mb-segmented">
                  <button
                    type="button"
                    className={editDocFormat === 'open' ? 'is-active' : ''}
                    onClick={() => setEditDocFormat('open')}
                  >
                    明标
                  </button>
                  <button
                    type="button"
                    className={editDocFormat === 'blind' ? 'is-active' : ''}
                    onClick={() => setEditDocFormat('blind')}
                  >
                    暗标
                  </button>
                </div>
              </div>
            ) : null}
          </div>

          <label className="mb-form-field">
            <span>策略说明</span>
            <textarea
              rows={2}
              value={editDocNote}
              onChange={(e) => setEditDocNote(e.target.value)}
              placeholder="记录本方案的核心亮点、目标页数或适用标段..."
            />
          </label>
        </form>
      </AppDialog>
    </div>
  );
}

function PencilIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 20h9" />
      <path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z" />
    </svg>
  );
}

function MoreDotsIcon() {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="5" cy="12" r="1.4" fill="currentColor" />
      <circle cx="12" cy="12" r="1.4" fill="currentColor" />
      <circle cx="19" cy="12" r="1.4" fill="currentColor" />
    </svg>
  );
}


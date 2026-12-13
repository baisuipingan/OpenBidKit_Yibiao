import { useCallback, useEffect, useState } from 'react';
import { onWebEventReconnect } from '../../../shared/bridge/web';
import { useToast } from '../../../shared/ui';
import BidAnalysisPage from '../../technical-plan/pages/BidAnalysisPage';
import DocumentAnalysisPage from '../../technical-plan/pages/DocumentAnalysisPage';
import { isProjectFoundationReady } from '../../technical-plan/services/projectFoundation';
import RequirementsReview from './RequirementsReview';
import type { ProjectFoundation, TechnicalPlanState } from '../../technical-plan/types';

type FoundationTab = 'materials' | 'analysis';

const tabs: { id: FoundationTab; title: string; guide: string; requirement?: string }[] = [
  { id: 'materials', title: '招标资料与标段', guide: '待上传主招标文件' },
  { id: 'analysis', title: '核对招标要求', guide: '待提取评分、风险、格式和工程信息', requirement: '解析主招标文件后开放' },
];

interface ProjectFoundationPanelProps {
  onMaterialsChanged: () => void;
  onReadyChange: (ready: boolean) => void;
  onStartWriting: (foundation: ProjectFoundation) => void;
  startLabel: (foundation: ProjectFoundation) => string;
  busy: boolean;
}

export default function ProjectFoundationPanel({
  onMaterialsChanged, onReadyChange, onStartWriting, startLabel, busy,
}: ProjectFoundationPanelProps) {
  const { showToast } = useToast();
  const [state, setState] = useState<TechnicalPlanState>();
  const [reviewTab, setReviewTab] = useState<FoundationTab | null>(() => {
    const tab = sessionStorage.getItem('milobid.reviewTab');
    sessionStorage.removeItem('milobid.reviewTab');
    return tab === 'analysis' || tab === 'materials' ? tab : null;
  });
  const [scoringDirty, setScoringDirty] = useState(false);
  const [tenderMarkdown, setTenderMarkdown] = useState('');
  const [loadError, setLoadError] = useState(false);
  const foundation = state?.projectFoundation;
  const analysisRunning = ['running', 'pausing'].includes(state?.bidAnalysisTask?.status || '')
    || ['running', 'pausing'].includes(state?.bidSectionExtractionTask?.status || '');
  const canAnalyze = Boolean(foundation?.hasMaterials);
  const needsScope = foundation?.scopeReady === false;
  const ready = isProjectFoundationReady(foundation) && !analysisRunning;
  const currentTab: FoundationTab | null = !canAnalyze ? 'materials'
    : ready ? null : 'analysis';
  const stepEnabled = { materials: true, analysis: canAnalyze };
  const tab = reviewTab && stepEnabled[reviewTab] ? reviewTab : currentTab;

  useEffect(() => onReadyChange(ready), [onReadyChange, ready]);

  const refresh = useCallback(async () => {
    try {
      setState(await window.milobid.technicalPlan.loadState());
      setLoadError(false);
    } catch {
      setLoadError(true);
    }
  }, []);

  useEffect(() => {
    void refresh();
    return window.milobid.tasks.onTaskEvent<TechnicalPlanState>(event => {
      if (event.task?.type !== 'bid-analysis' && event.task?.type !== 'bid-section-extraction') return;
      const patch = event.technicalPlanPatch || event.technicalPlan;
      if (patch) {
        setState(prev => prev ? {
          ...prev,
          ...patch,
          bidAnalysisTasks: { ...prev.bidAnalysisTasks, ...patch.bidAnalysisTasks },
        } : prev);
      }
      if (event.task.status !== 'running' && event.task.status !== 'pausing') void refresh();
    });
  }, [refresh]);

  useEffect(() => onWebEventReconnect(() => {
    if (analysisRunning) void refresh();
  }), [analysisRunning, refresh]);

  useEffect(() => {
    if (tab !== 'materials' || !state?.tenderFile || state.tenderFiles?.length) return;
    let active = true;
    void window.milobid.technicalPlan.readTenderMarkdown().then(markdown => {
      if (active) setTenderMarkdown(markdown);
    }).catch(error => {
      if (active) showToast(error instanceof Error ? error.message : '读取招标资料失败', 'error');
    });
    return () => { active = false; };
  }, [tab, state?.tenderFile, state?.tenderFiles?.length, showToast]);

  const completed = { materials: canAnalyze, analysis: ready };
  const status = {
    materials: canAnalyze ? '已导入 ' + (state?.tenderFiles?.length || 1) + ' 份资料' : '',
    analysis: ready ? '已核对' : analysisRunning ? '正在解析'
      : needsScope && canAnalyze ? '待确认投标范围'
        : foundation?.analysisReady ? '待对照原文核对' : '',
  };

  return (
    <section className="mb-dash-panel mb-shared-foundation" aria-labelledby="mb-foundation-title">
      <h2 id="mb-foundation-title" className="mb-foundation-title">技术标编制准备</h2>
      {!state && !loadError ? (
        <div className="mb-dash-loading" role="status" aria-live="polite">正在读取招标资料与核对进度...</div>
      ) : (
        <>
          <div className="mb-foundation-grid" role="group" aria-label="编制准备进度">
            {tabs.map(({ id, title, guide, requirement }, index) => (
              <button
                type="button"
                className={`mb-foundation-card${currentTab === id ? ' is-current' : ''}${tab === id ? ' is-open' : ''}${completed[id] ? ' is-complete' : ''}`}
                key={id}
                aria-current={state && currentTab === id ? 'step' : undefined}
                aria-expanded={tab === id}
                disabled={!state || !stepEnabled[id]}
                onClick={() => setReviewTab(tab === id ? null : id)}
              >
                <span className="mb-foundation-step" aria-hidden="true">{completed[id] ? '✓' : index + 1}</span>
                <span className="mb-foundation-copy">
                  <strong>{title}</strong>
                  <span>{!stepEnabled[id] ? requirement : status[id] || guide}</span>
                </span>
              </button>
            ))}
          </div>
          {foundation?.reviewRequired && (
            <p className="mb-foundation-review" role="status">项目资料有更新，请重新核对评分办法与工程事实，并复核已有大纲和正文。已编写的稿件仍可打开。</p>
          )}
          {ready && foundation && !tab && (
            <div className="mb-panel-head mb-foundation-ready">
              <div>
                <h2>招标要求已确认</h2>
                {foundation?.sectionTitle && <span>{foundation.sectionTitle}</span>}
              </div>
              <button type="button" className="primary-action" disabled={busy} onClick={() => onStartWriting(foundation)}>{startLabel(foundation)}</button>
            </div>
          )}
          {loadError && <p role="alert">读取项目底料失败。 <button type="button" className="text-button" onClick={() => void refresh()}>重试</button></p>}
        </>
      )}
      {tab === 'materials' && state && (
        <DocumentAnalysisPage
          tenderFile={state.tenderFile}
          tenderFiles={state.tenderFiles || []}
          hasMainTender={canAnalyze}
          tenderMarkdown={tenderMarkdown}
          onFileImported={(next, markdown) => {
            setState(next);
            setTenderMarkdown(markdown);
            setReviewTab(null);
            onMaterialsChanged();
          }}
          onProceedNext={canAnalyze ? () => setReviewTab('analysis') : undefined}
        />
      )}
      {tab === 'analysis' && state && (
        <div className="mb-foundation-editor">
          <BidAnalysisPage
            key={`${foundation?.sectionId || ''}:${state.tenderFile?.originalContentHash || state.tenderFile?.contentHash || ''}`}
            stepNumber="02"
            hasTenderFile={canAnalyze}
            mode={state.bidAnalysisMode}
            outlineMode="standalone-technical"
            selectedTaskIds={state.bidAnalysisSelectedTaskIds}
            bidSectionMode={state.bidSectionMode}
            bidSectionAutoEnabled={state.bidSectionAutoEnabled}
            bidSectionAutoMode={state.bidSectionAutoMode}
            bidSections={state.bidSections}
            bidSectionExtractionTask={state.bidSectionExtractionTask}
            bidSectionExtractionStatus={state.bidSectionExtractionStatus}
            bidSectionExtractionError={state.bidSectionExtractionError}
            selectedSectionTitle={state.tenderFile?.selectedSectionTitle}
            tasks={state.bidAnalysisTasks}
            task={state.bidAnalysisTask}
            progress={state.bidAnalysisProgress}
            scoringPoints={state.scoringPoints}
            technicalScoring={state.technicalScoring}
            scoringRevision={foundation?.analysisRevision}
            onProgressChange={progress => setState(prev => prev ? { ...prev, bidAnalysisProgress: progress } : prev)}
            onConfigSaved={setState}
            onScoringDirtyChange={setScoringDirty}
            needsScope={needsScope}
            renderReview={foundation?.analysisReady && foundation.scopeReady && !analysisRunning ? scoring => (
              <RequirementsReview state={state} foundation={foundation} scoring={scoring} disabled={busy} dirty={scoringDirty}
                onConfirmed={next => {
                  setState(next);
                  setReviewTab(null);
                  if (next.projectFoundation && isProjectFoundationReady(next.projectFoundation)) onStartWriting(next.projectFoundation);
                }} />
            ) : undefined}
          />
        </div>
      )}
    </section>
  );
}

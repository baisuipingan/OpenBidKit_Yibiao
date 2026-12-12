import { useCallback, useEffect, useMemo, useState } from 'react';
import { onWebEventReconnect } from '../../../shared/bridge/web';
import { AppField, AppTextarea, useToast } from '../../../shared/ui';
import BidAnalysisPage from '../../technical-plan/pages/BidAnalysisPage';
import DocumentAnalysisPage from '../../technical-plan/pages/DocumentAnalysisPage';
import { buildProjectFoundationDraft, isProjectFoundationReady, MAX_PROJECT_FACTS_LENGTH } from '../../technical-plan/services/projectFoundation';
import { bidAnalysisTasks } from '../../technical-plan/services/bidAnalysisWorkflow';
import type { ProjectFoundation, TechnicalPlanState } from '../../technical-plan/types';

type FoundationTab = 'materials' | 'analysis' | 'facts';

const tabs: { id: FoundationTab; title: string; guide: string; requirement?: string }[] = [
  { id: 'materials', title: '招标资料', guide: '待上传主招标文件' },
  { id: 'analysis', title: '核对评分与废标项', guide: '待提取评分和废标条款', requirement: '解析主招标文件后开放' },
  { id: 'facts', title: '确认工程信息', guide: '待核对工程事实', requirement: '核对评分与废标项后开放' },
];

interface FactsEditorProps {
  state: TechnicalPlanState;
  foundation: ProjectFoundation;
  aiDraft: string;
  onSaved: (state: TechnicalPlanState) => void;
  onReviewAnalysis: () => void;
}

function FactsEditor({ state, foundation, aiDraft, onSaved, onReviewAnalysis }: FactsEditorProps) {
  const { showToast } = useToast();
  const [facts, setFacts] = useState(() => foundation.facts.trim() ? foundation.facts : aiDraft);
  const [usingAiDraft, setUsingAiDraft] = useState(() => !foundation.facts.trim() && Boolean(aiDraft));
  const [draftRevision, setDraftRevision] = useState(foundation.revision);
  const [saving, setSaving] = useState(false);
  const overview = state.bidAnalysisTasks.projectOverview?.content?.trim();
  const delivery = state.bidAnalysisTasks.deliveryAndServiceRequirements?.content?.trim();
  const ready = isProjectFoundationReady(foundation);
  const analysisRunning = ['running', 'pausing'].includes(state.bidAnalysisTask?.status || '')
    || ['running', 'pausing'].includes(state.bidSectionExtractionTask?.status || '');
  const dirty = facts.trim() !== foundation.facts;
  const outdatedDraft = dirty && draftRevision !== foundation.revision;
  const missing = bidAnalysisTasks.filter(({ id }) => foundation.missingAnalysis.includes(id)).map(({ label }) => label);

  const save = async (confirm: boolean) => {
    setSaving(true);
    try {
      const next = await window.milobid.technicalPlan.saveProjectFoundation({
        revision: dirty ? draftRevision : foundation.revision,
        facts: facts.trim(),
        confirm,
      });
      onSaved(next);
      setFacts(next.projectFoundation?.facts || '');
      setUsingAiDraft(false);
      setDraftRevision(next.projectFoundation?.revision || foundation.revision);
      showToast(confirm ? '项目底料已确认，可以生成大纲' : '工程事实底账草稿已保存', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存项目底料失败', 'error');
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className="mb-foundation-editor" aria-label="确认工程信息">
      <div className="mb-panel-head">
        <div>
          <h3>确认工程信息</h3>
          <span>{foundation.sectionTitle ? `当前标段 · ${foundation.sectionTitle}` : '当前范围 · 整个项目'}</span>
        </div>
        <button type="button" className="secondary-action" onClick={onReviewAnalysis}>核对评分与废标项</button>
      </div>
      <AppField
        label={usingAiDraft ? 'AI 整理的工程事实草稿' : '工程事实'}
        htmlFor="project-foundation-facts"
        hint={usingAiDraft
          ? '已带入当前投标范围的 AI 解析结果。请对照招标资料核对，补充资料名和页码，缺失或冲突的条目可标为待核实。'
          : '记录工程地点、规模、工期上限、工程量和现场约束。建议注明资料名和页码。资料缺失或相互冲突的条目可标为待核实。'}
      >
        <AppTextarea
          id="project-foundation-facts"
          rows={12}
          maxLength={MAX_PROJECT_FACTS_LENGTH}
          value={facts}
          disabled={saving}
          onChange={event => {
            if (!dirty) setDraftRevision(foundation.revision);
            setFacts(event.target.value);
          }}
          placeholder="例如：合同工期上限 180 天（招标文件第 12 页）"
        />
      </AppField>
      {Boolean(overview || delivery) && (
        <details className="mb-foundation-candidates">
          <summary>查看解析出的项目概况与交付要求</summary>
          {overview && <pre>{overview}</pre>}
          {delivery && <pre>{delivery}</pre>}
        </details>
      )}
      {!foundation.scopeReady && <p role="status">请先在评分办法中确认投标标段。</p>}
      {missing.length > 0 && <p role="status">待解析 {missing.join('、')}</p>}
      {outdatedDraft && (
        <p role="status">
          编辑期间底料有更新。核对当前标段和资料后，可将这份草稿应用到新版底料。
          {' '}<button type="button" className="text-button" onClick={() => setDraftRevision(foundation.revision)}>继续编辑当前版本</button>
        </p>
      )}
      <div className="mb-foundation-actions">
        <button type="button" className="secondary-action" disabled={saving || !dirty || outdatedDraft} onClick={() => void save(false)}>保存草稿</button>
        <button
          type="button"
          className="primary-action"
          disabled={saving || analysisRunning || outdatedDraft || !foundation.analysisConfirmed || !facts.trim() || (ready && !dirty)}
          onClick={() => void save(true)}
        >
          {ready && !dirty ? '工程信息已确认' : '确认工程信息并完成准备'}
        </button>
      </div>
    </section>
  );
}

interface ProjectFoundationPanelProps {
  onMaterialsChanged: () => void;
  onReadyChange: (ready: boolean) => void;
  onStartWriting: () => void;
  startLabel: string;
  busy: boolean;
}

export default function ProjectFoundationPanel({
  onMaterialsChanged, onReadyChange, onStartWriting, startLabel, busy,
}: ProjectFoundationPanelProps) {
  const { showToast } = useToast();
  const [state, setState] = useState<TechnicalPlanState>();
  const [reviewTab, setReviewTab] = useState<FoundationTab | null>(null);
  const [confirmingAnalysis, setConfirmingAnalysis] = useState(false);
  const [scoringDirty, setScoringDirty] = useState(false);
  const [tenderMarkdown, setTenderMarkdown] = useState('');
  const [loadError, setLoadError] = useState(false);
  const foundation = state?.projectFoundation;
  const analysisRunning = ['running', 'pausing'].includes(state?.bidAnalysisTask?.status || '')
    || ['running', 'pausing'].includes(state?.bidSectionExtractionTask?.status || '');
  const canAnalyze = Boolean(foundation?.hasMaterials);
  const needsScope = foundation?.scopeReady === false;
  const canEditFacts = Boolean(foundation?.analysisConfirmed && !analysisRunning);
  const bidResults = state?.bidAnalysisTasks;
  const savedFacts = foundation?.facts;
  const aiDraft = useMemo(() => canEditFacts && bidResults && !savedFacts?.trim()
    ? buildProjectFoundationDraft(bidResults) : '', [canEditFacts, bidResults, savedFacts]);
  const ready = isProjectFoundationReady(foundation) && !analysisRunning;
  const currentTab: FoundationTab | null = !canAnalyze ? 'materials'
    : !canEditFacts ? 'analysis' : ready ? null : 'facts';
  const stepEnabled = { materials: true, analysis: canAnalyze, facts: canEditFacts };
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

  const confirmAnalysis = async () => {
    if (!foundation?.analysisReady || !foundation.scopeReady || analysisRunning || scoringDirty) return;
    setConfirmingAnalysis(true);
    try {
      const next = await window.milobid.technicalPlan.saveProjectFoundation({
        revision: foundation.analysisRevision,
        confirmAnalysis: true,
      });
      setState(next);
      setReviewTab('facts');
      showToast('评分办法与废标项已确认', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '确认评分办法与废标项失败', 'error');
      void refresh();
    } finally {
      setConfirmingAnalysis(false);
    }
  };

  const completed = { materials: canAnalyze, analysis: canEditFacts, facts: ready };
  const status = {
    materials: canAnalyze ? `已导入 ${state?.tenderFiles?.length || 1} 份资料` : '',
    analysis: canEditFacts ? '已核对'
      : analysisRunning ? '正在解析'
        : needsScope && canAnalyze ? '待确认投标范围'
          : foundation?.analysisReady ? '待对照原文核对' : '',
    facts: ready ? '已确认' : '',
  };

  return (
    <section className="mb-dash-panel mb-shared-foundation" aria-labelledby="mb-foundation-title">
      <h2 id="mb-foundation-title" className="mb-foundation-title">项目共享底料</h2>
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
      {ready && (
        <div className="mb-panel-head mb-foundation-ready">
          <div>
            <h2>编制准备已完成</h2>
            {foundation?.sectionTitle && <span>{foundation.sectionTitle}</span>}
          </div>
          <button type="button" className="primary-action" disabled={busy} onClick={onStartWriting}>{startLabel}</button>
        </div>
      )}
      {loadError && <p role="alert">读取项目底料失败。 <button type="button" className="text-button" onClick={() => void refresh()}>重试</button></p>}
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
            outlineMode="response-file"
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
            nextAction={foundation?.analysisReady && foundation.scopeReady && !analysisRunning && (
              <button
                type="button"
                className="primary-action mb-stage-cta"
                disabled={confirmingAnalysis || scoringDirty}
                title={scoringDirty ? '请先保存评分点修改' : undefined}
                onClick={canEditFacts ? () => setReviewTab('facts') : () => void confirmAnalysis()}
              >
                {canEditFacts ? '查看工程信息' : confirmingAnalysis ? '正在确认…' : '确认并进入下一步'}
              </button>
            )}
          />
        </div>
      )}
      {tab === 'facts' && state && foundation && (
        <FactsEditor
          key={foundation.sectionId}
          state={state}
          foundation={foundation}
          aiDraft={aiDraft}
          onSaved={next => {
            setState(next);
            if (isProjectFoundationReady(next.projectFoundation)) setReviewTab(null);
          }}
          onReviewAnalysis={() => setReviewTab('analysis')}
        />
      )}
    </section>
  );
}

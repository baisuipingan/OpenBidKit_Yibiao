import PendingFields from '../../quality/PendingFields';
import { isClosed, type SpecialSummary } from '../../quality/deliveryStatus';
import DeliveryQuality from '../../quality/DeliveryQuality';
import * as Dialog from '@radix-ui/react-dialog';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import GlobalFactsPage from './GlobalFactsPage';
import { getDocumentId } from '../../../shared/bridge/web';
import DeliveryChecklist from '../components/DeliveryChecklist';
import type { DeliveryCheck } from '../types';
import QuickSetupCards from '../components/QuickSetupCards';
import AdvancedSettingsDrawer from '../components/AdvancedSettingsDrawer';
import { isProjectFoundationReady } from '../services/projectFoundation';
import OutlineEditPage from './OutlineEditPage';
import ContentEditPage from './ContentEditPage';
import ReviewAndDeliveryStage, { type ActiveConsistencyFixView } from './ReviewAndDeliveryStage';
import DocumentAdjustmentConversation from '../components/DocumentAdjustmentConversation';
import ScheduleChartEditor from '../components/ScheduleChartEditor';
import SiteLayoutEditor from '../components/SiteLayoutEditor';
import { useTechnicalPlanWorkflow } from '../hooks/useTechnicalPlanWorkflow';
import type { GenerationSettingsTab } from '../generationSettingsTabs';
import { getLeafContentStatus } from '../services/contentProgress';
import { trackPageView } from '../../../shared/analytics/analytics';
import { BridgeError } from '../../../shared/bridge/web';
import ProcessStepBar from '../../../shared/ui/ProcessStepBar';
import WordExportPreview from '../../../shared/ui/WordExportPreview';
import { AppDialog, FloatingToolbar, ProgressBar, ToolbarArrowLeftIcon, ToolbarDocumentIcon, ToolbarSparkleIcon, useToast } from '../../../shared/ui';
import type { BackgroundTaskState, BidFormatMode, BidTemplateInspection, BusinessFillReviewSubmission, ContentConsistencyIssue, ContentGenerationOptions, GlobalFactGroupState, GlobalFactsMode, ResolvedConsistencyIssueRecord, SaveOutlineRequest, SaveOutlineSelectionRequest, ScoringPointItem, SectionAdjustmentTask, TechnicalPlanState, TechnicalPlanStep } from '../types';
import type {
  CommercialAccountView,
  EngineeringChartOutlineSection,
  EngineeringChartSummary,
  TechnicalPlanOutlineData as OutlineData,
  TechnicalPlanOutlineItem as OutlineItem,
  OutlineMode,
  OutlineWordControlOptions,
  WordExportProgressEvent,
} from '../../../shared/types';
import type { ExportTemplateRecord, ExportTemplateScope } from '../../../shared/types/exportFormat';
import type { WordExportSectionIssue } from '../../../shared/types/ipc';
import type { SectionId } from '../../../shared/types/navigation';
import { ExportTemplateEditorDialog } from '../../export-format/pages/ExportFormatPage';

interface TechnicalPlanHomeProps {
  registerLeaveGuard?: (guard: ((nextSection?: string) => Promise<boolean>) | null) => void;
  onNavigateSection?: (section: SectionId) => void;
  onOpenMembership?: () => void;
  onOpenEngineerAssist?: () => void;
}

interface OutlineSortGuard {
  hasUnsavedSort: () => boolean;
  saveSort: () => Promise<void>;
  discardSort: () => void;
}

type BidTemplateMismatchChoice = 'extract' | 'continue' | 'cancel';
type AdjustmentTaskType = 'outline-adjustment' | 'global-facts-adjustment';

interface WordControlWarningMetric {
  label: string;
  expected: string;
  actual: string;
}

interface WordControlWarningDialogState {
  taskId: string;
  title: string;
  message: string;
  metrics: WordControlWarningMetric[];
}

const PET_PLUGIN_ID = 'milobid-pet';
function adjustmentSubject(type: AdjustmentTaskType | undefined) {
  return type === 'outline-adjustment' ? '目录' : '方案编写口径';
}

const technicalPlanSteps: TechnicalPlanStep[] = ['outline-generation', 'content-edit', 'review-delivery'];

/** 递归统计目录节点总数（含所有层级）。 */
function countOutlineNodes(items: OutlineItem[]): number {
  return items.reduce((sum, item) => sum + 1 + countOutlineNodes(item.children || []), 0);
}

function collectLeafItems(items: OutlineItem[]): OutlineItem[] {
  return items.flatMap((item) => item.children?.length ? collectLeafItems(item.children) : [item]);
}

function hasOutlineContent(items: OutlineItem[]): boolean {
  return items.some(item => Boolean(item.content) || hasOutlineContent(item.children || []));
}

function isOutlineLeafCountOutsideRange(outlineData: OutlineData, options: OutlineWordControlOptions) {
  if (options.minimumWords === 0 && options.maximumWords === 0) return false;
  const effectiveSectionWords = options.sectionWords > 0 ? options.sectionWords : 3000;
  const leafCount = collectLeafItems(outlineData.outline || []).filter((item) => item.content_mode === 'ai-generate').length;
  if (leafCount === 0) return false;
  const minimumLeafCount = options.minimumWords > 0 ? Math.ceil(options.minimumWords / effectiveSectionWords) : null;
  const maximumLeafCount = options.maximumWords > 0 ? Math.floor(options.maximumWords / effectiveSectionWords) : null;
  return (minimumLeafCount !== null && leafCount < minimumLeafCount)
    || (maximumLeafCount !== null && leafCount > maximumLeafCount);
}

interface ExportProgressState {
  open: boolean;
  running: boolean;
  progress: number;
  message: string;
  warnings: string[];
  filePath?: string;
  assetId?: string;
  fileName?: string;
  showPreview?: boolean;
  locked?: boolean;
  previewPages?: number;
  error?: string;
  invalidSectionId?: string;
  sectionIssues?: (WordExportSectionIssue & { repairable: boolean })[];
  adjustmentFailureId?: string;
}

function readExportSectionIssues(payload: unknown, outline: OutlineItem[]): ExportProgressState['sectionIssues'] {
  if (!payload || typeof payload !== 'object' || !('sectionIssues' in payload) || !Array.isArray(payload.sectionIssues)) {
    return undefined;
  }
  const editable = new Set(collectLeafItems(outline).filter(item => item.content_mode === 'ai-generate').map(item => item.id));
  return payload.sectionIssues.flatMap((issue: unknown) => {
    if (!issue || typeof issue !== 'object' || !('sectionId' in issue) || typeof issue.sectionId !== 'string'
      || !('title' in issue) || typeof issue.title !== 'string' || !('problem' in issue) || typeof issue.problem !== 'string') {
      return [];
    }
    return [{
      sectionId: issue.sectionId,
      number: 'number' in issue && typeof issue.number === 'string' ? issue.number : undefined,
      title: issue.title,
      problem: issue.problem,
      repairable: editable.has(issue.sectionId),
    }];
  });
}

const initialExportProgress: ExportProgressState = {
  open: false,
  running: false,
  progress: 0,
  message: '',
  warnings: [],
};

const MAX_UI_TASK_LOGS = 80;

function hasOwnField<T extends object>(value: T, field: PropertyKey) {
  return Object.prototype.hasOwnProperty.call(value, field);
}

function trimTaskLogs(task?: BackgroundTaskState): BackgroundTaskState | undefined {
  if (!task?.logs || task.logs.length <= MAX_UI_TASK_LOGS) {
    return task;
  }

  return { ...task, logs: task.logs.slice(-MAX_UI_TASK_LOGS) };
}

function applySectionAdjustmentPatch(
  prev: TechnicalPlanState,
  patch: Partial<TechnicalPlanState>,
  task: SectionAdjustmentTask,
): TechnicalPlanState {
  return {
    ...prev,
    resolvedConsistencyIssues: hasOwnField(patch, 'resolvedConsistencyIssues') ? patch.resolvedConsistencyIssues || {} : prev.resolvedConsistencyIssues,
    sectionAdjustmentTask: task,
    outlineData: hasOwnField(patch, 'outlineData') ? patch.outlineData ?? null : prev.outlineData,
    contentGenerationTask: hasOwnField(patch, 'contentGenerationTask') ? trimTaskLogs(patch.contentGenerationTask) : prev.contentGenerationTask,
    contentGenerationSections: hasOwnField(patch, 'contentGenerationSections') ? patch.contentGenerationSections || {} : prev.contentGenerationSections,
    contentGenerationPlans: hasOwnField(patch, 'contentGenerationPlans') ? patch.contentGenerationPlans || {} : prev.contentGenerationPlans,
    contentGenerationRuntime: hasOwnField(patch, 'contentGenerationRuntime') ? patch.contentGenerationRuntime : prev.contentGenerationRuntime,
  };
}

function formatCountRange(minimum: number, maximum: number, unit: string) {
  if (minimum > 0 && maximum > 0) return `${minimum.toLocaleString('zh-CN')} 至 ${maximum.toLocaleString('zh-CN')} ${unit}`;
  if (minimum > 0) return `不少于 ${minimum.toLocaleString('zh-CN')} ${unit}`;
  if (maximum > 0) return `不超过 ${maximum.toLocaleString('zh-CN')} ${unit}`;
  return '未限制';
}

// 根据任务最终统计构建需要用户处理的字数警告弹窗。
function buildWordControlWarningDialog(task: BackgroundTaskState): WordControlWarningDialogState | null {
  const outlineStats = task.stats?.outline;
  if (outlineStats?.word_adjustment_warning) {
    // 质量类：叶子数量已达标，仅二审发现可优化点，不展示会误导的叶子数对比。
    if (outlineStats.word_adjustment_warning_kind === 'quality') {
      return {
        taskId: task.task_id,
        title: '目录已生成，建议人工核对',
        message: outlineStats.word_adjustment_warning,
        metrics: [],
      };
    }
    // 数量类：叶子数量未进入区间，展示预期与实际对比。
    const minimumLeafCount = outlineStats.minimum_leaf_count || 0;
    const maximumLeafCount = outlineStats.maximum_leaf_count || 0;
    const targetLeafCount = outlineStats.target_leaf_count;
    const currentLeafCount = outlineStats.current_leaf_count || 0;
    return {
      taskId: task.task_id,
      title: 'AI生成小节数量未达到预期',
      message: outlineStats.word_adjustment_warning,
      metrics: [{
        label: 'AI生成小节',
        expected: typeof targetLeafCount === 'number'
          ? `${targetLeafCount.toLocaleString('zh-CN')} 个`
          : formatCountRange(minimumLeafCount, maximumLeafCount, '个'),
        actual: `${currentLeafCount.toLocaleString('zh-CN')} 个`,
      }],
    };
  }

  return null;
}

function updateOutlineItemContent(items: OutlineItem[], itemId: string, content: string): OutlineItem[] {
  return items.map((item) => {
    if (item.id === itemId) {
      return { ...item, content };
    }

    return item.children?.length
      ? { ...item, children: updateOutlineItemContent(item.children, itemId, content) }
      : item;
  });
}

function TechnicalPlanHome({
  registerLeaveGuard,
  onNavigateSection,
  onOpenMembership,
  onOpenEngineerAssist,
}: TechnicalPlanHomeProps) {
  const { hydrated, state, setState } = useTechnicalPlanWorkflow();
  const { showToast } = useToast();
  const [chartDialogKind, setChartDialogKind] = useState<'schedule' | 'site-layout' | 'email-delivery' | null>(null);
  const [deliveryEmail, setDeliveryEmail] = useState('');
  const [deliveringEmail, setDeliveringEmail] = useState(false);
  const [commercialAccount, setCommercialAccount] = useState<CommercialAccountView | null>(null);
  const [unlockingExport, setUnlockingExport] = useState(false);
  const [reviewingFoundation, setReviewingFoundation] = useState(false);
  const [advancedSettingsOpen, setAdvancedSettingsOpen] = useState(false);
  const [showSchemeFacts, setShowSchemeFacts] = useState(false);
  const [exportProgress, setExportProgress] = useState<ExportProgressState>(initialExportProgress);
  const [documentAdjustmentDialog, setDocumentAdjustmentDialog] = useState<{ requirement?: string; failureId?: string } | null>(null);
  const [submittingDocumentAdjustment, setSubmittingDocumentAdjustment] = useState(false);
  const [sectionRepairRequest, setSectionRepairRequest] = useState<{ sectionId: string }>();
  // 整本导出前发现正文结构问题时，由用户决定是否继续；继续导出沿用同一次请求。
  const [exportTemplates, setExportTemplates] = useState<ExportTemplateRecord[]>([]);
  const [exportTemplatesLoading, setExportTemplatesLoading] = useState(false);
  const [exportTemplateEditorOpen, setExportTemplateEditorOpen] = useState(false);
  const [sortLeaveDialogOpen, setSortLeaveDialogOpen] = useState(false);
  const [outlineWordControlLeaveDialogOpen, setOutlineWordControlLeaveDialogOpen] = useState(false);
  const [bidTemplateMismatch, setBidTemplateMismatch] = useState<BidTemplateInspection | null>(null);
  const [wordControlWarningDialog, setWordControlWarningDialog] = useState<WordControlWarningDialogState | null>(null);
  const [pendingWordControlWarningTaskId, setPendingWordControlWarningTaskId] = useState<string | null>(null);
  const [savingSortBeforeLeave, setSavingSortBeforeLeave] = useState(false);
  const [petInstallDialogOpen, setPetInstallDialogOpen] = useState(false);
  const [installingPetPlugin, setInstallingPetPlugin] = useState(false);
  const [adjustmentDraft, setAdjustmentDraft] = useState<{ type: AdjustmentTaskType; requirement: string } | null>(null);
  const [submittingAdjustment, setSubmittingAdjustment] = useState(false);
  const [generationSettingsTab, setGenerationSettingsTab] = useState<GenerationSettingsTab>('content');
  const [contentStageMode, setContentStageMode] = useState<'writing' | 'delivery'>('writing');
  const submittingFix = useRef(false);
  const restoredFixes = useRef(new Set<string>());
  const [fixingIssueKey, setFixingIssueKey] = useState<string | null>(null);
  const [activeConsistencyFix, setActiveConsistencyFix] = useState<{
    issueKeys: string[];
    subjects: string[];
    taskId: string;
    taskType: 'section-adjustment' | 'bid-document-adjustment';
  } | null>(null);
  const [lastFixErrors, setLastFixErrors] = useState<Record<string, string>>({});
  const [qualityRunning, setQualityRunning] = useState(false);
  const [deliveryCheck, setDeliveryCheck] = useState<DeliveryCheck>();
  const [deliverySync, setDeliverySync] = useState<'checking' | 'ready' | 'error'>('checking');
  const [manualReady, setManualReady] = useState(false);
  const [fieldBusy, setFieldBusy] = useState(false);
  const [special, setSpecial] = useState<SpecialSummary>();
  const [launchAll, setLaunchAll] = useState(0);
  const versionRead = useRef(0);
  const updateCheck = useCallback((check: DeliveryCheck) => {
    versionRead.current++;
    setDeliveryCheck(check); setDeliverySync('ready');
  }, []);
  const [deliveryRetry, setDeliveryRetry] = useState(0);
  const [latestExportedAsset, setLatestExportedAsset] = useState<{ id: string; fileName?: string } | null>(null);
  const [engineeringCharts, setEngineeringCharts] = useState<EngineeringChartSummary[]>([]);
  const sortGuardRef = useRef<OutlineSortGuard | null>(null);
  const sortLeaveResolverRef = useRef<((allowed: boolean) => void) | null>(null);
  const outlineWordControlLeaveResolverRef = useRef<((allowed: boolean) => void) | null>(null);
  const bidTemplateMismatchResolverRef = useRef<((choice: BidTemplateMismatchChoice) => void) | null>(null);
  const shownWordControlWarningTaskIdsRef = useRef(new Set<string>());
  const shownAdjustmentTaskIdsRef = useRef(new Set<string>());
  const isWebRuntime = window.milobid?.platform === 'web';
  const persistedStep: string = state.step;
  const workbenchStep = persistedStep === 'review-delivery' ? 'review-delivery'
    : persistedStep === 'content-edit' || persistedStep === 'content-generation' || persistedStep === 'export'
      || (persistedStep === 'global-facts' && state.outlineData)
      ? 'content-edit' : 'outline-generation';
  const isDeliveryStage = workbenchStep === 'review-delivery' || (workbenchStep === 'content-edit' && contentStageMode === 'delivery');
  const activeStageKey = workbenchStep === 'outline-generation' ? 'outline' : isDeliveryStage ? 'delivery' : 'content';
  const activeStepNumber = activeStageKey === 'outline' ? '03' : activeStageKey === 'content' ? '04' : '05';
  const foundation = state.projectFoundation;
  const foundationReady = isProjectFoundationReady(foundation);
  const reference = state.documentFoundation;
  const wrongLot = Boolean((state.documentType === 'technical_plan' && ((state.documentLot || '') !== (foundation?.sectionId || '') || (state.documentLotTitle || '') !== (foundation?.sectionTitle || ''))) || reference?.revision && (reference.sectionId !== foundation?.sectionId || reference.sectionTitle !== foundation?.sectionTitle));
  const needsFoundationReview = reference?.revision
    ? reference.revision !== foundation?.revision
    : Boolean(state.outlineData && foundation?.materialsUpdatedForDrafts);

  const effectiveScoringPoints = useMemo(() => (state.scoringPoints ?? state.technicalScoring?.points ?? []).map(point => ({
    ...point, linkedNodeIds: state.schemeReview?.links?.[point.id] ?? point.linkedNodeIds,
  })), [state.scoringPoints, state.technicalScoring, state.schemeReview]);

  const contentLeaves = useMemo(
    () => collectLeafItems(state.outlineData?.outline || []).filter((item) => item.content_mode === 'ai-generate'),
    [state.outlineData?.outline],
  );
  const completedContentLeaves = useMemo(
    () => contentLeaves.filter((item) => getLeafContentStatus(item, state.contentGenerationSections) === 'success').length,
    [contentLeaves, state.contentGenerationSections],
  );
  const totalContentWords = useMemo(() => {
    const runtimeWords = state.contentGenerationRuntime?.section_words;
    if (runtimeWords && Object.keys(runtimeWords).length > 0) {
      return Object.values(runtimeWords).reduce((sum, n) => sum + (Number(n) || 0), 0);
    }
    return state.contentGenerationTask?.stats?.content?.current_words
      || contentLeaves.reduce((sum, item) => sum + ((item.content || state.contentGenerationSections[item.id]?.content || '').length), 0);
  }, [contentLeaves, state.contentGenerationRuntime?.section_words, state.contentGenerationSections, state.contentGenerationTask?.stats?.content?.current_words]);
  const fallbackChartSections = useMemo<EngineeringChartOutlineSection[]>(() => {
    const out: EngineeringChartOutlineSection[] = [];
    const walk = (items: OutlineItem[], prefix: string) => {
      items.forEach((item, idx) => {
        const num = item.number || (prefix ? `${prefix}.${idx + 1}` : `${idx + 1}`);
        const kids = item.children || [];
        out.push({
          id: item.id,
          number: num,
          title: item.title,
          level: prefix ? prefix.split('.').length + 1 : 1,
          isLeaf: kids.length === 0,
        });
        if (kids.length) walk(kids, num);
      });
    };
    walk(state.outlineData?.outline || [], '');
    return out;
  }, [state.outlineData?.outline]);

  const refreshEngineeringCharts = useCallback(async (invalidateExport = false) => {
    if (invalidateExport) {
      setExportProgress((prev) => (prev.assetId ? { ...prev, assetId: undefined, fileName: undefined, showPreview: false } : prev));
    }
    if (!window.milobid?.charts) return;
    try {
      const res = await window.milobid.charts.list();
      setEngineeringCharts(res.items || []);
    } catch {
      // 忽略静默拉取失败
    }
  }, []);

  useEffect(() => {
    if (workbenchStep === 'content-edit' || workbenchStep === 'review-delivery') {
      void refreshEngineeringCharts(false);
    }
  }, [refreshEngineeringCharts, workbenchStep]);

  const deliveryInputs = useMemo(() => isDeliveryStage ? JSON.stringify([
    state.schemeReview, state.outlineData, state.exportTemplateId, state.exportTemplateScope, state.globalFacts,
    state.contentGenerationOptions, state.outlineWordControlOptions, state.projectFoundation?.revision, foundationReady,
    state.documentFoundation, state.targetPages, state.outlineMode, state.bidFormatMode, engineeringCharts, state.resolvedConsistencyIssues,
  ]) : '', [isDeliveryStage, state.schemeReview, state.outlineData, state.exportTemplateId, state.exportTemplateScope, state.globalFacts,
    state.contentGenerationOptions, state.outlineWordControlOptions, state.projectFoundation?.revision, foundationReady,
    state.documentFoundation, state.targetPages, state.outlineMode, state.bidFormatMode, engineeringCharts, state.resolvedConsistencyIssues]);
  useEffect(() => {
    if (!isWebRuntime || !isDeliveryStage || !window.milobid?.assets?.list) return;
    let cancelled = false;
    if (state.documentType === 'technical_plan' && state.documentId) {
      // Keep the last confirmed version mounted during revalidation. Clearing it
      // here also changes the checklist key and loses the user's manual checks.
      const generation = ++versionRead.current;
      setDeliverySync('checking');
      window.milobid.technicalPlan.reviewDelivery({ documentId: state.documentId }).then(result => {
        if (cancelled || generation !== versionRead.current) return;
        setDeliveryCheck(result);
        setDeliverySync('ready');
      }).catch(() => { if (!cancelled && generation === versionRead.current) setDeliverySync('error'); });
      return () => { cancelled = true; };
    }
    window.milobid.assets.list({ kind: 'export' }).then((res) => {
      if (cancelled) return;
      const latest = res?.assets?.[0];
      if (latest?.id) {
        setLatestExportedAsset({ id: latest.id, fileName: latest.name });
      }
    }).catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [deliveryRetry, isDeliveryStage, isWebRuntime, state.documentType, state.documentId, deliveryInputs, exportProgress.assetId]);
  useEffect(() => {
    if (deliverySync !== 'error' || !isDeliveryStage) return;
    const retry = () => setDeliveryRetry(n => n + 1);
    const timer = window.setTimeout(retry, 10000);
    window.addEventListener('online', retry);
    return () => { window.clearTimeout(timer); window.removeEventListener('online', retry); };
  }, [deliverySync, isDeliveryStage]);

  const scheduleChartCount = useMemo(
    () => engineeringCharts.filter((c) => c.chartType === 'schedule_gantt' || c.chartType === 'schedule_network').length,
    [engineeringCharts],
  );
  const siteLayoutChartCount = useMemo(
    () => engineeringCharts.filter((c) => c.chartType === 'site_layout').length,
    [engineeringCharts],
  );
  const boundEngineeringChartCount = useMemo(
    () => engineeringCharts.filter((c) => Boolean(c.sectionId)).length,
    [engineeringCharts],
  );

  const consistencyIssueDetails = state.contentGenerationTask?.stats?.content?.consistency_issue_details || [];
  const consistencyFallbackTexts = state.contentGenerationTask?.stats?.content?.consistency_remaining_issues || [];
  const resolvedConsistencyIssues = state.resolvedConsistencyIssues || {};
  const totalConsistencyIssues = (deliveryCheck?.detectedIssues?.filter(issue => !isClosed(resolvedConsistencyIssues[issue.key])).length || 0) + useMemo(() => {
    if (consistencyIssueDetails.length > 0) {
      return consistencyIssueDetails.filter((issue, idx) => {
        const key = `${issue.severity}-${issue.subject}-${idx}`;
        return !isClosed(resolvedConsistencyIssues[key]);
      }).length;
    }
    return consistencyFallbackTexts.filter((_, idx) => !isClosed(resolvedConsistencyIssues[`fallback-${idx}`])).length;
  }, [consistencyFallbackTexts, consistencyIssueDetails, resolvedConsistencyIssues]);

  const processSteps = [
    { key: 'materials', label: '资料与标段', meta: foundation?.sectionTitle || '' },
    { key: 'analysis', label: '核对招标要求', meta: foundationReady ? '已确认' : '待核对' },
    {
      key: 'outline',
      label: '技术标大纲',
      meta: state.outlineData ? countOutlineNodes(state.outlineData.outline) + ' 节点' : '待生成',
    },
    {
      key: 'content',
      label: '正文与施工图件',
      meta: contentLeaves.length ? completedContentLeaves + '/' + contentLeaves.length + ' 节' : '待编写',
    },
    {
      key: 'delivery',
      label: '质检与交付',
      meta: totalConsistencyIssues > 0 ? '一致性 ' + totalConsistencyIssues + ' 项待核对' : '',
    },
  ];
  const technicalScoreMissing = state.bidAnalysisTasks.businessScoring?.status === 'success'
    && effectiveScoringPoints.length === 0;
  const isGlobalFactsAdjusting = state.globalFactsAdjustmentTask?.status === 'running' || state.globalFactsAdjustmentTask?.status === 'pausing';
  const contentTaskStatus = state.contentGenerationTask?.status;
  const isBidTemplateExtracting = state.bidTemplateExtractionTask?.status === 'running' || state.bidTemplateExtractionTask?.status === 'pausing';
  // AI 正文在会话 HTML 中；已完成记录及生成中保存的进度都需要清空确认。
  const hasGeneratedBody = Boolean(state.contentGenerationTask?.stats?.content?.generation_completed)
    || collectLeafItems(state.outlineData?.outline || []).some(item => item.content_mode === 'ai-generate' && (
      state.contentGenerationSections?.[item.id]?.status === 'success'
      || Object.hasOwn(state.contentGenerationRuntime?.section_words || {}, item.id)
      || state.contentGenerationRuntime?.html_output?.word_sections.some(section => section.section_id === item.id)
    ));
  const adjustmentClearsBody = hasOutlineContent(state.outlineData?.outline || [])
    || Object.values(state.contentGenerationSections || {}).some(section => section.content || section.status === 'success')
    || Object.keys(state.contentGenerationPlans || {}).length > 0;
  const adjustmentClearsBidTemplate = adjustmentDraft?.type === 'outline-adjustment' && Boolean(state.bidTemplateExists);
  const adjustmentClears = [
    adjustmentClearsBody && '当前正文及编排',
    adjustmentClearsBidTemplate && '投标模版',
  ].filter(Boolean).join('和');
  // 任一技术方案任务进行中（含正文已暂停）都锁定导出；失败不算进行中，导出时由 Main 跳过未完成小节。
  const exportBlockingTask = ([
    ['标段识别', state.bidSectionExtractionTask],
    ['招标文件解析', state.bidAnalysisTask],
    ['目录生成', state.outlineGenerationTask],
    ['目录AI调整', state.outlineAdjustmentTask],
    ['投标模版提取', state.bidTemplateExtractionTask],
    ['规则和页码编制', state.rulePageCompileTask],
    ['方案口径生成', state.globalFactsTask],
    ['方案口径 AI 调整', state.globalFactsAdjustmentTask],
    ['正文生成', state.contentGenerationTask],
    ['小节 AI 调整', state.sectionAdjustmentTask],
    ['整本 AI 调整', state.bidDocumentAdjustmentTask],
  ] as const).find(([, task]) => task?.status === 'running' || task?.status === 'pausing' || task?.status === 'paused' || ['pending', 'waiting'].includes(task?.status || ''));
  const isExporting = exportProgress.running;
  // The header already loads the compact task list. Use full snapshots only on
  // completion or as a fallback when the lightweight heartbeat is unavailable.
  const adjustmentPulse = useRef({ id: '', time: 0 });
  useEffect(() => {
    const pulse = (event: Event) => { adjustmentPulse.current = { id: (event as CustomEvent<string>).detail, time: Date.now() }; };
    window.addEventListener('milobid-adjustment-pulse', pulse);
    return () => window.removeEventListener('milobid-adjustment-pulse', pulse);
  }, []);
  const activeSectionAdjustment = state.sectionAdjustmentTask?.status === 'running' ? state.sectionAdjustmentTask.task_id : undefined;
  const acceptSectionAdjustmentStart = (task: SectionAdjustmentTask) => {
    setState(prev => prev.sectionAdjustmentTask?.task_id === task.task_id
      ? prev
      : { ...prev, sectionAdjustmentTask: task });
  };
  const showSectionAdjustmentOutcome = useCallback((task: SectionAdjustmentTask) => {
    if (task.status === 'running' || shownAdjustmentTaskIdsRef.current.has(task.task_id)) return;
    shownAdjustmentTaskIdsRef.current.add(task.task_id);
    if (task.consistencyFix) return;
    if (task.status === 'success') {
      showToast(task.message || '小节正文已按要求调整', 'success');
    } else {
      showToast(task.error || task.message || '小节 AI 调整失败', 'error');
    }
  }, [showToast]);

  useEffect(() => {
    if (!isWebRuntime || !activeSectionAdjustment) return;
    let active = true;
    let polling = false;
    const timer = window.setInterval(async () => {
      if (polling || (adjustmentPulse.current.id === activeSectionAdjustment && Date.now() - adjustmentPulse.current.time < 7000)) return;
      polling = true;
      try {
        const latest = await window.milobid.technicalPlan.loadState();
        const task = latest.sectionAdjustmentTask;
        if (!active || latest.documentId !== state.documentId || task?.task_id !== activeSectionAdjustment) return;
        if (task.status === 'running') {
          setState(prev => prev.sectionAdjustmentTask?.task_id === activeSectionAdjustment
            ? { ...prev, sectionAdjustmentTask: task }
            : prev);
          return;
        }
        setState(prev => prev.sectionAdjustmentTask?.task_id === activeSectionAdjustment
          && prev.sectionAdjustmentTask.status === 'running' ? applySectionAdjustmentPatch(prev, latest, task) : prev);
        showSectionAdjustmentOutcome(task);
      } catch {
        // The next poll can recover from a temporary network error.
      } finally { polling = false; }
    }, 5000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [activeSectionAdjustment, state.documentId, isWebRuntime, setState, showSectionAdjustmentOutcome]);
  const documentTask = state.bidDocumentAdjustmentTask;
  const documentTaskRunning = documentTask?.status === 'running';
  const documentTaskDetails = documentTask?.stats?.adjustment;
  const repairedWordAssetId = documentTask?.status === 'success' && documentTaskDetails?.export_verified
    ? documentTaskDetails.asset_id : undefined;
  const documentAdjustmentConversation = state.documentAdjustmentConversation || [];
  const canAdjustDocument = Boolean(state.documentAdjustmentEnabled || (contentTaskStatus === 'success'
    && collectLeafItems(state.outlineData?.outline || []).every(item => item.content_mode !== 'ai-generate'
      || Boolean(item.content?.trim() || state.contentGenerationSections[item.id]?.content?.trim()))));

  const applyDocumentAdjustment = useCallback((patch: Partial<TechnicalPlanState>) => {
    const task = patch.bidDocumentAdjustmentTask;
    setState(prev => {
      if (task && prev.bidDocumentAdjustmentTask?.task_id === task.task_id
        && prev.bidDocumentAdjustmentTask.status !== 'running' && task.status === 'running') return prev;
      return { ...prev, ...patch };
    });
    if (!task || task.status === 'running' || shownAdjustmentTaskIdsRef.current.has(task.task_id)) return;
    shownAdjustmentTaskIdsRef.current.add(task.task_id);
    if (task.consistencyFix) return;
    const message = task.stats?.adjustment?.export_verified ? '导出问题已修复，整本 Word 已验证，可下载修复版' : task.message;
    showToast(message || '投标文件调整已结束', task.status === 'success' ? 'success' : 'error');
  }, [setState, showToast]);

  useEffect(() => {
    if (!isWebRuntime || !documentTaskRunning || !documentTask?.task_id) return;
    let active = true;
    let polling = false;
    const timer = window.setInterval(async () => {
      if (polling || (adjustmentPulse.current.id === documentTask.task_id && Date.now() - adjustmentPulse.current.time < 7000)) return;
      polling = true;
      try {
        const latest = await window.milobid.technicalPlan.loadState();
        const task = latest.bidDocumentAdjustmentTask;
        if (!active || latest.documentId !== state.documentId || task?.task_id !== documentTask.task_id) return;
        // Progress snapshots contain fresh object references even when the
        // document is unchanged. Apply the full snapshot only after completion.
        applyDocumentAdjustment(task.status === 'running' ? { bidDocumentAdjustmentTask: task } : latest);
      } catch {
        // The next poll retries temporary connection failures.
      } finally {
        polling = false;
      }
    }, 4000);
    return () => {
      active = false;
      window.clearInterval(timer);
    };
  }, [applyDocumentAdjustment, documentTask?.task_id, documentTaskRunning, isWebRuntime, state.documentId]);

  // A second tab or the task center may launch a task without a local click.
  useEffect(() => {
    if (!isWebRuntime || !hydrated) return;
    let live = true;
    const sync = (event: Event) => {
      const expected = (event as CustomEvent<string>).detail;
      if (expected === documentTask?.task_id || expected === activeSectionAdjustment || (!expected && !documentTaskRunning && !activeSectionAdjustment)) return;
      void window.milobid.technicalPlan.loadState().then(latest => {
        if (!live || latest.documentId !== state.documentId) return;
        if (!expected) {
          if (documentTaskRunning && latest.bidDocumentAdjustmentTask?.task_id === documentTask?.task_id) applyDocumentAdjustment(latest);
          if (activeSectionAdjustment && latest.sectionAdjustmentTask?.task_id === activeSectionAdjustment) {
            const task = latest.sectionAdjustmentTask;
            setState(prev => applySectionAdjustmentPatch(prev, latest, task));
            showSectionAdjustmentOutcome(task);
          }
          return;
        }
        if (latest.sectionAdjustmentTask?.task_id === expected && expected) acceptSectionAdjustmentStart(latest.sectionAdjustmentTask);
        if (latest.bidDocumentAdjustmentTask?.task_id === expected && expected) applyDocumentAdjustment({ bidDocumentAdjustmentTask: latest.bidDocumentAdjustmentTask });
      }).catch(() => undefined);
    };
    window.addEventListener('milobid-adjustment-changed', sync);
    return () => { live = false; window.removeEventListener('milobid-adjustment-changed', sync); };
  }, [isWebRuntime, hydrated, documentTask?.task_id, documentTaskRunning, activeSectionAdjustment, state.documentId, applyDocumentAdjustment, setState, showSectionAdjustmentOutcome]);

  const submitDocumentAdjustment = async (resume = false) => {
    if (submittingDocumentAdjustment || documentTaskRunning) return;
    setSubmittingDocumentAdjustment(true);
    try {
      if (!resume && documentAdjustmentDialog
        && (!state.documentAdjustmentEnabled || documentAdjustmentDialog.failureId)) {
        const enable = window.milobid.technicalPlan.enableDocumentAdjustment;
        if (!enable) throw new Error('投标文件 AI 调整尚未就绪');
        const latest = await enable({ exportFailureId: documentAdjustmentDialog.failureId });
        applyDocumentAdjustment(latest);
        if (documentAdjustmentDialog.failureId) {
          setDocumentAdjustmentDialog(null);
          return;
        }
        setDocumentAdjustmentDialog({ requirement: '' });
        return;
      }
      const start = window.milobid.tasks.startBidDocumentAdjustment;
      if (!start) throw new Error('投标文件 AI 调整尚未就绪');
      const req = resume ? { resume: true as const } : { requirement: documentAdjustmentDialog?.requirement?.trim() || '' };
      const result = await start(req);
      applyDocumentAdjustment({
        bidDocumentAdjustmentTask: result.task,
        documentAdjustmentEnabled: true,
        documentAdjustmentHistory: result.documentAdjustmentHistory,
        documentAdjustmentConversation: result.documentAdjustmentConversation,
      });
      setDocumentAdjustmentDialog(dialog => dialog ? { requirement: '' } : null);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动投标文件 AI 调整失败', 'error');
    } finally {
      setSubmittingDocumentAdjustment(false);
    }
  };

  const downloadWordAsset = async (assetId: string, fileName?: string) => {
    try {
      const link = document.createElement('a');
      link.href = await window.milobid.assets.download(assetId);
      link.download = fileName || '投标文件.docx';
      link.click();
    } catch (error) {
      showToast(error instanceof Error ? error.message : '下载 Word 失败', 'error');
    }
  };

  const previewAdjustedWord = isWebRuntime && repairedWordAssetId ? () => {
    setDocumentAdjustmentDialog(null);
    setExportProgress({
      ...initialExportProgress,
      open: true,
      progress: 100,
      showPreview: true,
      assetId: repairedWordAssetId,
      fileName: documentTaskDetails?.file_name,
    });
  } : undefined;

  const downloadAdjustedWord = () => {
    if (documentTaskDetails?.asset_id) {
      void downloadWordAsset(documentTaskDetails.asset_id, documentTaskDetails.file_name);
    }
  };

  const generatedOutlineMode = state.outlineGenerationTask?.stats?.agent?.resume_payload?.outline_mode;
  const outlineModeRequiresRegeneration = Boolean(
    state.outlineData && generatedOutlineMode && generatedOutlineMode !== state.outlineMode,
  );
  const resolveSortLeave = (allowed: boolean) => {
    sortLeaveResolverRef.current?.(allowed);
    sortLeaveResolverRef.current = null;
    setSortLeaveDialogOpen(false);
  };

  const resolveOutlineWordControlLeave = (allowed: boolean) => {
    outlineWordControlLeaveResolverRef.current?.(allowed);
    outlineWordControlLeaveResolverRef.current = null;
    setOutlineWordControlLeaveDialogOpen(false);
  };

  const confirmOutlineWordControlLeave = () => {
    setOutlineWordControlLeaveDialogOpen(true);
    return new Promise<boolean>((resolve) => {
      outlineWordControlLeaveResolverRef.current = resolve;
    });
  };

  const resolveBidTemplateMismatch = (choice: BidTemplateMismatchChoice) => {
    bidTemplateMismatchResolverRef.current?.(choice);
    bidTemplateMismatchResolverRef.current = null;
    setBidTemplateMismatch(null);
  };

  // 目录中的商务节点与投标模版不一致时，由用户决定重新提取、照常继续或留在目录页。
  const confirmBidTemplateMismatch = (inspection: BidTemplateInspection) => {
    setBidTemplateMismatch(inspection);
    return new Promise<BidTemplateMismatchChoice>((resolve) => {
      bidTemplateMismatchResolverRef.current = resolve;
    });
  };

  const startBidTemplateExtraction = async () => {
    try {
      await window.milobid!.tasks.startBidTemplateExtraction();
      showToast('投标模版提取已在后台启动', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动投标模版提取失败', 'error');
    }
  };

  const confirmSortLeaveOnly = useCallback(async () => {
    const guard = sortGuardRef.current;
    if (!guard?.hasUnsavedSort()) {
      return true;
    }

    setSortLeaveDialogOpen(true);
    return new Promise<boolean>((resolve) => {
      sortLeaveResolverRef.current = resolve;
    });
  }, []);

  const confirmPendingSortLeave = useCallback(() => confirmSortLeaveOnly(), [confirmSortLeaveOnly]);

  const continueSorting = () => {
    resolveSortLeave(false);
  };

  const discardSortAndLeave = () => {
    sortGuardRef.current?.discardSort();
    resolveSortLeave(true);
  };

  const saveSortAndLeave = async () => {
    const guard = sortGuardRef.current;
    if (!guard) {
      resolveSortLeave(true);
      return;
    }

    try {
      setSavingSortBeforeLeave(true);
      await guard.saveSort();
      resolveSortLeave(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存排序失败', 'error');
    } finally {
      setSavingSortBeforeLeave(false);
    }
  };

  useEffect(() => {
    if (!hydrated) return;

    const analyticsSection = state.originalPlanFile ? 'existing-plan-expansion' : 'technical-plan';
    trackPageView(`${analyticsSection}/${workbenchStep}`);
    void window.milobid?.ui?.setCurrentView({ section: 'technical-plan', step: workbenchStep });
  }, [hydrated, state.originalPlanFile, workbenchStep]);

  useEffect(() => {
    if (!hydrated || wordControlWarningDialog) return;
    const currentStepTask = workbenchStep === 'outline-generation'
      ? state.outlineGenerationTask
      : workbenchStep === 'content-edit'
        ? state.contentGenerationTask
        : undefined;
    const task = pendingWordControlWarningTaskId
      ? [state.outlineGenerationTask, state.contentGenerationTask]
          .find((candidate) => candidate?.task_id === pendingWordControlWarningTaskId)
      : currentStepTask;
    if (!task || task.status !== 'success' || shownWordControlWarningTaskIdsRef.current.has(task.task_id)) return;
    const dialog = buildWordControlWarningDialog(task);
    if (!dialog) return;
    shownWordControlWarningTaskIdsRef.current.add(task.task_id);
    setPendingWordControlWarningTaskId(null);
    setWordControlWarningDialog(dialog);
  }, [hydrated, pendingWordControlWarningTaskId, state, wordControlWarningDialog]);

  useEffect(() => {
    if (!registerLeaveGuard) return;
    registerLeaveGuard(confirmPendingSortLeave);
    return () => registerLeaveGuard(null);
  }, [confirmPendingSortLeave, registerLeaveGuard]);

  const switchStep = async (
    step: TechnicalPlanStep,
    options?: { contentMode?: 'writing' | 'delivery' },
  ) => {
    setContentStageMode(step === 'review-delivery' ? 'delivery' : options?.contentMode || 'writing');
    if (step === workbenchStep) return;
    const allowed = await confirmPendingSortLeave();
    if (!allowed) {
      return;
    }

    if (workbenchStep === 'outline-generation' && step === 'content-edit') {
      const latestState = await window.milobid!.technicalPlan.loadState();
      setState((prev) => ({ ...prev, ...latestState }));
      const finalOutlineData = latestState.outlineData;
      const snapshot = latestState.outlineWordControlSnapshot;
      if (finalOutlineData && !snapshot) {
        showToast('当前目录缺少字数控制生效配置，请重新生成目录后再进入下一步', 'info');
        return;
      }
      // 整本导出只在一个“目录生成”小节处生成目录。
      const tocItems = collectLeafItems(finalOutlineData?.outline || []).filter((item) => item.content_mode === 'directory-generate');
      if (tocItems.length > 1) {
        showToast(`目录中有 ${tocItems.length} 个“目录生成”小节（${tocItems.map((item) => `${item.number} ${item.title}`).join('、')}），整本导出只能生成一个目录，请删除多余的小节或改为其他处理方式`, 'error');
        return;
      }
      if (finalOutlineData && snapshot && isOutlineLeafCountOutsideRange(finalOutlineData, snapshot)) {
        const continueAnyway = await confirmOutlineWordControlLeave();
        if (!continueAnyway) return;
      }
      // 投标模版核对失败不得把用户卡在目录页：字数警告已确认「仍然继续」后必须能前进。
      try {
        const inspection = await window.milobid!.technicalPlan.inspectBidTemplate();
        const added = Array.isArray(inspection?.added) ? inspection.added : [];
        const changed = Array.isArray(inspection?.changed) ? inspection.changed : [];
        if (added.length || changed.length) {
          const choice = await confirmBidTemplateMismatch({ added, changed });
          if (choice === 'cancel') return;
          if (choice === 'extract') {
            await startBidTemplateExtraction();
            return;
          }
        }
      } catch (error) {
        showToast(error instanceof Error ? error.message : '核对投标模版失败，已跳过并继续', 'info');
      }
    }
    setShowSchemeFacts(false);
    setState((prev) => ({ ...prev, step }));
    window.milobid?.technicalPlan.updateStep(step).catch((error) => {
      showToast(error instanceof Error ? error.message : '保存技术方案步骤失败', 'error');
    });
  };

  const reviewFoundation = async () => {
    if (!foundation?.revision) return;
    setReviewingFoundation(true);
    try {
      setState(await window.milobid.technicalPlan.reviewProjectFoundation({ revision: foundation.revision }));
      showToast('已记录本方案核对的项目底料版本', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '记录底料复核失败', 'error');
    } finally {
      setReviewingFoundation(false);
    }
  };

  const handleStageBarClick = (key: string) => {
    if (key === 'materials' || key === 'analysis') {
      sessionStorage.setItem('milobid.reviewTab', key);
      onNavigateSection?.('dashboard');
      return;
    }
    const index = processSteps.findIndex(step => step.key === key) - 2;
    if (index >= 0) void switchStep(technicalPlanSteps[index]);
  };

  useEffect(() => {
    if (!window.milobid?.tasks) {
      return;
    }

    const unsubscribe = window.milobid.tasks.onTaskEvent<typeof state>((event) => {
      const taskType = (event.task as { type?: string } | undefined)?.type;
      const latestTask = trimTaskLogs(event.task as BackgroundTaskState | undefined);
      const technicalPlan = event.technicalPlanPatch || event.technicalPlan;

      if (!technicalPlan || (technicalPlan.documentId && technicalPlan.documentId !== state.documentId)) {
        return;
      }

      if (isWebRuntime && taskType === 'bid-document-adjustment') {
        applyDocumentAdjustment(technicalPlan);
        return;
      }

      if (isWebRuntime && taskType === 'section-adjustment' && technicalPlan.sectionAdjustmentTask) {
        const task = technicalPlan.sectionAdjustmentTask;
        setState(prev => applySectionAdjustmentPatch(prev, technicalPlan, task));
        showSectionAdjustmentOutcome(task);
        return;
      }

      if (latestTask?.status === 'success' && !shownWordControlWarningTaskIdsRef.current.has(latestTask.task_id)) {
        const warning = latestTask.stats?.outline?.word_adjustment_warning;
        if (warning) {
          setPendingWordControlWarningTaskId(latestTask.task_id);
        }
      }

      if (isWebRuntime && (taskType === 'global-facts-adjustment' || taskType === 'outline-adjustment') && latestTask
        && ['success', 'error', 'interrupted'].includes(latestTask.status)
        && !shownAdjustmentTaskIdsRef.current.has(latestTask.task_id)) {
        shownAdjustmentTaskIdsRef.current.add(latestTask.task_id);
        const subject = adjustmentSubject(taskType);
        if (latestTask.status === 'success') {
          showToast(event.task.message || `${subject}已按要求调整`, 'success');
        } else {
          showToast(latestTask.error || event.task.message || `${subject} AI 调整失败`, 'error');
        }
      }

      setState((prev) => {
        if (taskType === 'outline-generation') {
          const hasOutlineData = hasOwnField(technicalPlan, 'outlineData');
          const nextOutlineData = hasOutlineData ? (technicalPlan.outlineData || null) : prev.outlineData;
          const outlineDataChanged = nextOutlineData !== prev.outlineData;

          return {
            ...prev,
            outlineGenerationTask: trimTaskLogs(technicalPlan.outlineGenerationTask) || latestTask,
            documentFoundation: technicalPlan.documentFoundation ?? prev.documentFoundation,
            outlineMode: technicalPlan.outlineMode ?? prev.outlineMode,
            outlineExpansionMode: technicalPlan.outlineExpansionMode ?? prev.outlineExpansionMode,
            outlineWordControlOptions: technicalPlan.outlineWordControlOptions ?? prev.outlineWordControlOptions,
            outlineWordControlSnapshot: hasOwnField(technicalPlan, 'outlineWordControlSnapshot') ? technicalPlan.outlineWordControlSnapshot : prev.outlineWordControlSnapshot,
            referenceKnowledgeDocumentIds: Array.isArray(technicalPlan.referenceKnowledgeDocumentIds)
              ? technicalPlan.referenceKnowledgeDocumentIds
              : prev.referenceKnowledgeDocumentIds,
            outlineData: nextOutlineData,
            globalFactsTask: hasOwnField(technicalPlan, 'globalFactsTask') ? trimTaskLogs(technicalPlan.globalFactsTask) : prev.globalFactsTask,
            globalFactsAdjustmentTask: hasOwnField(technicalPlan, 'globalFactsAdjustmentTask') ? trimTaskLogs(technicalPlan.globalFactsAdjustmentTask) : prev.globalFactsAdjustmentTask,
            globalFacts: hasOwnField(technicalPlan, 'globalFacts') ? (technicalPlan.globalFacts || []) : prev.globalFacts,
            contentGenerationTask: hasOwnField(technicalPlan, 'contentGenerationTask') ? trimTaskLogs(technicalPlan.contentGenerationTask) : (outlineDataChanged ? undefined : prev.contentGenerationTask),
            contentGenerationSections: hasOwnField(technicalPlan, 'contentGenerationSections') ? (technicalPlan.contentGenerationSections || {}) : (outlineDataChanged ? {} : prev.contentGenerationSections),
            contentGenerationPlans: hasOwnField(technicalPlan, 'contentGenerationPlans') ? (technicalPlan.contentGenerationPlans || {}) : (outlineDataChanged ? {} : prev.contentGenerationPlans),
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : (outlineDataChanged ? undefined : prev.contentGenerationRuntime),
            bidTemplateExists: hasOwnField(technicalPlan, 'bidTemplateExists') ? Boolean(technicalPlan.bidTemplateExists) : prev.bidTemplateExists,
            bidTemplateChapterIds: hasOwnField(technicalPlan, 'bidTemplateChapterIds') ? technicalPlan.bidTemplateChapterIds : prev.bidTemplateChapterIds,
          };
        }

        if (taskType === 'outline-adjustment') {
          const hasOutlineData = hasOwnField(technicalPlan, 'outlineData');
          return {
            ...prev,
            outlineAdjustmentTask: trimTaskLogs(technicalPlan.outlineAdjustmentTask) || latestTask,
            outlineData: hasOutlineData ? (technicalPlan.outlineData || null) : prev.outlineData,
            bidTemplateExists: hasOwnField(technicalPlan, 'bidTemplateExists') ? Boolean(technicalPlan.bidTemplateExists) : prev.bidTemplateExists,
            bidTemplateChapterIds: hasOwnField(technicalPlan, 'bidTemplateChapterIds') ? technicalPlan.bidTemplateChapterIds : prev.bidTemplateChapterIds,
            bidTemplateExtractionTask: hasOwnField(technicalPlan, 'bidTemplateExtractionTask') ? trimTaskLogs(technicalPlan.bidTemplateExtractionTask) : prev.bidTemplateExtractionTask,
            globalFacts: hasOwnField(technicalPlan, 'globalFacts') ? (technicalPlan.globalFacts || []) : prev.globalFacts,
            globalFactsTask: hasOwnField(technicalPlan, 'globalFactsTask') ? trimTaskLogs(technicalPlan.globalFactsTask) : prev.globalFactsTask,
            globalFactsAdjustmentTask: hasOwnField(technicalPlan, 'globalFactsAdjustmentTask') ? trimTaskLogs(technicalPlan.globalFactsAdjustmentTask) : prev.globalFactsAdjustmentTask,
            contentGenerationTask: hasOwnField(technicalPlan, 'contentGenerationTask') ? trimTaskLogs(technicalPlan.contentGenerationTask) : prev.contentGenerationTask,
            contentGenerationSections: hasOwnField(technicalPlan, 'contentGenerationSections') ? (technicalPlan.contentGenerationSections || {}) : prev.contentGenerationSections,
            contentGenerationPlans: hasOwnField(technicalPlan, 'contentGenerationPlans') ? (technicalPlan.contentGenerationPlans || {}) : prev.contentGenerationPlans,
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : prev.contentGenerationRuntime,
          };
        }

        if (taskType === 'bid-template-extraction') {
          return {
            ...prev,
            bidTemplateExtractionTask: trimTaskLogs(technicalPlan.bidTemplateExtractionTask) || latestTask,
            bidTemplateExists: hasOwnField(technicalPlan, 'bidTemplateExists') ? Boolean(technicalPlan.bidTemplateExists) : prev.bidTemplateExists,
            bidTemplateChapterIds: hasOwnField(technicalPlan, 'bidTemplateChapterIds') ? technicalPlan.bidTemplateChapterIds : prev.bidTemplateChapterIds,
          };
        }

        if (taskType === 'rule-page-compile') {
          return {
            ...prev,
            rulePageCompileTask: trimTaskLogs(technicalPlan.rulePageCompileTask) || latestTask,
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : prev.contentGenerationRuntime,
          };
        }

        if (taskType === 'global-facts-generation') {
          const hasGlobalFacts = hasOwnField(technicalPlan, 'globalFacts');
          return {
            ...prev,
            globalFactsTask: trimTaskLogs(technicalPlan.globalFactsTask) || latestTask,
            globalFactsAdjustmentTask: hasOwnField(technicalPlan, 'globalFactsAdjustmentTask') ? trimTaskLogs(technicalPlan.globalFactsAdjustmentTask) : prev.globalFactsAdjustmentTask,
            globalFacts: hasGlobalFacts ? (technicalPlan.globalFacts || []) : prev.globalFacts,
            contentGenerationTask: hasOwnField(technicalPlan, 'contentGenerationTask') ? trimTaskLogs(technicalPlan.contentGenerationTask) : prev.contentGenerationTask,
            contentGenerationSections: hasOwnField(technicalPlan, 'contentGenerationSections') ? (technicalPlan.contentGenerationSections || {}) : prev.contentGenerationSections,
            contentGenerationPlans: hasOwnField(technicalPlan, 'contentGenerationPlans') ? (technicalPlan.contentGenerationPlans || {}) : prev.contentGenerationPlans,
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : prev.contentGenerationRuntime,
          };
        }

        if (taskType === 'global-facts-adjustment') {
          const hasGlobalFacts = hasOwnField(technicalPlan, 'globalFacts');
          return {
            ...prev,
            globalFactsAdjustmentTask: trimTaskLogs(technicalPlan.globalFactsAdjustmentTask) || latestTask,
            globalFacts: hasGlobalFacts ? (technicalPlan.globalFacts || []) : prev.globalFacts,
            outlineData: hasOwnField(technicalPlan, 'outlineData') ? technicalPlan.outlineData ?? null : prev.outlineData,
            contentGenerationTask: hasOwnField(technicalPlan, 'contentGenerationTask') ? trimTaskLogs(technicalPlan.contentGenerationTask) : prev.contentGenerationTask,
            contentGenerationSections: hasOwnField(technicalPlan, 'contentGenerationSections') ? (technicalPlan.contentGenerationSections || {}) : prev.contentGenerationSections,
            contentGenerationPlans: hasOwnField(technicalPlan, 'contentGenerationPlans') ? (technicalPlan.contentGenerationPlans || {}) : prev.contentGenerationPlans,
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : prev.contentGenerationRuntime,
          };
        }

        if (taskType === 'content-generation') {
          const hasPatchOutlineData = hasOwnField(technicalPlan, 'outlineData') || hasOwnField(event, 'outlineData');
          const patchOutlineData = hasOwnField(technicalPlan, 'outlineData') ? technicalPlan.outlineData : event.outlineData;
          const contentSection = event.contentSection;
          const nextSections = hasOwnField(technicalPlan, 'contentGenerationSections')
            ? (technicalPlan.contentGenerationSections || {})
            : contentSection
              ? { ...prev.contentGenerationSections, [contentSection.id]: contentSection }
              : prev.contentGenerationSections;
          const nextOutlineData = hasPatchOutlineData
            ? (patchOutlineData || null)
            : contentSection?.content !== undefined && prev.outlineData
              ? { ...prev.outlineData, outline: updateOutlineItemContent(prev.outlineData.outline, contentSection.id, contentSection.content) }
              : prev.outlineData;
          return {
            ...prev,
            contentGenerationTask: latestTask || trimTaskLogs(technicalPlan.contentGenerationTask),
            outlineWordControlSnapshot: hasOwnField(technicalPlan, 'outlineWordControlSnapshot') ? technicalPlan.outlineWordControlSnapshot : prev.outlineWordControlSnapshot,
            outlineMode: technicalPlan.outlineMode ?? prev.outlineMode,
            referenceKnowledgeDocumentIds: Array.isArray(technicalPlan.referenceKnowledgeDocumentIds)
              ? technicalPlan.referenceKnowledgeDocumentIds
              : prev.referenceKnowledgeDocumentIds,
            contentGenerationSections: nextSections,
            contentGenerationPlans: hasOwnField(technicalPlan, 'contentGenerationPlans') ? (technicalPlan.contentGenerationPlans || {}) : prev.contentGenerationPlans,
            contentGenerationRuntime: hasOwnField(technicalPlan, 'contentGenerationRuntime') ? technicalPlan.contentGenerationRuntime : prev.contentGenerationRuntime,
            outlineData: nextOutlineData,
          };
        }

        return prev;
      });
    });
    window.milobid.tasks.getActiveTasks().catch((error) => {
      console.warn('获取后台任务状态失败', error);
    });

    return unsubscribe;
  }, [applyDocumentAdjustment, isWebRuntime, setState, showSectionAdjustmentOutcome, showToast, state.documentId]);

  const loadExportTemplates = useCallback(async () => {
    setExportTemplatesLoading(true);
    try {
      const templates = await window.milobid?.templates.list();
      const nextTemplates = templates || [];
      setExportTemplates(nextTemplates);
    } catch (error) {
      setExportTemplates([]);
      showToast(error instanceof Error ? error.message : '读取导出模板失败', 'error');
    } finally {
      setExportTemplatesLoading(false);
    }
  }, [showToast]);

  useEffect(() => {
    if (advancedSettingsOpen) void loadExportTemplates();
  }, [advancedSettingsOpen, loadExportTemplates]);

  // 检查不通过时只提示转入正文修复，成功导出才提供文件入口。
  const runExportWord = async () => {
    if (!state.outlineData?.outline?.length) {
      showToast('请先生成目录', 'info');
      return;
    }

    const requestId = `export-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    let unsubscribe: (() => void) | undefined;

    try {
      setExportProgress({
        open: true,
        running: true,
        progress: 2,
        message: '正在准备导出 Word。',
        warnings: [],
      });

      unsubscribe = window.milobid?.export.onWordExportProgress((event: WordExportProgressEvent) => {
        if (event.requestId && event.requestId !== requestId) {
          return;
        }

        setExportProgress((prev) => ({
          ...prev,
          open: true,
          running: event.phase === 'running',
          progress: event.progress,
          message: event.message,
          warnings: event.warnings || prev.warnings,
          error: event.phase === 'error' ? event.message : undefined,
        }));
      });

      const result = await window.milobid?.export.exportWord({
        requestId,
        source: 'technical-plan',
      });
      if (result?.canceled) {
        setExportProgress(initialExportProgress);
        showToast('已取消导出', 'info');
        return;
      }
      if (result?.success === false) {
        const message = result.message || '本次未导出 Word。';
        const sectionIssues = readExportSectionIssues(result, state.outlineData.outline);
        setExportProgress({ open: true, running: false, progress: 100, warnings: [],
          message: sectionIssues?.length ? result.autoRepairError || '' : message,
          error: result.adjustment_failure_id ? message : undefined,
          sectionIssues,
          adjustmentFailureId: result.adjustment_failure_id,
        });
        if (!sectionIssues?.length) showToast(message, 'info');
        return;
      }
      if (result?.assetId) {
        setLatestExportedAsset({ id: result.assetId, fileName: result.fileName });
      }
      setExportProgress((prev) => ({
        ...prev,
        open: true,
        running: false,
        progress: 100,
        showPreview: result?.locked ? true : prev.showPreview,
        locked: Boolean(result?.locked),
        previewPages: result?.previewPages,
        message: result?.message || 'Word 已导出，请打开文档核对图片、表格和版式。',
        warnings: result?.warnings || prev.warnings,
        filePath: result?.locked ? undefined : result?.path,
        assetId: result?.assetId,
        fileName: result?.fileName,
      }));
      void refreshCommercialAccount();
      showToast(result?.message || 'Word 已导出', (result?.warnings?.length || result?.locked) ? 'info' : 'success');
    } catch (error) {
      const message = error instanceof Error ? error.message : '导出 Word 失败';
      const detail = isWebRuntime && error instanceof BridgeError && error.code === 'INVALID_SECTION_BODY'
        ? error.detail : undefined;
      const sectionId = detail && typeof detail === 'object' && 'sectionId' in detail
        && typeof detail.sectionId === 'string' ? detail.sectionId : undefined;
      const sectionIssues = readExportSectionIssues(detail, state.outlineData.outline);
      const repairable = !sectionIssues?.length && sectionId && collectLeafItems(state.outlineData.outline)
        .some(item => item.id === sectionId && item.content_mode === 'ai-generate');
      setExportProgress((prev) => ({
        ...prev,
        open: true,
        running: false,
        progress: 100,
        message: sectionIssues?.length ? '' : message,
        error: message,
        invalidSectionId: repairable ? sectionId : undefined,
        sectionIssues,
      }));
      if (!sectionIssues?.length) showToast(message, 'error');
    } finally {
      unsubscribe?.();
    }
  };

  const openInvalidSection = (sectionId: string) => {
    setExportProgress(initialExportProgress);
    setSectionRepairRequest({ sectionId });
    void switchStep('content-edit');
  };

  const handleOpenExportedFile = async () => {
    if (isWebRuntime && exportProgress.assetId) {
      await downloadWordAsset(exportProgress.assetId, exportProgress.fileName);
      return;
    }
    if (!exportProgress.filePath) return;
    try {
      await window.milobid?.export.openFile(exportProgress.filePath);
    } catch (error) {
      const message = error instanceof Error ? error.message : '打开文件失败';
      showToast(message, 'error');
    }
  };

  // 使用「导出模板」中保存的模板直接导出，不再临时改选。
  const exportWordWithConfiguredTemplate = async () => {
    const templateId = state.exportTemplateId.trim();
    if (!templateId && state.documentType !== 'technical_plan') {
      showToast('请先到「编制方案 → 导出模板」选择模板', 'info');
      return;
    }
    await runExportWord();
  };

  const createExportTemplate = () => {
    setExportTemplateEditorOpen(true);
  };

  const saveBusinessFillReview = async (submission: BusinessFillReviewSubmission) => {
    const saved = await window.milobid!.technicalPlan.saveBusinessFillReview(submission);
    setState((prev) => ({ ...prev, ...saved }));
  };

  // 无论操作成功或失败，都读取后台完整快照，让正文及 Word 缓存跟随实际状态。
  const runAndRefreshTechnicalPlan = async <T,>(action: () => Promise<T>): Promise<T> => {
    let operationFailed = false;
    try {
      return await action();
    } catch (error) {
      operationFailed = true;
      throw error;
    } finally {
      try {
        const latestState = await window.milobid!.technicalPlan.loadState();
        setState(latestState);
      } catch (error) {
        const message = `刷新技术方案状态失败：${error instanceof Error ? error.message : String(error)}`;
        // 刷新失败不能覆盖原操作异常；操作成功时则阻止调用方继续提示成功。
        if (!operationFailed) throw new Error(message);
        showToast(message, 'error');
      }
    }
  };

  // 重置正文阶段；清理报错后也同步已提交的正文状态。
  const resetContentGeneration = async () => {
    await runAndRefreshTechnicalPlan(() => window.milobid!.technicalPlan.resetContentGeneration());
  };

  const saveContentGenerationOptions = async (contentGenerationOptions: ContentGenerationOptions) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ contentGenerationOptions });
    setState(prev => ({ ...prev, contentGenerationOptions: saved?.contentGenerationOptions ?? contentGenerationOptions }));
  };

  // 保存后同步当前方案口径及任务状态。
  const saveGlobalFacts = async (globalFacts: GlobalFactGroupState[]) => {
    await runAndRefreshTechnicalPlan(() => window.milobid!.technicalPlan.saveGlobalFacts(globalFacts));
  };

  // 保存目录后同步快照，不用提交前的目录覆盖后台实际结果。
  const saveOutline = async (request: SaveOutlineRequest) => {
    await runAndRefreshTechnicalPlan(() => window.milobid!.technicalPlan.saveOutline(request));
  };

  const saveOutlineSelection = async (request: SaveOutlineSelectionRequest) => {
    await window.milobid?.technicalPlan.saveOutlineSelection(request);
  };

  const saveGenerationOutlineMode = async (outlineMode: TechnicalPlanState['outlineMode']) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ outlineMode });
    setState((prev) => ({ ...prev, outlineMode: saved?.outlineMode ?? outlineMode }));
  };

  const saveGenerationOutlineExpansionMode = async (outlineExpansionMode: TechnicalPlanState['outlineExpansionMode']) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ outlineExpansionMode });
    setState((prev) => ({ ...prev, outlineExpansionMode: saved?.outlineExpansionMode ?? outlineExpansionMode }));
  };

  const saveGenerationWordControlOptions = async (outlineWordControlOptions: OutlineWordControlOptions) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ outlineWordControlOptions });
    setState((prev) => ({
      ...prev,
      outlineWordControlOptions: saved?.outlineWordControlOptions ?? outlineWordControlOptions,
      targetPages: saved.targetPages,
    }));
  };

  const saveGenerationReferenceKnowledge = async (referenceKnowledgeDocumentIds: string[]) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ referenceKnowledgeDocumentIds });
    setState((prev) => ({
      ...prev,
      referenceKnowledgeDocumentIds: saved?.referenceKnowledgeDocumentIds ?? referenceKnowledgeDocumentIds,
    }));
  };

  const saveGenerationGlobalFactsMode = async (globalFactsMode: GlobalFactsMode) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ globalFactsMode });
    setState((prev) => ({ ...prev, globalFactsMode: saved?.globalFactsMode ?? globalFactsMode }));
  };

  const saveGenerationExportTemplate = async (exportTemplateId: string) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ exportTemplateId });
    setState((prev) => ({ ...prev, exportTemplateId: saved?.exportTemplateId ?? exportTemplateId }));
  };

  // 独立保存模板样式范围，只合并本字段，避免覆盖同时保存的模板和任务状态。
  const saveGenerationExportTemplateScope = async (exportTemplateScope: ExportTemplateScope) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ exportTemplateScope });
    setState((prev) => ({ ...prev, exportTemplateScope: saved?.exportTemplateScope ?? exportTemplateScope }));
  };

  const saveBidFormatMode = async (bidFormatMode: BidFormatMode) => {
    const saved = await window.milobid.technicalPlan.saveGenerationConfig({ bidFormatMode });
    setState(prev => ({ ...prev, bidFormatMode: saved.bidFormatMode, contentGenerationOptions: saved.contentGenerationOptions }));
  };

  const saveScheme = async (change: Partial<NonNullable<TechnicalPlanState['schemeReview']>>) => {
    const schemeReview = { duration: 0, focus: '', links: null, ...state.schemeReview, ...change };
    await window.milobid.technicalPlan.saveGenerationConfig({ schemeReview, documentId: state.documentId || getDocumentId() || '' });
    setState(prev => ({ ...prev, schemeReview }));
  };

  const saveTargetPages = async (targetPages: number, outlineWordControlOptions: OutlineWordControlOptions) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({
      targetPages,
      outlineWordControlOptions,
    });
    setState((prev) => ({
      ...prev,
      targetPages: saved?.targetPages ?? targetPages,
      outlineWordControlOptions: saved?.outlineWordControlOptions ?? outlineWordControlOptions,
    }));
  };

  const saveModelPresetId = async (modelPresetId: string) => {
    const saved = await window.milobid!.technicalPlan.saveGenerationConfig({ modelPresetId });
    setState((prev) => ({ ...prev, modelPresetId: saved?.modelPresetId ?? modelPresetId }));
  };

  const handleAiRefineChapter = async (chapter: OutlineItem, range: '3-5' | '6-10') => {
    const requirement = `请将章节「${chapter.number} ${chapter.title}」按照招标评分要点与现场工程施工逻辑，细化拆分为 ${range} 条具体可执行的子目（保留其余章节结构不变），每条子目补充清晰的编制要点描述。`;
    if (!isWebRuntime || !window.milobid?.tasks.startOutlineAdjustment) {
      setAdjustmentDraft({ type: 'outline-adjustment', requirement });
      return;
    }
    try {
      const result = await window.milobid.tasks.startOutlineAdjustment({
        requirement,
        confirmInvalidateContent: Boolean(adjustmentClears),
      });
      if (!result?.success || !result.taskId) {
        throw new Error('启动 AI 细化子目失败');
      }
      const now = new Date().toISOString();
      setState((prev) => ({
        ...prev,
        outlineAdjustmentTask: {
          task_id: result.taskId,
          type: 'outline-adjustment',
          status: result.status,
          progress: 5,
          logs: [`正在按评分细则细化「${chapter.title}」（${range} 条子目）...`],
          started_at: now,
          updated_at: now,
        },
      }));
      showToast(`已启动「${chapter.title}」AI 拆解（${range} 条子目）`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : 'AI 细化子目失败', 'error');
    }
  };

  const handlePageBudgetTrim = async (payload: { targetPages: number; targetWords: number; requirement: string }) => {
    try {
      const nextWordOptions: OutlineWordControlOptions = {
        minimumWords: Math.max(1000, Math.round((payload.targetWords * 0.9) / 1000) * 1000),
        maximumWords: Math.max(2000, Math.round((payload.targetWords * 1.1) / 1000) * 1000),
        sectionWords: state.outlineWordControlOptions?.sectionWords || 3000,
      };
      await saveTargetPages(payload.targetPages, nextWordOptions);

      if (isWebRuntime && window.milobid?.tasks.startBidDocumentAdjustment) {
        if (!state.documentAdjustmentEnabled && window.milobid.technicalPlan.enableDocumentAdjustment) {
          const enabled = await window.milobid.technicalPlan.enableDocumentAdjustment({});
          applyDocumentAdjustment(enabled);
        }
        const result = await window.milobid.tasks.startBidDocumentAdjustment({ requirement: payload.requirement });
        if (!result?.success || !result.task) {
          throw new Error('启动按页数精简任务失败');
        }
        applyDocumentAdjustment({
          bidDocumentAdjustmentTask: result.task,
          documentAdjustmentEnabled: true,
          documentAdjustmentHistory: result.documentAdjustmentHistory,
          documentAdjustmentConversation: result.documentAdjustmentConversation,
        });
        showToast(`已启动整本按页数调整任务（目标约 ${payload.targetPages} 页）`, 'success');
      } else {
        setDocumentAdjustmentDialog({ requirement: payload.requirement });
        showToast(`目标篇幅已更新为约 ${payload.targetPages} 页，请在调整窗口中确认提交`, 'info');
      }
    } catch (error) {
      showToast(error instanceof Error ? error.message : '发起按页数调整失败', 'error');
      throw error;
    }
  };

  const handleAiSupplementScoringPoint = async (point: ScoringPointItem) => {
    const requirement = `请针对当前大纲尚未覆盖的招标评分点「${point.title}」（分值权重：${point.weight === null ? '未单列' : `${point.weight} 分`}；评分要求：${point.requirement || '完整响应该项技术评分细则'}），在当前目录结构中最合理的位置增补专门的对应章节或子目（保留其余已有章节结构与编排不变），并写明该新增章节的编制思路与关键技术响应点。`;
    if (!isWebRuntime || !window.milobid?.tasks.startOutlineAdjustment) {
      setAdjustmentDraft({ type: 'outline-adjustment', requirement });
      return;
    }
    try {
      const result = await window.milobid.tasks.startOutlineAdjustment({
        requirement,
        confirmInvalidateContent: Boolean(adjustmentClears),
      });
      if (!result?.success || !result.taskId) {
        throw new Error('启动 AI 增补章节失败');
      }
      const now = new Date().toISOString();
      setState((prev) => ({
        ...prev,
        outlineAdjustmentTask: {
          task_id: result.taskId,
          type: 'outline-adjustment',
          status: result.status,
          progress: 8,
          logs: [`正在针对评分点「${point.title}」（${point.weight}分）增补对应章节...`],
          started_at: now,
          updated_at: now,
        },
      }));
      showToast(`已启动 AI 针对「${point.title}」自动增补章节`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : 'AI 增补章节失败', 'error');
    }
  };

  // The server carries issue ids through all phases, including after a remount.
  useEffect(() => {
    if (!hydrated || activeConsistencyFix || fixingIssueKey) return;
    const tasks = [state.bidDocumentAdjustmentTask, state.sectionAdjustmentTask];
    const task = tasks.find(item => item?.consistencyFix && item.status === 'running')
      || tasks.find(item => item?.consistencyFix && !restoredFixes.current.has(item.task_id));
    if (!task?.consistencyFix) return;
    restoredFixes.current.add(task.task_id);
    const fix = task.consistencyFix;
    if (task.status === 'success' || (task.status !== 'running' && !fix.issueKeys.some(key => {
      const record = state.resolvedConsistencyIssues?.[key];
      return !isClosed(record) && (!record?.taskId || record.taskId === task.task_id || Date.parse(record.resolvedAt) < Date.parse(task.finished_at || task.updated_at));
    }))) return;
    setActiveConsistencyFix({ ...fix, taskId: task.task_id, taskType: task.type });
  }, [hydrated, activeConsistencyFix, fixingIssueKey, state.bidDocumentAdjustmentTask, state.sectionAdjustmentTask, state.resolvedConsistencyIssues]);

  const handleFixConflict = (error: unknown) => {
    if (!(error instanceof BridgeError) || error.code !== 'TASK_RUNNING') return false;
    showToast('已有任务占用编制工作区，请查看任务进度后再试', 'info');
    window.dispatchEvent(new Event('milobid-task-center'));
    void window.milobid.technicalPlan.loadState().then(latest => {
      if (latest.documentId === state.documentId) applyDocumentAdjustment(latest);
    }).catch(() => undefined);
    return true;
  };

  // 监听阶段 5 一致性 AI 修复后台任务：以服务端事务内的逐项复核结果为准
  useEffect(() => {
    if (!activeConsistencyFix) return;
    const task = activeConsistencyFix.taskType === 'section-adjustment'
      ? state.sectionAdjustmentTask
      : state.bidDocumentAdjustmentTask;
    if (!task || task.task_id !== activeConsistencyFix.taskId) return;
    if (task.status === 'running' || task.status === 'pausing') return;
    restoredFixes.current.add(task.task_id);

    if (task.status === 'success') {
      const passed = activeConsistencyFix.issueKeys.filter(k => isClosed(state.resolvedConsistencyIssues?.[k])).length;
      setLastFixErrors((prev) => {
        const next = { ...prev };
        activeConsistencyFix.issueKeys.forEach((k) => delete next[k]);
        return next;
      });
      // 正文已更新，清除旧导出缓存提示用户重新合成最新成品
      setExportProgress((prev) => (prev.assetId ? { ...prev, assetId: undefined, fileName: undefined, showPreview: false } : prev));
      setLatestExportedAsset(null);
      setActiveConsistencyFix(null);
      showToast(`AI 修订结束，复核通过 ${passed} 项，仍需处理 ${activeConsistencyFix.issueKeys.length - passed} 项`, 'info');
      return;
    }

    const errMsg = task.error || task.message || 'AI 修复任务未完成，请重试';
    setLastFixErrors((prev) => {
      const next = { ...prev };
      activeConsistencyFix.issueKeys.forEach((k) => {
        if (!isClosed(state.resolvedConsistencyIssues?.[k])) next[k] = errMsg;
      });
      return next;
    });
    setActiveConsistencyFix(null);
  }, [activeConsistencyFix, showToast, state.bidDocumentAdjustmentTask, state.resolvedConsistencyIssues, state.sectionAdjustmentTask]);

  const activeConsistencyFixView = useMemo<ActiveConsistencyFixView | null>(() => {
    if (!activeConsistencyFix) return null;
    const task = activeConsistencyFix.taskType === 'section-adjustment'
      ? state.sectionAdjustmentTask
      : state.bidDocumentAdjustmentTask;
    const latestLog = task?.logs?.[task.logs.length - 1];
    const message = (task?.task_id === activeConsistencyFix.taskId ? (task.message || latestLog) : '')
      || `正在修订「${activeConsistencyFix.subjects.slice(0, 2).join('、')}」涉及章节...`;
    return {
      issueKeys: activeConsistencyFix.issueKeys,
      taskId: activeConsistencyFix.taskId,
      taskType: activeConsistencyFix.taskType,
      message,
      status: task?.status || 'running',
    };
  }, [activeConsistencyFix, state.bidDocumentAdjustmentTask, state.sectionAdjustmentTask]);

  const handleAiFixConsistencyIssue = async (issue: ContentConsistencyIssue, key: string) => {
    if (submittingFix.current || deliveryBusy) {
      showToast('当前已有 AI 修复任务正在执行，请等待完成后继续', 'info');
      return;
    }
    const consistencyFix = { issueKeys: [key], subjects: [issue.subject], batch: false };
    const sectionIds = Array.from(new Set((issue.evidence || []).map((ev) => ev.sectionId).filter(Boolean)));
    const requirement = `请修复全文一致性风险【${issue.subject}】：${issue.description}${issue.suggestion ? `。修改要求：${issue.suggestion}` : '。请严格对照全局锁定工程指标统一相关数值与表述。'}`;
    submittingFix.current = true;
    setFixingIssueKey(key);
    setLastFixErrors((prev) => {
      if (!prev[key]) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
    try {
      if (isWebRuntime && sectionIds.length === 1 && !state.documentAdjustmentEnabled && window.milobid?.tasks.startSectionAdjustment) {
        const result = await window.milobid.tasks.startSectionAdjustment({ sectionId: sectionIds[0], requirement, consistencyFix });
        if (!result?.success || !result.task) throw new Error('启动小节 AI 修复失败');
        acceptSectionAdjustmentStart(result.task);
        setActiveConsistencyFix({
          issueKeys: [key],
          subjects: [issue.subject],
          taskId: result.task.task_id,
          taskType: 'section-adjustment',
        });
        return;
      }
      if (isWebRuntime && window.milobid?.tasks.startBidDocumentAdjustment) {
        if (!state.documentAdjustmentEnabled && window.milobid.technicalPlan.enableDocumentAdjustment) {
          const enabled = await window.milobid.technicalPlan.enableDocumentAdjustment({});
          applyDocumentAdjustment(enabled);
        }
        const result = await window.milobid.tasks.startBidDocumentAdjustment({
          requirement, consistencyFix,
          ...(sectionIds.length ? { sectionIds } : {}),
        });
        if (!result?.success || !result.task) throw new Error('启动整本 AI 修复失败');
        applyDocumentAdjustment({
          bidDocumentAdjustmentTask: result.task,
          documentAdjustmentEnabled: true,
          documentAdjustmentHistory: result.documentAdjustmentHistory,
          documentAdjustmentConversation: result.documentAdjustmentConversation,
        });
        setActiveConsistencyFix({
          issueKeys: [key],
          subjects: [issue.subject],
          taskId: result.task.task_id,
          taskType: 'bid-document-adjustment',
        });
        return;
      }
      setDocumentAdjustmentDialog({ requirement });
    } catch (error) {
      if (handleFixConflict(error)) return;
      const msg = error instanceof Error ? error.message : '一键 AI 修复启动失败';
      setLastFixErrors((prev) => ({ ...prev, [key]: msg }));
      showToast(msg, 'error');
    } finally {
      submittingFix.current = false;
      setFixingIssueKey(null);
    }
  };

  const handleAiBatchFixConsistencyIssues = async (issues: Array<ContentConsistencyIssue & { key: string }>) => {
    if (!issues.length) return;
    if (submittingFix.current || deliveryBusy) {
      showToast('当前已有 AI 修复任务正在执行，请等待完成后继续', 'info');
      return;
    }
    const issueKeys = issues.map((item) => item.key);
    const subjects = issues.map((item) => item.subject);
    const consistencyFix = { issueKeys, subjects, batch: true };
    const sectionIds = Array.from(new Set(
      issues.flatMap((issue) => (issue.evidence || []).map((ev) => ev.sectionId).filter(Boolean)),
    ));
    const detailsText = issues
      .map((issue, idx) => `${idx + 1}. 【${issue.subject}】${issue.description}${issue.suggestion ? `；建议：${issue.suggestion}` : ''}`)
      .join('\n');
    const requirement = `请一次性批量修复以下 ${issues.length} 项全文一致性冲突，严格保持全文口径统一且不改变其他无关段落：\n${detailsText}`;

    submittingFix.current = true;
    setFixingIssueKey(issueKeys[0]);
    try {
      if (isWebRuntime && window.milobid?.tasks.startBidDocumentAdjustment) {
        if (!state.documentAdjustmentEnabled && window.milobid.technicalPlan.enableDocumentAdjustment) {
          const enabled = await window.milobid.technicalPlan.enableDocumentAdjustment({});
          applyDocumentAdjustment(enabled);
        }
        const result = await window.milobid.tasks.startBidDocumentAdjustment({
          requirement, consistencyFix,
          ...(sectionIds.length ? { sectionIds } : {}),
        });
        if (!result?.success || !result.task) throw new Error('启动批量 AI 修复失败');
        applyDocumentAdjustment({
          bidDocumentAdjustmentTask: result.task,
          documentAdjustmentEnabled: true,
          documentAdjustmentHistory: result.documentAdjustmentHistory,
          documentAdjustmentConversation: result.documentAdjustmentConversation,
        });
        setActiveConsistencyFix({
          issueKeys,
          subjects,
          taskId: result.task.task_id,
          taskType: 'bid-document-adjustment',
        });
        return;
      }
      setDocumentAdjustmentDialog({ requirement });
    } catch (error) {
      if (handleFixConflict(error)) return;
      showToast(error instanceof Error ? error.message : '启动批量 AI 修复失败', 'error');
    } finally {
      submittingFix.current = false;
      setFixingIssueKey(null);
    }
  };

  const handleMarkIssueResolvedManually = async (issue: ContentConsistencyIssue & { key: string }) => {
    const nextResolved: Record<string, ResolvedConsistencyIssueRecord> = {
      ...(state.resolvedConsistencyIssues || {}),
      [issue.key]: {
        issueKey: issue.key,
        subject: issue.subject,
        summary: '已由人工核对确认无误', verification: 'manual',
        resolvedAt: new Date().toISOString(),
      },
    };
    if (submittingFix.current || deliveryBusy || !window.milobid.technicalPlan.saveResolvedConsistencyIssues) return;
    submittingFix.current = true; setFieldBusy(true);
    try {
      const latest = await window.milobid.technicalPlan.saveResolvedConsistencyIssues({ [issue.key]: nextResolved[issue.key] }, state.documentId);
      if (latest.documentId !== state.documentId) return;
      setState(prev => ({ ...prev, resolvedConsistencyIssues: latest.resolvedConsistencyIssues }));
    } catch (e) { showToast(e instanceof Error ? e.message : '保存核对结果失败', 'error'); return; }
    finally { submittingFix.current = false; setFieldBusy(false); }
    showToast(`已将「${issue.subject}」标记为已核对`, 'success');
  };

  const refreshCommercialAccount = useCallback(async () => {
    if (!window.milobid?.commercial) return;
    try {
      const account = await window.milobid.commercial.getAccount();
      setCommercialAccount(account);
    } catch {
      // ignore if commercial service unavailable
    }
  }, []);

  useEffect(() => {
    if (hydrated || exportProgress.open) {
      void refreshCommercialAccount();
    }
  }, [hydrated, contentStageMode, exportProgress.open, refreshCommercialAccount]);

  const handleUnlockProjectExport = async () => {
    if (!window.milobid?.commercial) return;
    setUnlockingExport(true);
    try {
      const updated = await window.milobid.commercial.unlockExport();
      setCommercialAccount(updated);
      setExportProgress((prev) => ({
        ...prev,
        locked: false,
        message: prev.assetId ? '已解锁完整版，可立即下载 DOCX 或发送成品至邮箱。' : prev.message,
      }));
      showToast(`已成功解锁完整版导出（当前剩余额度 ${updated.creditsBalance} 点）`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '解锁完整版失败', 'error');
    } finally {
      setUnlockingExport(false);
    }
  };

  const handleDeliverEmail = async () => {
    if (!deliveryEmail.trim()) {
      showToast('请先输入接收邮箱地址', 'info');
      return;
    }
    if (!window.milobid?.commercial) {
      showToast('邮件服务不可用，未发送成品', 'error');
      return;
    }
    setDeliveringEmail(true);
    try {
      const assetId = currentReadyExportAssetId;
      if (managedTechnical && (deliveryBusy || !deliveryCheck?.final || !assetId)) throw new Error('请先复核本版成品并定稿');
      if (managedTechnical) {
        const current = await window.milobid.technicalPlan.reviewDelivery({ documentId: state.documentId! });
        updateCheck(current);
        if (!current.final || current.stale || current.assetId !== assetId) throw new Error('检查稿已变化，请重新核对后发送');
      }
      const res = await window.milobid.commercial.deliverEmail({
        recipientEmail: deliveryEmail.trim(),
        ...(managedTechnical ? { documentId: state.documentId } : {}),
        ...(assetId ? { assetId } : {}),
      });
      showToast(res.message || `已将成品发送至 ${deliveryEmail.trim()}`, 'success');
      setChartDialogKind(null);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '发送成品邮件失败', 'error');
    } finally {
      setDeliveringEmail(false);
    }
  };

  const managedTechnical = state.documentType === 'technical_plan' && !!state.documentId;
  const deliveryLocked = isWebRuntime && managedTechnical && deliverySync !== 'ready';
  const deliveryBusy = fieldBusy || deliveringEmail || deliveryLocked || !!exportBlockingTask || isExporting || qualityRunning || !!fixingIssueKey || !!activeConsistencyFix;
  const currentReadyExportAssetId = managedTechnical ? (deliveryCheck?.stale ? undefined : deliveryCheck?.assetId) : exportProgress.assetId || repairedWordAssetId || latestExportedAsset?.id;
  const currentReadyExportFileName = managedTechnical ? deliveryCheck?.fileName : exportProgress.fileName || documentTaskDetails?.file_name || latestExportedAsset?.fileName;

  const handleDownloadWordFromStage5 = () => {
    if (currentReadyExportAssetId) {
      void downloadWordAsset(currentReadyExportAssetId, currentReadyExportFileName);
      return;
    }
    void exportWordWithConfiguredTemplate();
  };

  const handlePreviewPdfFromStage5 = () => {
    if (currentReadyExportAssetId) {
      setExportProgress((prev) => ({
        ...prev,
        open: true,
        running: false,
        progress: 100,
        showPreview: true,
        assetId: currentReadyExportAssetId,
        fileName: currentReadyExportFileName,
      }));
      return;
    }
    void exportWordWithConfiguredTemplate();
  };

  const handleExportTemplateSaved = async (template: ExportTemplateRecord) => {
    await loadExportTemplates();
    try {
      await saveGenerationExportTemplate(template.template_id);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存导出模板选择失败', 'error');
    }
  };

  const openBidTemplate = async () => {
    const result = await window.milobid?.technicalPlan.openBidTemplate();
    if (!result?.success) {
      showToast(result?.message || '无法打开投标模版', 'error');
    }
  };

  const outlineGenerationStatus = state.outlineGenerationTask?.status;
  const isOutlineGenerating = outlineGenerationStatus === 'running' || outlineGenerationStatus === 'pausing';
  const outlineAdjustmentStatus = state.outlineAdjustmentTask?.status;
  const isOutlineAdjusting = outlineAdjustmentStatus === 'running' || outlineAdjustmentStatus === 'pausing';
  const generationConfigLocked = Boolean(state.contentGenerationRuntime?.generation_started || state.contentGenerationTask);
  const outlineConfigLocked = generationConfigLocked || isOutlineGenerating;
  const isGlobalFactsGenerating = state.globalFactsTask?.status === 'running' || state.globalFactsTask?.status === 'pausing';
  const globalFactsConfigLocked = generationConfigLocked || isGlobalFactsGenerating || isGlobalFactsAdjusting;
  const contentConfigLocked = generationConfigLocked;
  const isFactsAiStep = showSchemeFacts && workbenchStep === 'content-edit';
  const adjustmentType: AdjustmentTaskType = isFactsAiStep ? 'global-facts-adjustment' : 'outline-adjustment';
  const webAdjustmentBlocked = isWebRuntime && (Boolean(exportBlockingTask) || submittingAdjustment);
  const isAiAdjusting = isFactsAiStep ? isGlobalFactsAdjusting : isOutlineAdjusting;
  const aiAdjustDisabled = webAdjustmentBlocked || (isFactsAiStep
    ? !state.globalFacts.length || isGlobalFactsGenerating || isGlobalFactsAdjusting
    : !state.outlineData || !state.outlineWordControlSnapshot || isOutlineGenerating || isOutlineAdjusting || isBidTemplateExtracting);
  const adjustmentHint = isWebRuntime
    ? (exportBlockingTask ? '请先结束当前技术方案任务' : `按要求调整当前${adjustmentSubject(adjustmentType)}`)
    : `通过桌宠 AI 对话调整当前${adjustmentSubject(adjustmentType)}`;
  const aiAdjustTooltip = isFactsAiStep
    ? (isGlobalFactsAdjusting
      ? 'AI 正在按要求调整方案编写口径，请稍候'
      : isGlobalFactsGenerating || !state.globalFacts.length
        ? '方案口径生成结束后才能使用 AI 调整'
        : adjustmentHint)
    : (isOutlineAdjusting
      ? 'AI 正在按要求调整目录，请稍候'
      : isBidTemplateExtracting
        ? '投标模版正在重新提取，请等待结束后再调整目录'
      : isOutlineGenerating || !state.outlineData
        ? '目录生成结束后才能使用 AI 调整'
        : !state.outlineWordControlSnapshot
          ? '当前目录缺少字数控制生效配置，请重新生成目录'
          : adjustmentHint);

  const openPetAiChat = useCallback(async () => {
    await window.milobid!.plugins.notifyEvent(PET_PLUGIN_ID, 'open-ai-chat');
  }, []);

  const handleAiAdjustClick = useCallback(async () => {
    if (isWebRuntime) {
      setAdjustmentDraft({ type: adjustmentType, requirement: '' });
      return;
    }
    try {
      const plugins = await window.milobid!.plugins.getAvailablePlugins();
      const pet = plugins.find((plugin) => plugin.id === PET_PLUGIN_ID);
      if (!pet) {
        showToast('插件市场中未找到桌宠插件，请在插件市场刷新后重试', 'error');
        return;
      }
      if (!pet.installed || !pet.enabled) {
        setPetInstallDialogOpen(true);
        return;
      }
      await openPetAiChat();
      showToast('请在桌宠对话框中输入调整要求', 'info');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '打开桌宠 AI 对话失败', 'error');
    }
  }, [adjustmentType, isWebRuntime, openPetAiChat, showToast]);

  const submitAdjustment = async () => {
    const requirement = adjustmentDraft?.requirement.trim();
    if (!adjustmentDraft || !requirement || aiAdjustDisabled) return;

    const type = adjustmentDraft.type;
    const subject = adjustmentSubject(type);
    const taskField = type === 'outline-adjustment' ? 'outlineAdjustmentTask' : 'globalFactsAdjustmentTask';
    setSubmittingAdjustment(true);
    try {
      const payload = { requirement, confirmInvalidateContent: Boolean(adjustmentClears) };
      const result = type === 'outline-adjustment'
        ? await window.milobid?.tasks.startOutlineAdjustment?.(payload)
        : await window.milobid?.tasks.startGlobalFactsAdjustment?.(payload);
      if (!result?.success || !result.taskId) {
        throw new Error(`启动${subject} AI 调整失败`);
      }
      const now = new Date().toISOString();
      setState(prev => {
        // 快速完成的任务可能先通过 SSE 到达。
        if (prev[taskField]?.task_id === result.taskId) return prev;
        return {
          ...prev,
          [taskField]: {
            task_id: result.taskId,
            type,
            status: result.status,
            progress: 5,
            logs: [`已启动${subject} AI 调整`],
            started_at: now,
            updated_at: now,
          },
        };
      });
      setAdjustmentDraft(null);
    } catch (error) {
      showToast(error instanceof Error ? error.message : `启动${subject} AI 调整失败`, 'error');
    } finally {
      setSubmittingAdjustment(false);
    }
  };

  const installPetPluginAndOpenChat = useCallback(async () => {
    setInstallingPetPlugin(true);
    try {
      const plugins = await window.milobid!.plugins.getAvailablePlugins();
      const pet = plugins.find((plugin) => plugin.id === PET_PLUGIN_ID);
      if (!pet) {
        throw new Error('插件市场中未找到桌宠插件');
      }
      if (!pet.installed) {
        await window.milobid!.plugins.install(PET_PLUGIN_ID);
      }
      await window.milobid!.plugins.enable(PET_PLUGIN_ID);
      setPetInstallDialogOpen(false);
      await openPetAiChat();
      showToast('桌宠已启用，请在桌宠对话框中输入调整要求', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '安装桌宠插件失败', 'error');
    } finally {
      setInstallingPetPlugin(false);
    }
  }, [openPetAiChat, showToast]);
  const navigationActions = workbenchStep === 'content-edit' && !isDeliveryStage ? [
    {
      id: 'previous-step',
      label: '返回大纲',
      icon: <ToolbarArrowLeftIcon />,
      onClick: () => { void switchStep('outline-generation'); },
    },
    {
      id: 'document-adjustment',
      label: documentTaskRunning ? 'AI 调整中…' : '整本 AI 调整',
      disabled: !canAdjustDocument || (Boolean(exportBlockingTask) && !documentTaskRunning) || isExporting || submittingDocumentAdjustment,
      tooltip: documentTaskRunning ? '查看调整对话' : canAdjustDocument ? '提交整本投标文件的调整要求' : '完成正文生成后可启用整本 AI 调整',
      onClick: () => setDocumentAdjustmentDialog({ requirement: '' }),
    },
  ] : [];

  const toolbarGroups = [
    ...(workbenchStep === 'outline-generation' || (isFactsAiStep && Boolean(state.globalFacts.length)) ? [{
      id: 'technical-plan-ai',
      actions: [
        {
          id: 'ai-adjust',
          label: isAiAdjusting ? 'AI调整中' : 'AI调整',
          icon: <ToolbarSparkleIcon />,
          variant: 'ai' as const,
          disabled: aiAdjustDisabled,
          tooltip: aiAdjustTooltip,
          onClick: () => { void handleAiAdjustClick(); },
        },
      ],
    }] : []),
    ...((workbenchStep === 'outline-generation' || workbenchStep === 'content-edit') && state.bidTemplateExists ? [{
      id: 'technical-plan-template',
      actions: [
        {
          id: 'view-bid-template',
          label: '查看投标模版',
          icon: <ToolbarDocumentIcon />,
          variant: 'secondary' as const,
          tooltip: '在 Word 中查看投标模版；在 Word 中的手工修改会在回填时被覆盖',
          onClick: () => { void openBidTemplate(); },
        },
      ],
    }] : []),
    ...(navigationActions.length > 0 ? [{
      id: 'technical-plan-navigation',
      actions: navigationActions,
    }] : []),
  ];

  if (!hydrated) {
    return (
      <div className="page-stack technical-workbench">
        <div className="mb-dash-loading" role="status" aria-live="polite">
          正在加载标书编制工作台...
        </div>
      </div>
    );
  }

  return (
    <div className="page-stack technical-workbench has-page-toolbar">
      <ProcessStepBar
        steps={processSteps}
        currentKey={activeStageKey}
        onStepClick={handleStageBarClick}
      />

      <section className="mb-content-extension-bar" aria-label="项目底料与编制设置">
          <div className="mb-ext-group">
            <span className="mb-ext-label">{foundation?.sectionTitle || '编制依据'}</span>
            <span role="status">{wrongLot
              ? '请在看板切回本方案的标段 ' + (state.documentLotTitle || reference?.sectionTitle || '')
              : needsFoundationReview ? '招标要求有更新，请对照最新资料复核已有大纲和正文'
                : foundationReady ? '招标要求已确认' : '请先在「工程项目」确认底料，再生成大纲'}</span>
          </div>
          <div className="mb-ext-group">
            <span>{state.bidFormatMode === 'blind' ? '暗标' : '明标'}{foundation?.rules?.monochrome ? ' · 黑白' : ''}{state.targetPages ? ' · 目标 ' + state.targetPages + ' 页' : ''}{foundation?.rules?.pageLimit ? ' · 上限 ' + foundation.rules.pageLimit + ' 页' : ''}</span>
            {foundationReady && needsFoundationReview && !wrongLot && state.outlineData && (
              <button type="button" className="mb-ext-chip" disabled={reviewingFoundation} onClick={() => void reviewFoundation()}>
                已核对本方案
              </button>
            )}
            <button type="button" className="mb-ext-chip" aria-expanded={advancedSettingsOpen} onClick={() => { setGenerationSettingsTab('content'); setAdvancedSettingsOpen(true); }}>编制方案</button>
          </div>
        </section>

      <AdvancedSettingsDrawer
        open={advancedSettingsOpen}
        onOpenChange={setAdvancedSettingsOpen}
        settingsProps={{
          activeTab: generationSettingsTab,
          pageCap: foundation?.rules?.pageLimit,
          technical: state.documentType === 'technical_plan',
          schemeControls: <QuickSetupCards state={state} configLocked={outlineConfigLocked}
            modelPresets={commercialAccount?.modelPresets || []} onSaveBidFormatMode={saveBidFormatMode}
            onSaveTargetPages={saveTargetPages} onSaveModelPresetId={saveModelPresetId} onSaveReview={saveScheme} />,
          onActiveTabChange: setGenerationSettingsTab,
          originalPlanFile: state.originalPlanFile,
          outlineMode: state.outlineMode,
          outlineModeRequiresRegeneration: outlineModeRequiresRegeneration,
          outlineExpansionMode: state.outlineExpansionMode || 'ai-complement',
          outlineWordControlOptions: state.outlineWordControlOptions,
          outlineWordControlSnapshot: state.outlineWordControlSnapshot,
          referenceKnowledgeDocumentIds: state.referenceKnowledgeDocumentIds,
          globalFactsMode: state.globalFactsMode || 'fabricate',
          exportTemplateId: state.exportTemplateId,
          exportTemplateScope: state.exportTemplateScope,
          exportTemplates: exportTemplates,
          exportTemplatesLoading: exportTemplatesLoading,
          contentGenerationOptions: state.contentGenerationOptions,
          hasOutlineData: Boolean(state.outlineData),
          outlineConfigLocked: outlineConfigLocked,
          globalFactsConfigLocked: globalFactsConfigLocked,
          contentConfigLocked: contentConfigLocked,
          generationConfigLocked: generationConfigLocked,
          onOriginalPlanChanged: (nextState) => setState((prev) => ({ ...prev, ...nextState })),
          onOutlineModeChange: saveGenerationOutlineMode,
          onOutlineExpansionModeChange: saveGenerationOutlineExpansionMode,
          onOutlineWordControlOptionsChange: saveGenerationWordControlOptions,
          onReferenceKnowledgeDocumentIdsChange: saveGenerationReferenceKnowledge,
          onGlobalFactsModeChange: saveGenerationGlobalFactsMode,
          onExportTemplateIdChange: saveGenerationExportTemplate,
          onExportTemplateScopeChange: saveGenerationExportTemplateScope,
          onCreateExportTemplate: createExportTemplate,
          onContentGenerationOptionsChange: saveContentGenerationOptions,
        }}
      />

      <ExportTemplateEditorDialog
        open={exportTemplateEditorOpen}
        mode="create"
        returnLabel="返回编制配置"
        onOpenChange={setExportTemplateEditorOpen}
        onSaved={handleExportTemplateSaved}
      />

      {workbenchStep === 'outline-generation' && (
        <OutlineEditPage
          stepNumber={activeStepNumber}
          hasOriginalPlan={Boolean(state.originalPlanFile)}
          projectOverview={foundation?.facts || state.projectOverview || state.bidAnalysisTasks.projectOverview?.content || ''}
          scoringPoints={effectiveScoringPoints}
          bidFormatMode={state.bidFormatMode || 'open'}
          bidAnalysisReady={foundationReady && !wrongLot}
          technicalScoreMissing={technicalScoreMissing}
          outlineMode={state.outlineMode}
          outlineModeRequiresRegeneration={outlineModeRequiresRegeneration}
          outlineExpansionMode={state.outlineExpansionMode || 'ai-complement'}
          outlineWordControlOptions={state.outlineWordControlOptions}
          referenceKnowledgeDocumentIds={state.referenceKnowledgeDocumentIds}
          outlineData={state.outlineData}
          task={state.outlineGenerationTask}
          outlineAdjustmentTask={state.outlineAdjustmentTask}
          contentTaskStatus={state.contentGenerationTask?.status}
          aiAdjustmentRunning={isOutlineAdjusting}
          documentAdjustmentEnabled={Boolean(state.documentAdjustmentEnabled)}
          templateExtractionTask={state.bidTemplateExtractionTask}
          rulePageCompileTask={state.rulePageCompileTask}
          onOutlineSaved={saveOutline}
          onOutlineSelectionSaved={saveOutlineSelection}
          onConfirmAndStartContent={() => {
            void switchStep('content-edit', { contentMode: 'writing' });
          }}
          onAiRefineChapter={handleAiRefineChapter}
          onBindPoint={(id, ids) => saveScheme({ links: { ...state.schemeReview?.links, [id]: ids } })}
          onAiSupplementScoringPoint={handleAiSupplementScoringPoint}
          onSortGuardChange={(guard) => {
            sortGuardRef.current = guard;
          }}
        />
      )}

      {isDeliveryStage && (
        <ReviewAndDeliveryStage
          check={deliveryCheck} targetPages={state.targetPages} limit={foundation?.rules?.pageLimit}
          manualReady={manualReady} special={special} onLaunchAll={() => setLaunchAll(n => n + 1)}
          onRequirements={() => handleStageBarClick('analysis')} requirementsReady={foundationReady && !wrongLot && !needsFoundationReview}
          auditDone={state.contentGenerationTask?.stats?.content?.consistency_status === 'completed'}
          fields={managedTechnical && <PendingFields documentId={state.documentId!} lot={foundation?.sectionId || ''}
            fields={deliveryCheck ? deliveryCheck.fields || [] : undefined} disabled={deliveryBusy} onBusy={setFieldBusy}
            retry={() => setDeliveryRetry(n => n + 1)} onSaved={latest => {
              setState(prev => ({ ...prev, ...latest })); setDeliveryCheck(old => old && { ...old, final: false, stale: !!old.assetId });
              setDeliveryRetry(n => n + 1);
            }} />}
          monochrome={foundation?.rules?.monochrome ?? state.bidFormatMode === 'blind'}
          emailDisabled={!!managedTechnical && !deliveryCheck?.final}
          deliverySync={isWebRuntime && managedTechnical ? deliverySync : 'ready'}
          retryDelivery={() => setDeliveryRetry(value => value + 1)}
          quality={isWebRuntime && <DeliveryQuality launchAll={launchAll} onSummary={setSpecial}
            blind={state.bidFormatMode === 'blind'} assetId={currentReadyExportAssetId} fileName={currentReadyExportFileName}
            stale={deliveryCheck?.stale} disabled={deliveryBusy}
            missing={contentLeaves.length - completedContentLeaves} issues={totalConsistencyIssues}
            running={qualityRunning} setRunning={setQualityRunning} onCheck={updateCheck} navigate={onNavigateSection} />}
          checklist={managedTechnical && <DeliveryChecklist
            key={[state.documentId, foundation?.sectionId, deliveryCheck?.assetId, deliveryCheck?.revision, !!deliveryCheck?.stale].join(':')}
            check={deliveryCheck} state={state} points={effectiveScoringPoints} onUpdate={updateCheck} onReady={setManualReady} retry={() => setDeliveryRetry(n => n + 1)}
            disabled={deliveryBusy || wrongLot || needsFoundationReview || !foundationReady || !!deliveryCheck?.fields?.length || totalConsistencyIssues > 0 || completedContentLeaves < contentLeaves.length}
            onLocate={sectionId => { setSectionRepairRequest({ sectionId }); void switchStep('content-edit', { contentMode: 'writing' }); }} />}
          bidFormatMode={state.bidFormatMode || 'open'}
          modelPresetId={state.modelPresetId || ''}
          totalWords={totalContentWords}
          completedLeaves={completedContentLeaves}
          totalLeaves={contentLeaves.length}
          auditIssueDetails={consistencyIssueDetails}
          auditIssueFallbackTexts={consistencyFallbackTexts}
          resolvedIssues={resolvedConsistencyIssues}
          blockingTask={exportBlockingTask?.[0] || (fieldBusy ? '保存修订' : isExporting ? '合成检查稿' : qualityRunning ? '全面质检' : '')}
          activeFix={activeConsistencyFixView}
          lastFixErrors={lastFixErrors}
          hasExportedAsset={Boolean(currentReadyExportAssetId)}
          exportedFileName={currentReadyExportFileName}
          exportDisabled={deliveryBusy}
          exporting={isExporting}
          fixingIssueKey={fixingIssueKey}
          onLocateSection={(sectionId) => {
            setSectionRepairRequest({ sectionId });
            void switchStep('content-edit', { contentMode: 'writing' });
          }}
          onAiFixIssue={handleAiFixConsistencyIssue}
          onAiBatchFixIssues={handleAiBatchFixConsistencyIssues}
          onMarkIssueResolvedManually={handleMarkIssueResolvedManually}
          onNavigateSection={onNavigateSection}
          onExportWord={() => void exportWordWithConfiguredTemplate()}
          onDownloadWord={handleDownloadWordFromStage5}
          onPreviewPdf={handlePreviewPdfFromStage5}
          onOpenEmailDelivery={() => setChartDialogKind('email-delivery')}
          onOpenEngineerAssist={onOpenEngineerAssist}
          onOpenMembership={onOpenMembership}
          boundChartCount={boundEngineeringChartCount}
          commercialAccount={commercialAccount}
          unlockingExport={unlockingExport}
          onUnlockExport={() => void handleUnlockProjectExport()}
          onOpenScheduleChart={() => setChartDialogKind('schedule')}
          onOpenSiteLayoutChart={() => setChartDialogKind('site-layout')}
          onBackToContent={() => void switchStep('content-edit', { contentMode: 'writing' })}
        />
      )}

      {workbenchStep === 'content-edit' && !isDeliveryStage && (
        <>
          <section className="mb-content-extension-bar" aria-label="施工图件与方案编写口径">
            <div className="mb-ext-group">
              <span className="mb-ext-label">施工图件</span>
              <button type="button" className="mb-ext-chip" onClick={() => setChartDialogKind('schedule')}>
                施工进度计划{scheduleChartCount > 0 ? ` · ${scheduleChartCount}` : ''}
              </button>
              <button type="button" className="mb-ext-chip" onClick={() => setChartDialogKind('site-layout')}>
                总平面布置图{siteLayoutChartCount > 0 ? ` · ${siteLayoutChartCount}` : ''}
              </button>
            </div>
            <div className="mb-ext-group">
              <button type="button" className="mb-ext-chip" aria-expanded={showSchemeFacts} onClick={() => setShowSchemeFacts(open => !open)}>
                方案编写口径{state.globalFacts.length > 0 ? ` · ${state.globalFacts.length} 组` : ''}
              </button>
            </div>
          </section>

          {showSchemeFacts && (
            <GlobalFactsPage
              stepNumber={activeStepNumber}
              outlineData={state.outlineData}
              globalFacts={state.globalFacts}
              globalFactsMode={state.globalFactsMode || 'placeholder'}
              task={isGlobalFactsAdjusting ? state.globalFactsAdjustmentTask : state.globalFactsTask}
              aiAdjustmentRunning={isGlobalFactsAdjusting}
              contentTaskStatus={contentTaskStatus}
              rulePageCompileStatus={state.rulePageCompileTask?.status}
              hasGeneratedBody={hasGeneratedBody}
              onGlobalFactsSaved={saveGlobalFacts}
            />
          )}
          <ContentEditPage
          stepNumber={activeStepNumber}
          hasOriginalPlan={Boolean(state.originalPlanFile?.markdownPath)}
          originalPlanContentHash={state.originalPlanFile?.contentHash}
          outlineWordControlSnapshot={state.outlineWordControlSnapshot}
          outlineData={state.outlineData}
          task={state.contentGenerationTask}
          sectionAdjustmentTask={state.sectionAdjustmentTask}
          documentAdjustmentEnabled={Boolean(state.documentAdjustmentEnabled)}
          documentAdjustmentTask={documentTask}
          onResumeDocumentAdjustment={() => void submitDocumentAdjustment(true)}
          onDownloadAdjustedWord={downloadAdjustedWord}
          onPreviewAdjustedWord={previewAdjustedWord}
          onDocumentAdjustmentStarted={(task, history, conversation) => applyDocumentAdjustment({
            bidDocumentAdjustmentTask: task,
            documentAdjustmentEnabled: true,
            documentAdjustmentHistory: history,
            documentAdjustmentConversation: conversation,
          })}
          sectionAdjustmentBlocked={Boolean(exportBlockingTask) || isExporting}
          onSectionAdjustmentStarted={acceptSectionAdjustmentStart}
          sectionRepairRequest={sectionRepairRequest}
          onSectionRepairOpened={() => setSectionRepairRequest(undefined)}
          rulePageCompileTask={state.rulePageCompileTask}
          contentGenerationRuntime={state.contentGenerationRuntime}
          contentGenerationOptions={state.contentGenerationOptions}
          exportTemplateId={state.exportTemplateId}
          sections={state.contentGenerationSections}
          bidTemplateExists={Boolean(state.bidTemplateExists)}
          bidTemplateChapterIds={state.bidTemplateChapterIds}
          scoringPoints={effectiveScoringPoints}
          onSubmitPageBudgetTrim={handlePageBudgetTrim}
          onProceedToDelivery={() => void switchStep('review-delivery')}
          onOpenGenerationSettingsAppearance={() => {
            setGenerationSettingsTab('appearance');
            setAdvancedSettingsOpen(true);
          }}
          onContentGenerationOptionsChange={saveContentGenerationOptions}
          onContentGenerationReset={resetContentGeneration}
          onExportWord={() => void exportWordWithConfiguredTemplate()}
          exportDisabled={Boolean(exportBlockingTask) || qualityRunning || !!fixingIssueKey}
          exporting={isExporting}
          onBusinessFillReviewConfirmed={isWebRuntime ? () => {
            void window.milobid.technicalPlan.loadState()
              .then(latest => setState(latest))
              .catch(() => {});
          } : undefined}
          onBusinessFillReviewSave={saveBusinessFillReview}
        />
        </>
      )}

      <ScheduleChartEditor
        open={chartDialogKind === 'schedule'}
        onOpenChange={(open) => !open && setChartDialogKind(null)}
        bidFormatMode={state.bidFormatMode || 'open'}
        fallbackSections={fallbackChartSections}
        onChartsChanged={() => void refreshEngineeringCharts(true)}
      />

      <SiteLayoutEditor
        open={chartDialogKind === 'site-layout'}
        onOpenChange={(open) => !open && setChartDialogKind(null)}
        bidFormatMode={state.bidFormatMode || 'open'}
        fallbackSections={fallbackChartSections}
        onChartsChanged={() => void refreshEngineeringCharts(true)}
      />

      <AppDialog
        open={chartDialogKind === 'email-delivery'}
        onOpenChange={(open) => !open && setChartDialogKind(null)}
        kicker="成品交付"
        title="发送投标文件成品至邮箱"
        description="系统将读取最近一次导出的完整版 Word（.docx）直接发送至指定邮箱；超过附件阈值的大文件会自动生成带有效期下载链接。"
        actions={
          <>
            <button type="button" className="secondary-action" onClick={() => setChartDialogKind(null)} disabled={deliveringEmail}>取消</button>
            <button
              type="button"
              className="primary-action"
              disabled={deliveringEmail}
              onClick={() => void handleDeliverEmail()}
            >
              {deliveringEmail ? '正在发送至邮箱…' : '立即发送成品至邮箱'}
            </button>
          </>
        }
      >
        <label className="mb-form-field">
          <span>接收成品邮箱</span>
          <input
            type="email"
            value={deliveryEmail}
            onChange={(e) => setDeliveryEmail(e.target.value)}
            placeholder="例如：bid-team@company.com"
          />
        </label>
      </AppDialog>
      <AppDialog
        open={sortLeaveDialogOpen}
        onOpenChange={(open) => !open && continueSorting()}
        kicker="目录排序"
        title="排序结果是否保存"
        description="当前目录排序还没有保存。保存后会更新目录编号并保留已生成正文；不保存则丢弃本次排序草稿。"
        cardClassName="outline-sort-leave-card"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={continueSorting} disabled={savingSortBeforeLeave}>继续排序</button>
            <button type="button" className="secondary-action" onClick={discardSortAndLeave} disabled={savingSortBeforeLeave}>不保存</button>
            <button type="button" className="primary-action" onClick={() => { void saveSortAndLeave(); }} disabled={savingSortBeforeLeave}>
              {savingSortBeforeLeave ? '正在保存...' : '保存排序'}
            </button>
          </>
        )}
      />

      <AppDialog
        open={Boolean(wordControlWarningDialog)}
        onOpenChange={(open) => !open && setWordControlWarningDialog(null)}
        kicker="结果提醒"
        title={wordControlWarningDialog?.title}
        description={wordControlWarningDialog?.message}
        cardClassName="word-control-result-card"
        actions={<Dialog.Close className="primary-action" type="button">知道了</Dialog.Close>}
      >
        <div className="word-control-result-body">
              <div className="word-control-result-metrics">
                {wordControlWarningDialog?.metrics.map((metric) => (
                  <section className="word-control-result-metric" key={metric.label}>
                    <strong>{metric.label}</strong>
                    <dl>
                      <div>
                        <dt>预期</dt>
                        <dd>{metric.expected}</dd>
                      </div>
                      <div>
                        <dt>实际</dt>
                        <dd>{metric.actual}</dd>
                      </div>
                    </dl>
                  </section>
                ))}
              </div>
        </div>
      </AppDialog>

      <AppDialog
        open={documentAdjustmentDialog !== null}
        onOpenChange={open => { if (!open && !submittingDocumentAdjustment) setDocumentAdjustmentDialog(null); }}
        title={documentAdjustmentDialog?.failureId ? 'AI 修复 Word 导出' : state.documentAdjustmentEnabled ? '整本投标文件 AI 调整' : '启用整本 AI 调整'}
        description={documentAdjustmentDialog?.failureId
          ? '程序将根据刚才的失败记录修复，并按原配置复核整本 Word。'
          : documentTaskRunning ? '当前调整结束后可提交新的要求。' : state.documentAdjustmentEnabled ? '请描述需要调整的章节和内容。' : '启用后，通过 AI 调整当前投标文件。需要重新生成正文时，可在正文页重置。'}
        cardClassName="content-regenerate-card document-adjustment-dialog"
        preventClose={submittingDocumentAdjustment}
        actions={(
          <>
            <button type="button" className="secondary-action" disabled={submittingDocumentAdjustment} onClick={() => setDocumentAdjustmentDialog(null)}>{state.documentAdjustmentEnabled && !documentAdjustmentDialog?.failureId ? '关闭' : '取消'}</button>
            <button type="button" className="primary-action"
              disabled={submittingDocumentAdjustment || documentTaskRunning || (!documentAdjustmentDialog?.failureId && Boolean(state.documentAdjustmentEnabled) && !documentAdjustmentDialog?.requirement?.trim())}
              onClick={() => void submitDocumentAdjustment()}
            >{submittingDocumentAdjustment ? '提交中…' : documentAdjustmentDialog?.failureId ? '确认并修复' : state.documentAdjustmentEnabled ? '发送调整要求' : '确认启用'}</button>
          </>
        )}
      >
        {state.documentAdjustmentEnabled && !documentAdjustmentDialog?.failureId && (
          <DocumentAdjustmentConversation
            turns={documentAdjustmentConversation}
            activeTaskId={documentTask?.task_id}
            retryDisabled={submittingDocumentAdjustment || Boolean(exportBlockingTask)}
            onRetry={() => void submitDocumentAdjustment(true)}
            onDownload={documentTaskDetails?.asset_id ? downloadAdjustedWord : undefined}
            onPreview={previewAdjustedWord}
          />
        )}
        {state.documentAdjustmentEnabled && !documentAdjustmentDialog?.failureId && (
          <textarea aria-label="整本调整要求" placeholder="例如，统一两处交付周期，补充质量回访措施。"
            value={documentAdjustmentDialog?.requirement || ''} maxLength={8000} disabled={submittingDocumentAdjustment || documentTaskRunning}
            onChange={event => setDocumentAdjustmentDialog({ requirement: event.target.value })}
          />
        )}
      </AppDialog>

      <AppDialog
        open={adjustmentDraft !== null}
        onOpenChange={open => { if (!open && !submittingAdjustment) setAdjustmentDraft(null); }}
        title={`AI 调整${adjustmentSubject(adjustmentDraft?.type)}`}
        description={adjustmentClears ? `调整成功后会清空${adjustmentClears}。` : '调整结果会写入当前项目。'}
        cardClassName="content-regenerate-card"
        preventClose={submittingAdjustment}
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => setAdjustmentDraft(null)} disabled={submittingAdjustment}>取消</button>
            <button type="button" className="primary-action" onClick={() => void submitAdjustment()} disabled={!adjustmentDraft?.requirement.trim() || aiAdjustDisabled}>
              {submittingAdjustment ? '提交中…' : adjustmentClearsBidTemplate ? '确认清空并调整' : adjustmentClearsBody ? '调整并清空正文' : '开始调整'}
            </button>
          </>
        )}
      >
        <textarea
          aria-label="调整要求"
          placeholder={adjustmentDraft?.type === 'outline-adjustment' ? '例如，将质量管理章节分为质量控制与质量验收。' : '例如，将交付周期改为 30 天，并统一项目经理姓名。'}
          value={adjustmentDraft?.requirement ?? ''}
          onChange={event => {
            if (adjustmentDraft) setAdjustmentDraft({ ...adjustmentDraft, requirement: event.target.value });
          }}
          disabled={submittingAdjustment}
        />
      </AppDialog>

      <AppDialog
        open={petInstallDialogOpen}
        onOpenChange={(open) => !open && !installingPetPlugin && setPetInstallDialogOpen(false)}
        kicker="AI 调整"
        title="需要安装桌宠插件"
        description="AI 调整通过桌宠的 AI 对话完成。当前桌宠插件尚未安装或未启用，是否立即安装并启用？"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => setPetInstallDialogOpen(false)} disabled={installingPetPlugin}>取消</button>
            <button type="button" className="primary-action" onClick={() => { void installPetPluginAndOpenChat(); }} disabled={installingPetPlugin}>
              {installingPetPlugin ? '正在安装...' : '安装并启用'}
            </button>
          </>
        )}
      />

      <AppDialog
        open={outlineWordControlLeaveDialogOpen}
        onOpenChange={(open) => !open && resolveOutlineWordControlLeave(false)}
        kicker="字数检查"
        title="AI生成小节数量未达预期"
        description="您手动修改的目录可能导致生成正文字数不符合预期"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => resolveOutlineWordControlLeave(false)}>再修改目录</button>
            <button type="button" className="primary-action" onClick={() => resolveOutlineWordControlLeave(true)}>仍然继续</button>
          </>
        )}
      />

      <AppDialog
        open={Boolean(bidTemplateMismatch)}
        onOpenChange={(open) => !open && resolveBidTemplateMismatch('cancel')}
        kicker="投标模版"
        title="目录与投标模版不一致"
        description="当前投标模版中没有这些章节或填写方式不符，是否重新提取投标模版？重新提取会替换现有模版，耗时数分钟。"
        cardClassName="bid-template-mismatch-card"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => resolveBidTemplateMismatch('continue')}>暂不提取，继续</button>
            <button type="button" className="primary-action" onClick={() => resolveBidTemplateMismatch('extract')}>重新提取</button>
          </>
        )}
      >
        <div className="bid-template-mismatch-body">
          {Boolean(bidTemplateMismatch?.added.length) && (
            <section className="bid-template-mismatch-group">
              <strong>{`新增 ${bidTemplateMismatch?.added.length} 个商务节点`}</strong>
              <ul>
                {bidTemplateMismatch?.added.map((item) => <li key={item.id}>{`${item.number} ${item.title}`}</li>)}
              </ul>
            </section>
          )}
          {Boolean(bidTemplateMismatch?.changed.length) && (
            <section className="bid-template-mismatch-group">
              <strong>{`${bidTemplateMismatch?.changed.length} 个节点的填写方式已变化`}</strong>
              <ul>
                {bidTemplateMismatch?.changed.map((item) => (
                  <li key={item.id}>{`${item.number} ${item.title}（改为${item.rule_page ? '规则和页码' : item.auto_fill ? '自动填写' : '人工填写'}）`}</li>
                ))}
              </ul>
            </section>
          )}
        </div>
      </AppDialog>


      <Dialog.Root
        open={exportProgress.open}
        onOpenChange={(open) => {
          if (!open && !exportProgress.running) {
            setExportProgress(initialExportProgress);
          }
        }}
      >
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className={`export-progress-card${exportProgress.showPreview ? ' is-previewing' : ''}`} aria-describedby={undefined}>
            <div className="content-regenerate-card-head">
              <span className="section-kicker">Word 导出</span>
              <Dialog.Title>{exportProgress.showPreview ? '整本排版预览' : exportProgress.running ? '正在导出 Word' : exportProgress.error ? '导出失败' : (exportProgress.filePath || exportProgress.assetId) ? '导出完成' : '本次未导出'}</Dialog.Title>
            </div>
            {exportProgress.showPreview && exportProgress.assetId ? (
              <WordExportPreview
                assetId={exportProgress.assetId}
                locked={Boolean(exportProgress.locked || (commercialAccount?.requireUnlockPay && !commercialAccount.projectUnlocked))}
                unlockCost={commercialAccount?.unlockCost ?? 1}
                unlocking={unlockingExport}
                onUnlock={() => void handleUnlockProjectExport()}
              />
            ) : <div className="export-progress-body">
              {!isWebRuntime && !exportProgress.sectionIssues?.length && <ProgressBar value={exportProgress.progress} label={`Word 导出进度 ${exportProgress.progress}%`} />}
              {/* 导出完成且有提示时，汇总消息与“需要核对”重复，只保留后者。 */}
              {(exportProgress.message || !exportProgress.sectionIssues?.length) && (exportProgress.running || exportProgress.error || !exportProgress.warnings.length) && (
                <p>{exportProgress.message || '正在处理导出任务，请稍候。'}</p>
              )}
              {!!exportProgress.sectionIssues?.length && (
                <ul className="export-warning-list export-section-issues" aria-label="正文格式异常的小节">
                  {exportProgress.sectionIssues.map(issue => {
                    const label = [issue.number, issue.title].filter(Boolean).join(' ');
                    return (
                      <li key={`${issue.sectionId}:${issue.problem}`}>
                        <div><strong>{label}</strong><small>{issue.problem}</small></div>
                        {issue.repairable && (
                          <button className="secondary-action" type="button" aria-label={`修正 ${label}`} onClick={() => openInvalidSection(issue.sectionId)}>修正</button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              )}
              {exportProgress.warnings.length > 0 && (
                <div className="export-warning-list">
                  <strong>需要核对</strong>
                  {exportProgress.warnings.slice(0, 4).map((warning) => <small key={warning}>{warning}</small>)}
                  {exportProgress.warnings.length > 4 && <small>还有 {exportProgress.warnings.length - 4} 条提示，请打开导出的 Word 核对。</small>}
                </div>
              )}
            </div>}
            {!exportProgress.running && (
              <div className="content-regenerate-actions">
                {isWebRuntime && !exportProgress.error && exportProgress.assetId && !exportProgress.showPreview && (
                  <button className="secondary-action" type="button" onClick={() => setExportProgress(prev => ({ ...prev, showPreview: true }))}>预览整本排版</button>
                )}
                {!exportProgress.error && (exportProgress.filePath || exportProgress.assetId) && (
                  (exportProgress.locked || (commercialAccount?.requireUnlockPay && !commercialAccount.projectUnlocked)) ? (
                    <button
                      className="primary-action"
                      type="button"
                      disabled={unlockingExport}
                      onClick={() => { void handleUnlockProjectExport(); }}
                    >
                      {unlockingExport ? '解锁中…' : `消耗 ${commercialAccount?.unlockCost ?? 1} 点解锁完整 Word`}
                    </button>
                  ) : (
                    <button className="primary-action" type="button" onClick={() => { void handleOpenExportedFile(); }}>{isWebRuntime ? '下载 Word' : '打开文件'}</button>
                  )
                )}
                {exportProgress.adjustmentFailureId && canAdjustDocument && (
                  <button className="primary-action" type="button" onClick={() => {
                    setDocumentAdjustmentDialog({ failureId: exportProgress.adjustmentFailureId });
                    setExportProgress(initialExportProgress);
                  }}>AI 修复导出</button>
                )}
                {exportProgress.invalidSectionId && (
                  <button className="primary-action" type="button" onClick={() => {
                    if (exportProgress.invalidSectionId) openInvalidSection(exportProgress.invalidSectionId);
                  }}>修正该小节</button>
                )}
                <Dialog.Close className={exportProgress.invalidSectionId || (exportProgress.adjustmentFailureId && canAdjustDocument) || ((exportProgress.filePath || exportProgress.assetId) && !exportProgress.error) ? 'secondary-action' : 'primary-action'} type="button">知道了</Dialog.Close>
              </div>
            )}
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      <FloatingToolbar groups={toolbarGroups} label="技术方案工具条" />
    </div>
  );
}

export default TechnicalPlanHome;

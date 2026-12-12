import { loadWorkspaceRuntime } from '../../../shared/bridge/web';
import * as Dialog from '@radix-ui/react-dialog';
import * as Popover from '@radix-ui/react-popover';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react';
import { trackConfigUsage } from '../../../shared/analytics/analytics';
import { AppDialog, ProgressBar, ResumeBanner, useToast } from '../../../shared/ui';
import { OUTLINE_CONTENT_MODE_LABELS } from '../../../shared/types';
import type { OutlineContentMode, TechnicalPlanOutlineData as OutlineData, TechnicalPlanOutlineItem as OutlineItem, OutlineWordControlOptions } from '../../../shared/types';
import type { BackgroundTaskState, BusinessFillReview, BusinessTemplateFillState, BusinessFillReviewSubmission, ContentGenerationOptions, ContentGenerationPhase, ContentGenerationRuntimeState, ContentGenerationSectionStatus, ContentGenerationSections, DocumentAdjustmentRecord, DocumentAdjustmentTask, DocumentAdjustmentTurn, RulePageState, SectionAdjustmentTask } from '../types';
import BusinessFillReviewDialog from '../components/BusinessFillReviewDialog';
import ContentWordPreview from '../components/ContentWordPreview';
import PageBudgetTrimDialog from '../components/PageBudgetTrimDialog';
import { normalizeContentGenerationOptions } from '../contentGenerationOptions';
import { getLeafContentStatus } from '../services/contentProgress';
import { estimatePagesFromWords, formatWanWords } from '../services/milobidV2Helpers';
import type { ScoringPointItem } from '../types';
import type { ExportFormatConfig } from '../../../shared/types/exportFormat';
import { DEFAULT_EXPORT_FORMAT } from '../../../shared/types/exportFormat';
import { formatOutlineTitle } from '../../../shared/utils/outlineNumbering';
import { getDefaultImageLayoutShares, type ImageLayoutKey } from '../../../../shared/imageLayout/index.mjs';

interface ContentEditPageProps {
  stepNumber: string;
  hasOriginalPlan: boolean;
  originalPlanContentHash?: string;
  outlineWordControlSnapshot?: OutlineWordControlOptions;
  outlineData: OutlineData | null;
  task?: BackgroundTaskState;
  sectionAdjustmentTask?: SectionAdjustmentTask;
  documentAdjustmentTask?: DocumentAdjustmentTask;
  documentAdjustmentEnabled: boolean;
  onResumeDocumentAdjustment: () => void;
  onDownloadAdjustedWord: () => void;
  onPreviewAdjustedWord?: () => void;
  onDocumentAdjustmentStarted: (task: DocumentAdjustmentTask, history: DocumentAdjustmentRecord[], conversation: DocumentAdjustmentTurn[]) => void;
  sectionAdjustmentBlocked: boolean;
  onSectionAdjustmentStarted: (task: SectionAdjustmentTask) => void;
  sectionRepairRequest?: { sectionId: string };
  onSectionRepairOpened: () => void;
  rulePageCompileTask?: BackgroundTaskState;
  contentGenerationRuntime?: ContentGenerationRuntimeState;
  contentGenerationOptions?: ContentGenerationOptions;
  exportTemplateId: string;
  sections: ContentGenerationSections;
  bidTemplateExists?: boolean;
  bidTemplateChapterIds?: string[];
  onOpenGenerationSettingsAppearance: () => void;
  onContentGenerationOptionsChange: (options: ContentGenerationOptions) => Promise<void>;
  onContentGenerationReset: () => Promise<void>;
  onExportWord: () => void;
  exportDisabled: boolean;
  exporting: boolean;
  scoringPoints?: ScoringPointItem[];
  onSubmitPageBudgetTrim?: (payload: { targetPages: number; targetWords: number; requirement: string }) => Promise<void>;
  onProceedToDelivery?: () => void;
  onBusinessFillReviewConfirmed?: () => void;
  onBusinessFillReviewSave: (submission: BusinessFillReviewSubmission) => Promise<void>;
}

type TreeStatus = ContentGenerationSectionStatus | 'partial' | 'planning' | 'pending';

interface OutlineNodeMeta {
  status: TreeStatus;
  leafCount: number;
  words: number;
}

type ContentGenerationAction = 'start' | 'continue' | 'regenerate' | 'regenerate_section';

const OUTLINE_SPLITTER_WIDTH = 8;
const webContentPhaseLabels: Partial<Record<ContentGenerationPhase, string>> = {
  planning: '编排正文',
  restoring: '还原原方案',
  generating: '撰写正文',
  auditing: '核对正文一致性',
  saving: '保存正文',
  'word-adjusting': '调整字数',
  'layout-checking': '检查排版',
  'table-cleaning': '整理正文表格',
  'business-filling': '填写商务模版',
  'word-converting': '转换 Word',
  'export-repair': '修复导出格式',
};
const auditSeverityLabels = { high: '高风险', medium: '中风险', low: '低风险' };

// 布局开关只上报当前配图比例档位可用的布局，档位份额为 0 的布局不计入统计。
function buildImageLayoutUsage(options: ContentGenerationOptions) {
  const defaultShares = getDefaultImageLayoutShares(options.imageQuantity);
  const usage = (key: ImageLayoutKey, enabled: boolean) => (defaultShares[key] > 0 ? enabled : undefined);
  return {
    image_layout_single: usage('single', options.useSingleImageLayout),
    image_layout_image_text: usage('imageText', options.useImageTextLayout),
    image_layout_three_images: usage('threeImages', options.useThreeImagesLayout),
    image_layout_four_images: usage('fourImages', options.useFourImagesLayout),
  };
}

const statusLabels: Record<TreeStatus, string> = {
  idle: '待生成',
  running: '生成中',
  success: '已生成',
  error: '失败',
  partial: '部分生成',
  planning: '编排中',
  pending: '待处理',
};

const pendingModeDescriptions: Record<Exclude<OutlineContentMode, 'ai-generate'>, string> = {
  'template-fill': '商务模版中没有该小节的章节（如招标文件为 PDF），导出时保留“待填写”提示，请导出后按招标文件格式补充。',
  'rule-page': '商务模版中没有该小节的章节（如招标文件为 PDF），导出时保留“待填写”提示，请导出后按招标文件要求逐项编制并填写页码。',
  'directory-generate': '导出时根据实际页码自动生成目录。',
  'manual-fill': '该小节已标记为人工填写，请在导出后补充内容。',
  other: '该小节采用其他处理模式，暂不进入 AI 正文生成流程。',
};

function collectLeafItems(items: OutlineItem[]): OutlineItem[] {
  return items.flatMap((item) => item.children?.length ? collectLeafItems(item.children) : [item]);
}

function findItemPath(items: OutlineItem[], id: string): OutlineItem[] | null {
  for (const item of items) {
    if (item.id === id) {
      return [item];
    }

    if (item.children?.length) {
      const path = findItemPath(item.children, id);
      if (path) {
        return [item, ...path];
      }
    }
  }

  return null;
}

function getTreeStatus(item: OutlineItem, sections: ContentGenerationSections): TreeStatus {
  if (!item.children?.length) {
    return getLeafContentStatus(item, sections);
  }

  const childStatuses = item.children.map((child) => getTreeStatus(child, sections));
  if (childStatuses.some((status) => status === 'running')) {
    return 'running';
  }
  if (childStatuses.every((status) => status === 'success')) {
    return 'success';
  }
  if (childStatuses.every((status) => status === 'pending')) {
    return 'pending';
  }
  if (childStatuses.some((status) => status === 'error')) {
    return 'error';
  }
  if (childStatuses.some((status) => status === 'success' || status === 'partial' || status === 'pending')) {
    return 'partial';
  }

  return 'idle';
}

function getParentStatus(childStatuses: TreeStatus[]): TreeStatus {
  if (childStatuses.some((status) => status === 'running')) return 'running';
  if (childStatuses.every((status) => status === 'success')) return 'success';
  if (childStatuses.every((status) => status === 'pending')) return 'pending';
  if (childStatuses.some((status) => status === 'error')) return 'error';
  if (childStatuses.some((status) => status === 'success' || status === 'partial' || status === 'pending')) return 'partial';
  if (childStatuses.some((status) => status === 'planning')) return 'planning';
  return 'idle';
}

// 商务模版整份一起填写，各章节共用填写状态；标签与页头“商务模版”一致。
function getBusinessFillPhaseLabel(businessFill: BusinessTemplateFillState | undefined, { paused, taskInFlight }: { paused: boolean; taskInFlight: boolean }) {
  if (!businessFill) return '待填写';
  if (businessFill.phase === 'completed') return '已完成';
  if (businessFill.status === 'error') return '填写失败';
  if (businessFill.status === 'paused' || (paused && businessFill.status === 'running')) return '已暂停';
  if (businessFill.status === 'interrupted' || !taskInFlight) return '已中断';
  return businessFill.phase === 'reviewing' ? '待确认' : businessFill.phase === 'rendering' ? '回填 Word 中' : '填写中';
}

// 规则和页码各章节一起编制，共用编制状态。
function getRulePageLabel(rulePage: RulePageState | undefined, { paused, inFlight }: { paused: boolean; inFlight: boolean }) {
  if (!rulePage) return '待编制';
  if (rulePage.phase === 'completed') return '已编制';
  if (rulePage.status === 'error') return '编制失败';
  if (rulePage.status === 'paused' || (paused && rulePage.status === 'running')) return '已暂停';
  if (rulePage.status === 'interrupted' || !inFlight) return '已中断';
  return rulePage.phase === 'rendering' ? '回填 Word 中' : '编制中';
}

function getRulePageTreeStatus(rulePage: RulePageState | undefined, inFlight: boolean): TreeStatus {
  if (rulePage?.phase === 'completed') return 'success';
  if (rulePage?.status === 'error') return 'error';
  if (inFlight && rulePage?.status === 'running') return 'running';
  return 'pending';
}

// 商务章节在目录树中的圆点与父目录汇总沿用现有状态。
function getBusinessTreeStatus(businessFill: BusinessTemplateFillState | undefined, taskInFlight: boolean): TreeStatus {
  if (businessFill?.phase === 'completed') return 'success';
  if (businessFill?.status === 'error') return 'error';
  if (taskInFlight && businessFill?.status === 'running' && (businessFill.phase === 'filling' || businessFill.phase === 'rendering')) return 'running';
  return 'pending';
}

function buildOutlineMeta(
  items: OutlineItem[],
  sections: ContentGenerationSections,
  planning: boolean,
  sectionWords: Record<string, number> = {},
  businessChapterIds: Set<string> = new Set(),
  businessTreeStatus: TreeStatus = 'pending',
  ruleChapterIds: Set<string> = new Set(),
  ruleTreeStatus: TreeStatus = 'pending',
) {
  const meta = new Map<string, OutlineNodeMeta>();

  function visit(item: OutlineItem): OutlineNodeMeta {
    if (!item.children?.length) {
      const ai = item.content_mode === 'ai-generate';
      const baseStatus = ruleChapterIds.has(item.id) ? ruleTreeStatus
        : ai || !businessChapterIds.has(item.id) ? getLeafContentStatus(item, sections) : businessTreeStatus;
      const status: TreeStatus = planning && ai && baseStatus === 'idle' ? 'planning' : baseStatus;
      const words = ai ? sectionWords[item.id] || 0 : 0;
      const nodeMeta: OutlineNodeMeta = { status, leafCount: 1, words };
      meta.set(item.id, nodeMeta);
      return nodeMeta;
    }

    const children = item.children.map(visit);
    const nodeMeta = {
      status: getParentStatus(children.map((child) => child.status)),
      leafCount: children.reduce((sum, child) => sum + child.leafCount, 0),
      words: children.reduce((sum, child) => sum + child.words, 0),
    };
    meta.set(item.id, nodeMeta);
    return nodeMeta;
  }

  items.forEach(visit);
  return meta;
}

function ContentEditPage({
  stepNumber,
  hasOriginalPlan,
  originalPlanContentHash,
  outlineWordControlSnapshot,
  outlineData,
  task,
  sectionAdjustmentTask,
  documentAdjustmentTask,
  documentAdjustmentEnabled,
  onResumeDocumentAdjustment,
  onDownloadAdjustedWord,
  onPreviewAdjustedWord,
  onDocumentAdjustmentStarted,
  sectionAdjustmentBlocked,
  onSectionAdjustmentStarted,
  sectionRepairRequest,
  onSectionRepairOpened,
  rulePageCompileTask,
  contentGenerationRuntime,
  contentGenerationOptions,
  exportTemplateId,
  sections,
  bidTemplateExists = false,
  bidTemplateChapterIds,
  onOpenGenerationSettingsAppearance,
  onContentGenerationOptionsChange,
  onContentGenerationReset,
  onExportWord,
  exportDisabled,
  exporting,
  scoringPoints = [],
  onSubmitPageBudgetTrim,
  onProceedToDelivery,
  onBusinessFillReviewConfirmed,
  onBusinessFillReviewSave,
}: ContentEditPageProps) {
  const { showToast } = useToast();
  const isWebRuntime = window.milobid?.platform === 'web';
  const outline = outlineData?.outline;
  const allLeaves = useMemo(() => outline ? collectLeafItems(outline) : [], [outline]);
  const leaves = useMemo(() => allLeaves.filter((item) => item.content_mode === 'ai-generate'), [allLeaves]);
  const [selectedItemId, setSelectedItemId] = useState('');
  const [collapsedOutlineIds, setCollapsedOutlineIds] = useState(() => new Set<string>());
  const workspaceRef = useRef<HTMLElement>(null);
  const [workspaceWidth, setWorkspaceWidth] = useState<number>();
  const [outlineWidth, setOutlineWidth] = useState(360);
  const outlineDragStart = useRef({ x: 0, width: 0 });
  const hasOutline = Boolean(outline?.length);
  const maxOutlineWidth = workspaceWidth === undefined
    ? 560
    : Math.max(0, Math.min(560, Math.floor((workspaceWidth - OUTLINE_SPLITTER_WIDTH) / 2)));
  const minOutlineWidth = Math.min(280, maxOutlineWidth);
  const clampOutlineWidth = (width: number) => Math.min(maxOutlineWidth, Math.max(minOutlineWidth, width));
  const visibleOutlineWidth = clampOutlineWidth(outlineWidth);

  useLayoutEffect(() => {
    const workspace = workspaceRef.current;
    if (!hasOutline || !workspace) return;
    const measure = () => setWorkspaceWidth(workspace.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(workspace);
    return () => observer.disconnect();
  }, [hasOutline]);

  const [wordPreviewRequest, setWordPreviewRequest] = useState<{ sectionId: string; context: object; version: number }>();
  const [confirmRegenerateItem, setConfirmRegenerateItem] = useState<OutlineItem | null>(null);
  const [requirementItem, setRequirementItem] = useState<OutlineItem | null>(null);
  const [regenerateRequirement, setRegenerateRequirement] = useState('');
  const [adjustmentItem, setAdjustmentItem] = useState<OutlineItem | null>(null);
  const [adjustmentDrafts, setAdjustmentDrafts] = useState<Record<string, string>>({});
  const [submittingAdjustment, setSubmittingAdjustment] = useState(false);
  const [submittedAdjustment, setSubmittedAdjustment] = useState<SectionAdjustmentTask>();
  const [statsCollapsed, setStatsCollapsed] = useState(() => task?.status === 'success');
  const [auditReviewOpen, setAuditReviewOpen] = useState(false);
  const [pageTrimOpen, setPageTrimOpen] = useState(false);
  const [submittingPageTrim, setSubmittingPageTrim] = useState(false);
  const [progressNow, setProgressNow] = useState(Date.now);
  const [pausePending, setPausePending] = useState(false);
  const [developerStageActionPending, setDeveloperStageActionPending] = useState<'continue' | 'restart' | null>(null);
  const [resetDialogOpen, setResetDialogOpen] = useState(false);
  const [resetPending, setResetPending] = useState(false);
  const [sectionSubmitting, setSectionSubmitting] = useState(false);
  const [templateRequiredDialogOpen, setTemplateRequiredDialogOpen] = useState(false);
  const [concurrencyWarning, setConcurrencyWarning] = useState('');
  const [aiImageUnavailableTarget, setAiImageUnavailableTarget] = useState<'generation' | 'section' | null>(null);
  const [generationSubmitting, setGenerationSubmitting] = useState(false);
  const generationStarting = useRef(false);
  const [exportFormat, setExportFormat] = useState<ExportFormatConfig>(DEFAULT_EXPORT_FORMAT);
  const [developerMode, setDeveloperMode] = useState(false);
  // confirm：任务等待确认时打开；edit：填写完成后从“编辑提取结果”打开。
  const [businessReviewMode, setBusinessReviewMode] = useState<'confirm' | 'edit' | null>(null);
  const businessReviewOpen = businessReviewMode !== null;
  const [businessReview, setBusinessReview] = useState<BusinessFillReview | null>(null);
  const [businessReviewSaving, setBusinessReviewSaving] = useState(false);
  const firstLeafId = allLeaves[0]?.id || '';
  const selectedItem = useMemo(() => outline && selectedItemId ? findItemPath(outline, selectedItemId)?.at(-1) ?? null : null, [outline, selectedItemId]);
  // 定位小节时展开上级目录，手动折叠保留右侧当前内容。
  const selectOutlineItemById = useCallback((id: string) => {
    setSelectedItemId(id);
    setCollapsedOutlineIds((previous) => {
      if (!previous.size || !outline) return previous;
      const next = new Set(previous);
      findItemPath(outline, id)?.slice(0, -1).forEach((item) => next.delete(item.id));
      return next.size === previous.size ? previous : next;
    });
  }, [outline]);
  const selectedIsLeaf = Boolean(selectedItem && !selectedItem.children?.length);
  const selectedIsWord = selectedIsLeaf && selectedItem?.content_mode === 'ai-generate';
  const selectedWebBody = isWebRuntime && selectedIsWord && selectedItem
    ? selectedItem.content || sections[selectedItem.id]?.content || '' : '';
  const sectionAdjustmentRunning = sectionAdjustmentTask?.status === 'running';
  const selectedSectionAdjusting = sectionAdjustmentRunning && sectionAdjustmentTask.section_id === selectedItem?.id;
  const selectedAdjustmentError = sectionAdjustmentTask?.section_id === selectedItem?.id
    && (sectionAdjustmentTask?.status === 'error' || sectionAdjustmentTask?.status === 'interrupted')
    ? sectionAdjustmentTask.error || sectionAdjustmentTask.message : undefined;
  // 清空、目录变化或新任务使旧预览失效；扫描和正式转换进度不触发临时转换。
  const hasContentTask = Boolean(task || contentGenerationRuntime?.html_output);
  const previewOutline = isWebRuntime ? undefined : outlineData;
  const wordContentContext = useMemo(() => ({}), [previewOutline, hasContentTask, task?.task_id, selectedWebBody]);
  const running = task?.status === 'running';
  const pausing = task?.status === 'pausing' || pausePending;
  const paused = task?.status === 'paused';
  const taskFailed = task?.status === 'error' || task?.status === 'interrupted';
  const taskInFlight = running || pausing;
  const phaseVisible = taskInFlight || paused || taskFailed;
  const lastTaskErrorRef = useRef<string>('');
  useEffect(() => {
    if (!taskInFlight) return;
    setProgressNow(Date.now());
    const timer = window.setInterval(() => setProgressNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [taskInFlight]);
  useEffect(() => {
    if (task?.status !== 'error' && task?.status !== 'interrupted') {
      if (task?.status === 'running' || task?.status === 'success') lastTaskErrorRef.current = '';
      return;
    }
    const message = String(task.error || (task.status === 'interrupted' ? '正文生成已中断' : '正文生成失败')).trim();
    if (!message || message === lastTaskErrorRef.current) return;
    lastTaskErrorRef.current = message;
    showToast(message, 'error');
  }, [task?.status, task?.error, showToast]);
  const documentAdjusting = documentAdjustmentTask?.status === 'running';
  const adjustmentInFlight = sectionAdjustmentRunning || submittingAdjustment || documentAdjusting;
  const taskBlocksGeneration = taskInFlight || paused || sectionSubmitting || generationSubmitting || adjustmentInFlight;
  const adjustmentDisabled = sectionAdjustmentBlocked || taskBlocksGeneration;
  const adjustmentRequirement = adjustmentDrafts[adjustmentItem?.id || ''] ?? '';
  useEffect(() => {
    if (!submittedAdjustment || sectionAdjustmentTask?.task_id !== submittedAdjustment.task_id
      || sectionAdjustmentTask.status === 'running') return;
    if (sectionAdjustmentTask.status === 'success') {
      const sectionId = submittedAdjustment.section_id;
      setAdjustmentDrafts(drafts => {
        const remaining = { ...drafts };
        delete remaining[sectionId];
        return remaining;
      });
    }
    setSubmittedAdjustment(undefined);
  }, [sectionAdjustmentTask, submittedAdjustment]);
  const contentStats = task?.stats?.content;
  const previewReadySectionIds = useMemo(() => new Set(contentStats?.preview_ready_section_ids || []), [contentStats?.preview_ready_section_ids]);
  const originalRestoration = hasOriginalPlan && typeof contentStats?.original_restoration?.total_words === 'number' && contentStats.original_restoration.source_hash === originalPlanContentHash
    ? contentStats?.original_restoration : undefined;
  const developerStageGate = developerMode && paused ? contentStats?.developer_stage_gate : undefined;
  const progressDetail = task?.progress_detail || contentStats?.output_progress;
  const planning = phaseVisible && contentStats?.phase === 'planning';
  const restoring = phaseVisible && contentStats?.phase === 'restoring';
  const auditing = phaseVisible && contentStats?.phase === 'auditing';
  const tableCleaning = phaseVisible && contentStats?.phase === 'table-cleaning';
  const layoutChecking = phaseVisible && contentStats?.phase === 'layout-checking';
  const wordRepairing = phaseVisible && contentStats?.phase === 'word-adjusting';
  const contentCorrecting = auditing || tableCleaning;
  const sectionWords = contentGenerationRuntime?.section_words;
  // 商务模版填写与正文并行；没有 AI 小节时只填写商务模版。
  const businessFill = contentGenerationRuntime?.business_fill ?? contentStats?.business_fill;
  // 非 AI 小节在商务模版中有对应章节时，从当前结果文档截取该章只读预览，目录树显示商务填写状态。
  // 目录生成小节在导出时生成目录，老项目模版中残留的目录章节不再预览。
  const businessChapterIds = useMemo(() => {
    const tocIds = new Set(allLeaves.filter((item) => item.content_mode === 'directory-generate').map((item) => item.id));
    return new Set((bidTemplateChapterIds || []).filter((id) => !tocIds.has(id)));
  }, [allLeaves, bidTemplateChapterIds]);
  const businessTreeStatus = getBusinessTreeStatus(businessFill, taskInFlight);
  const businessPhaseLabel = getBusinessFillPhaseLabel(businessFill, { paused, taskInFlight });
  // 规则和页码与商务模版填写并行编制，也可单独“重新编制”；有商务模版章节的规则和页码小节按编制状态显示。
  const rulePage = contentGenerationRuntime?.rule_page ?? contentStats?.rule_page;
  const rulePageCompiling = rulePageCompileTask?.status === 'running' || rulePageCompileTask?.status === 'pausing';
  const rulePageInFlight = taskInFlight || rulePageCompiling;
  const ruleChapterIds = useMemo(() => new Set(allLeaves
    .filter((item) => item.content_mode === 'rule-page' && businessChapterIds.has(item.id))
    .map((item) => item.id)), [allLeaves, businessChapterIds]);
  const rulePageLabel = getRulePageLabel(rulePage, { paused, inFlight: rulePageInFlight });
  const ruleTreeStatus = getRulePageTreeStatus(rulePage, rulePageInFlight);
  const outlineMeta = useMemo(() => outlineData?.outline
    ? buildOutlineMeta(outlineData.outline, sections, planning, sectionWords, businessChapterIds, businessTreeStatus, ruleChapterIds, ruleTreeStatus)
    : new Map<string, OutlineNodeMeta>(), [outlineData, planning, sections, sectionWords, businessChapterIds, businessTreeStatus, ruleChapterIds, ruleTreeStatus]);
  const contentSummary = useMemo(() => leaves.reduce((summary, item) => {
    const status = getLeafContentStatus(item, sections);
    return {
      completedCount: summary.completedCount + (status === 'success' ? 1 : 0),
      failedCount: summary.failedCount + (status === 'error' ? 1 : 0),
      totalWords: summary.totalWords + (outlineMeta.get(item.id)?.words || 0),
    };
  }, { completedCount: 0, failedCount: 0, totalWords: 0 }), [leaves, outlineMeta, sections]);
  const { completedCount, failedCount, totalWords } = contentSummary;
  // 待处理只统计没有商务模版章节的非 AI 小节，有章节的按商务填写状态显示；目录在导出时自动生成，不计入。
  const modeCounts = allLeaves.reduce<Record<OutlineContentMode, number>>((counts, item) => {
    if (item.content_mode && !(item.content_mode !== 'ai-generate' && businessChapterIds.has(item.id))) counts[item.content_mode] += 1;
    return counts;
  }, { 'ai-generate': 0, 'template-fill': 0, 'rule-page': 0, 'directory-generate': 0, 'manual-fill': 0, other: 0 });
  const pendingCount = modeCounts['template-fill'] + modeCounts['rule-page'] + modeCounts['manual-fill'] + modeCounts.other;
  const progress = leaves.length ? Math.round((completedCount / leaves.length) * 100) : 0;
  const planningTotal = contentStats?.planning_total || leaves.length;
  const planningCompleted = contentStats?.planning_completed || 0;
  const planningProgress = planningTotal ? Math.round((planningCompleted / planningTotal) * 100) : 0;
  const minimumWords = contentStats?.minimum_words ?? outlineWordControlSnapshot?.minimumWords ?? 0;
  const maximumWords = contentStats?.maximum_words ?? outlineWordControlSnapshot?.maximumWords ?? 0;
  const currentWords = contentStats?.current_words ?? totalWords;
  const retryingTableCleanup = taskFailed && contentStats?.phase === 'table-cleaning';
  const retryingLayoutCheck = taskFailed && contentStats?.phase === 'layout-checking';
  const retryingWordRepair = taskFailed && contentStats?.phase === 'word-adjusting';
  const exportRepairing = contentStats?.phase === 'export-repair';
  const retryingExportRepair = taskFailed && exportRepairing;
  const exportRepairCompleted = task?.status === 'success' && exportRepairing;
  const retryingWordConversion = taskFailed && ['sections-completed', 'word-converting'].includes(contentStats?.phase || '');
  const retryingConsistency = taskFailed && contentStats?.phase === 'auditing';
  const retryingSave = isWebRuntime && taskFailed && contentStats?.phase === 'saving';
  const retryingGeneration = taskFailed && (contentStats?.phase === 'generating' || (isWebRuntime && (contentStats?.phase === 'planning' || contentStats?.phase === 'restoring'))
    || (isWebRuntime && task.type === 'content-generation' && !contentStats?.phase));
  const targetedGeneration = Boolean(task?.target?.nodeIds?.length || contentGenerationRuntime?.target_item_id);
  const retryingSectionModification = retryingGeneration && targetedGeneration;
  const retryingBodyGeneration = retryingGeneration && !targetedGeneration;
  const selectedIsRuleChapter = Boolean(selectedItem && ruleChapterIds.has(selectedItem.id));
  // 规则和页码尚未编制完成时不预览，显示编制状态。
  const selectedIsBusinessWord = Boolean(selectedItem && selectedIsLeaf && selectedItem.content_mode !== 'ai-generate' && businessChapterIds.has(selectedItem.id)
    && (!selectedIsRuleChapter || rulePage?.phase === 'completed'));
  // 结果文档重新回填（商务回填完成、编辑保存、规则和页码编制完成）或目录、章节变化时撤下旧的商务预览。
  const businessDocumentVersion = businessFill?.phase === 'completed' ? businessFill.updated_at : businessFill?.phase;
  const rulePageDocumentVersion = rulePage?.phase === 'completed' ? rulePage.updated_at : rulePage?.phase;
  const businessWordContext = useMemo(() => ({}), [wordContentContext, bidTemplateChapterIds, businessDocumentVersion, rulePageDocumentVersion]);
  const rulePageRecompileDisabled = taskBlocksGeneration || rulePageCompiling || task?.status === 'error';
  const recompileRulePage = async () => {
    try {
      await window.milobid!.tasks.startRulePageCompile();
      trackConfigUsage({ content_generation_action: 'recompile_rule_page' });
      showToast('已开始重新编制规则和页码小节', 'info');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '重新编制失败', 'error');
    }
  };
  const selectedWordContext = selectedIsBusinessWord ? businessWordContext : wordContentContext;
  const webPreviewAvailable = isWebRuntime && (selectedIsBusinessWord || Boolean(selectedWebBody.trim()));
  const wordRequestVersion = wordPreviewRequest?.sectionId === selectedItemId && wordPreviewRequest.context === selectedWordContext
    ? wordPreviewRequest.version : webPreviewAvailable ? 1 : 0;
  const businessOnly = !leaves.length && bidTemplateExists;
  const businessFillPending = bidTemplateExists && businessFill?.phase !== 'completed';
  const retryingBusinessFill = taskFailed && businessFill?.status === 'error';
  const businessCompleted = businessOnly && task?.status === 'success' && businessFill?.phase === 'completed';
  const businessFillSummary = businessFill?.phase === 'completed'
    ? `已填 ${businessFill.filled_count} 项，人工 ${businessFill.manual_count} 项，无法确定 ${businessFill.unresolved.length} 项`
    : '';
  const businessFillLabel = businessFill?.phase === 'completed' ? businessFillSummary : businessPhaseLabel;
  // 与一级目录确认相同：任务运行中等待确认时自动弹窗，关闭后可从命令栏重新打开。
  const awaitingBusinessReview = taskInFlight && businessFill?.phase === 'reviewing' && businessFill.status === 'running';
  // 等待确认时打开确认弹窗；填写完成后可随时编辑，与正文生成并行不冲突。
  const businessReviewEditable = awaitingBusinessReview || businessFill?.phase === 'completed';
  const businessFillTitle = businessFill?.status === 'error'
    ? `失败原因：${businessFill.error || '未知错误'}`
    : businessFill?.phase === 'completed' && businessFill.unresolved.length
      ? `无法确定的字段：\n${businessFill.unresolved.map((item) => `${item.label}：${item.reason}`).join('\n')}`
      : `商务模版的 AI 字段和附件由副 Agent 结合资信库、招标文件${leaves.length ? '和全局事实' : ''}填写，确认后回填 Word；签字和盖章保留人工处理。`;
  const latestTaskLog = task?.logs?.[task.logs.length - 1] || '';
  const taskErrorMessage = contentStats?.layout_error || contentStats?.table_cleanup_error || contentStats?.consistency_error || contentStats?.word_repair_error || task?.error || latestTaskLog || '正文生成任务失败';
  // 单轮审计：先并发核对各小节事实，再由主 Agent 跨节比对并统一修复。
  const consistencyStatus = contentStats?.consistency_status || 'extracting';
  const consistencyExtractCompleted = contentStats?.consistency_extract_completed || 0;
  const consistencyExtractTotal = contentStats?.consistency_extract_total || 0;
  const auditProgress = consistencyStatus === 'completed' ? 100 : consistencyStatus === 'running' ? 60
    : consistencyExtractTotal ? Math.round((consistencyExtractCompleted / consistencyExtractTotal) * 50) : 0;
  const tableCleanupTotal = contentStats?.table_cleanup_total || 0;
  const tableCleanupCompleted = contentStats?.table_cleanup_completed || 0;
  const tableCleanupProgress = tableCleanupTotal ? Math.round((tableCleanupCompleted / tableCleanupTotal) * 100) : 0;
  const auditCorrectionCount = consistencyStatus === 'completed' ? '已完成' : consistencyStatus === 'running' ? '比对修复中'
    : `${consistencyExtractCompleted}/${consistencyExtractTotal}`;
  const contentCorrectionProgress = tableCleaning ? tableCleanupProgress : auditProgress;
  const contentCorrectionCount = tableCleaning
    ? tableCleanupTotal ? `${tableCleanupCompleted}/${tableCleanupTotal}` : '检查中'
    : auditCorrectionCount;
  const wordTargetText = minimumWords > 0 && maximumWords > 0 ? `${minimumWords} 至 ${maximumWords} 字` : minimumWords > 0 ? `不少于 ${minimumWords} 字` : maximumWords > 0 ? `不超过 ${maximumWords} 字` : '未限制';
  const htmlOutputProgress = progressDetail?.mode === 'html' || progressDetail?.mode === 'html-single';
  const currentProgressDetail = (phaseVisible || htmlOutputProgress) && progressDetail?.phase === contentStats?.phase ? progressDetail : undefined;
  // 任务成功且 Word 全部转换后展示整体完成信号，只改页面文案，不改变后端阶段和进度计算。
  const contentCompleted = htmlOutputProgress && task?.status === 'success' && currentProgressDetail?.phase === 'word-completed';
  const singleSectionCompleted = contentCompleted && currentProgressDetail?.mode === 'html-single';
  const completedLabel = singleSectionCompleted ? '小节修改完成' : '全部完成';
  const completedImageCount = Object.values(contentStats?.workflow_progress?.steps['generating/0/images']?.items || {})
    .filter((item) => item.status === 'success').length;
  const completedDescription = singleSectionCompleted
    ? '小节修改完成，Word 已更新。'
    : `正文生成全部完成：共 ${currentProgressDetail?.total || 0} 个小节，实际 ${contentStats?.generated_html_words || 0} 字${completedImageCount ? `，新增配图 ${completedImageCount} 张` : ''}，Word 已全部生成。`;
  const displayProgress = htmlOutputProgress ? task?.progress || 0 : currentProgressDetail ? currentProgressDetail.phase_progress : planning ? planningProgress : contentCorrecting ? contentCorrectionProgress : progress;
  const displayProgressLabel = exportRepairCompleted ? '导出修复结束' : contentCompleted ? completedLabel : currentProgressDetail ? currentProgressDetail.phase_label : planning ? '编排统计' : restoring ? '原方案还原' : contentCorrecting ? '内容矫正' : '生成统计';
  // 编辑类步骤按累计完成数展示，不以随分批派发增长的已派发数作分母。
  const displayProgressCount = exportRepairing
    ? exportRepairCompleted ? '已结束' : taskFailed ? '失败' : paused ? '已暂停' : '处理中'
    : currentProgressDetail?.cumulative && currentProgressDetail.unit
    ? `已完成 ${currentProgressDetail.completed} ${currentProgressDetail.unit}${currentProgressDetail.failed ? `，失败 ${currentProgressDetail.failed} ${currentProgressDetail.unit}` : ''}`
    : currentProgressDetail?.unit
    ? `${currentProgressDetail.completed}/${currentProgressDetail.total}${currentProgressDetail.unit}`
    : currentProgressDetail?.indeterminate ? '处理中' : auditing ? auditCorrectionCount : htmlOutputProgress && currentProgressDetail
    ? `${currentProgressDetail.completed}/${currentProgressDetail.total}`
    : planning
    ? `${planningCompleted}/${planningTotal}`
    : restoring && currentProgressDetail
      ? `${currentProgressDetail.completed}/${currentProgressDetail.total}`
    : contentCorrecting
      ? contentCorrectionCount
          : `${completedCount}/${leaves.length}`;
  const progressPhaseLabel = exportRepairCompleted ? '导出修复结束' : contentCompleted ? completedLabel : currentProgressDetail ? currentProgressDetail.phase_label : planning ? '正文编排' : restoring ? '原方案还原' : contentCorrecting ? '内容矫正' : '正文生成';
  const progressTone = planning || contentCompleted || exportRepairCompleted
    ? 'success'
    : contentCorrecting
      ? 'sky'
      : 'primary';
  const progressActive = taskInFlight && (htmlOutputProgress || planning || restoring || contentCorrecting || layoutChecking || wordRepairing);
  const stepSeconds = currentProgressDetail?.started_at
    ? Math.max(0, Math.floor(((taskInFlight ? progressNow : Date.parse(task?.updated_at || currentProgressDetail.started_at)) - Date.parse(currentProgressDetail.started_at)) / 1000)) : 0;
  const workflowDescription = currentProgressDetail?.started_at ? [
    currentProgressDetail.step_label,
    currentProgressDetail.unit
      ? `成功 ${currentProgressDetail.completed}${currentProgressDetail.cumulative ? '' : `/${currentProgressDetail.total}`} ${currentProgressDetail.unit}` : '',
    currentProgressDetail.running ? `处理中 ${currentProgressDetail.running}（含队列等待）` : '',
    currentProgressDetail.pending ? `待处理 ${currentProgressDetail.pending}` : '',
    currentProgressDetail.failed ? `失败或待修复 ${currentProgressDetail.failed}` : '',
    currentProgressDetail.cancelled ? `已中断 ${currentProgressDetail.cancelled}` : '',
    currentProgressDetail.detail_text, currentProgressDetail.activity,
    `本次步骤用时 ${Math.floor(stepSeconds / 60)}分${stepSeconds % 60}秒`,
  ].filter(Boolean).join('；') : '';
  const progressDescription = developerStageGate
    ? `${progressPhaseLabel}阶段已完成。可继续下一阶段，或从正文编排重新执行全部阶段。`
    : taskFailed
    ? taskErrorMessage
    : exportRepairing
    ? exportRepairCompleted ? '导出修复已结束，请重新点击导出。'
      : paused ? '导出修复已暂停，继续时沿用原正文会话。'
      : pausing ? '正在暂停导出修复。'
      : currentProgressDetail?.step_label || '正在修复导出正文。'
    : contentCompleted
    ? completedDescription
    : workflowDescription
    ? `${paused ? '已暂停：' : ''}${workflowDescription}`
    : layoutChecking
    ? `${paused ? '已暂停：' : ''}${currentProgressDetail?.step_label || '正在检测页栏留白'}，补写 ${contentStats?.layout_completed || 0}/${contentStats?.layout_total || 0} 个小节。`
    : wordRepairing
    ? `${paused ? '已暂停：' : ''}${currentProgressDetail?.step_label || '正在校正全文字数'}`
    : htmlOutputProgress && currentProgressDetail && ['generating', 'sections-completed', 'word-converting', 'word-completed'].includes(currentProgressDetail.phase)
    ? `${paused ? '已暂停：' : ''}${currentProgressDetail.phase_label}，${currentProgressDetail.phase === 'generating' ? '已保存' : '已完成'} ${currentProgressDetail.completed}/${currentProgressDetail.total} 个小节。`
    : planning
    ? paused ? `正文生成已暂停在编排阶段，已完成 ${planningCompleted}/${planningTotal} 个小节。` : `正在编排正文结构，已完成 ${planningCompleted}/${planningTotal} 个小节。`
    : restoring
      ? paused
        ? `正文生成已暂停在原方案还原阶段，已完成 ${progressDetail?.completed || 0}/${progressDetail?.total || 0} 个小节。`
        : `${progressDetail?.step_label || '正在还原原方案内容'}，已完成 ${progressDetail?.completed || 0}/${progressDetail?.total || 0} 个小节。`
    : auditing
      ? `${paused ? '已暂停：' : ''}${consistencyStatus === 'extracting'
        ? isWebRuntime
          ? consistencyExtractTotal ? `已核对 ${consistencyExtractCompleted}/${consistencyExtractTotal} 批正文。` : '正在核对正文事实。'
          : `一致性审计：正在并发核对小节事实，已完成 ${consistencyExtractCompleted}/${consistencyExtractTotal} 个小节。`
        : `正在跨节比对并修复一致性问题。${contentStats?.consistency_summary || ''}`}`
      : tableCleaning
        ? `${paused ? '已暂停：' : ''}将数据表格转换为普通文字，保留图片表格。${tableCleanupTotal ? `已处理 ${tableCleanupCompleted}/${tableCleanupTotal} 个小节。` : '正在检查本次正文。'}`
          : pausing
            ? '正在暂停正文生成，已发出的 AI 请求完成后会停止调度新任务。'
            : running
              ? latestTaskLog || '正文生成任务正在运行。'
              : paused
                ? '正文生成已暂停，可点击继续。'
                : completedCount
                  ? `已生成 ${completedCount} 个小节，共 ${totalWords} 字。`
                  : '点击生成正文后，目录会实时显示每个小节状态。';
  // 没有 AI 小节时进度区改为展示商务模版填写状态。
  const businessPanel = businessOnly ? {
    progress: businessCompleted ? 100 : task?.progress || 0,
    label: businessCompleted ? '商务模版填写完成' : '商务模版填写',
    count: businessFillLabel,
    tone: businessCompleted ? 'success' as const : 'primary' as const,
    description: taskFailed
      ? taskErrorMessage
      : businessCompleted
        ? `商务模版填写完成：${businessFillSummary}。`
        : pausing
          ? '正在暂停商务模版填写。'
          : paused
            ? '商务模版填写已暂停，可点击继续。'
            : running
              ? latestTaskLog || '商务模版填写中。'
              : '当前目录没有 AI 生成小节，点击“填写商务模版”后将结合资信库和招标文件填写商务模版。',
    ...(ruleChapterIds.size ? { rulePage: `规则和页码：${rulePage?.phase === 'completed' ? `已编制 ${rulePage.table_count} 张表，${rulePage.row_count} 行` : rulePageLabel}` } : {}),
  } : null;
  const auditIssueDetails = contentStats?.consistency_issue_details;
  const auditIssueDescriptions = contentStats?.consistency_remaining_issues;
  const auditIssueCount = auditIssueDetails?.length || auditIssueDescriptions?.length || 0;
  const phaseLabel = businessOnly || businessFill?.status === 'error' || awaitingBusinessReview
    ? '填写商务模版'
    : (contentStats?.phase && webContentPhaseLabels[contentStats.phase]) || '生成正文';
  const wordReady = task?.status === 'success' && (businessOnly ? businessCompleted : leaves.length > 0 && completedCount === leaves.length);
  const webStatusLabel = exporting ? '正在导出 Word'
    : pausing ? '正在暂停'
    : paused ? '已暂停'
    : taskFailed ? (retryingSave ? '正文保存失败' : task?.status === 'interrupted' ? '任务已中断' : `${phaseLabel}失败`)
    : awaitingBusinessReview ? '等待确认商务模版'
    : running ? `正在${phaseLabel}`
    : wordReady && !exportDisabled ? '可以导出 Word'
    : '';
  const webStatusDescription = paused ? `暂停在「${phaseLabel}」，点击“继续”从原进度恢复。`
    : retryingSave ? '已生成的正文保留在任务中，点击“重试保存正文”即可继续保存。'
    : taskFailed ? taskErrorMessage
    : awaitingBusinessReview ? '请先确认商务模版字段，系统会继续处理。'
    : running && auditing ? progressDescription : '';
  const webTaskProgress = Math.min(99, Math.max(0, task?.progress || 0));
  const showContentCount = leaves.length > 0 && (!retryingSave || completedCount > 0);
  const saving = isWebRuntime && running && phaseLabel === '保存正文';
  const selectedStatus = selectedItem ? outlineMeta.get(selectedItem.id)?.status || 'idle' : 'idle';
  const retryableSection = isWebRuntime && !documentAdjustmentEnabled && selectedItem && selectedIsWord
    && selectedStatus === 'error' && !selectedWebBody.trim() ? selectedItem : null;
  const regenerationSection = leaves.find((item) => item.id === requirementItem?.id);
  const replacesBody = Boolean(regenerationSection
    && (regenerationSection.content || sections[regenerationSection.id]?.content)?.trim());
  const webRegenerationAllowed = Boolean(regenerationSection && !documentAdjustmentEnabled
    && !sectionAdjustmentBlocked && (replacesBody || sections[regenerationSection.id]?.status === 'error'));
  useEffect(() => {
    if (!awaitingBusinessReview) {
      setBusinessReviewMode((current) => current === 'confirm' ? null : current);
      return;
    }
    setBusinessReviewMode('confirm');
  }, [awaitingBusinessReview, task?.task_id]);

  useEffect(() => {
    if (!businessReviewOpen) return;
    let cancelled = false;
    setBusinessReview(null);
    window.milobid.technicalPlan.getBusinessFillReview()
      .then((review) => { if (!cancelled) setBusinessReview(review); })
      .catch((error) => { if (!cancelled) showToast(error instanceof Error ? error.message : '读取商务模版字段值失败', 'error'); });
    return () => { cancelled = true; };
  }, [businessReviewOpen, showToast]);

  const confirmBusinessReview = async (submission: BusinessFillReviewSubmission) => {
    if (!task?.task_id) return;
    try {
      setBusinessReviewSaving(true);
      const result = await window.milobid.tasks.confirmBusinessFillReview({ taskId: task.task_id, ...submission });
      if (!result.success) throw new Error('确认商务模版字段值失败');
      setBusinessReviewMode(null);
      onBusinessFillReviewConfirmed?.();
      showToast(isWebRuntime ? '已确认商务模版字段值，并回填 Word' : '已确认商务模版字段值，正在回填 Word', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '确认商务模版字段值失败', 'error');
    } finally {
      setBusinessReviewSaving(false);
    }
  };

  // 填写完成后编辑字段值：Main 按新值重新回填 Word 后保存。
  const saveBusinessReviewEdit = async (submission: BusinessFillReviewSubmission) => {
    try {
      setBusinessReviewSaving(true);
      await onBusinessFillReviewSave(submission);
      setBusinessReviewMode(null);
      showToast('商务模版字段值已保存，并重新回填 Word', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存商务模版字段值失败', 'error');
    } finally {
      setBusinessReviewSaving(false);
    }
  };

  // 用户修改字段值时停止当前弹窗的自动确认计时。
  const suppressBusinessReviewAutoConfirmation = () => {
    if (!task?.task_id) return;
    void window.milobid.tasks.suppressBusinessFillReviewAutoConfirmation({ taskId: task.task_id }).catch(() => undefined);
  };

  const generationButtonLabel = pausing
    ? '正在暂停中...'
    : saving
      ? '正在保存'
    : running
      ? '暂停'
      : paused
        ? '继续'
        : retryingSave
          ? '重试保存正文'
        : retryingExportRepair
          ? '重试导出修复'
        : retryingSectionModification
          ? '继续生成小节'
        : retryingBodyGeneration
          ? '重试正文生成'
        : retryingConsistency
          ? '继续一致性审计'
        : retryingWordConversion
          ? '重试 Word 转换'
        : retryingTableCleanup
          ? '重试去表格'
        : retryingLayoutCheck
          ? '重试格式自检'
        : retryingWordRepair
          ? '继续字数校正'
        : retryingBusinessFill
          ? '重试商务模版填写'
        : businessOnly
          ? businessFill?.phase === 'completed' ? '重新填写商务模版' : '填写商务模版'
          : completedCount === leaves.length && leaves.length
              ? businessFillPending ? '填写商务模版' : '重新生成正文'
              : completedCount > 0
                ? '继续生成正文'
                : '生成正文';

  useEffect(() => {
    if (!outline?.length) {
      setSelectedItemId('');
      return;
    }

    if (!selectedItem) {
      selectOutlineItemById(firstLeafId || outline[0].id);
    }
  }, [firstLeafId, outline, selectedItem, selectOutlineItemById]);

  useEffect(() => {
    if (!sectionRepairRequest) return;
    const item = leaves.find(leaf => leaf.id === sectionRepairRequest.sectionId);
    if (item) {
      selectOutlineItemById(item.id);
      setAdjustmentItem(item);
      setAdjustmentDrafts(drafts => drafts[item.id]?.trim() ? drafts : {
        ...drafts,
        [item.id]: '请修复本小节中影响 Word 导出的正文格式，保留原有文字、表格、配图及其顺序。',
      });
    }
    onSectionRepairOpened();
  }, [leaves, onSectionRepairOpened, sectionRepairRequest, selectOutlineItemById]);

  useEffect(() => {
    loadWorkspaceRuntime()
      .then((config) => {
        setDeveloperMode(Boolean(config.developer_mode));
        if (config.export_format) {
          setExportFormat(config.export_format);
        }
      })
      .catch((error) => console.warn('读取开发者模式失败', error));
  }, []);

  useEffect(() => {
    if (task?.status !== 'running') {
      setPausePending(false);
    }
    if (task?.status !== 'paused') {
      setDeveloperStageActionPending(null);
    }
  }, [task?.status]);

  const pauseGeneration = async () => {
    if (!running) {
      return;
    }

    setPausePending(true);
    try {
      await window.milobid?.tasks.pauseContentGeneration();
      showToast('正在暂停正文生成，当前 AI 请求完成后会停止调度新任务', 'info');
    } catch (error) {
      setPausePending(false);
      showToast(error instanceof Error ? error.message : '暂停正文生成失败', 'error');
    }
  };

  const resumeGeneration = async () => {
    if (!paused) {
      return;
    }

    if (developerStageGate) setDeveloperStageActionPending('continue');
    try {
      await window.milobid?.tasks.startContentGeneration({
        resume: true,
        ...(developerStageGate ? { developerStageAction: 'continue', developerStage: developerStageGate } : {}),
      });
      showToast(developerStageGate ? '已开始执行下一阶段' : '已继续正文生成任务', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '继续正文生成失败', 'error');
    } finally {
      setDeveloperStageActionPending(null);
    }
  };

  // 新建正文会话前确认「导出模板」中保存的模板仍然存在。
  const ensureValidContentTemplate = async () => {
    const template = exportTemplateId ? await window.milobid?.templates.get(exportTemplateId) : null;
    if (template) return true;
    setTemplateRequiredDialogOpen(true);
    return false;
  };

  // 开发者阶段停点直接复用全量重新生成，不保留当前阶段产物。
  const restartContentGeneration = async () => {
    if (!developerStageGate || developerStageActionPending) return;
    try {
      if (!await ensureValidContentTemplate()) return;
      setDeveloperStageActionPending('restart');
      await window.milobid?.tasks.startContentGeneration({ developerRestart: true, regenerate: true });
      showToast('已从正文编排重新执行全部阶段', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '重新执行正文生成失败', 'error');
    } finally {
      setDeveloperStageActionPending(null);
    }
  };

  // 停止当前任务并清空正文阶段，供开发者从头重试完整流程。
  const resetContentGeneration = async () => {
    if (resetPending) return;
    setResetPending(true);
    try {
      await onContentGenerationReset();
      setResetDialogOpen(false);
      showToast('正文阶段已重置', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '重置正文阶段失败', 'error');
    } finally {
      setResetPending(false);
    }
  };

  // 失败重试续接原正文会话及后处理阶段，转换失败则只续转 Word。
  const retryFailedSections = async () => {
    if (taskBlocksGeneration || (!retryingSave && !retryingWordConversion && !retryingConsistency && !retryingSectionModification && !retryingBodyGeneration && !retryingTableCleanup && !retryingLayoutCheck && !retryingWordRepair && !retryingBusinessFill && !retryingExportRepair)) return;
    try {
      if (isWebRuntime && (retryingSave || retryingGeneration || retryingConsistency || retryingTableCleanup || retryingLayoutCheck || retryingWordRepair || retryingBusinessFill)) {
        if (!task?.task_id) throw new Error('找不到需要重试的正文任务');
        const result = await window.milobid.tasks.resumeContentGeneration({ taskId: task.task_id });
        if (result.resumed === false) {
          showToast(result.message || '该任务已完成，无需恢复', 'info');
          return;
        }
      } else {
        await window.milobid?.tasks.startContentGeneration({ retryFailedSections: true });
      }
      trackConfigUsage({ content_generation_action: 'retry_failed_sections' });
      showToast(retryingSave
        ? '正文保存重试已启动'
        : retryingExportRepair
        ? '导出修复已从原会话继续'
        : retryingWordRepair
        ? '字数校正已从原进度继续'
        : retryingBusinessFill && !retryingWordConversion && !retryingConsistency && !retryingSectionModification && !retryingBodyGeneration && !retryingTableCleanup && !retryingLayoutCheck
        ? '商务模版填写已从原会话继续'
        : retryingLayoutCheck ? '格式自检已从原进度继续' : retryingTableCleanup ? '去表格已从原会话继续' : retryingSectionModification ? '小节生成已从原进度继续' : retryingBodyGeneration ? '正文生成已从原会话继续' : retryingConsistency ? '一致性审计已从原会话继续' : retryingWordConversion ? 'Word 转换重试已在后台启动' : '失败小节重试任务已在后台启动', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动失败小节重试失败', 'error');
    }
  };

  // 暂停继续与失败重试按当前阶段处理，避免修复失败误入重新生成。
  const handleGenerationButtonClick = () => {
    if (running) {
      void pauseGeneration();
      return;
    }
    if (paused) {
      void resumeGeneration();
      return;
    }
    if (retryingSave || retryingWordConversion || retryingConsistency || retryingSectionModification || retryingBodyGeneration || retryingTableCleanup || retryingLayoutCheck || retryingWordRepair || retryingBusinessFill || retryingExportRepair) {
      void retryFailedSections();
      return;
    }
    void startGeneration();
  };

  const launchContentGeneration = async ({
    savedGenerationOptions,
    config,
    regenerate,
    contentGenerationAction,
  }: {
    savedGenerationOptions: ContentGenerationOptions;
    config?: Awaited<ReturnType<typeof loadWorkspaceRuntime>>;
    regenerate: boolean;
    contentGenerationAction: ContentGenerationAction;
  }) => {
    if (!outlineData?.outline?.length) {
      showToast('请先生成目录', 'info');
      return;
    }

    await window.milobid!.tasks.startContentGeneration({
      regenerate,
      generationOptions: savedGenerationOptions,
      outlineWordControlSnapshot,
    });
    trackConfigUsage({
      table_requirement: savedGenerationOptions.tableRequirement,
      use_mermaid_images: savedGenerationOptions.useMermaidImages,
      use_ai_images: savedGenerationOptions.useAiImages,
      image_quantity: savedGenerationOptions.imageQuantity,
      ...buildImageLayoutUsage(savedGenerationOptions),
      content_generation_action: contentGenerationAction,
      enable_consistency_audit: true,
      consistency_repair_mode: 'agent',
      enable_original_plan_coverage_audit: false,
    }, config);
    showToast(businessOnly
      ? '商务模版填写任务已在后台启动'
      : regenerate ? '正文重新生成任务已在后台启动' : '正文生成任务已在后台启动', 'success');
  };

  // AI 生图开启但生图模型不可用时先弹窗提醒；用户继续后直接关闭本项目 AI 生图，编排阶段不再安排 AI 图片。
  const resolveAiImageOptions = async (
    options: ContentGenerationOptions,
    imageModelAvailable: boolean,
    target: 'generation' | 'section',
    disableAiImages: boolean,
  ) => {
    if (options.imageQuantity <= 0 || !options.useAiImages) return options;
    if (disableAiImages) {
      const nextOptions = { ...options, useAiImages: false };
      await onContentGenerationOptionsChange(nextOptions);
      return nextOptions;
    }
    if (imageModelAvailable) return options;
    setAiImageUnavailableTarget(target);
    return null;
  };

  // 启动前提醒当前模型并发偏低；用户确认后仍使用最新配置，重复点击不重复提交。
  const startGeneration = async (confirmedConcurrency = false, disableAiImages = false) => {
    if (generationStarting.current || taskBlocksGeneration || (concurrencyWarning && !confirmedConcurrency)) return;
    if (!outlineData?.outline?.length) {
      showToast('请先生成目录', 'info');
      return;
    }

    generationStarting.current = true;
    setGenerationSubmitting(true);
    if (confirmedConcurrency) setConcurrencyWarning('');
    try {
      // 没有 AI 小节时只填写商务模版，不需要正文模板和并发提示。
      if (leaves.length && !await ensureValidContentTemplate()) return;
      const config = await loadWorkspaceRuntime();
      if (leaves.length && config && !confirmedConcurrency && (config.concurrency_limit < 50 || config.image_model.concurrency_limit < 50)) {
        setConcurrencyWarning(`当前设置的文本模型并发${config.concurrency_limit}，生图模型并发${config.image_model.concurrency_limit}，建议设置50或更高，否则生成速度会比较慢`);
        return;
      }
      const nextImageModelStatus = config?.image_model?.status || 'untested';
      const nextImageModelAvailable = nextImageModelStatus === 'available';
      const normalizedOptions = normalizeContentGenerationOptions(contentGenerationOptions, nextImageModelAvailable);
      // 没有 AI 小节时只填写商务模版，不涉及生图，不提示 AI 生图不可用。
      const savedGenerationOptions = leaves.length
        ? await resolveAiImageOptions(normalizedOptions, nextImageModelAvailable, 'generation', disableAiImages)
        : normalizedOptions;
      if (!savedGenerationOptions) return;
      const regenerate = leaves.length > 0
        ? completedCount === leaves.length && !businessFillPending
        : businessFill?.phase === 'completed';
      const contentGenerationAction: ContentGenerationAction = regenerate
          ? 'regenerate'
          : completedCount > 0
            ? 'continue'
            : 'start';
      await launchContentGeneration({ savedGenerationOptions, config, regenerate, contentGenerationAction });
    } catch (error) {
      let message = '启动正文生成任务失败';
      if (error instanceof Error && error.message.trim()) message = error.message.trim();
      else if (error && typeof error === 'object' && 'code' in error) {
        const code = String((error as { code?: unknown }).code || '').trim();
        if (code) message = code;
      }
      showToast(message, 'error');
    } finally {
      generationStarting.current = false;
      setGenerationSubmitting(false);
    }
  };

  const startSectionRegeneration = async (disableAiImages = false) => {
    if (taskBlocksGeneration || !outlineData?.outline?.length || !requirementItem) {
      return;
    }
    if (isWebRuntime && !webRegenerationAllowed) return;

    setSectionSubmitting(true);
    try {
      const config = await loadWorkspaceRuntime();
      const nextImageModelStatus = config?.image_model?.status || 'untested';
      const nextImageModelAvailable = nextImageModelStatus === 'available';
      const savedGenerationOptions = await resolveAiImageOptions(
        normalizeContentGenerationOptions(contentGenerationOptions, nextImageModelAvailable),
        nextImageModelAvailable,
        'section',
        disableAiImages,
      );
      if (!savedGenerationOptions) return;
      await window.milobid?.tasks.startContentGeneration({
        regenerate: true,
        targetItemId: requirementItem.id,
        requirement: regenerateRequirement,
        ...(isWebRuntime ? { generationOptions: savedGenerationOptions } : {}),
      });
      trackConfigUsage({
        table_requirement: savedGenerationOptions.tableRequirement,
        use_mermaid_images: savedGenerationOptions.useMermaidImages,
        use_ai_images: savedGenerationOptions.useAiImages,
        content_generation_action: 'regenerate_section',
        enable_consistency_audit: false,
        consistency_repair_mode: 'agent',
        enable_original_plan_coverage_audit: false,
      }, config);
      selectOutlineItemById(requirementItem.id);
      setRequirementItem(null);
      setRegenerateRequirement('');
      showToast('小节重新生成任务已在后台启动', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动小节重新生成失败', 'error');
    } finally {
      setSectionSubmitting(false);
    }
  };

  const startSectionAdjustment = async () => {
    const requirement = adjustmentRequirement.trim();
    if (!adjustmentItem || !requirement || adjustmentDisabled) return;

    setSubmittingAdjustment(true);
    try {
      if (isWebRuntime && documentAdjustmentEnabled) {
        const result = await window.milobid?.tasks.startBidDocumentAdjustment?.({ sectionIds: [adjustmentItem.id], requirement });
        if (!result?.success || !result.task) throw new Error('启动小节 AI 调整失败');
        onDocumentAdjustmentStarted(result.task, result.documentAdjustmentHistory, result.documentAdjustmentConversation);
      } else {
        const result = await window.milobid?.tasks.startSectionAdjustment?.({ sectionId: adjustmentItem.id, requirement });
        if (!result?.success || !result.task) throw new Error('启动小节 AI 调整失败');
        setSubmittedAdjustment(result.task);
        onSectionAdjustmentStarted(result.task);
      }
      setAdjustmentItem(null);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动小节 AI 调整失败', 'error');
    } finally {
      setSubmittingAdjustment(false);
    }
  };

  // 每次明确点击都读取最新正文；重复点击同一小节也生成新的临时 Word。
  const selectOutlineItem = (item: OutlineItem) => {
    selectOutlineItemById(item.id);
    if (item.children?.length) return;
    if (item.content_mode === 'ai-generate') {
      setWordPreviewRequest((previous) => ({ sectionId: item.id, context: wordContentContext, version: (previous?.version || 0) + 1 }));
    } else if (businessChapterIds.has(item.id)) {
      setWordPreviewRequest((previous) => ({ sectionId: item.id, context: businessWordContext, version: (previous?.version || 0) + 1 }));
    }
  };

  // 每行独立缩进，收起分组时只隐藏目录子树。
  const renderTree = (items: OutlineItem[], level = 0): ReactNode => items.map((item) => {
    const meta = outlineMeta.get(item.id);
    const status = meta?.status || 'idle';
    const isLeaf = !item.children?.length;
    const isExpanded = !collapsedOutlineIds.has(item.id);
    const title = formatOutlineTitle(item.number, item.title, exportFormat.headings[Math.min(level, 5)]);
    const previewReady = isLeaf && item.content_mode === 'ai-generate' && previewReadySectionIds.has(item.id);
    const leafCount = meta?.leafCount || 0;
    const modeLabel = isLeaf && item.content_mode ? OUTLINE_CONTENT_MODE_LABELS[item.content_mode] : '';

    const hasExistingBody = Boolean((item.content || sections[item.id]?.content)?.trim());
    const showWebRegeneration = isWebRuntime && !documentAdjustmentEnabled && isLeaf && item.content_mode === 'ai-generate'
      && (hasExistingBody || status === 'error');
    const regenerateLabel = hasExistingBody ? '重新生成' : '重试小节';
    return (
      <div className="content-outline-node" key={item.id}>
        <div className={`content-outline-row${showWebRegeneration ? ' has-regeneration-action' : ''}`} style={{ '--content-level': level } as CSSProperties}>
          {!isLeaf && (
            <button
              type="button"
              className="content-outline-toggle"
              aria-label={`${isExpanded ? '折叠' : '展开'} ${title}`}
              aria-expanded={isExpanded}
              onClick={() => setCollapsedOutlineIds((previous) => {
                const next = new Set(previous);
                if (next.has(item.id)) next.delete(item.id);
                else next.add(item.id);
                return next;
              })}
            >
              <span aria-hidden="true">›</span>
            </button>
          )}
          <button
            type="button"
            className={`content-outline-item is-${status}${selectedItemId === item.id ? ' is-active' : ''}`}
            onClick={() => selectOutlineItem(item)}
          >
            <span className="content-outline-dot" aria-hidden="true" />
            <span className="content-outline-text">
              <strong title={title}>{title}</strong>
              <small>{isLeaf ? item.content_mode === 'ai-generate' ? `${modeLabel} · ${status === 'success' ? '已完成' : statusLabels[status]} · ${previewReady ? '可预览' : 'Word 预览'}`
                : ruleChapterIds.has(item.id) ? `${modeLabel} · ${rulePageLabel}${rulePage?.phase === 'completed' ? ' · Word 预览' : ''}`
                : businessChapterIds.has(item.id) ? `${modeLabel} · ${businessPhaseLabel} · Word 预览`
                  : item.content_mode === 'directory-generate' ? `${modeLabel} · 导出时生成` : `${modeLabel || '未标记'} · ${statusLabels[status]}` : `${leafCount} 个小节`}</small>
            </span>
            {!isWebRuntime && isLeaf && item.content_mode === 'ai-generate' && (status === 'success' || status === 'error') ? (
              <Popover.Root
                open={!taskBlocksGeneration && confirmRegenerateItem?.id === item.id}
                onOpenChange={(open) => setConfirmRegenerateItem(open && !taskBlocksGeneration ? item : null)}
              >
                <Popover.Trigger asChild>
                  <em
                    className={taskBlocksGeneration ? undefined : 'is-clickable'}
                    aria-disabled={taskBlocksGeneration}
                    onClick={(event) => {
                      event.stopPropagation();
                      if (taskBlocksGeneration) event.preventDefault();
                    }}
                  >重新生成</em>
                </Popover.Trigger>
                <Popover.Portal>
                  <Popover.Content className="content-regenerate-popover" side="top" align="end" sideOffset={8}>
                    <strong>重新生成此小节？</strong>
                    <span>{status === 'error' ? '将重新尝试生成失败的小节。' : '将覆盖当前正文内容。'}</span>
                    <div>
                      <button
                        type="button"
                        className="primary-action"
                        disabled={taskBlocksGeneration}
                        onClick={() => {
                          setRequirementItem(item);
                          setRegenerateRequirement('');
                          setConfirmRegenerateItem(null);
                        }}
                      >是</button>
                      <Popover.Close className="secondary-action" type="button">否</Popover.Close>
                    </div>
                    <Popover.Arrow className="content-regenerate-popover-arrow" />
                  </Popover.Content>
                </Popover.Portal>
              </Popover.Root>
            ) : !showWebRegeneration ? (
              <em>{isLeaf && item.content_mode === 'ai-generate' ? '查看 Word' : statusLabels[status]}</em>
            ) : null}
          </button>
          {showWebRegeneration && (
            <button
              className="content-outline-regenerate"
              type="button"
              aria-label={`${regenerateLabel} ${title}`}
              disabled={adjustmentDisabled}
              onClick={() => {
                setRequirementItem(item);
                setRegenerateRequirement('');
              }}
            >{regenerateLabel}</button>
          )}
        </div>
        {isExpanded && item.children?.length ? renderTree(item.children, level + 1) : null}
      </div>
    );
  });

  if (!outlineData?.outline?.length) {
    return (
      <div className="plan-step-body content-generation-page">
        <section className="markdown-empty-state content-generation-empty">
          <strong>暂无目录</strong>
          <p>请先在目录生成步骤完成技术方案目录，再进入正文生成。</p>
        </section>
      </div>
    );
  }

  const currentEstimatedPages = estimatePagesFromWords(currentWords || totalWords);
  const showGlobalProgressBanner = Boolean(
    task && ['running', 'pausing', 'paused', 'error', 'interrupted'].includes(task.status),
  );
  const bannerElapsedSeconds = useMemo(() => {
    const startTs = task?.started_at ? Date.parse(task.started_at) : NaN;
    if (!Number.isFinite(startTs)) return 0;
    const endTs = taskInFlight ? progressNow : Date.parse(task?.updated_at || task?.started_at || '');
    return Math.max(0, Math.floor((endTs - startTs) / 1000));
  }, [progressNow, task?.started_at, task?.updated_at, taskInFlight]);
  const bannerElapsedText = `${String(Math.floor(bannerElapsedSeconds / 60)).padStart(2, '0')}:${String(bannerElapsedSeconds % 60).padStart(2, '0')}`;
  const bannerPhaseStageIndex = useMemo(() => {
    const p = contentStats?.phase || '';
    if (task?.status === 'success' || p === 'done' || p === 'word-completed') return 4;
    if (p === 'auditing' || p === 'layout-checking' || p === 'table-cleaning' || p === 'word-adjusting' || p === 'export-repair') return 3;
    if (p === 'word-converting' || p === 'business-filling' || p === 'saving') return 2;
    if (p === 'generating' || p === 'sections-completed') return 1;
    return 0;
  }, [contentStats?.phase, task?.status]);
  const bannerSteps = [
    { label: '编排正文', idx: 0 },
    { label: `撰写各节 (${completedCount}/${leaves.length})`, idx: 1 },
    { label: '施工图件与排版', idx: 2 },
    { label: '一致性审计', idx: 3 },
    { label: '完成', idx: 4 },
  ];

  const handleConfirmPageTrim = async (payload: { targetPages: number; targetWords: number; requirement: string }) => {
    if (!onSubmitPageBudgetTrim) return;
    setSubmittingPageTrim(true);
    try {
      await onSubmitPageBudgetTrim(payload);
      setPageTrimOpen(false);
    } finally {
      setSubmittingPageTrim(false);
    }
  };

  return (
    <div className="plan-step-body content-generation-page">
      {/* 中断任务恢复：服务重启/报错导致中断时，可从中断处续跑 */}
      <ResumeBanner
        refreshKey={taskInFlight ? 0 : 1}
        onResumed={() => {
          // 恢复任务的消息流走的是独立的 SSE 通道，
          // 页面需要重新加载一次才能接上新任务的进度事件
          window.setTimeout(() => window.location.reload(), 800);
        }}
      />

      {/* 不可忽视的全局进度横幅（running / pausing / paused / error / interrupted） */}
      {showGlobalProgressBanner && (
        <section
          className={`mb-gen-progress-banner is-${task?.status || 'running'}`}
          role="status"
          aria-live="polite"
          aria-label="正文生成全局进度"
        >
          <div className="mb-gen-banner-top">
            <div className="mb-gen-banner-title">
              <span className={`mb-gen-status-dot is-${task?.status || 'running'}`} aria-hidden="true" />
              <strong>
                {taskFailed
                  ? `${phaseLabel}出现异常`
                  : paused
                    ? `正文编写已暂停 · ${phaseLabel}`
                    : pausing
                      ? '正在安全暂停正文任务...'
                      : `AI 正在编写技术标 · ${phaseLabel}`}
              </strong>
              <span className="mb-pill is-indigo">{Math.max(0, Math.min(100, Math.round(displayProgress || webTaskProgress || 0)))}%</span>
            </div>
            <div className="mb-gen-banner-metrics">
              <span>已完成 <strong>{completedCount}/{leaves.length}</strong> 节</span>
              <span>累计 <strong>{formatWanWords(currentWords || totalWords)}</strong> 万字 · 预计 <strong>约 {currentEstimatedPages} 页</strong></span>
              <span>已运行 <strong>{bannerElapsedText}</strong></span>
              <button
                type="button"
                className={running ? 'secondary-action' : 'primary-action'}
                onClick={handleGenerationButtonClick}
                disabled={generationSubmitting || sectionSubmitting || pausing}
              >
                {running ? '暂停任务' : paused ? '继续编写' : '重试任务'}
              </button>
            </div>
          </div>

          <div className="mb-gen-phase-axis" aria-label="生成阶段进度轴">
            {bannerSteps.map((step) => {
              const stateCls = step.idx < bannerPhaseStageIndex
                ? 'is-done'
                : step.idx === bannerPhaseStageIndex
                  ? (taskFailed ? 'is-error' : 'is-active')
                  : 'is-pending';
              return (
                <div key={step.label} className={`mb-gen-phase-node ${stateCls}`}>
                  <span className="mb-gen-phase-dot" />
                  <span>{step.label}</span>
                </div>
              );
            })}
          </div>

          <ProgressBar
            value={Math.max(0, Math.min(100, Math.round(displayProgress || webTaskProgress || 0)))}
            active={running}
            tone={taskFailed ? 'primary' : progressTone}
            label={`正文生成全局进度 ${Math.round(displayProgress || webTaskProgress || 0)}%`}
          />

          <p className="mb-gen-banner-log">
            {taskFailed ? taskErrorMessage : (latestTaskLog || progressDescription)}
          </p>
        </section>
      )}

      <section className="content-generation-command-bar">
        <div>
          <span className="section-kicker">阶段 {stepNumber} · 正文编写、按页控篇与施工图件</span>
          <strong>技术标正文编写工作台</strong>
          {!isWebRuntime && <p>对标记为“AI生成”的叶子小节生成正文；存在商务模版时同步填写模版字段，其他模式保留为待处理。</p>}
        </div>
        <div className="content-generation-stats" aria-label="正文生成统计">
          <span className="mb-page-budget-stat">
            当前约 <strong>{currentEstimatedPages}</strong> 页（<strong>{formatWanWords(currentWords || totalWords)}</strong> 万字）
          </span>
          <span><strong>{completedCount}/{leaves.length}</strong> 个 AI 小节</span>
          {typeof contentStats?.word_conversion_completed === 'number' && <span><strong>{contentStats.word_conversion_completed}</strong> 本次 Word 已转换</span>}
          <span title={`模板填写 ${modeCounts['template-fill']}，规则和页码 ${modeCounts['rule-page']}，人工填写 ${modeCounts['manual-fill']}，其他模式 ${modeCounts.other}`}><strong>{pendingCount}</strong> 待处理</span>
          {bidTemplateExists && (
            <span className={`content-business-fill-status${businessFill?.status === 'error' ? ' is-error' : ''}`} title={businessFillTitle}>
              商务模版 <strong>{businessFillLabel}</strong>
            </span>
          )}
          {hasOriginalPlan && (
            <span title="按原方案导入的图片引用统计，回填时同时核对本地资源；原图不受新增配图数量设置影响。">
              原方案图片 <strong>{originalRestoration && typeof originalRestoration.total_images === 'number'
                ? `${originalRestoration.restored_images}/${originalRestoration.total_images}` : '待统计'}</strong>
            </span>
          )}
          {hasOriginalPlan && (
            <span title={originalRestoration
              ? `已回填 ${originalRestoration.restored_words.toLocaleString()} / 原文共 ${originalRestoration.total_words.toLocaleString()} 字。已还原原文字数 ÷ 原方案总字数，使用相同可读字数口径，不计新增目录标题和结构标记，不代表后续扩写的内容保留率。${originalRestoration.rate === null ? '没有可统计内容。' : ''}`
              : '原方案还原完成后统计。'}>
              原方案还原率 <strong>{originalRestoration
                ? originalRestoration.rate === null ? '—' : `${originalRestoration.rate.toFixed(1)}%`
                : '待统计'}</strong>
            </span>
          )}
        </div>
        <div className="content-generation-actions">
          {onSubmitPageBudgetTrim && (
            <button
              type="button"
              className="secondary-action"
              onClick={() => setPageTrimOpen(true)}
              disabled={taskInFlight || adjustmentInFlight || currentWords <= 0}
              title={currentWords > 0 ? '按目标页数（如 100 页 → 42 页）按评分权重批量精简或扩写' : '生成正文后即可按目标页数一键调整篇幅'}
            >
              按页数调整篇幅
            </button>
          )}
          {bidTemplateExists && (
            <button
              type="button"
              className="secondary-action"
              onClick={() => setBusinessReviewMode(awaitingBusinessReview ? 'confirm' : 'edit')}
              disabled={!businessReviewEditable || adjustmentInFlight}
              title={businessReviewEditable ? undefined : '商务模版字段值填写完成或等待确认时可编辑'}
            >
              编辑提取结果
            </button>
          )}
          {(developerMode || (isWebRuntime && documentAdjustmentEnabled)) && (
            <button
              type="button"
              className="danger-action"
              onClick={() => setResetDialogOpen(true)}
              disabled={resetPending || adjustmentInFlight}
            >
              {resetPending ? '正在重置...' : '重置正文阶段'}
            </button>
          )}
          {isWebRuntime && documentAdjustmentEnabled ? null : developerStageGate ? (
            <>
              <button
                type="button"
                className="secondary-action"
                onClick={() => void restartContentGeneration()}
                disabled={Boolean(developerStageActionPending)}
              >
                {developerStageActionPending === 'restart' ? '正在重新执行...' : '从正文编排重新执行'}
              </button>
              <button
                type="button"
                className="primary-action"
                onClick={() => void resumeGeneration()}
                disabled={Boolean(developerStageActionPending)}
              >
                {developerStageActionPending === 'continue' ? '正在继续...' : '继续下一阶段'}
              </button>
            </>
          ) : (
            <button type="button" className={isWebRuntime && wordReady ? 'secondary-action' : 'primary-action'} onClick={handleGenerationButtonClick} disabled={generationSubmitting || sectionSubmitting || adjustmentInFlight || pausing || saving || (isWebRuntime && exporting) || (!leaves.length && !bidTemplateExists)}>
              {generationButtonLabel}
            </button>
          )}
          {onProceedToDelivery && (
            <button
              type="button"
              className={wordReady ? 'primary-action mb-stage-cta' : 'secondary-action'}
              onClick={onProceedToDelivery}
            >
              质检校对与交付{auditIssueCount > 0 ? ` (${auditIssueCount})` : ' →'}
            </button>
          )}
          {isWebRuntime && !exportDisabled && !exporting && !onProceedToDelivery && (
            <button type="button" className={wordReady ? 'primary-action' : 'secondary-action'} onClick={onExportWord}>
              {wordReady ? '导出 Word' : '导出当前草稿'}
            </button>
          )}
        </div>
        {isWebRuntime && (webStatusLabel || auditIssueCount > 0) && (
          <div className="content-generation-status">
            <div className="content-generation-status-text" role="status">
              {webStatusLabel && <span className={taskFailed ? 'is-error' : wordReady ? 'is-ready' : undefined}>{webStatusLabel}</span>}
              {showContentCount && <span>正文已完成 {completedCount}/{leaves.length} 节</span>}
              {taskInFlight && !exporting && webTaskProgress > 0 && <span>任务进度 {webTaskProgress}%</span>}
              {webStatusDescription && <p>{webStatusDescription}</p>}
            </div>
            {auditIssueCount > 0 && !onProceedToDelivery && (
              <button type="button" className="secondary-action" onClick={() => setAuditReviewOpen(true)}>
                查看审计问题（{auditIssueCount}）
              </button>
            )}
            {taskInFlight && !exporting && (
              <ProgressBar value={webTaskProgress} label={webTaskProgress ? `正文任务进度 ${webTaskProgress}%` : '正文任务正在处理'} active />
            )}
          </div>
        )}
      </section>

      <section
        className="content-generation-workspace content-generation-workspace--technical"
        ref={workspaceRef}
        style={{
          '--content-outline-width': `${visibleOutlineWidth}px`,
          '--content-outline-splitter-width': `${OUTLINE_SPLITTER_WIDTH}px`,
        } as CSSProperties}
      >
        <aside className="content-outline-panel" id="technical-content-outline">
          <div className="analysis-result-head">
            <strong>标书目录</strong>
            <span>{leaves.length} 个小节</span>
          </div>
          <div className={`content-outline-stats${statsCollapsed ? ' is-collapsed' : ''}`}>
            <button type="button" onClick={() => setStatsCollapsed((prev) => !prev)} aria-expanded={!statsCollapsed}>
              <span>{businessPanel?.label ?? displayProgressLabel}</span>
              <strong>{businessPanel?.count ?? displayProgressCount}</strong>
              <em>{statsCollapsed ? '展开' : '折叠'}</em>
            </button>
            {!statsCollapsed && (
              <div className="content-outline-stats-body">
                <ProgressBar
                  value={businessPanel?.progress ?? displayProgress}
                  tone={businessPanel?.tone ?? progressTone}
                  active={progressActive || (businessOnly && taskInFlight)}
                  label={`${businessPanel?.label ?? progressPhaseLabel}进度 ${businessPanel?.progress ?? displayProgress}%`}
                />
                <p>{businessPanel?.description ?? progressDescription}</p>
                {isWebRuntime && documentAdjustmentEnabled && <p>已启用整本 AI 调整。需要重新生成正文时，可重置正文阶段。</p>}
                {documentAdjusting && <>
                  <ProgressBar value={documentAdjustmentTask.progress} active label="投标文件 AI 调整进度" />
                  <p role="status">{documentAdjustmentTask.message}</p>
                </>}
                {(documentAdjustmentTask?.status === 'error' || documentAdjustmentTask?.status === 'interrupted') && <>
                  <p role="alert">{documentAdjustmentTask.error || documentAdjustmentTask.message}</p>
                  <button type="button" className="secondary-action" disabled={sectionAdjustmentBlocked} onClick={onResumeDocumentAdjustment}>继续调整</button>
                </>}
                {documentAdjustmentTask?.status === 'success' && (
                  <p role="status">{documentAdjustmentTask.stats?.adjustment?.summary || '投标文件 AI 调整完成'}</p>
                )}
                {documentAdjustmentTask?.stats?.adjustment?.asset_id && (
                  <button type="button" className="secondary-action" onClick={onDownloadAdjustedWord}>下载修复后的 Word</button>
                )}
                {onPreviewAdjustedWord && (
                  <button type="button" className="secondary-action" onClick={onPreviewAdjustedWord}>预览修复后的排版</button>
                )}
                {businessPanel?.rulePage && <p>{businessPanel.rulePage}</p>}
                {contentStats?.layout_summary && !layoutChecking && <p>{contentStats.layout_summary}</p>}
                {contentStats?.consistency_status === 'completed' && !contentCorrecting && <p>{contentStats.consistency_summary}</p>}
                {!isWebRuntime && Boolean(contentStats?.consistency_remaining_issues?.length) && (
                  <details>
                    <summary>待人工复核的一致性问题</summary>
                    <ul>{contentStats?.consistency_remaining_issues?.map((issue, index) => <li key={index}>{issue}</li>)}</ul>
                  </details>
                )}
                {contentStats?.word_repair?.status === 'completed' && !contentStats.word_repair.inRange && (
                  <p>字数校正后共 {contentStats.word_repair.currentWords} 字，仍未达到设定范围。</p>
                )}
                {failedCount > 0 && <small>失败 {failedCount} 个小节</small>}
              </div>
            )}
          </div>
          <div className="content-outline-list">
            {renderTree(outlineData.outline)}
          </div>
        </aside>

        <div
          className="content-outline-resize-handle"
          role="separator"
          tabIndex={0}
          aria-label="标书目录宽度"
          aria-controls="technical-content-outline"
          aria-orientation="vertical"
          aria-valuemin={minOutlineWidth}
          aria-valuemax={maxOutlineWidth}
          aria-valuenow={visibleOutlineWidth}
          onPointerDown={(event) => {
            if (event.button !== 0) return;
            // 捕获指针，移出窄拖柄也能继续拖动；松开或取消时由浏览器释放。
            event.preventDefault();
            event.currentTarget.focus({ preventScroll: true });
            outlineDragStart.current = { x: event.clientX, width: visibleOutlineWidth };
            event.currentTarget.setPointerCapture(event.pointerId);
          }}
          onPointerMove={(event) => {
            // 以按下时的宽度和实际位移调整，拖柄不会跳动。
            if (event.currentTarget.hasPointerCapture(event.pointerId)) {
              const { x, width } = outlineDragStart.current;
              setOutlineWidth(clampOutlineWidth(width + event.clientX - x));
            }
          }}
          onKeyDown={(event) => {
            // 分隔线获得焦点后，左右键调整目录宽度。
            const delta = event.key === 'ArrowLeft' ? -16 : event.key === 'ArrowRight' ? 16 : 0;
            if (delta) {
              event.preventDefault();
              setOutlineWidth(clampOutlineWidth(visibleOutlineWidth + delta));
            }
          }}
        />

        <article className="content-reader-panel">
          <div className="content-reader-head">
            <div>
              <span className="section-kicker">正文内容</span>
              <strong>{selectedItem ? `${selectedItem.number} ${selectedItem.title}` : '选择小节'}</strong>
              <p>{selectedItem?.description || '选择左侧目录项查看生成正文。'}</p>
            </div>
            <div className="content-reader-actions">
              {retryableSection && (
                <button
                  type="button"
                  className="secondary-action"
                  disabled={adjustmentDisabled}
                  onClick={() => {
                    setRequirementItem(retryableSection);
                    setRegenerateRequirement('');
                  }}
                >重试小节</button>
              )}
              {selectedItem && Boolean(selectedWebBody.trim()) && (
                <button
                  type="button"
                  className="secondary-action"
                  disabled={adjustmentDisabled}
                  title={adjustmentDisabled && !selectedSectionAdjusting ? '请先结束当前任务' : undefined}
                  onClick={() => setAdjustmentItem(selectedItem)}
                >{selectedSectionAdjusting ? 'AI 调整中…' : 'AI 调整小节'}</button>
              )}
              {selectedIsRuleChapter && (
                <button
                  type="button"
                  className="secondary-action"
                  disabled={rulePageRecompileDisabled}
                  title={rulePageRecompileDisabled ? '正文任务未结束或正在编制时不能重新编制' : '按当前目录重新编制全部规则和页码小节'}
                  onClick={() => void recompileRulePage()}
                >重新编制</button>
              )}
              <span className={`content-status-badge is-${selectedIsWord || selectedIsBusinessWord ? 'pending' : selectedStatus}`}>{selectedIsWord || selectedIsBusinessWord ? 'Word 只读预览' : statusLabels[selectedStatus]}</span>
            </div>
          </div>

          {selectedItem && selectedIsWord ? (
            <ContentWordPreview key={selectedItem.id} sectionId={selectedItem.id} requestVersion={wordRequestVersion} contentContext={wordContentContext} />
          ) : selectedItem && selectedIsBusinessWord ? (
            <ContentWordPreview key={`business-${selectedItem.id}`} source="business" sectionId={selectedItem.id} requestVersion={wordRequestVersion} contentContext={businessWordContext} />
          ) : selectedItem && selectedIsRuleChapter ? (
            <div className="markdown-empty-state content-generation-empty">
              <strong>{rulePage?.status === 'error' ? `编制失败：${rulePage.error || '未知错误'}` : `规则和页码${rulePageLabel}`}</strong>
              <p>{rulePageInFlight
                ? '正在按招标文件逐项编制表格，完成后在这里预览。'
                : '生成正文时会同时编制规则表。也可点击“重新编制”单独运行。导出 Word 时按实际排版填写页码。'}</p>
            </div>
          ) : selectedItem && selectedIsLeaf ? (
            <div className="markdown-empty-state content-generation-empty">
              <strong>{getLeafContentStatus(selectedItem, sections) === 'error'
                ? sections[selectedItem.id]?.error || '正文生成失败'
                : selectedItem.content_mode === 'ai-generate' ? '正文待生成'
                  : selectedItem.content_mode === 'directory-generate' ? '导出时生成目录' : '该小节等待后续处理'}</strong>
              <p>{selectedItem.content_mode && selectedItem.content_mode !== 'ai-generate'
                ? `${pendingModeDescriptions[selectedItem.content_mode]}${selectedItem.content_mode === 'other' && selectedItem.content_mode_note ? ` ${selectedItem.content_mode_note}` : ''}`
                : taskInFlight ? '如果该小节正在生成，模型返回内容后会实时显示在这里。' : paused ? '任务已暂停，可点击继续。' : '点击生成正文后，后台会按 AI 生成小节生成内容。'}</p>
            </div>
          ) : (
            <div className="markdown-empty-state content-generation-empty">
              <strong>当前是目录分组</strong>
              <p>该目录下包含 {selectedItem?.children ? collectLeafItems(selectedItem.children).length : 0} 个小节，请选择叶子小节查看具体正文。</p>
            </div>
          )}
        </article>
      </section>
      {isWebRuntime && auditIssueCount > 0 && (
        <AppDialog
          open={auditReviewOpen}
          onOpenChange={setAuditReviewOpen}
          title="一致性审计待复核"
          description={contentStats?.consistency_summary}
          cardClassName="content-audit-review"
          actions={<button type="button" className="secondary-action" onClick={() => setAuditReviewOpen(false)}>关闭</button>}
        >
          <ul className="content-audit-issues">
            {auditIssueDetails?.length ? auditIssueDetails.map((issue, index) => (
              <li key={index}>
                <div className="content-audit-issue-title">
                  <strong>{issue.subject || issue.type}</strong>
                  {auditSeverityLabels[issue.severity] && (
                    <span className={`content-audit-risk is-${issue.severity}`}>{auditSeverityLabels[issue.severity]}</span>
                  )}
                </div>
                <p>{issue.description}</p>
                {issue.suggestion && <p className="content-audit-suggestion">{issue.suggestion}</p>}
                {issue.evidence?.map((evidence, evidenceIndex) => {
                  const linked = findItemPath(outlineData.outline, evidence.sectionId)?.at(-1);
                  const title = [linked?.number, linked?.title || evidence.sectionTitle].filter(Boolean).join(' ') || '原文证据';
                  return (
                    <div className="content-audit-evidence" key={evidenceIndex}>
                      <strong>{title}</strong>
                      {linked && <button type="button" className="text-button" aria-label={`查看小节 ${title}`} onClick={() => {
                        selectOutlineItem(linked);
                        setAuditReviewOpen(false);
                      }}>查看小节</button>}
                      {evidence.quote && <blockquote>{evidence.quote}</blockquote>}
                    </div>
                  );
                })}
              </li>
            )) : auditIssueDescriptions?.map((issue, index) => <li key={index}>{issue}</li>)}
          </ul>
        </AppDialog>
      )}

      <AppDialog
        open={adjustmentItem !== null}
        onOpenChange={open => { if (!open && !submittingAdjustment) setAdjustmentItem(null); }}
        title="AI 调整小节"
        description={adjustmentItem ? `${adjustmentItem.number} ${adjustmentItem.title}` : undefined}
        cardClassName="content-regenerate-card"
        preventClose={submittingAdjustment}
        actions={(
          <>
            <button type="button" className="secondary-action" disabled={submittingAdjustment} onClick={() => setAdjustmentItem(null)}>取消</button>
            <button type="button" className="primary-action" disabled={!adjustmentRequirement.trim() || adjustmentDisabled} onClick={() => void startSectionAdjustment()}>
              {submittingAdjustment ? '提交中…' : '开始调整'}
            </button>
          </>
        )}
      >
        {selectedAdjustmentError && <p role="status">{selectedAdjustmentError}</p>}
        <textarea
          aria-label="调整要求"
          placeholder="例如，保留现有表格和配图，补充验收环节的责任人与交付材料。"
          value={adjustmentRequirement}
          disabled={submittingAdjustment}
          onChange={event => {
            if (adjustmentItem) setAdjustmentDrafts(drafts => ({ ...drafts, [adjustmentItem.id]: event.target.value }));
          }}
        />
      </AppDialog>

      <AppDialog
        open={Boolean(concurrencyWarning)}
        onOpenChange={(open) => { if (!open) setConcurrencyWarning(''); }}
        title="生成速度提醒"
        description={concurrencyWarning}
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => setConcurrencyWarning('')}>取消</button>
            <button type="button" className="primary-action" disabled={generationSubmitting} onClick={() => void startGeneration(true)}>继续生成</button>
          </>
        )}
      />

      <AppDialog
        open={Boolean(aiImageUnavailableTarget)}
        onOpenChange={(open) => { if (!open) setAiImageUnavailableTarget(null); }}
        title="AI 生图不可用"
        description="您启用了AI生图，但检测结果显示不可用。继续生成将关闭本项目的AI生图，改用其他已开启的图片类型，是否继续"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => setAiImageUnavailableTarget(null)}>取消</button>
            <button
              type="button"
              className="primary-action"
              disabled={generationSubmitting || sectionSubmitting}
              onClick={() => {
                const target = aiImageUnavailableTarget;
                setAiImageUnavailableTarget(null);
                void (target === 'section' ? startSectionRegeneration(true) : startGeneration(true, true));
              }}
            >
              继续
            </button>
          </>
        )}
      />

      <AppDialog
        open={templateRequiredDialogOpen}
        onOpenChange={setTemplateRequiredDialogOpen}
        kicker="正文生成"
        title="未选择有效的正文模板"
        description="正文生成前，请先在 STEP 02「生成设置 → 导出模板」中选择有效的模板。"
        actions={(
          <button
            type="button"
            className="primary-action"
            onClick={() => {
              setTemplateRequiredDialogOpen(false);
              onOpenGenerationSettingsAppearance();
            }}
          >
            确定
          </button>
        )}
      />

      <BusinessFillReviewDialog
        open={businessReviewOpen}
        mode={businessReviewMode || 'confirm'}
        review={businessReview}
        autoAnswerAt={businessFill?.auto_answer_at}
        saving={businessReviewSaving}
        onDismiss={() => setBusinessReviewMode(null)}
        onInteraction={businessReviewMode === 'confirm' ? suppressBusinessReviewAutoConfirmation : undefined}
        onConfirm={(submission) => { void (businessReviewMode === 'edit' ? saveBusinessReviewEdit(submission) : confirmBusinessReview(submission)); }}
      />

      <Dialog.Root
        open={resetDialogOpen}
        onOpenChange={(open) => {
          if (!resetPending) setResetDialogOpen(open);
        }}
      >
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className="content-regenerate-card">
            <div className="content-regenerate-card-head">
              <Dialog.Title>重置正文阶段？</Dialog.Title>
              <Dialog.Description>
                将停止当前正文任务，并清空已生成正文、生成进度、正文编排缓存；已填写的商务模版恢复为待填写。目录、全局事实及 Step 02 生成设置会保留。
              </Dialog.Description>
            </div>
            <div className="content-regenerate-actions">
              <Dialog.Close className="secondary-action" type="button" disabled={resetPending}>取消</Dialog.Close>
              <button type="button" className="danger-action" onClick={() => void resetContentGeneration()} disabled={resetPending}>
                {resetPending ? '正在重置...' : '确认重置'}
              </button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      <Dialog.Root
        open={Boolean(requirementItem)}
        onOpenChange={(open) => {
          if (!open && (!isWebRuntime || !sectionSubmitting)) {
            setRequirementItem(null);
            setRegenerateRequirement('');
          }
        }}
      >
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className="content-regenerate-card">
            <div className="content-regenerate-card-head">
              <span className="section-kicker">{isWebRuntime && !replacesBody ? '重试小节' : '重新生成'}</span>
              <Dialog.Title>{requirementItem?.number} {requirementItem?.title}</Dialog.Title>
              <Dialog.Description>{isWebRuntime && replacesBody
                ? '重新生成成功后将覆盖当前小节的正文。可填写本次生成要求。'
                : isWebRuntime ? '可填写本次重试的要求。系统只生成当前小节正文。'
                : '输入本次重新生成的具体要求，AI 会只覆盖当前小节正文。'}</Dialog.Description>
            </div>
            <textarea
              aria-label="生成要求"
              value={regenerateRequirement}
              onChange={(event) => setRegenerateRequirement(event.target.value)}
              placeholder="例如：强化实施步骤，减少背景描述，突出设备配置与运维响应。"
            />
            <div className="content-regenerate-actions">
              <Dialog.Close className="secondary-action" type="button" disabled={isWebRuntime && sectionSubmitting}>取消</Dialog.Close>
              <button type="button" className="primary-action" onClick={() => void startSectionRegeneration()} disabled={taskBlocksGeneration || (isWebRuntime && !webRegenerationAllowed)}>{isWebRuntime && !replacesBody ? '开始重试' : '开始重新生成'}</button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
      <PageBudgetTrimDialog
        open={pageTrimOpen}
        onOpenChange={setPageTrimOpen}
        outline={outlineData?.outline || []}
        sectionWords={contentGenerationRuntime?.section_words || {}}
        currentTotalWords={currentWords || totalWords}
        scoringPoints={scoringPoints}
        submitting={submittingPageTrim}
        onConfirmTrim={handleConfirmPageTrim}
      />
    </div>
  );
}

export default ContentEditPage;

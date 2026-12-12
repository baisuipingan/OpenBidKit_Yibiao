import { loadWorkspaceRuntime } from '../../../shared/bridge/web';
import * as Dialog from '@radix-ui/react-dialog';
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { trackConfigUsage } from '../../../shared/analytics/analytics';
import { bidAnalysisTasks, getRequiredBidAnalysisTasks, isMissingBidAnalysisResult } from '../services/bidAnalysisWorkflow';
import { formatJsonValue, jsonFieldLabels, tryParseJsonObject } from '../services/bidAnalysisResultFormat';
import { ScoringReviewDialog } from '../components/ScoringReviewDialog';
import { AppInput, AppTextarea, MarkdownFullscreenViewer, MarkdownRenderer, ProgressBar, useToast } from '../../../shared/ui';
import BidSectionSelectorDialog from '../components/BidSectionSelectorDialog';
import type { BackgroundTaskState, BidAnalysisMode, BidAnalysisTasks, BidAnalysisTaskState, BidSectionChoice, BidSectionExtractionStatus, BidSectionMode, DetectedBidSection, ScoringPointItem, TechnicalPlanState, TechnicalScoringReview } from '../types';
import type { OutlineMode } from '../../../shared/types';

interface BidAnalysisPageProps {
  stepNumber: string;
  hasTenderFile: boolean;
  mode: BidAnalysisMode;
  /** 生成类型决定技术评分要求、商务评分要求是否必选。 */
  outlineMode: OutlineMode;
  selectedTaskIds: string[];
  bidSectionMode: BidSectionMode;
  bidSectionAutoEnabled: boolean;
  bidSectionAutoMode: BidSectionMode | null;
  bidSections: DetectedBidSection[];
  bidSectionExtractionTask?: BackgroundTaskState;
  bidSectionExtractionStatus: BidSectionExtractionStatus;
  bidSectionExtractionError?: string;
  selectedSectionTitle?: string;
  tasks: BidAnalysisTasks;
  task?: BackgroundTaskState;
  progress: number;
  scoringPoints?: ScoringPointItem[] | null;
  technicalScoring?: TechnicalScoringReview | null;
  scoringRevision?: string;
  focusTaskRequest?: { taskId: string } | null;
  onProgressChange: (progress: number) => void;
  onConfigSaved: (state: TechnicalPlanState) => void;
  onScoringDirtyChange?: (dirty: boolean) => void;
  needsScope?: boolean;
  nextAction?: ReactNode;
  renderReview?: (scoring: ReactNode) => ReactNode;
}

const modeOptions: Array<{ id: 'key' | 'full'; title: string; badge: string }> = [
  {
    id: 'key',
    title: '只解析关键项',
    badge: '默认',
  },
  {
    id: 'full',
    title: '完整解析',
    badge: '更多 Token',
  },
];

const allBidAnalysisTaskIds = bidAnalysisTasks.map((task) => task.id);

function AnalysisTiming({ task }: { task?: BackgroundTaskState }) {
  const [now, setNow] = useState(Date.now);
  const active = task?.status === 'running' || task?.status === 'pausing';
  const started = Date.parse(task?.started_at || '');
  const ended = Date.parse(task?.completed_at || task?.finished_at || '');
  const lastUpdate = Date.parse(task?.updated_at || task?.started_at || '');

  useEffect(() => {
    if (!active || !Number.isFinite(started)) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active, started]);

  if (!Number.isFinite(started)) return null;
  const elapsed = Math.max(0, Math.floor(((active ? now : ended) - started) / 1000));
  const minutes = Math.floor(elapsed / 60).toString().padStart(2, '0');
  const seconds = (elapsed % 60).toString().padStart(2, '0');
  const startTime = new Date(started).toLocaleTimeString('zh-CN', { hour12: false });

  return (
    <div className="mb-analysis-timing">
      <span>开始于 {startTime}{Number.isFinite(elapsed) && ` · ${active ? '已用时' : '总耗时'} ${minutes}:${seconds}`}</span>
      {active && now - lastUpdate >= 90000 && <span>已有 90 秒以上无新进度</span>}
    </div>
  );
}

// 必选项随生成类型变化，由组件按 outlineMode 计算后传入。
function normalizeSelectedTaskIds(taskIds: string[], requiredTaskIds: string[]) {
  const requestedIds = new Set([...requiredTaskIds, ...taskIds]);
  return allBidAnalysisTaskIds.filter((taskId) => requestedIds.has(taskId));
}

function getSelectedTaskIdsForMode(mode: BidAnalysisMode, taskIds: string[], requiredTaskIds: string[]) {
  if (mode === 'full') {
    return allBidAnalysisTaskIds;
  }
  if (mode === 'custom') {
    return normalizeSelectedTaskIds(taskIds, requiredTaskIds);
  }
  return requiredTaskIds;
}

function getModeForSelection(taskIds: string[], requiredTaskIds: string[]): BidAnalysisMode {
  const selectedIds = normalizeSelectedTaskIds(taskIds, requiredTaskIds);
  if (selectedIds.length === allBidAnalysisTaskIds.length) {
    return 'full';
  }
  if (selectedIds.some((taskId) => !requiredTaskIds.includes(taskId))) {
    return 'custom';
  }
  return 'key';
}

function getModeLabel(mode: BidAnalysisMode) {
  if (mode === 'full') return '完整解析';
  if (mode === 'custom') return '自定义解析';
  return '只解析关键项';
}

const scoringTaskIds = ['businessScoring'];
const emptyScoringPoints: ScoringPointItem[] = [];

// 评分要求在当前生成类型下必选时归入关键项，否则归入评审要求。
function buildTaskGroups(requiredTaskIds: string[]) {
  const keyScoringIds = scoringTaskIds.filter((taskId) => requiredTaskIds.includes(taskId));
  const otherScoringIds = scoringTaskIds.filter((taskId) => !requiredTaskIds.includes(taskId));
  return [
    { title: '关键项', ids: ['projectOverview', ...keyScoringIds, 'projectInfo', 'partAInfo', 'deliveryAndServiceRequirements', 'responseFileRequirements'] },
    { title: '采购项', ids: ['procurementList'] },
    { title: '投标流程', ids: ['keyInfo', 'marginInfo', 'openBid'] },
    { title: '评审要求', ids: ['qualificationReview', 'complianceCheck', 'evaluationBid', ...otherScoringIds] },
    { title: '主体与合同', ids: ['agentInfo', 'discardedBids', 'signingProcess', 'terminationCondition'] },
  ];
}

const statusLabel: Record<string, string> = {
  idle: '待解析',
  pending: '待解析',
  running: '解析中',
  success: '已完成',
  error: '失败',
};

function JsonResultTable({ content }: { content: string }) {
  const data = tryParseJsonObject(content);

  if (!data) {
    return (
      <MarkdownFullscreenViewer className="markdown-viewer bid-analysis-output" title="JSON 内容全屏预览">
        <MarkdownRenderer>
          {`\`\`\`json\n${content}\n\`\`\``}
        </MarkdownRenderer>
      </MarkdownFullscreenViewer>
    );
  }

  return (
    <div className="bid-analysis-json-table-wrap">
      <table className="bid-analysis-json-table">
        <tbody>
          {Object.entries(data).map(([key, value]) => (
            <tr key={key}>
              <th>{jsonFieldLabels[key] || key}</th>
              <td>{formatJsonValue(value)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function BidAnalysisPage({
  stepNumber: _stepNumber,
  hasTenderFile,
  mode,
  outlineMode,
  selectedTaskIds,
  bidSectionMode,
  bidSectionAutoEnabled,
  bidSectionAutoMode,
  bidSections,
  bidSectionExtractionTask,
  bidSectionExtractionStatus,
  bidSectionExtractionError,
  selectedSectionTitle,
  tasks,
  task,
  progress,
  scoringPoints: persistedScoringPoints,
  technicalScoring,
  scoringRevision,
  focusTaskRequest,
  onProgressChange,
  onConfigSaved,
  onScoringDirtyChange,
  needsScope,
  nextAction,
  renderReview,
}: BidAnalysisPageProps) {
  const requiredTasks = useMemo(() => [
    ...getRequiredBidAnalysisTasks(outlineMode),
    ...bidAnalysisTasks.filter(({ id }) => id === 'discardedBids'),
  ], [outlineMode]);
  const requiredTaskIds = useMemo(() => requiredTasks.map((item) => item.id), [requiredTasks]);
  const taskGroups = useMemo(() => buildTaskGroups(requiredTaskIds), [requiredTaskIds]);
  const [running, setRunning] = useState(false);
  const [fullRerunTaskId, setFullRerunTaskId] = useState<string | null>(null);
  const [selectedTaskId, setSelectedTaskId] = useState('businessScoring');
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [draftSelectedTaskIds, setDraftSelectedTaskIds] = useState<string[]>(() => getSelectedTaskIdsForMode(mode, selectedTaskIds, requiredTaskIds));
  const savedBidSectionChoice = bidSectionAutoEnabled ? 'auto' : bidSectionMode;
  const [draftBidSectionMode, setDraftBidSectionMode] = useState<BidSectionChoice>(savedBidSectionChoice);
  const [sectionSelectorOpen, setSectionSelectorOpen] = useState(false);
  const [selectingSection, setSelectingSection] = useState(false);
  const [scoringReviewOpen, setScoringReviewOpen] = useState(false);
  const [scoringExpansion, setScoringExpansion] = useState<boolean>();
  const [savingScoringPoints, setSavingScoringPoints] = useState(false);
  const [newPointTitle, setNewPointTitle] = useState('');
  const [newPointWeight, setNewPointWeight] = useState('');
  const [newPointReq, setNewPointReq] = useState('');
  const { showToast } = useToast();
  const parsedTechScoringPoints = technicalScoring?.points ?? emptyScoringPoints;
  const baseScoringPoints = persistedScoringPoints ?? parsedTechScoringPoints;
  const [editedScoringPoints, setDraftScoringPoints] = useState<ScoringPointItem[] | null>(null);
  const draftScoringPoints = editedScoringPoints ?? baseScoringPoints;
  const scoringPointsDirty = editedScoringPoints !== null;
  const scoringExpanded = scoringExpansion ?? (draftScoringPoints.length > 0 || !!technicalScoring);

  useEffect(() => onScoringDirtyChange?.(scoringPointsDirty), [onScoringDirtyChange, scoringPointsDirty]);

  const totalScoringWeight = draftScoringPoints.reduce((sum, item) => sum + (item.weight ?? 0), 0);
  const declaredTotal = technicalScoring?.declaredTotal;
  const hasUnweightedPoints = draftScoringPoints.some(point => point.weight == null);
  const invalidScoringTotal = declaredTotal !== undefined && (totalScoringWeight - declaredTotal > 1e-7
    || (!hasUnweightedPoints && Math.abs(totalScoringWeight - declaredTotal) > 1e-7));

  const updateScoringPoint = (id: string, patch: Partial<ScoringPointItem>) => {
    setDraftScoringPoints(points => (points ?? baseScoringPoints).map(point => point.id === id ? { ...point, ...patch } : point));
  };

  const persistScoringPoints = async () => {
    if (draftScoringPoints.some(point => !point.title.trim() || (point.weight != null && (!Number.isFinite(point.weight) || point.weight <= 0)))) {
      showToast('请填写评分项名称和有效分值，原文未单列时可留空', 'info');
      return;
    }
    setSavingScoringPoints(true);
    try {
      const saved = await window.milobid.technicalPlan.saveBidAnalysisConfig({ scoringPoints: draftScoringPoints, scoringRevision });
      if (saved) onConfigSaved(saved);
      setDraftScoringPoints(null);
      showToast('技术评分点已保存', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存评分点权重失败', 'error');
    } finally {
      setSavingScoringPoints(false);
    }
  };

  const handleAddScoringPoint = () => {
    const title = newPointTitle.trim();
    const weight = newPointWeight.trim() ? Number(newPointWeight) : null;
    if (!title) {
      showToast('请输入评分大项名称', 'info');
      return;
    }
    if (weight !== null && (!Number.isFinite(weight) || weight <= 0)) {
      showToast('请输入有效分值，原文未单列时可留空', 'info');
      return;
    }
    const next: ScoringPointItem[] = [
      ...draftScoringPoints,
      {
        id: `manual_sp_${Date.now()}`,
        title,
        weight,
        requirement: newPointReq.trim(),
        source: 'manual',
      },
    ];
    setDraftScoringPoints(next);
    setNewPointTitle('');
    setNewPointWeight('');
    setNewPointReq('');
  };
  const effectiveSelectedTaskIds = useMemo(() => getSelectedTaskIdsForMode(mode, selectedTaskIds, requiredTaskIds), [mode, selectedTaskIds, requiredTaskIds]);
  const selectedTasks = useMemo(() => {
    const selectedIdSet = new Set(effectiveSelectedTaskIds);
    return bidAnalysisTasks.filter((task) => selectedIdSet.has(task.id));
  }, [effectiveSelectedTaskIds]);
  const visibleSelectedTaskId = selectedTasks.some((task) => task.id === selectedTaskId)
    ? selectedTaskId
    : selectedTasks[0]?.id || 'projectOverview';
  const activeTask = selectedTasks.find((task) => task.id === visibleSelectedTaskId) || selectedTasks[0];
  const activeTaskState = activeTask ? tasks[activeTask.id] : undefined;
  const activeTaskStatus = activeTaskState?.status || 'idle';
  const activeTaskContent = activeTaskState?.content || '';
  const activeTaskMissingResult = isMissingBidAnalysisResult(activeTask, activeTaskContent);
  const firstMissingSelectedTask = selectedTasks.find((selectedTask) => (
    isMissingBidAnalysisResult(selectedTask, tasks[selectedTask.id]?.content)
  ));
  const failedTaskCount = selectedTasks.filter((task) => tasks[task.id]?.status === 'error').length;
  const doneCount = selectedTasks.filter((task) => {
    const status = tasks[task.id]?.status;
    return status === 'success' || status === 'error';
  }).length;
  const sectionTaskRunning = bidSectionExtractionTask?.status === 'running' || bidSectionExtractionTask?.status === 'pausing';
  const fullRerunLocked = fullRerunTaskId !== null && fullRerunTaskId !== task?.task_id;
  const taskRunning = running || fullRerunLocked || sectionTaskRunning || task?.status === 'running' || task?.status === 'pausing';
  const autoSectionReady = !bidSectionAutoEnabled || bidSectionAutoMode === bidSectionMode;
  // 自动判定尚未进入清单提取时，失败原因保存在识别任务里。
  const sectionError = !autoSectionReady && bidSectionExtractionTask?.status === 'error'
    ? bidSectionExtractionTask.error
    : autoSectionReady && bidSectionMode === 'multiple' && bidSectionExtractionStatus === 'error' && !sectionTaskRunning
      ? bidSectionExtractionError
      : undefined;
  const requiredDone = requiredTasks.every((task) => tasks[task.id]?.status === 'success' && String(tasks[task.id]?.content || '').trim());
  const analysisComplete = !taskRunning && task?.status !== 'error' && requiredDone && !firstMissingSelectedTask
    && selectedTasks.every(({ id }) => tasks[id]?.status === 'success' && tasks[id]?.content?.trim());
  const itemProgress = selectedTasks.length > 0 ? Math.round((doneCount / selectedTasks.length) * 100) : 0;
  const effectiveProgress = analysisComplete ? 100 : Math.min(95, taskRunning ? Math.max(progress, itemProgress) : progress);
  const liveTaskMessage = taskRunning ? String(task?.message || '').trim() : '';
  const isPromptCacheOptimizing = !liveTaskMessage
    && taskRunning
    && selectedTasks.length > 1
    && selectedTasks.some((task) => task.id === 'projectOverview')
    && tasks.projectOverview?.status === 'running'
    && doneCount === 0;
  const progressMessage = !taskRunning && task?.status === 'error' && task.error
    ? task.error
    : liveTaskMessage
    ? liveTaskMessage
    : isPromptCacheOptimizing
      ? '正在优化提示词缓存'
      : requiredDone && taskRunning
        ? '关键项已解析完成，等待当前解析任务结束后进入下一步。'
        : firstMissingSelectedTask
          ? `${firstMissingSelectedTask.label}未提取到有效内容，请重新解析该项。`
          : needsScope ? '请先确认投标范围。' : analysisComplete ? '招标文件解析任务已结束，可以进入下一步。' : '等待所选解析项完成';
  const bidSectionConfigLabel = bidSectionMode === 'multiple'
    ? selectedSectionTitle ? `多标段 · ${selectedSectionTitle}` : '多标段 · 待选择'
    : '单标段';
  const scopeLabel = bidSectionAutoEnabled
    ? autoSectionReady ? `自动识别 · ${bidSectionConfigLabel}` : '自动识别标段'
    : bidSectionConfigLabel;
  const configLabel = `${scopeLabel} · ${getModeLabel(mode)}`;

  const syncProgressForSelection = (nextTaskIds: string[]) => {
    const selectedIdSet = new Set(normalizeSelectedTaskIds(nextTaskIds, requiredTaskIds));
    const nextTasks = bidAnalysisTasks.filter((task) => selectedIdSet.has(task.id));
    const nextDoneCount = nextTasks.filter((task) => {
      const status = tasks[task.id]?.status;
      return status === 'success' || status === 'error';
    }).length;
    onProgressChange(Math.round((nextDoneCount / nextTasks.length) * 100));
  };

  useEffect(() => {
    if (focusTaskRequest && selectedTasks.some((selectedTask) => selectedTask.id === focusTaskRequest.taskId)) {
      setSelectedTaskId(focusTaskRequest.taskId);
    }
  }, [focusTaskRequest, selectedTasks]);

  useEffect(() => {
    if (fullRerunTaskId === task?.task_id) setFullRerunTaskId(null);
  }, [fullRerunTaskId, task?.task_id]);

  useEffect(() => {
    setDraftBidSectionMode(savedBidSectionChoice);
  }, [savedBidSectionChoice]);

  useEffect(() => {
    if (autoSectionReady && bidSectionMode === 'multiple' && bidSectionExtractionStatus === 'success' && bidSections.length >= 2 && !selectedSectionTitle && !sectionTaskRunning) {
      setSectionSelectorOpen(true);
    }
  }, [autoSectionReady, bidSectionMode, bidSectionExtractionStatus, bidSections.length, selectedSectionTitle, sectionTaskRunning]);

  useEffect(() => {
    if (!settingsOpen) {
      return;
    }

    setDraftSelectedTaskIds(effectiveSelectedTaskIds);
    setDraftBidSectionMode(savedBidSectionChoice);
  }, [savedBidSectionChoice, effectiveSelectedTaskIds, settingsOpen]);

  const openSettingsDialog = () => {
    if (taskRunning) {
      showToast('招标文件解析任务正在运行，请等待任务结束后再调整配置', 'info');
      return;
    }
    setDraftSelectedTaskIds(effectiveSelectedTaskIds);
    setDraftBidSectionMode(savedBidSectionChoice);
    setSettingsOpen(true);
  };

  // 保存解析项和范围偏好；自动模式不替换已经生效的范围。
  const saveConfig = async (nextTaskIds = draftSelectedTaskIds, closeDialog = true, sectionChoice = draftBidSectionMode) => {
    const normalizedTaskIds = normalizeSelectedTaskIds(nextTaskIds, requiredTaskIds);
    const nextMode = getModeForSelection(normalizedTaskIds, requiredTaskIds);
    const saved = await window.milobid.technicalPlan.saveBidAnalysisConfig({
      mode: nextMode,
      selectedTaskIds: normalizedTaskIds,
      bidSectionAutoEnabled: sectionChoice === 'auto',
      ...(sectionChoice === 'auto' ? {} : { bidSectionMode: sectionChoice }),
    });
    if (saved) onConfigSaved(saved);
    syncProgressForSelection(normalizedTaskIds);
    if (closeDialog) {
      setSettingsOpen(false);
      showToast('招标文件解析配置已保存', 'success');
    }
    return { mode: nextMode, selectedTaskIds: normalizedTaskIds };
  };

  // 只提交一次解析请求，是否等待选段及何时续接由 Main 决定。
  const startAnalysis = async (taskIds?: string[], nextTaskIds = draftSelectedTaskIds, sectionChoice = draftBidSectionMode) => {
    if (!hasTenderFile) {
      showToast('请先上传招标文件', 'info');
      return;
    }
    try {
      setRunning(true);
      if (!scoringPointsDirty) setScoringExpansion(undefined);
      const configState = await saveConfig(nextTaskIds, false, sectionChoice);
      const config = await loadWorkspaceRuntime();
      const forceRerun = !taskIds?.length && configState.selectedTaskIds.every((id) => tasks[id]?.status === 'success');
      const result = await window.milobid?.tasks.startBidAnalysis({
        mode: configState.mode,
        selected_task_ids: configState.selectedTaskIds,
        task_ids: taskIds,
        force_rerun: forceRerun,
      });
      if (!result) throw new Error('解析接口未就绪');
      setSettingsOpen(false);
      if (result.phase === 'waiting-selection') {
        setSectionSelectorOpen(true);
      } else if (result.phase === 'preparing') {
        showToast('标段识别任务已在后台启动', 'success');
      } else {
        if (forceRerun) setFullRerunTaskId(result.taskId);
        const retryTask = taskIds?.length === 1 ? bidAnalysisTasks.find((item) => item.id === taskIds[0]) : undefined;
        showToast(retryTask ? `${retryTask.label}重新解析任务已在后台启动` : '招标文件解析任务已在后台启动', 'success');
      }
      trackConfigUsage({ bid_analysis_mode: configState.mode }, config);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动解析任务失败', 'error');
    } finally {
      setRunning(false);
    }
  };

  const retryActiveTask = () => {
    if (!activeTask || (activeTaskStatus !== 'error' && !activeTaskMissingResult)) {
      showToast('当前解析项没有失败，无需单独重试', 'info');
      return;
    }

    void startAnalysis([activeTask.id], effectiveSelectedTaskIds, savedBidSectionChoice);
  };

  // 单独识别清单，不续接招标解析。
  const startSectionExtractionOnly = async () => {
    if (!hasTenderFile) {
      showToast('请先上传招标文件', 'info');
      return;
    }
    try {
      await saveConfig(draftSelectedTaskIds, false);
      setSettingsOpen(false);
      await window.milobid?.tasks.startBidSectionExtraction({});
      showToast('多标段识别任务已在后台启动', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动多标段识别失败', 'error');
    }
  };

  const handleSectionSelect = async (sectionId: string) => {
    const selectedSection = bidSections.find((section) => section.id === sectionId);
    if (!selectedSection) {
      showToast('未找到选择的投标范围', 'error');
      return;
    }
    try {
      setSelectingSection(true);
      const result = await window.milobid?.technicalPlan.selectBidSection(selectedSection);
      if (!result?.success) {
        showToast(result?.message || '投标范围选择失败', 'error');
        return;
      }
      onConfigSaved(await window.milobid.technicalPlan.loadState());
      setSectionSelectorOpen(false);
      showToast(result.message || '已选择投标范围', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '投标范围选择失败', 'error');
    } finally {
      setSelectingSection(false);
    }
  };

  // 显式取消才丢弃后台待续接请求；切换步骤不会调用此处。
  const handleSectionCancel = async () => {
    try {
      await window.milobid?.tasks.cancelPendingBidAnalysis();
      setSectionSelectorOpen(false);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '取消待解析请求失败', 'error');
    }
  };

  const toggleDraftTask = (taskId: string) => {
    if (requiredTaskIds.includes(taskId) || taskRunning) {
      return;
    }

    setDraftSelectedTaskIds((prev) => {
      const selectedSet = new Set(normalizeSelectedTaskIds(prev, requiredTaskIds));
      if (selectedSet.has(taskId)) {
        selectedSet.delete(taskId);
      } else {
        selectedSet.add(taskId);
      }
      return allBidAnalysisTaskIds.filter((id) => selectedSet.has(id));
    });
  };

  const selectPreset = (preset: 'key' | 'full') => {
    setDraftSelectedTaskIds(preset === 'full' ? allBidAnalysisTaskIds : requiredTaskIds);
  };

  const openSectionSelectorFromConfig = async () => {
    try {
      await saveConfig(draftSelectedTaskIds, false);
      setSettingsOpen(false);
      setSectionSelectorOpen(true);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '打开标段选择失败', 'error');
    }
  };

  const copyActiveResult = async () => {
    if (!activeTaskContent) {
      showToast('当前没有可复制的解析结果', 'info');
      return;
    }

    await navigator.clipboard.writeText(activeTaskContent);
    showToast('解析结果已复制', 'success');
  };

  const renderConfigTask = (definition: typeof bidAnalysisTasks[number]) => {
    const selected = normalizeSelectedTaskIds(draftSelectedTaskIds, requiredTaskIds).includes(definition.id);
    const required = requiredTaskIds.includes(definition.id);

    return (
      <label className={`bid-analysis-config-item${selected ? ' is-selected' : ''}${required ? ' is-required' : ''}`} key={definition.id}>
        <input
          type="checkbox"
          checked={selected}
          disabled={required || taskRunning}
          onChange={() => toggleDraftTask(definition.id)}
        />
        <span>
          <strong>{definition.label}</strong>
        </span>
        {required && <em>必选</em>}
      </label>
    );
  };

  const draftMode = getModeForSelection(draftSelectedTaskIds, requiredTaskIds);
  const draftSelectedCount = normalizeSelectedTaskIds(draftSelectedTaskIds, requiredTaskIds).length;
  const hasExtractedBidSections = bidSectionExtractionStatus === 'success' && bidSections.length >= 2;
  const bidSectionActionLabel = sectionTaskRunning
    ? '识别中...'
    : hasExtractedBidSections
      ? selectedSectionTitle ? '更换' : '选择标段'
      : bidSectionExtractionStatus === 'error' ? '重新识别标段' : '识别标段';
  const canSelectSection = autoSectionReady && bidSectionMode === 'multiple' && hasExtractedBidSections;
  const visibleNextAction = !taskRunning && (needsScope ? (
    <button
      type="button"
      className="primary-action mb-stage-cta"
      onClick={canSelectSection ? () => setSectionSelectorOpen(true) : openSettingsDialog}
    >
      {canSelectSection ? '选择投标标段' : '设置投标范围'}
    </button>
  ) : nextAction);

  const showWorkspace = taskRunning || Boolean(focusTaskRequest) || effectiveProgress > 0 || task?.status === 'error'
    || selectedTasks.some(({ id }) => {
      const result = tasks[id];
      return Boolean(result?.content?.trim() || (result && result.status !== 'idle'));
    });
  const showProgress = taskRunning || Boolean(sectionError) || (showWorkspace && !analysisComplete);

  return (
    <div className="plan-step-body bid-analysis-page">
      <section className="bid-analysis-summary" aria-label="核对招标要求">
        <header className="bid-analysis-command-bar">
          <div>
            <strong>核对招标要求</strong>
            <p>对照原文确认本标段适用的评分、风险、格式和工程参数。</p>
          </div>
          <div className="bid-analysis-command-actions">
            {!renderReview && <button
              type="button"
              className="text-button"
              onClick={() => setScoringExpansion(!scoringExpanded)}
              aria-expanded={scoringExpanded}
            >
              {scoringExpanded ? '收起评分表' : draftScoringPoints.length ? '展开评分表' : '手动补充评分点'}
            </button>}
            <button
              type="button"
              className="text-button"
              onClick={openSettingsDialog}
              disabled={taskRunning}
              title={configLabel}
            >
              解析设置
            </button>
            <button
              type="button"
              className={visibleNextAction || (requiredDone && failedTaskCount === 0) ? 'secondary-action' : 'primary-action'}
              onClick={() => void startAnalysis(undefined, effectiveSelectedTaskIds, savedBidSectionChoice)}
              disabled={taskRunning || !hasTenderFile}
            >
              {sectionTaskRunning ? '识别标段中…' : taskRunning ? 'AI 解析中…' : failedTaskCount > 0 ? `重试失败项 (${failedTaskCount})` : effectiveProgress > 0 ? '重新解析' : '开始 AI 解析'}
            </button>
            {visibleNextAction}
          </div>
        </header>

        {showProgress && (
          <section className={`mb-analysis-live-bar${taskRunning ? ' is-running' : ''}${sectionError || task?.status === 'error' ? ' is-error' : ''}`}>
            <div className="mb-analysis-live-head" aria-live="polite">
              <strong>{sectionError && needsScope ? '标段识别失败，请在「设置投标范围」中核对标段模式或重新识别。'
                : sectionError ? `标段识别异常：${sectionError}` : progressMessage}</strong>
              <span>{doneCount} / {selectedTasks.length} 项 · {effectiveProgress}%</span>
            </div>
            <ProgressBar value={effectiveProgress} active={taskRunning} label={`招标解析进度 ${effectiveProgress}%`} />
            <AnalysisTiming task={sectionTaskRunning || (sectionError && !taskRunning) ? bidSectionExtractionTask : task} />
          </section>
        )}

        {(renderReview ?? ((node: ReactNode) => node))((scoringExpanded || renderReview) && (
          <section className="mb-scoring-matrix-card" aria-label="技术评分点权重表">
            <div className="mb-scoring-matrix-head">
              <strong>
                技术评分点权重表
                {draftScoringPoints.length > 0 && (
                  <span className="mb-pill is-accent" style={{ marginLeft: 8 }}>
                    {draftScoringPoints.length} 项 · 已列 {Number(totalScoringWeight.toFixed(8))} 分
                    {declaredTotal !== undefined && ` / 技术总分 ${declaredTotal} 分`}
                  </span>
                )}
              </strong>
              <div className="mb-scoring-matrix-actions">
                {parsedTechScoringPoints.length > 0 && (
                  <button
                    type="button"
                    className="secondary-action"
                    disabled={taskRunning || savingScoringPoints}
                    onClick={() => setScoringReviewOpen(true)}
                  >
                    按评标标准重抽
                  </button>
                )}
                {scoringPointsDirty && (
                  <button
                    type="button"
                    className="primary-action"
                    disabled={taskRunning || savingScoringPoints}
                    onClick={() => void persistScoringPoints()}
                  >
                    {savingScoringPoints ? '保存中…' : '保存评分点'}
                  </button>
                )}
              </div>
            </div>

            {technicalScoring?.warning && <p className="mb-scoring-warning" role="status">{technicalScoring.warning}</p>}
            {invalidScoringTotal && !technicalScoring?.warning && (
              <p className="mb-scoring-warning" role="status">当前评分表与原文技术总分不一致，请核对重抽结果或按原文修正。</p>
            )}
            {draftScoringPoints.length === 0 && <p>暂无技术评分点，可对照评标办法补录。</p>}
            {draftScoringPoints.length > 0 && (
              <div className="mb-scoring-table-wrap">
                <table className="mb-scoring-table">
                  <thead>
                    <tr>
                      <th style={{ width: '24%' }}>评分大项</th>
                      <th style={{ width: '13%' }}>分值权重</th>
                      <th style={{ width: '20%' }}>权重占比</th>
                      <th>核心得分要求</th>
                      <th style={{ width: '64px' }}>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {draftScoringPoints.map((item) => {
                      const denominator = declaredTotal ?? (hasUnweightedPoints ? 0 : totalScoringWeight);
                      const ratio = !invalidScoringTotal && denominator > 0 && item.weight != null
                        ? Math.round((item.weight / denominator) * 1000) / 10 : null;
                      return (
                        <tr key={item.id}>
                          <td>
                            <AppInput
                              className="mb-scoring-cell-input is-title"
                              aria-label="评分项名称"
                              value={item.title}
                              onChange={event => updateScoringPoint(item.id, { title: event.target.value })}
                            />
                            {item.reference && <small className="mb-scoring-reference">{item.reference}</small>}
                          </td>
                          <td>
                            <div className="mb-scoring-weight-input">
                              <AppInput
                                type="number"
                                min={0}
                                step="any"
                                aria-label={`${item.title}的分值`}
                                value={item.weight ?? ''}
                                title={item.weight == null ? '未单列分值' : undefined}
                                onChange={event => updateScoringPoint(item.id, {
                                  weight: event.target.value ? Number(event.target.value) : null,
                                })}
                              />
                              <span>分</span>
                            </div>
                            {item.weight == null && <small className="mb-scoring-reference">未单列分值</small>}
                          </td>
                          <td>
                            {ratio === null ? '—' : (
                              <div className="mb-weight-bar-cell">
                                <div className="mb-weight-bar-track">
                                  <span style={{ width: `${ratio}%` }} />
                                </div>
                                <em>{ratio}%</em>
                              </div>
                            )}
                          </td>
                          <td>
                            <AppTextarea
                              className="mb-scoring-cell-input"
                              aria-label={`${item.title}的评分细则`}
                              value={item.requirement}
                              rows={2}
                              onChange={event => updateScoringPoint(item.id, { requirement: event.target.value })}
                            />
                          </td>
                          <td>
                            <button
                              type="button"
                              className="mb-inline-btn is-danger"
                              onClick={() => {
                                setDraftScoringPoints(draftScoringPoints.filter(point => point.id !== item.id));
                              }}
                            >
                              删除
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}

            {technicalScoring?.rules && (
              <details className="mb-scoring-rules">
                <summary>技术扣分与归零规则</summary>
                <MarkdownRenderer allowRawHtml={false}>{technicalScoring.rules}</MarkdownRenderer>
              </details>
            )}
            <div className="mb-scoring-add-row">
              <AppInput
                type="text"
                aria-label="评分大项"
                placeholder="评分大项，如关键工序施工方案"
                value={newPointTitle}
                onChange={(e) => setNewPointTitle(e.target.value)}
              />
              <div className="mb-scoring-weight-input is-add">
                <AppInput
                  type="number"
                  aria-label="分值"
                  min={0}
                  step="any"
                  value={newPointWeight}
                  onChange={(e) => setNewPointWeight(e.target.value)}
                />
                <span>分</span>
              </div>
              <AppInput
                type="text"
                aria-label="核心得分要点（选填）"
                className="is-req"
                placeholder="核心得分要点（选填）"
                value={newPointReq}
                onChange={(e) => setNewPointReq(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') handleAddScoringPoint();
                }}
              />
              <button type="button" className="secondary-action" onClick={handleAddScoringPoint}>
                添加评分点
              </button>
            </div>
          </section>
        ))}
      </section>

      {showWorkspace && (
        <details className="mb-analysis-details" open={!renderReview || Boolean(focusTaskRequest)}>
          <summary>查看全部解析结果 · {doneCount}/{selectedTasks.length} 项</summary>
        <section className="bid-analysis-workspace">
          <aside className="bid-analysis-task-pane" aria-label="解析任务列表">
            <div className="analysis-result-head bid-analysis-task-head">
              <strong>解析结果</strong>
              <span>{doneCount}/{selectedTasks.length} 项</span>
            </div>
            <div className="bid-analysis-task-list">
              {taskGroups.map((group) => {
                const groupTasks = selectedTasks.filter((task) => group.ids.includes(task.id));
                if (!groupTasks.length) {
                  return null;
                }

                return (
                  <div className="bid-analysis-task-group" key={group.title}>
                    <span>{group.title}</span>
                    {groupTasks.map((task) => {
                      const status = tasks[task.id]?.status || 'idle';
                      const content = tasks[task.id]?.content || '';
                      const missingResult = isMissingBidAnalysisResult(task, content);

                      return (
                        <button
                          type="button"
                          className={`bid-analysis-task-item is-${missingResult ? 'error' : status}${visibleSelectedTaskId === task.id ? ' is-active' : ''}`}
                          key={task.id}
                          onClick={() => setSelectedTaskId(task.id)}
                        >
                          <strong>{task.label}</strong>
                          <small>{content ? `${content.length} 字` : task.description}</small>
                          <em>{missingResult ? '未提取到' : (statusLabel[status] || '待解析')}</em>
                        </button>
                      );
                    })}
                  </div>
                );
              })}
            </div>
          </aside>

          <article className="bid-analysis-reader">
            <div className="bid-analysis-reader-head">
              <div>
                <strong>{activeTask?.label || '解析结果'}</strong>
                <p>{activeTask?.description || '选择左侧任务查看解析结果。'}</p>
              </div>
              <div className="bid-analysis-reader-actions">
                <span className={`bid-analysis-status is-${activeTaskMissingResult ? 'error' : activeTaskStatus}`}>{activeTaskMissingResult ? '未提取到' : (statusLabel[activeTaskStatus] || '待解析')}</span>
                {(activeTaskStatus === 'error' || activeTaskMissingResult) && (
                  <button type="button" className="secondary-action" onClick={retryActiveTask} disabled={taskRunning || !hasTenderFile}>重新解析此项</button>
                )}
                <button type="button" className="secondary-action" onClick={copyActiveResult} disabled={!activeTaskContent}>复制</button>
              </div>
            </div>

            {activeTaskContent ? (
              activeTask?.output === 'json' ? (
                <JsonResultTable content={activeTaskContent} />
              ) : (
                <MarkdownFullscreenViewer className="markdown-viewer bid-analysis-output" title={`${activeTask?.label || '解析结果'}全屏预览`}>
                  <MarkdownRenderer allowRawHtml={false}>
                    {activeTaskContent}
                  </MarkdownRenderer>
                </MarkdownFullscreenViewer>
              )
            ) : (
              <div className="markdown-empty-state bid-analysis-empty">
                <strong>{activeTaskStatus === 'error' ? activeTaskState?.error || '解析失败' : activeTaskMissingResult ? '未提取到有效内容' : '等待解析结果'}</strong>
              </div>
            )}
          </article>
        </section>
        </details>
      )}

      <Dialog.Root open={settingsOpen} onOpenChange={setSettingsOpen}>
        <Dialog.Portal>
          <Dialog.Overlay className="content-regenerate-modal" />
          <Dialog.Content className="bid-analysis-config-card">
            <Dialog.Title className="sr-only">招标文件解析配置</Dialog.Title>
            <Dialog.Description className="sr-only">选择本次招标文件需要解析的项目。</Dialog.Description>

            <header className="bid-analysis-config-head">
              <div>
                <span className="section-kicker">解析配置</span>
                <strong>招标文件解析配置</strong>
              </div>
            </header>

            <div className="bid-analysis-config-body">
              <section className="bid-analysis-config-section is-compact">
                <div className="bid-analysis-config-section-head">
                  <strong>投标范围</strong>
                  <span>{draftBidSectionMode === 'auto' ? '自动识别标段' : draftBidSectionMode === 'multiple' ? '多标段' : '默认单标段'}</span>
                </div>
                <div className="bid-analysis-config-presets" role="group" aria-label="投标范围模式">
                  <button
                    type="button"
                    className={`bid-analysis-config-preset${draftBidSectionMode === 'single' ? ' is-active' : ''}`}
                    onClick={() => setDraftBidSectionMode('single')}
                    disabled={taskRunning}
                  >
                    <span>单标段</span>
                    <small>默认</small>
                  </button>
                  <button
                    type="button"
                    className={`bid-analysis-config-preset${draftBidSectionMode === 'multiple' ? ' is-active' : ''}`}
                    onClick={() => setDraftBidSectionMode('multiple')}
                    disabled={taskRunning}
                  >
                    <span>多标段</span>
                    <small>AI 识别</small>
                  </button>
                  <button
                    type="button"
                    className={`bid-analysis-config-preset${draftBidSectionMode === 'auto' ? ' is-active' : ''}`}
                    onClick={() => setDraftBidSectionMode('auto')}
                    disabled={taskRunning}
                  >
                    <span>自动识别标段</span>
                  </button>
                </div>
                {(draftBidSectionMode === 'multiple' || (draftBidSectionMode === 'auto' && bidSectionAutoMode === 'multiple' && bidSectionMode === 'multiple')) && (
                  <div className="bid-analysis-section-action">
                    {selectedSectionTitle && (
                      <>
                        <span className="bid-analysis-section-label">当前选择的标段</span>
                        <span className="bid-analysis-section-chip">{selectedSectionTitle}</span>
                      </>
                    )}
                    <button
                      type="button"
                      className="secondary-action bid-analysis-section-change"
                      onClick={() => {
                        if (hasExtractedBidSections) {
                          void openSectionSelectorFromConfig();
                          return;
                        }
                        void startSectionExtractionOnly();
                      }}
                      disabled={!hasTenderFile || taskRunning}
                    >
                      {bidSectionActionLabel}
                    </button>
                  </div>
                )}
              </section>

              <section className="bid-analysis-config-section is-compact">
                <div className="bid-analysis-config-section-head">
                  <strong>解析范围</strong>
                  <span>{getModeLabel(draftMode)}</span>
                </div>
                <div className="bid-analysis-config-presets" role="group" aria-label="快速选择解析项">
                  {modeOptions.map((option) => (
                    <button
                      type="button"
                      className={`bid-analysis-config-preset${draftMode === option.id ? ' is-active' : ''}`}
                      key={option.id}
                      onClick={() => selectPreset(option.id)}
                      disabled={taskRunning}
                    >
                      <span>{option.title}</span>
                      <small>{option.badge}</small>
                    </button>
                  ))}
                </div>
              </section>

              <section className="bid-analysis-config-section">
                <div className="bid-analysis-config-section-head">
                  <strong>关键项</strong>
                  <span>{requiredTaskIds.length} 项必选</span>
                </div>
                <div className="bid-analysis-config-grid">
                  {bidAnalysisTasks.filter((definition) => requiredTaskIds.includes(definition.id)).map(renderConfigTask)}
                </div>
              </section>

              <section className="bid-analysis-config-section">
                <div className="bid-analysis-config-section-head">
                  <strong>其他项</strong>
                  <span>当前共选择 {draftSelectedCount} 项</span>
                </div>
                <div className="bid-analysis-config-grid">
                  {bidAnalysisTasks.filter((definition) => !requiredTaskIds.includes(definition.id)).map(renderConfigTask)}
                </div>
              </section>
            </div>

            <div className="content-regenerate-actions bid-analysis-config-actions">
              <Dialog.Close className="secondary-action" type="button">取消</Dialog.Close>
              <button
                type="button"
                className="secondary-action"
                onClick={() => {
                  void saveConfig().catch((error) => showToast(error instanceof Error ? error.message : '保存解析配置失败', 'error'));
                }}
                disabled={taskRunning}
              >
                保存配置
              </button>
              <button
                type="button"
                className="primary-action"
                onClick={() => { void startAnalysis(undefined, draftSelectedTaskIds); }}
                disabled={taskRunning || !hasTenderFile}
              >
                开始解析
              </button>
            </div>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>

      {technicalScoring && (
        <ScoringReviewDialog
          open={scoringReviewOpen}
          onOpenChange={setScoringReviewOpen}
          current={draftScoringPoints}
          review={technicalScoring}
          disabled={taskRunning || savingScoringPoints || parsedTechScoringPoints.length === 0}
          onApply={points => {
            setDraftScoringPoints(points);
            setScoringReviewOpen(false);
          }}
        />
      )}

      <BidSectionSelectorDialog
        open={sectionSelectorOpen}
        sections={bidSections}
        onSelect={handleSectionSelect}
        onCancel={handleSectionCancel}
        busy={selectingSection}
      />
    </div>
  );
}

export default BidAnalysisPage;

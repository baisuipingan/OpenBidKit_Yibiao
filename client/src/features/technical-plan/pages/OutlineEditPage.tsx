import { loadWorkspaceRuntime } from '../../../shared/bridge/web';
import { useEffect, useMemo, useRef, useState } from 'react';
import type { CSSProperties, DragEvent } from 'react';
import { trackConfigUsage } from '../../../shared/analytics/analytics';
import { AppDialog, AppSelect, MarkdownEditor, ProgressBar, useToast } from '../../../shared/ui';
import type { BackgroundTaskState, BidFormatMode, OutlineSelectionItem, SaveOutlineRequest, SaveOutlineSelectionRequest, ScoringPointItem } from '../types';
import { OUTLINE_CONTENT_MODE_LABELS, OUTLINE_RULE_BASIS_LABELS } from '../../../shared/types';
import type { TechnicalPlanOutlineData as OutlineData, OutlineExpansionMode, TechnicalPlanOutlineItem as OutlineItem, OutlineMode, OutlineWordControlOptions } from '../../../shared/types';
import type { ExportFormatConfig } from '../../../shared/types/exportFormat';
import { DEFAULT_EXPORT_FORMAT } from '../../../shared/types/exportFormat';
import { formatOutlineTitle, numberTechnicalPlanOutline } from '../../../shared/utils/outlineNumbering';
import OutlineSelectionDialog from '../components/OutlineSelectionDialog';
import OutlineLayoutPreviewPane from '../components/OutlineLayoutPreviewPane';
import {
  computeScoringCoverage,
  countChapterLeafStats,
  DEFAULT_SECTION_WORDS,
  formatWanWords,
} from '../services/milobidV2Helpers';

const EMPTY_SCORING_POINTS: ScoringPointItem[] = [];

interface OutlineEditPageProps {
  stepNumber: string;
  hasOriginalPlan: boolean;
  projectOverview: string;
  scoringPoints?: ScoringPointItem[];
  bidFormatMode?: BidFormatMode;
  bidAnalysisReady: boolean;
  technicalScoreMissing: boolean;
  outlineMode: OutlineMode;
  outlineModeRequiresRegeneration: boolean;
  outlineExpansionMode: OutlineExpansionMode;
  outlineWordControlOptions: OutlineWordControlOptions;
  referenceKnowledgeDocumentIds: string[];
  outlineData: OutlineData | null;
  task?: BackgroundTaskState;
  outlineAdjustmentTask?: BackgroundTaskState;
  contentTaskStatus?: BackgroundTaskState['status'];
  aiAdjustmentRunning?: boolean;
  documentAdjustmentEnabled?: boolean;
  templateExtractionTask?: BackgroundTaskState;
  /** 正文页单独“重新编制”规则和页码的任务；运行时锁定目录，避免清掉正在编制的结果。 */
  rulePageCompileTask?: BackgroundTaskState;
  onOutlineSaved: (request: SaveOutlineRequest) => Promise<void>;
  onOutlineSelectionSaved: (request: SaveOutlineSelectionRequest) => Promise<void>;
  onConfirmAndStartContent?: () => void;
  onAiRefineChapter?: (chapter: OutlineItem, range: '3-5' | '6-10') => Promise<void> | void;
  onAiSupplementScoringPoint?: (point: ScoringPointItem) => Promise<void> | void;
  onSaveScoringPoints?: (points: ScoringPointItem[]) => Promise<void> | void;
  onSortGuardChange?: (guard: OutlineSortGuard | null) => void;
}

interface OutlineSortGuard {
  hasUnsavedSort: () => boolean;
  saveSort: () => Promise<void>;
  discardSort: () => void;
}

interface OutlineLocation {
  parentId: string | null;
  level: number;
  index: number;
}

interface DropTargetState {
  itemId: string;
  position: 'before' | 'after';
  valid: boolean;
}

const outlineExpansionModeLabels: Record<OutlineExpansionMode, string> = {
  'original-only': '仅使用原方案目录',
  'ai-complement': 'AI基于原方案补充',
};
const outlineModeLabels: Record<OutlineMode, string> = {
  'response-file': '完整投标文件',
  'standalone-technical': '技术文件独立成册',
  'standalone-business': '商务标独立成册',
};

function collectOutlineIds(items: OutlineItem[], ids = new Set<string>()) {
  items.forEach((item) => {
    ids.add(item.id);
    if (item.children?.length) {
      collectOutlineIds(item.children, ids);
    }
  });
  return ids;
}

function collectRootIds(items: OutlineItem[]) {
  return new Set(items.map((item) => item.id));
}

function formatDuration(milliseconds: number) {
  const totalSeconds = Math.max(0, Math.floor(milliseconds / 1000));
  const minutes = Math.floor(totalSeconds / 60).toString().padStart(2, '0');
  const seconds = (totalSeconds % 60).toString().padStart(2, '0');
  return `${minutes}:${seconds}`;
}

// 叶子的处理模式标签；规则和页码另标应答依据。
function contentModeLabel(item: OutlineItem) {
  const label = item.content_mode ? OUTLINE_CONTENT_MODE_LABELS[item.content_mode] : '';
  return item.content_mode === 'rule-page' && item.rule_basis ? `${label}·${OUTLINE_RULE_BASIS_LABELS[item.rule_basis]}` : label;
}

// 父节点不保存处理模式，叶子保留已经明确选择的处理模式。
function normalizeOutlineContentModes(items: OutlineItem[]): OutlineItem[] {
  return items.map((item) => {
    if (item.children?.length) {
      const branch = { ...item };
      delete branch.content_mode;
      delete branch.content_mode_note;
      delete branch.rule_basis;
      return { ...branch, children: normalizeOutlineContentModes(item.children) };
    }
    const leaf = { ...item };
    delete leaf.children;
    const contentMode = item.content_mode;
    return {
      ...leaf,
      content_mode: contentMode,
      ...(contentMode === 'other' && item.content_mode_note?.trim()
        ? { content_mode_note: item.content_mode_note.trim() }
        : { content_mode_note: undefined }),
      ...(contentMode === 'rule-page' ? {} : { rule_basis: undefined }),
    };
  });
}

function assertLeafContentModes(items: OutlineItem[]) {
  items.forEach((item) => {
    if (item.children?.length) {
      assertLeafContentModes(item.children);
    } else if (!item.content_mode) {
      throw new Error(`目录“${item.title}”缺少内容处理模式，请重新生成目录`);
    }
  });
}

function findOutlineLocation(items: OutlineItem[], itemId: string, parentId: string | null = null, level = 0): OutlineLocation | null {
  for (let index = 0; index < items.length; index += 1) {
    const item = items[index];
    if (item.id === itemId) {
      return { parentId, level, index };
    }
    if (item.children?.length) {
      const child = findOutlineLocation(item.children, itemId, item.id, level + 1);
      if (child) return child;
    }
  }
  return null;
}

function reorderSiblingItems(items: OutlineItem[], draggedId: string, targetId: string, position: 'before' | 'after') {
  const draggedIndex = items.findIndex((item) => item.id === draggedId);
  const targetIndex = items.findIndex((item) => item.id === targetId);
  if (draggedIndex < 0 || targetIndex < 0 || draggedIndex === targetIndex) {
    return items;
  }

  const next = [...items];
  const [dragged] = next.splice(draggedIndex, 1);
  const adjustedTargetIndex = next.findIndex((item) => item.id === targetId);
  const insertIndex = position === 'before' ? adjustedTargetIndex : adjustedTargetIndex + 1;
  next.splice(insertIndex, 0, dragged);
  return next;
}

function reorderOutlineSiblings(items: OutlineItem[], parentId: string | null, draggedId: string, targetId: string, position: 'before' | 'after'): OutlineItem[] {
  if (parentId === null) {
    return reorderSiblingItems(items, draggedId, targetId, position);
  }

  return items.map((item) => {
    if (item.id === parentId) {
      return {
        ...item,
        children: reorderSiblingItems(item.children || [], draggedId, targetId, position),
      };
    }
    return item.children?.length
      ? { ...item, children: reorderOutlineSiblings(item.children, parentId, draggedId, targetId, position) }
      : item;
  });
}

function updateOutlineItem(items: OutlineItem[], itemId: string, updater: (item: OutlineItem) => OutlineItem): OutlineItem[] {
  return items.map((item) => {
    if (item.id === itemId) {
      return updater(item);
    }

    return {
      ...item,
      children: item.children ? updateOutlineItem(item.children, itemId, updater) : undefined,
    };
  });
}

function deleteOutlineItem(items: OutlineItem[], itemId: string): OutlineItem[] {
  return items.flatMap((item) => {
    if (item.id === itemId) {
      return [];
    }

    const children = item.children ? deleteOutlineItem(item.children, itemId) : undefined;
    return [{
      ...item,
      children: children?.length ? children : undefined,
      ...(!children?.length && item.children?.length ? { content_mode: 'ai-generate' as const } : {}),
    }];
  });
}

function findOutlineItem(items: OutlineItem[], itemId: string): OutlineItem | null {
  for (const item of items) {
    if (item.id === itemId) {
      return item;
    }
    const child = item.children ? findOutlineItem(item.children, itemId) : null;
    if (child) {
      return child;
    }
  }
  return null;
}

function findAncestorIds(items: OutlineItem[], targetId: string, path: string[] = []): string[] | null {
  for (const item of items) {
    if (item.id === targetId) {
      return path;
    }
    if (item.children?.length) {
      const found = findAncestorIds(item.children, targetId, [...path, item.id]);
      if (found) return found;
    }
  }
  return null;
}

function flattenOutlineOptions(items: OutlineItem[], depth = 0): Array<{ id: string; label: string }> {
  const out: Array<{ id: string; label: string }> = [];
  for (const item of items) {
    const prefix = depth === 0 ? '' : `${'　'.repeat(depth)}└ `;
    out.push({ id: item.id, label: `${prefix}${item.number ? `${item.number} ` : ''}${item.title}` });
    if (item.children?.length) {
      out.push(...flattenOutlineOptions(item.children, depth + 1));
    }
  }
  return out;
}

function OutlineEditPage({
  stepNumber,
  hasOriginalPlan,
  projectOverview,
  scoringPoints: effectiveScoringPoints = EMPTY_SCORING_POINTS,
  bidFormatMode = 'open',
  bidAnalysisReady,
  technicalScoreMissing,
  outlineMode,
  outlineModeRequiresRegeneration,
  outlineExpansionMode,
  outlineWordControlOptions,
  referenceKnowledgeDocumentIds,
  outlineData,
  task,
  outlineAdjustmentTask,
  contentTaskStatus,
  aiAdjustmentRunning = false,
  documentAdjustmentEnabled = false,
  templateExtractionTask,
  rulePageCompileTask,
  onOutlineSaved,
  onOutlineSelectionSaved,
  onConfirmAndStartContent,
  onAiRefineChapter,
  onAiSupplementScoringPoint,
  onSaveScoringPoints,
  onSortGuardChange,
}: OutlineEditPageProps) {
  const isWebRuntime = window.milobid?.platform === 'web';
  const [expandedItems, setExpandedItems] = useState<Set<string>>(new Set());
  const [selectedItemId, setSelectedItemId] = useState<string | null>(null);
  const [selectedRadarPointId, setSelectedRadarPointId] = useState<string | null>(null);
  const [supplementingPointId, setSupplementingPointId] = useState<string | null>(null);
  const [linkingPointId, setLinkingPointId] = useState<string | null>(null);
  const [editingPointId, setEditingPointId] = useState<string | null>(null);
  const [editPointDraft, setEditPointDraft] = useState<{ title: string; weight: string; requirement: string }>({
    title: '',
    weight: '',
    requirement: '',
  });
  const [savingPoint, setSavingPoint] = useState(false);
  const [editingItemId, setEditingItemId] = useState<string | null>(null);
  const [editTitle, setEditTitle] = useState('');
  const [editDescription, setEditDescription] = useState('');
  const [startingOutline, setStartingOutline] = useState(false);
  const [progressCollapsed, setProgressCollapsed] = useState(() => Boolean(outlineData));
  /**
   * 左侧「生成过程」整栏是否收起。
   *
   * 为什么需要：这一栏占 300px，但只有任务运行时才有内容，
   * 其余时间是「等待生成任务启动」的空框。开着它等于白占
   * 20% 宽度，把真正的目录树挤在中间。
   *
   * 收起后只留 48px 竖条（进度环 + 竖排文字），点击展开。
   */
  const [progressRailCollapsed, setProgressRailCollapsed] = useState(false);
  const [rightPaneTab, setRightPaneTab] = useState<'detail' | 'preview'>('detail');
  const [refiningChapterRange, setRefiningChapterRange] = useState<'3-5' | '6-10' | null>(null);
  const [noScoreConfirmationOpen, setNoScoreConfirmationOpen] = useState(false);
  const [localStartAt, setLocalStartAt] = useState<number | null>(null);
  const [nowTick, setNowTick] = useState(() => Date.now());
  const [sorting, setSorting] = useState(false);
  const [draftOutlineData, setDraftOutlineData] = useState<OutlineData | null>(null);
  const [exportFormat, setExportFormat] = useState<ExportFormatConfig>(DEFAULT_EXPORT_FORMAT);
  const [sortDirty, setSortDirty] = useState(false);
  const [savingSort, setSavingSort] = useState(false);
  const [selectionDialogOpen, setSelectionDialogOpen] = useState(false);
  const [savingOutlineSelection, setSavingOutlineSelection] = useState(false);
  const [draggingItemId, setDraggingItemId] = useState<string | null>(null);
  const [dropTarget, setDropTarget] = useState<DropTargetState | null>(null);
  const progressDetailsRef = useRef<HTMLDivElement | null>(null);
  const shownTaskErrorIdRef = useRef<string | null>(null);
  const runningExtractionIdRef = useRef<string | null>(null);
  const runningOutlineIdRef = useRef<string | null>(null);
  const { showToast } = useToast();
  const activeOutlineData = sorting ? draftOutlineData : outlineData;
  const selectedItem = activeOutlineData && selectedItemId ? findOutlineItem(activeOutlineData.outline, selectedItemId) : null;
  const scoringCoverage = useMemo(
    () => computeScoringCoverage(effectiveScoringPoints, activeOutlineData?.outline),
    [effectiveScoringPoints, activeOutlineData?.outline],
  );
  const coveredScoringCount = scoringCoverage.filter((item) => item.covered).length;
  const flatOutlineOptions = useMemo(
    () => flattenOutlineOptions(activeOutlineData?.outline || []),
    [activeOutlineData?.outline],
  );
  // 每个评分点仅计入其主归属一级章，避免同一评分项跨章重复叠加超过满分
  const chapterWeightMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const cov of scoringCoverage) {
      if (!cov.primaryRootId) continue;
      const prev = map.get(cov.primaryRootId) || 0;
      map.set(cov.primaryRootId, Math.round((prev + (Number(cov.point.weight) || 0)) * 10) / 10);
    }
    return map;
  }, [scoringCoverage]);

  // 双向高亮 1：选中左侧评分点时，收集右侧目录应高亮的节点 ID
  const radarHighlightedNodeIds = useMemo(() => {
    const ids = new Set<string>();
    if (!selectedRadarPointId) return ids;
    const match = scoringCoverage.find((cov) => cov.point.id === selectedRadarPointId);
    if (match) {
      match.matchedNodes.forEach((n) => ids.add(n.id));
    }
    return ids;
  }, [scoringCoverage, selectedRadarPointId]);

  // 双向高亮 2：选中中间目录节点时，高亮左侧所有由该章节（或其子节）覆盖的评分点
  const treeLinkedScoringIds = useMemo(() => {
    const ids = new Set<string>();
    if (!selectedItemId || !activeOutlineData?.outline?.length) return ids;
    const activeNode = findOutlineItem(activeOutlineData.outline, selectedItemId);
    if (!activeNode) return ids;
    const subtreeIds = collectOutlineIds([activeNode]);
    for (const cov of scoringCoverage) {
      if (cov.matchedNodes.some((n) => subtreeIds.has(n.id))) {
        ids.add(cov.point.id);
      }
    }
    return ids;
  }, [activeOutlineData?.outline, scoringCoverage, selectedItemId]);

  const jumpToOutlineNode = (nodeId: string, pointId?: string) => {
    if (pointId) setSelectedRadarPointId(pointId);
    if (activeOutlineData?.outline?.length) {
      const ancestors = findAncestorIds(activeOutlineData.outline, nodeId) || [];
      setExpandedItems((prev) => {
        const next = new Set(prev);
        ancestors.forEach((id) => next.add(id));
        next.add(nodeId);
        return next;
      });
    }
    setSelectedItemId(nodeId);
    setRightPaneTab('detail');
    window.setTimeout(() => {
      document.querySelector(`[data-outline-node-id="${nodeId}"]`)?.scrollIntoView({
        behavior: 'smooth',
        block: 'center',
      });
    }, 50);
  };

  const handleSupplementPoint = async (point: ScoringPointItem) => {
    if (!onAiSupplementScoringPoint) return;
    if (outlineMutationLocked || sorting) {
      showToast(documentAdjustmentEnabled ? '正文已启用整本 AI 调整，如需改动大纲请先重置正文阶段' : '当前有任务运行中，请稍候再试', 'info');
      return;
    }
    setSupplementingPointId(point.id);
    try {
      await onAiSupplementScoringPoint(point);
    } finally {
      setSupplementingPointId(null);
    }
  };

  const handleBindScoringPointToNode = async (point: ScoringPointItem, nodeId: string) => {
    if (!nodeId || !onSaveScoringPoints) return;
    setSavingPoint(true);
    try {
      const nextPoints = effectiveScoringPoints.map((item) => {
        if (item.id !== point.id) return item;
        const existing = item.linkedNodeIds || [];
        return {
          ...item,
          linkedNodeIds: existing.includes(nodeId) ? existing : [nodeId, ...existing],
        };
      });
      await onSaveScoringPoints(nextPoints);
      setLinkingPointId(null);
      jumpToOutlineNode(nodeId, point.id);
      showToast(`已将评分点「${point.title}」关联至所选章节`, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '关联章节失败', 'error');
    } finally {
      setSavingPoint(false);
    }
  };

  const openPointEditor = (point: ScoringPointItem) => {
    setEditingPointId(point.id);
    setLinkingPointId(null);
    setEditPointDraft({
      title: point.title,
      weight: point.weight === null ? '' : String(point.weight),
      requirement: point.requirement || '',
    });
  };

  const savePointEditor = async (pointId: string) => {
    if (!onSaveScoringPoints) return;
    const title = editPointDraft.title.trim();
    const weight = Number(editPointDraft.weight);
    if (!title) {
      showToast('评分点名称不能为空', 'info');
      return;
    }
    setSavingPoint(true);
    try {
      const nextPoints = effectiveScoringPoints.map((item) => (
        item.id === pointId
          ? {
              ...item,
              title,
              weight: editPointDraft.weight.trim() === '' ? null : Number.isFinite(weight) && weight > 0 ? weight : item.weight,
              requirement: editPointDraft.requirement.trim() || item.requirement,
              source: 'manual' as const,
            }
          : item
      ));
      await onSaveScoringPoints(nextPoints);
      setEditingPointId(null);
      showToast('评分点已更新', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存评分点失败', 'error');
    } finally {
      setSavingPoint(false);
    }
  };
  const effectiveSectionWords = outlineWordControlOptions.sectionWords > 0
    ? outlineWordControlOptions.sectionWords
    : DEFAULT_SECTION_WORDS;
  const totalOutlineStats = useMemo(() => {
    const roots = activeOutlineData?.outline || [];
    return roots.reduce((acc, root) => {
      const stat = countChapterLeafStats(root, effectiveSectionWords);
      return {
        aiLeaves: acc.aiLeaves + stat.aiLeaves,
        estimatedWords: acc.estimatedWords + stat.estimatedWords,
        estimatedPages: acc.estimatedPages + stat.estimatedPages,
      };
    }, { aiLeaves: 0, estimatedWords: 0, estimatedPages: 0 });
  }, [activeOutlineData?.outline, effectiveSectionWords]);

  const handleRefineChapter = async (chapter: OutlineItem, range: '3-5' | '6-10') => {
    if (!onAiRefineChapter || outlineMutationLocked || sorting) return;
    setRefiningChapterRange(range);
    try {
      await onAiRefineChapter(chapter, range);
    } finally {
      setRefiningChapterRange(null);
    }
  };
  const taskRunning = task?.status === 'running';
  const taskFailed = task?.status === 'error';
  const outlineSelection = task?.stats?.outline_selection;
  const hasOutlineSelection = Boolean(outlineSelection?.items?.length);
  const awaitingOutlineSelection = Boolean(taskRunning && hasOutlineSelection && !outlineSelection?.confirmed);
  const generating = startingOutline || taskRunning;
  // 重新提取投标模版运行时锁定目录，生成过程面板改为展示该任务。
  const templateExtracting = templateExtractionTask?.status === 'running' || templateExtractionTask?.status === 'pausing';
  const progressTask = templateExtracting ? templateExtractionTask : task;
  const panelBusy = generating || templateExtracting;
  const contentMutationLocked = contentTaskStatus === 'running' || contentTaskStatus === 'pausing' || contentTaskStatus === 'paused';
  const rulePageCompiling = ['running', 'pausing', 'paused'].includes(rulePageCompileTask?.status || '');
  const outlineSortLocked = generating || templateExtracting || contentMutationLocked || rulePageCompiling || savingSort || aiAdjustmentRunning;
  const outlineMutationLocked = outlineSortLocked || documentAdjustmentEnabled;
  const outlineStopped = taskFailed || task?.status === 'interrupted';
  const canGenerateOutline = Boolean(projectOverview && bidAnalysisReady)
    && !generating && !templateExtracting && !sorting && !contentMutationLocked && !rulePageCompiling;
  const hasCurrentWebOutline = isWebRuntime && Boolean(outlineData) && !outlineModeRequiresRegeneration && !outlineStopped;
  const progressLogs = progressTask?.logs || [];
  const latestLog = progressLogs[progressLogs.length - 1];
  const progress = panelBusy
    ? Math.max(5, Math.min(99, progressTask?.progress || 5))
    : taskFailed
      ? Math.max(0, Math.min(99, task?.progress || 0))
      : outlineData || task?.status === 'success'
        ? 100
        : 0;
  const statusText = awaitingOutlineSelection
    ? '待确认'
    : panelBusy
      ? '运行中'
    : taskFailed
      ? '失败'
      : outlineData
        ? '已完成'
        : hasOutlineSelection
          ? outlineSelection?.confirmed ? '已确认' : '待确认'
          : '未开始';
  const statusMessage = templateExtracting
    ? latestLog || '正在重新提取投标模版'
    : taskFailed ? task?.error || latestLog || '目录生成失败，请查看开发者日志。' : latestLog || '点击生成目录后，这里会显示目录生成、审核和修正过程。';
  const startedAt = progressTask?.started_at ? Date.parse(progressTask.started_at) : NaN;
  const updatedAt = progressTask?.updated_at ? Date.parse(progressTask.updated_at) : NaN;
  const effectiveStartedAt = Number.isFinite(startedAt) ? startedAt : localStartAt;
  const elapsedText = panelBusy && effectiveStartedAt ? `已运行 ${formatDuration(nowTick - effectiveStartedAt)}` : '';
  const staleText = panelBusy && Number.isFinite(updatedAt) ? `最近更新 ${Math.floor(Math.max(0, nowTick - updatedAt) / 1000)} 秒前` : '';
  const showWebProgress = isWebRuntime && panelBusy && !awaitingOutlineSelection;
  const webProgress = startingOutline && !taskRunning ? 5 : progress;
  const generateLabel = generating
    ? 'AI 正在按评分点编制大纲...'
    : isWebRuntime && outlineStopped
      ? '重试生成大纲'
      : outlineData
        ? '重新按评分点生成大纲'
        : 'AI 按评分点生成大纲';

  let webOutlineMessage = '';
  if (awaitingOutlineSelection) {
    webOutlineMessage = '一级目录已就绪，确认选用哪些章节后继续生成。';
  } else if (startingOutline && !taskRunning) {
    webOutlineMessage = '正在启动目录生成。';
  } else if (panelBusy) {
    webOutlineMessage = progressTask?.message || latestLog || (templateExtracting ? '正在重新提取投标模版。' : '正在生成标书目录。');
  } else if (outlineStopped) {
    webOutlineMessage = task?.error || (taskFailed ? '目录生成失败，可以重试。' : '目录生成中断，可以重试。');
  } else if (outlineModeRequiresRegeneration) {
    webOutlineMessage = '生成范围已改变，请重新生成目录。';
  } else if (outlineData && !outlineMutationLocked && !sorting) {
    webOutlineMessage = '目录已生成。选择章节可编辑标题和描述，核对后进入下一步。';
  } else if (!projectOverview || !bidAnalysisReady) {
    webOutlineMessage = '请先返回上一步，完成必填的招标文件解析项。';
  }
  useEffect(() => {
    let cancelled = false;
    loadWorkspaceRuntime().then((cfg) => {
      if (cancelled) return;
      if (cfg?.export_format) {
        setExportFormat(cfg.export_format);
      }
    }).catch(() => {});
    return () => { cancelled = true; };
  }, []);

  useEffect(() => {
    if (activeOutlineData?.outline?.length) {
      const validIds = collectOutlineIds(activeOutlineData.outline);
      setExpandedItems((prev) => {
        const next = new Set([...prev].filter((id) => validIds.has(id)));
        return next.size || sorting ? next : collectRootIds(activeOutlineData.outline);
      });
      setSelectedItemId((prev) => (prev && validIds.has(prev) ? prev : activeOutlineData.outline[0]?.id || null));
      return;
    }

    setExpandedItems(new Set());
    setSelectedItemId(null);
  }, [activeOutlineData]);

  useEffect(() => {
    if (task?.status) {
      setStartingOutline(false);
      if (task.status !== 'running') {
        setLocalStartAt(null);
      }
    }
  }, [task?.status]);

  useEffect(() => {
    if (task?.status !== 'error' || !task.task_id || shownTaskErrorIdRef.current === task.task_id) return;
    shownTaskErrorIdRef.current = task.task_id;
    showToast(task.error || '目录生成失败，请调整设置后重新生成目录', 'error');
  }, [showToast, task?.error, task?.status, task?.task_id]);

  // 目录生成成功但并行的投标模版提取失败时提示一次；只提示本页面看到运行过的任务，重新进入页面不重复提示。
  useEffect(() => {
    const taskId = task?.task_id;
    if (!taskId) return;
    if (task?.status === 'running') {
      runningOutlineIdRef.current = taskId;
      return;
    }
    if (runningOutlineIdRef.current !== taskId) return;
    runningOutlineIdRef.current = null;
    const templateAgent = task?.stats?.template_agent;
    if (task?.status === 'success' && templateAgent?.status === 'error') {
      showToast(`目录已生成，但投标模版提取失败：${templateAgent.error || '未知原因'}。请点击“下一步”重新提取投标模版`, 'error');
    }
  }, [showToast, task?.status, task?.task_id, task?.stats?.template_agent]);

  // 只提示本页面看到运行过的提取任务结果，重新进入页面不重复提示。
  useEffect(() => {
    const taskId = templateExtractionTask?.task_id;
    if (!taskId) return;
    if (templateExtracting) {
      runningExtractionIdRef.current = taskId;
      return;
    }
    if (runningExtractionIdRef.current !== taskId) return;
    runningExtractionIdRef.current = null;
    if (templateExtractionTask?.status === 'success') {
      showToast('投标模版已重新提取', 'success');
    } else if (templateExtractionTask?.status === 'error') {
      showToast(templateExtractionTask.error || '投标模版提取失败，请点击“下一步”重新提取', 'error');
    }
  }, [showToast, templateExtracting, templateExtractionTask?.error, templateExtractionTask?.status, templateExtractionTask?.task_id]);

  useEffect(() => {
    if (!awaitingOutlineSelection) {
      setSelectionDialogOpen(false);
      return;
    }
    setSelectionDialogOpen(true);
  }, [awaitingOutlineSelection, task?.task_id]);

  useEffect(() => {
    if (!panelBusy) {
      return;
    }

    const timer = window.setInterval(() => setNowTick(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [panelBusy]);

  useEffect(() => {
    if (progressDetailsRef.current) {
      progressDetailsRef.current.scrollTop = progressDetailsRef.current.scrollHeight;
    }
  }, [progressCollapsed, progressRailCollapsed, progressLogs.length]);

  const generateOutline = async (noTechnicalScoreMode = false) => {
    const lockMessage = getMutationLockMessage(false);
    if (lockMessage) {
      throw new Error(lockMessage);
    }
    if (!projectOverview) {
      showToast('请先在「工程项目」确认共享底料', 'info');
      return;
    }
    if (!bidAnalysisReady) {
      showToast('请先完成必填招标文件解析项', 'info');
      return;
    }
    if (technicalScoreMissing && !noTechnicalScoreMode && outlineMode !== 'standalone-business') {
      setNoScoreConfirmationOpen(true);
      return;
    }

    try {
      const startedNow = Date.now();
      setStartingOutline(true);
      setLocalStartAt(startedNow);
      setNowTick(startedNow);
      const nextOutlineExpansionMode = hasOriginalPlan ? outlineExpansionMode : 'ai-complement';
      await window.milobid?.tasks.startOutlineGeneration({ no_technical_score_mode: noTechnicalScoreMode });
      trackConfigUsage({
        outline_mode: outlineMode,
        outline_expansion_mode: hasOriginalPlan ? nextOutlineExpansionMode : undefined,
        word_control_enabled: outlineWordControlOptions.minimumWords > 0 || outlineWordControlOptions.maximumWords > 0 || outlineWordControlOptions.sectionWords > 0,
        minimum_words: outlineWordControlOptions.minimumWords,
        maximum_words: outlineWordControlOptions.maximumWords,
        section_words: outlineWordControlOptions.sectionWords,
      });
      showToast('目录生成任务已在后台启动', 'success');
    } catch (error) {
      setStartingOutline(false);
      setLocalStartAt(null);
      showToast(error instanceof Error ? error.message : '启动目录生成任务失败', 'error');
    }
  };

  const confirmOutlineSelection = async (items: OutlineSelectionItem[], selectedIds: string[]) => {
    if (!task?.task_id) return;
    try {
      setSavingOutlineSelection(true);
      await onOutlineSelectionSaved({ taskId: task.task_id, items, selectedIds });
      setSelectionDialogOpen(false);
      showToast('已确认目录选择', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存一级目录选择失败', 'error');
    } finally {
      setSavingOutlineSelection(false);
    }
  };

  // 用户修改一级目录选择时停止当前弹窗的自动确认计时。
  const suppressOutlineSelectionAutoConfirmation = () => {
    if (!task?.task_id) return;
    void window.milobid.tasks.suppressOutlineSelectionAutoConfirmation({ taskId: task.task_id }).catch(() => undefined);
  };

  const getMutationLockMessage = (includeDocumentAdjustment = true) => {
    if (generating) return '目录生成任务正在运行，当前目录暂不可编辑';
    if (templateExtracting) return '投标模版正在重新提取，当前目录暂不可编辑';
    if (contentMutationLocked) return '正文生成任务正在运行或暂停中，请结束后再调整目录';
    if (rulePageCompiling) return '规则和页码正在编制，请结束后再调整目录';
    if (includeDocumentAdjustment && documentAdjustmentEnabled) return '已启用 AI 调整，目录修改请通过 AI 调整完成；如需手动调整，请先重置正文阶段';
    return '';
  };

  const saveOutlineChange = async (outline: OutlineItem[], reason: SaveOutlineRequest['reason'], affectedNodeIds: string[] = []) => {
    if (!outlineData) {
      return;
    }
    const lockMessage = getMutationLockMessage();
    if (lockMessage) {
      showToast(lockMessage, 'info');
      return;
    }

    const normalizedOutline = normalizeOutlineContentModes(outline);
    assertLeafContentModes(normalizedOutline);
    const renumbered = numberTechnicalPlanOutline(normalizedOutline);
    await onOutlineSaved({
      outlineData: { ...outlineData, outline: renumbered },
      reason,
      affectedNodeIds,
    });
  };

  // 初始化当前目录项的标题和 Markdown 描述草稿。
  const startEditing = (item: OutlineItem) => {
    if (sorting || outlineMutationLocked) {
      return;
    }
    setSelectedItemId(item.id);
    setEditingItemId(item.id);
    setEditTitle(item.title);
    setEditDescription(item.description);
  };

  // 保存标题和描述，失败时保留当前编辑草稿。
  const saveEditing = async () => {
    if (!outlineData || !editingItemId || sorting || outlineMutationLocked) {
      return;
    }

    try {
      await saveOutlineChange(updateOutlineItem(outlineData.outline, editingItemId, (item) => ({
        ...item,
        title: editTitle.trim() || item.title,
        description: editDescription.trim(),
      })), 'edit');
      setEditingItemId(null);
      showToast('目录项已更新', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存目录项失败', 'error');
    }
  };

  const addRootItem = async () => {
    if (!outlineData || sorting || outlineMutationLocked) {
      return;
    }

    const newItem: OutlineItem = {
      id: crypto.randomUUID(),
      number: String(outlineData.outline.length + 1),
      title: '新目录项',
      description: '请编辑描述',
      content_mode: 'ai-generate',
    };
    try {
      await saveOutlineChange([...outlineData.outline, newItem], 'add-root');
      setSelectedItemId(newItem.id);
      setEditingItemId(newItem.id);
      setEditTitle(newItem.title);
      setEditDescription(newItem.description);
      showToast('一级目录已添加', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '添加一级目录失败', 'error');
    }
  };

  const addChildItem = async (parentId: string) => {
    if (!outlineData || sorting || outlineMutationLocked) {
      return;
    }

    const parent = findOutlineItem(outlineData.outline, parentId);
    const nextIndex = (parent?.children?.length || 0) + 1;
    const newItem: OutlineItem = {
      id: crypto.randomUUID(),
      number: `${parent?.number}.${nextIndex}`,
      title: '新目录项',
      description: '请编辑描述',
      content_mode: 'ai-generate',
    };

    try {
      await saveOutlineChange(updateOutlineItem(outlineData.outline, parentId, (item) => ({
        ...item,
        children: [...(item.children || []), newItem],
      })), 'add-child', parent?.children?.length ? [] : [parentId]);
      setExpandedItems((prev) => new Set(prev).add(parentId));
      setSelectedItemId(newItem.id);
      setEditingItemId(newItem.id);
      setEditTitle(newItem.title);
      setEditDescription(newItem.description);
      showToast(parent?.children?.length ? '子目录已添加' : '子目录已添加，原叶子节点正文已清空', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '添加子目录失败', 'error');
    }
  };

  const removeItem = async (itemId: string) => {
    if (!outlineData || sorting || outlineMutationLocked) {
      return;
    }
    try {
      const removedItem = findOutlineItem(outlineData.outline, itemId);
      const removedIds = removedItem ? [...collectOutlineIds([removedItem])] : [itemId];
      const nextOutline = deleteOutlineItem(outlineData.outline, itemId);
      if (!nextOutline.length) {
        showToast('至少保留一个目录项', 'info');
        return;
      }
      await saveOutlineChange(nextOutline, 'delete', removedIds);
      setSelectedItemId(null);
      showToast('目录项已删除', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '删除目录项失败', 'error');
    }
  };

  const toggleExpanded = (itemId: string) => {
    setExpandedItems((prev) => {
      const next = new Set(prev);
      if (next.has(itemId)) {
        next.delete(itemId);
      } else {
        next.add(itemId);
      }
      return next;
    });
  };

  const expandAllItems = () => {
    if (activeOutlineData?.outline?.length) {
      setExpandedItems(collectOutlineIds(activeOutlineData.outline));
    }
  };

  const collapseAllItems = () => {
    setExpandedItems(new Set());
  };

  const startSorting = () => {
    if (!outlineData?.outline?.length) {
      return;
    }
    const lockMessage = getMutationLockMessage(false);
    if (lockMessage) {
      showToast(lockMessage, 'info');
      return;
    }

    setDraftOutlineData(outlineData);
    setSorting(true);
    setSortDirty(false);
    setEditingItemId(null);
    setDraggingItemId(null);
    setDropTarget(null);
    showToast('仅支持同级目录排序；拖动只在前端调整，点击保存排序后才会写入数据库。', 'info');
  };

  const discardSorting = () => {
    setSorting(false);
    setDraftOutlineData(null);
    setSortDirty(false);
    setSavingSort(false);
    setDraggingItemId(null);
    setDropTarget(null);
  };

  const saveSorting = async () => {
    if (!draftOutlineData?.outline?.length) {
      discardSorting();
      return;
    }
    if (!sortDirty) {
      discardSorting();
      return;
    }
    const lockMessage = getMutationLockMessage(false);
    if (lockMessage) {
      throw new Error(lockMessage);
    }

    setSavingSort(true);
    try {
      await onOutlineSaved({
        outlineData: draftOutlineData,
        reason: 'sort',
      });
      discardSorting();
      showToast('目录排序已保存', 'success');
    } finally {
      setSavingSort(false);
    }
  };

  useEffect(() => {
    if (!onSortGuardChange) return;
    onSortGuardChange({
      hasUnsavedSort: () => sorting && sortDirty,
      saveSort: saveSorting,
      discardSort: discardSorting,
    });
    return () => onSortGuardChange(null);
  }, [onSortGuardChange, sorting, sortDirty, draftOutlineData]);

  const getDropPosition = (event: DragEvent<HTMLElement>) => {
    const rect = event.currentTarget.getBoundingClientRect();
    return event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
  };

  const canDropOnTarget = (draggedId: string, targetId: string) => {
    if (!activeOutlineData?.outline?.length || draggedId === targetId) return false;
    const dragged = findOutlineLocation(activeOutlineData.outline, draggedId);
    const target = findOutlineLocation(activeOutlineData.outline, targetId);
    return Boolean(dragged && target && dragged.parentId === target.parentId && dragged.level === target.level);
  };

  const handleDragStart = (event: DragEvent<HTMLDivElement>, item: OutlineItem) => {
    if (!sorting) {
      return;
    }
    setDraggingItemId(item.id);
    event.dataTransfer.effectAllowed = 'move';
    event.dataTransfer.setData('text/plain', item.id);
  };

  const handleDragOver = (event: DragEvent<HTMLDivElement>, item: OutlineItem) => {
    if (!sorting || !draggingItemId) {
      return;
    }
    event.preventDefault();
    const valid = canDropOnTarget(draggingItemId, item.id);
    event.dataTransfer.dropEffect = valid ? 'move' : 'none';
    setDropTarget({ itemId: item.id, position: getDropPosition(event), valid });
  };

  const handleDrop = (event: DragEvent<HTMLDivElement>, item: OutlineItem) => {
    event.preventDefault();
    if (!sorting || !draftOutlineData?.outline?.length || !draggingItemId) {
      return;
    }

    const valid = canDropOnTarget(draggingItemId, item.id);
    if (!valid) {
      setDraggingItemId(null);
      setDropTarget(null);
      showToast('只能同级目录排序', 'info');
      return;
    }

    const sourceLocation = findOutlineLocation(draftOutlineData.outline, draggingItemId);
    if (!sourceLocation) {
      setDraggingItemId(null);
      setDropTarget(null);
      return;
    }

    const position = dropTarget?.itemId === item.id ? dropTarget.position : getDropPosition(event);
    const reordered = reorderOutlineSiblings(draftOutlineData.outline, sourceLocation.parentId, draggingItemId, item.id, position);
    const renumbered = numberTechnicalPlanOutline(reordered);
    setDraftOutlineData({ ...draftOutlineData, outline: renumbered });
    setSortDirty(true);
    setDraggingItemId(null);
    setDropTarget(null);
  };

  const handleDragEnd = () => {
    setDraggingItemId(null);
    setDropTarget(null);
  };

  const renderItem = (item: OutlineItem, level = 0) => {
    const hasChildren = Boolean(item.children?.length);
    const isExpanded = expandedItems.has(item.id);
    const isActive = selectedItemId === item.id;
    const isRadarLinked = radarHighlightedNodeIds.has(item.id);
    const isDragging = draggingItemId === item.id;
    const isDropTarget = dropTarget?.itemId === item.id;
    const dropClass = isDropTarget
      ? dropTarget.valid
        ? ` is-drop-${dropTarget.position}`
        : ' is-drop-invalid'
      : '';

    return (
      <div className="outline-tree-node" key={item.id} data-outline-node-id={item.id} style={{ '--outline-level': level } as CSSProperties}>
        <div
          className={`outline-tree-item${isActive ? ' is-active' : ''}${isRadarLinked ? ' is-radar-linked' : ''}${sorting ? ' is-sorting' : ''}${isDragging ? ' is-dragging' : ''}${dropClass}`}
          draggable={sorting}
          onDragStart={(event) => handleDragStart(event, item)}
          onDragOver={(event) => handleDragOver(event, item)}
          onDrop={(event) => handleDrop(event, item)}
          onDragEnd={handleDragEnd}
        >
          {sorting && <span className="outline-tree-drag-handle" aria-hidden="true">⋮⋮</span>}
          <button
            type="button"
            className={`outline-tree-toggle${hasChildren ? '' : ' is-leaf'}${isExpanded ? ' is-expanded' : ''}`}
            onClick={() => hasChildren && toggleExpanded(item.id)}
            disabled={!hasChildren}
            aria-label={hasChildren ? `${isExpanded ? '折叠' : '展开'} ${item.title}` : `${item.title} 无子目录`}
          >
            {hasChildren ? '›' : '•'}
          </button>
          <button
            type="button"
            className="outline-tree-content"
            onClick={() => {
              setSelectedItemId(item.id);
              setRightPaneTab('detail');
            }}
            onDoubleClick={() => hasChildren && toggleExpanded(item.id)}
          >
            <strong>{formatOutlineTitle(item.number, item.title, exportFormat.headings[Math.min(level, 5)])}</strong>
            {level === 0 && (
              <span className="mb-chapter-badges">
                {chapterWeightMap.get(item.id) ? (
                  <em className="mb-weight-badge">关联 {chapterWeightMap.get(item.id)} 分</em>
                ) : null}
                {(() => {
                  const stat = countChapterLeafStats(item, effectiveSectionWords);
                  return stat.estimatedPages > 0 ? (
                    <em className="mb-page-badge">约 {stat.estimatedPages} 页 · {formatWanWords(stat.estimatedWords)} 万字</em>
                  ) : null;
                })()}
              </span>
            )}
            {!hasChildren && item.content_mode && (
              <span className={`outline-content-mode-badge is-${item.content_mode}`}>{contentModeLabel(item)}</span>
            )}
          </button>
        </div>
        {hasChildren && isExpanded && item.children?.map((child) => renderItem(child, level + 1))}
      </div>
    );
  };

  return (
    <div className="plan-step-body outline-generation-page">
      <section className="outline-command-bar mb-outline-command-bar">
        <div>
          <span className="section-kicker">阶段 {stepNumber} · 评分大纲与版式预览</span>
          <strong>评分点驱动大纲与实时版式预演</strong>
          {(!isWebRuntime || !panelBusy) && (
            <p>
              {`编制范围：${outlineModeLabels[outlineMode]} · 格式：${bidFormatMode === 'blind' ? '暗标黑白合规' : '明标彩色图文'}`}
              {totalOutlineStats.aiLeaves > 0 ? ` · 当前大纲预计约 ${totalOutlineStats.estimatedPages} 页（${formatWanWords(totalOutlineStats.estimatedWords)} 万字 / ${totalOutlineStats.aiLeaves} 个 AI 小节）` : ''}
            </p>
          )}
          {isWebRuntime ? (
            <>
              <p role="status">
                {webOutlineMessage}
                {showWebProgress && ` ${webProgress}%`}
              </p>
              {showWebProgress && (
                <div role="progressbar" aria-label="目录生成进度" aria-valuenow={webProgress}>
                  <ProgressBar value={webProgress} active />
                </div>
              )}
            </>
          ) : outlineModeRequiresRegeneration && <p>生成范围已改变，当前目录仍为原生成结果，请重新生成目录使新范围生效。</p>}
        </div>
        <div className="outline-command-actions">
          {awaitingOutlineSelection && (
            <button type="button" className={isWebRuntime ? 'primary-action' : 'secondary-action'} onClick={() => setSelectionDialogOpen(true)}>
              {isWebRuntime ? '确认一级目录并继续' : '确认一级目录'}
            </button>
          )}
          {(!isWebRuntime || !panelBusy) && (
            <button type="button" className={outlineData ? 'secondary-action' : 'primary-action mb-stage-cta'} onClick={() => void generateOutline()} disabled={!canGenerateOutline}>
              {generateLabel}
            </button>
          )}
          {outlineData && onConfirmAndStartContent && (
            <button
              type="button"
              className="primary-action mb-stage-cta"
              disabled={panelBusy || sorting || aiAdjustmentRunning}
              onClick={onConfirmAndStartContent}
            >
              确认大纲，开始生成技术标 →
            </button>
          )}
        </div>
      </section>

      <section className={`outline-generation-workspace mb-outline-v2-workspace${progressRailCollapsed ? ' is-rail-collapsed' : ''}`}>
        <aside className="outline-progress-panel mb-scoring-radar-panel">
          {progressRailCollapsed ? (
            <button
              type="button"
              className="outline-progress-rail"
              onClick={() => setProgressRailCollapsed(false)}
              title="展开评分覆盖雷达与进度"
              aria-label="展开评分覆盖雷达与进度"
            >
              <span
                className="rail-ring"
                style={{ '--rail-progress': String(progress) } as CSSProperties}
              >
                <em>{effectiveScoringPoints.length ? `${coveredScoringCount}/${effectiveScoringPoints.length}` : `${progress}%`}</em>
              </span>
              <span className="rail-text">评分雷达</span>
            </button>
          ) : (
            <>
              {/* 评分点覆盖雷达 */}
              <div className="mb-radar-section">
                <div className="analysis-result-head mb-radar-heading">
                  <div>
                    <strong>评分点覆盖雷达</strong>
                    <span>
                      {effectiveScoringPoints.length
                        ? `${coveredScoringCount}/${effectiveScoringPoints.length} 已覆盖`
                        : '待解析'}
                    </span>
                  </div>
                  <button
                    type="button"
                    className="outline-progress-collapse"
                    onClick={() => setProgressRailCollapsed(true)}
                    title="收起评分覆盖雷达"
                    aria-label="收起评分覆盖雷达"
                  >
                    ‹
                  </button>
                </div>
                <p className="mb-radar-guide">
                  点选评分项可定位对应章节；未覆盖项支持一键 AI 增补章节或手动关联。
                </p>
                {aiAdjustmentRunning && outlineAdjustmentTask && (
                  <div className="mb-radar-ai-progress" role="status">
                    <div className="mb-radar-ai-progress-row">
                      <span>AI 正在增补/调整目录...</span>
                      <strong>{Math.max(5, Math.min(99, outlineAdjustmentTask.progress || 10))}%</strong>
                    </div>
                    <ProgressBar value={Math.max(5, Math.min(99, outlineAdjustmentTask.progress || 10))} active />
                  </div>
                )}
                {scoringCoverage.length > 0 ? (
                  <div className="mb-radar-list">
                    {scoringCoverage.map(({ point, covered, matchedNodes }) => {
                      const isPointSelected = selectedRadarPointId === point.id;
                      const isTreeLinked = treeLinkedScoringIds.has(point.id);
                      const isEditingThis = editingPointId === point.id;
                      const isLinkingThis = linkingPointId === point.id;
                      const isSupplementingThis = supplementingPointId === point.id;
                      return (
                        <div
                          key={point.id}
                          className={`mb-radar-item${covered ? ' is-covered' : ' is-missing'}${isPointSelected ? ' is-selected' : ''}${isTreeLinked ? ' is-tree-linked' : ''}`}
                          onClick={() => {
                            if (isEditingThis || isLinkingThis) return;
                            setSelectedRadarPointId((prev) => (prev === point.id ? null : point.id));
                            if (matchedNodes[0]) {
                              jumpToOutlineNode(matchedNodes[0].id, point.id);
                            }
                          }}
                        >
                          {isEditingThis ? (
                            <div className="mb-radar-edit-form" onClick={(e) => e.stopPropagation()}>
                              <input
                                type="text"
                                value={editPointDraft.title}
                                onChange={(e) => setEditPointDraft((prev) => ({ ...prev, title: e.target.value }))}
                                placeholder="评分点名称"
                              />
                              <div className="mb-radar-edit-row">
                                <input
                                  type="number"
                                  min={1}
                                  max={100}
                                  step={0.5}
                                  value={editPointDraft.weight}
                                  onChange={(e) => setEditPointDraft((prev) => ({ ...prev, weight: e.target.value }))}
                                  placeholder="分值"
                                />
                                <span>分</span>
                              </div>
                              <textarea
                                rows={2}
                                value={editPointDraft.requirement}
                                onChange={(e) => setEditPointDraft((prev) => ({ ...prev, requirement: e.target.value }))}
                                placeholder="评分细则与响应要点"
                              />
                              <div className="mb-radar-edit-actions">
                                <button type="button" className="mb-inline-btn" onClick={() => setEditingPointId(null)} disabled={savingPoint}>取消</button>
                                <button type="button" className="mb-inline-btn is-primary" onClick={() => void savePointEditor(point.id)} disabled={savingPoint}>
                                  {savingPoint ? '保存中...' : '保存'}
                                </button>
                              </div>
                            </div>
                          ) : (
                            <>
                              <div className="mb-radar-item-head">
                                <strong>{point.title}</strong>
                                <div className="mb-radar-head-right">
                                  <span className="mb-radar-score">{point.weight === null ? '未单列分值' : `${point.weight} 分`}</span>
                                  {onSaveScoringPoints && (
                                    <button
                                      type="button"
                                      className="mb-radar-icon-btn"
                                      title="编辑评分点名称、分值或要求"
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        openPointEditor(point);
                                      }}
                                    >
                                      改
                                    </button>
                                  )}
                                </div>
                              </div>

                              {isTreeLinked && (
                                <div className="mb-radar-active-tag">← 当前选中章节响应此项</div>
                              )}

                              <div className="mb-radar-item-foot">
                                <span className={`mb-radar-status ${covered ? 'is-ok' : 'is-warn'}`}>
                                  {covered ? '已覆盖' : '待补充'}
                                </span>
                                {matchedNodes.length > 0 ? (
                                  <div className="mb-radar-links">
                                    {matchedNodes.map((node) => (
                                      <button
                                        key={node.id}
                                        type="button"
                                        className="mb-radar-node-link"
                                        onClick={(e) => {
                                          e.stopPropagation();
                                          jumpToOutlineNode(node.id, point.id);
                                        }}
                                        title={`定位至：${node.number} ${node.title}`}
                                      >
                                        {node.number || node.title.slice(0, 6)}
                                      </button>
                                    ))}
                                  </div>
                                ) : (
                                  <div className="mb-radar-missing-actions" onClick={(e) => e.stopPropagation()}>
                                    {onAiSupplementScoringPoint && (
                                      <button
                                        type="button"
                                        className="mb-radar-ai-btn"
                                        disabled={aiAdjustmentRunning || isSupplementingThis || outlineMutationLocked || !outlineData}
                                        title={documentAdjustmentEnabled ? '正文已锁定大纲，如需 AI 增补请先在正文页重置正文' : '由 AI 根据该评分点自动在目录中增补对应章节'}
                                        onClick={() => void handleSupplementPoint(point)}
                                      >
                                        {isSupplementingThis || aiAdjustmentRunning ? 'AI 增补中...' : '✨ AI 增补章节'}
                                      </button>
                                    )}
                                    {onSaveScoringPoints && flatOutlineOptions.length > 0 && (
                                      <button
                                        type="button"
                                        className="mb-radar-link-btn"
                                        onClick={() => setLinkingPointId((prev) => (prev === point.id ? null : point.id))}
                                      >
                                        关联章节
                                      </button>
                                    )}
                                  </div>
                                )}
                              </div>

                              {isLinkingThis && (
                                <div className="mb-radar-link-picker" onClick={(e) => e.stopPropagation()}>
                                  <AppSelect
                                    size="sm"
                                    value=""
                                    placeholder="选择覆盖此评分点的章节..."
                                    aria-label="选择覆盖此评分点的章节"
                                    searchable={flatOutlineOptions.length > 8}
                                    disabled={savingPoint}
                                    onValueChange={(val) => {
                                      if (val) {
                                        void handleBindScoringPointToNode(point, val);
                                      }
                                    }}
                                  >
                                    {flatOutlineOptions.map((opt) => (
                                      <option key={opt.id} value={opt.id}>{opt.label}</option>
                                    ))}
                                  </AppSelect>
                                </div>
                              )}
                            </>
                          )}
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  <p className="mb-radar-empty">完成阶段 2 评分解析后，此处将自动列出全部技术评分大项与章节覆盖状态。</p>
                )}
              </div>

              {/* 折叠式实时大纲生成日志 */}
              <div className={`content-outline-stats outline-progress-summary${progressCollapsed ? ' is-collapsed' : ''}`}>
                <button type="button" onClick={() => setProgressCollapsed((prev) => !prev)} aria-expanded={!progressCollapsed}>
                  <span>生成过程</span>
                  <strong>{statusText} · {progress}%</strong>
                  <em>{progressCollapsed ? '展开' : '折叠'}</em>
                </button>
                {!progressCollapsed && (
                  <div className="content-outline-stats-body">
                    <ProgressBar value={progress} label={`目录生成进度 ${progress}%`} />
                    <div className="outline-progress-details" ref={progressDetailsRef}>
                      <p>{statusMessage}</p>
                      {(elapsedText || staleText) && (
                        <div className="outline-progress-meta">
                          {elapsedText && <span>{elapsedText}</span>}
                          {staleText && <span>{staleText}</span>}
                        </div>
                      )}
                      {taskFailed && <small>{task?.error || latestLog || '目录生成失败'}</small>}
                      <div className="outline-progress-log">
                        {progressLogs.length ? progressLogs.slice(-15).map((item, index) => (
                          <p className={index === Math.min(progressLogs.length, 15) - 1 ? 'is-latest' : ''} key={`${item}-${index}`}>{item}</p>
                        )) : <p>等待生成任务启动。</p>}
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </>
          )}
        </aside>

        <section className="outline-tree-panel">
          <div className="analysis-result-head outline-tree-head">
            <div>
              <strong>目录结构</strong>
              <span>{activeOutlineData?.outline?.length || 0} 个一级目录{sorting ? ' · 排序中' : ''}</span>
            </div>
            <div className="outline-tree-tools">
              {sorting ? (
                <>
                  <button type="button" className="outline-save-sort-action" onClick={() => { void saveSorting().catch((error) => showToast(error instanceof Error ? error.message : '保存排序失败', 'error')); }} disabled={savingSort}>
                    {savingSort ? '正在保存...' : '保存排序'}
                  </button>
                  <button type="button" onClick={expandAllItems} disabled={!activeOutlineData?.outline?.length}>全部展开</button>
                  <button type="button" onClick={collapseAllItems} disabled={!activeOutlineData?.outline?.length}>全部折叠</button>
                </>
              ) : (
                <>
                {outlineData && (
                <button type="button" className="outline-add-root-action" onClick={() => { void addRootItem(); }} disabled={outlineMutationLocked}>
                  添加一级目录
                </button>
                )}
                {outlineData && (
                  <button type="button" onClick={startSorting} disabled={outlineSortLocked || !outlineData?.outline?.length}>目录排序</button>
                )}
                <button type="button" onClick={expandAllItems} disabled={!activeOutlineData?.outline?.length}>全部展开</button>
                <button type="button" onClick={collapseAllItems} disabled={!activeOutlineData?.outline?.length}>全部折叠</button>
                </>
              )}
            </div>
          </div>
          {activeOutlineData?.outline?.length ? (
            <div className={`outline-tree-list${sorting ? ' is-sorting' : ''}`}>
              {activeOutlineData.outline.map((item) => renderItem(item))}
            </div>
          ) : (
            <div className="markdown-empty-state outline-empty-state">
              <strong>{awaitingOutlineSelection ? (isWebRuntime ? '一级目录待确认' : '一级目录已生成') : isWebRuntime && generating ? '正在编制目录' : '尚未生成目录'}</strong>
              {isWebRuntime ? (
                !generating && !outlineStopped && canGenerateOutline && <p>根据招标要求和已解析的评分项生成目录，生成后可编辑。</p>
              ) : (
                <p>{awaitingOutlineSelection
                  ? '请查看并确认需要继续使用的一级目录。'
                  : taskFailed ? '上次目录生成未完成，请重新生成目录。' : '先完成招标文件解析，再生成技术方案目录。'}</p>
              )}
            </div>
          )}
        </section>

        <aside className="outline-detail-panel mb-outline-right-pane">
          <div className="mb-right-pane-tabs" role="tablist" aria-label="章节编辑与版式预览切换">
            <button
              type="button"
              role="tab"
              aria-selected={rightPaneTab === 'detail'}
              className={`mb-right-pane-tab${rightPaneTab === 'detail' ? ' is-active' : ''}`}
              onClick={() => setRightPaneTab('detail')}
            >
              章节编辑与思路
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={rightPaneTab === 'preview'}
              className={`mb-right-pane-tab${rightPaneTab === 'preview' ? ' is-active' : ''}`}
              onClick={() => setRightPaneTab('preview')}
            >
              版式效果实时预览
            </button>
          </div>

          {rightPaneTab === 'preview' ? (
            <OutlineLayoutPreviewPane
              bidFormatMode={bidFormatMode}
              outlineItems={activeOutlineData?.outline || []}
              selectedItem={selectedItem}
              projectTitle={activeOutlineData?.project_name}
            />
          ) : selectedItem ? (
            <div className="outline-detail-body">
              {(generating || templateExtracting || contentMutationLocked || rulePageCompiling || sorting || documentAdjustmentEnabled) && (
                <div className="outline-detail-lock">
                  {sorting
                    ? '目录排序中，当前目录暂不可编辑。'
                    : templateExtracting
                      ? '投标模版正在重新提取，当前目录暂不可编辑。'
                    : contentMutationLocked
                      ? '正文生成任务正在运行或暂停中，当前目录暂不可编辑。'
                    : rulePageCompiling
                      ? '规则和页码正在编制，当前目录暂不可编辑。'
                    : documentAdjustmentEnabled && !sorting
                      ? '已启用 AI 调整：目录的新增、编辑和删除请通过 AI 调整完成；如需手动调整，请先重置正文阶段。'
                      : '目录生成任务正在运行，当前目录暂不可编辑，避免覆盖后台生成结果。'}
                </div>
              )}
              {editingItemId === selectedItem.id ? (
                <>
                  <label>
                    <span>章节标题</span>
                    <input value={editTitle} onChange={(event) => setEditTitle(event.target.value)} disabled={outlineMutationLocked || sorting} />
                  </label>
                  <div className="outline-description-edit">
                    <span>工程师编制思路与现场经验要求（正文生成将严格遵循）</span>
                    <MarkdownEditor
                      value={editDescription}
                      onChange={setEditDescription}
                      disabled={outlineMutationLocked || sorting}
                      placeholder="例如：重点突出跨河道围堰施工工艺、临近高压线防触电净距控制、机械配置表与实测实量验收指标..."
                      fullscreenTitle="编辑工程师编制思路"
                      fullscreenDescription="填写本章的编制要点、工艺路线与现场经验要求，正文生成将严格遵循。"
                    />
                  </div>
                  <div className="outline-detail-actions">
                    <button type="button" className="primary-action" onClick={() => { void saveEditing(); }} disabled={outlineMutationLocked || sorting}>保存思路</button>
                    <button type="button" className="secondary-action" onClick={() => setEditingItemId(null)}>取消</button>
                  </div>
                </>
              ) : (
                <>
                  <h3>{selectedItem.title}</h3>
                  {(() => {
                    const stat = countChapterLeafStats(selectedItem, effectiveSectionWords);
                    return (
                      <div className="mb-detail-metrics-strip">
                        <span>预计篇幅：<strong>约 {stat.estimatedPages} 页</strong></span>
                        <span>目标字数：<strong>约 {formatWanWords(stat.estimatedWords)} 万字</strong></span>
                        <span>AI 撰写节数：<strong>{stat.aiLeaves} 节</strong></span>
                      </div>
                    );
                  })()}
                  <div className="mb-engineer-note-box">
                    <span className="mb-engineer-note-label">工程师编制思路与现场经验要求</span>
                    <p>{selectedItem.description || '尚未填写具体编制思路；点击下方「编辑编制思路」可注入工艺亮点与现场经验，正文生成将严格遵循。'}</p>
                  </div>
                  {!selectedItem.children?.length && selectedItem.content_mode && (
                    <span className={`outline-content-mode-badge is-${selectedItem.content_mode}`}>{contentModeLabel(selectedItem)}</span>
                  )}
                  {!selectedItem.children?.length && selectedItem.content_mode === 'other' && selectedItem.content_mode_note && (
                    <small>{selectedItem.content_mode_note}</small>
                  )}
                  {selectedItem.source_requirement_title && (
                    <small>{hasOriginalPlan && outlineExpansionMode === 'original-only' ? '来源原方案目录' : '来源响应文件目录'}：{selectedItem.source_requirement_title}</small>
                  )}

                  {/* AI 细化子目快捷操作（拆 3-5 条 / 拆 6-10 条） */}
                  {onAiRefineChapter && (
                    <div className="mb-ai-refine-box">
                      <span className="mb-engineer-note-label">AI 按评分细则细化子目</span>
                      <div className="mb-ai-refine-actions">
                        <button
                          type="button"
                          className="secondary-action"
                          disabled={outlineMutationLocked || sorting || refiningChapterRange !== null}
                          onClick={() => void handleRefineChapter(selectedItem, '3-5')}
                        >
                          {refiningChapterRange === '3-5' ? '拆解中...' : 'AI 拆 3–5 条子目'}
                        </button>
                        <button
                          type="button"
                          className="secondary-action"
                          disabled={outlineMutationLocked || sorting || refiningChapterRange !== null}
                          onClick={() => void handleRefineChapter(selectedItem, '6-10')}
                        >
                          {refiningChapterRange === '6-10' ? '拆解中...' : 'AI 拆 6–10 条子目'}
                        </button>
                      </div>
                    </div>
                  )}

                  <div className="outline-detail-actions">
                    <button type="button" className="primary-action" onClick={() => startEditing(selectedItem)} disabled={outlineMutationLocked || sorting}>编辑编制思路</button>
                    <button type="button" className="secondary-action" onClick={() => { void addChildItem(selectedItem.id); }} disabled={outlineMutationLocked || sorting}>+ 手动子目</button>
                    <button type="button" className="danger-action" onClick={() => { void removeItem(selectedItem.id); }} disabled={outlineMutationLocked || sorting}>删除</button>
                  </div>
                </>
              )}
            </div>
          ) : (!isWebRuntime || Boolean(activeOutlineData?.outline?.length)) && (
            <div className="markdown-empty-state outline-empty-state">
              <strong>选择一个目录项</strong>
              <p>在中间目录树中选择章节后，可编辑编制思路、AI 细化子目，或切换上方标签实时预览明/暗标排版效果。</p>
            </div>
          )}
        </aside>
      </section>

      {outlineSelection && (
        <OutlineSelectionDialog
          open={selectionDialogOpen}
          selection={outlineSelection}
          saving={savingOutlineSelection}
          onDismiss={() => setSelectionDialogOpen(false)}
          onInteraction={suppressOutlineSelectionAutoConfirmation}
          onConfirm={(items, selectedIds) => { void confirmOutlineSelection(items, selectedIds); }}
        />
      )}

      <AppDialog
        open={noScoreConfirmationOpen}
        onOpenChange={setNoScoreConfirmationOpen}
        kicker="生成目录"
        title="确认无技术评分项模式"
        description="未解析到技术评分项，请您确认是否以无技术评分项模式开始编写投标文件？"
        actions={(
          <>
            <button type="button" className="secondary-action" onClick={() => {
              setNoScoreConfirmationOpen(false);
            }}>取消</button>
            <button type="button" className="primary-action" onClick={() => {
              setNoScoreConfirmationOpen(false);
              void generateOutline(true);
            }}>确认</button>
          </>
        )}
      />
    </div>
  );
}

export default OutlineEditPage;

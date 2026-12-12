import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type {
  BidEvaluationDetail,
  BidEvaluationItem,
  BidEvaluationSummary,
  BidPlanVariantSummary,
  PublicModelPreset,
  TechnicalPlanOutlineItem,
  VariantBatchTaskStatus,
  VariantComparisonMatrixEntry,
  VariantStrategySpec,
} from '../../../shared/types';
import { AppDialog, InlineSpinner, useToast } from '../../../shared/ui';
import type { TechnicalPlanState } from '../../technical-plan/types';
import BatchGenerateDialog from '../components/BatchGenerateDialog';
import EvaluationDetailPanel, { type OutlineLeafOption } from '../components/EvaluationDetailPanel';

interface AiEvaluationPageProps {
  onOpenWorkbench?: () => void;
  onOpenEngineerAssist?: () => void;
}

interface PendingFixRequest {
  evaluationId: string;
  evaluationVariantId?: string | null;
  evaluationVariantName: string;
  item: BidEvaluationItem;
  sectionId: string;
}

const MAX_VARIANTS = 1000;

function collectOutlineLeaves(items?: TechnicalPlanOutlineItem[] | null): OutlineLeafOption[] {
  if (!items || items.length === 0) return [];
  const out: OutlineLeafOption[] = [];
  const walk = (nodes: TechnicalPlanOutlineItem[]) => {
    for (const node of nodes) {
      if (node.children && node.children.length > 0) {
        walk(node.children);
        continue;
      }
      if (!node.content_mode || node.content_mode === 'ai-generate') {
        out.push({ id: node.id, title: node.title || node.id });
      }
    }
  };
  walk(items);
  return out;
}

function countStateContentWords(state: TechnicalPlanState | null): number {
  if (!state) return 0;
  let total = 0;
  const sections = state.contentGenerationSections || {};
  for (const sec of Object.values(sections)) {
    const text = sec?.content?.trim();
    if (text) total += text.replace(/\s+/g, '').length;
  }
  if (total > 0) return total;
  const walk = (nodes?: TechnicalPlanOutlineItem[] | null) => {
    if (!nodes) return;
    for (const node of nodes) {
      if (node.content?.trim()) total += node.content.trim().length;
      if (node.children?.length) walk(node.children);
    }
  };
  walk(state.outlineData?.outline);
  return total;
}

function formatModelPresetLabel(presetId: string | undefined, presets: PublicModelPreset[]): string {
  if (!presetId) return '默认模型';
  const matched = presets.find((p) => p.id === presetId);
  return matched ? matched.label : '默认模型';
}

function formatModeLabel(mode?: string): string {
  return mode === 'blind' ? '暗标' : '明标';
}

export default function AiEvaluationPage({
  onOpenWorkbench,
  onOpenEngineerAssist,
}: AiEvaluationPageProps) {
  const { showToast } = useToast();

  const [initialLoading, setInitialLoading] = useState(true);
  const [planState, setPlanState] = useState<TechnicalPlanState | null>(null);
  const [variants, setVariants] = useState<BidPlanVariantSummary[]>([]);
  const [batchTask, setBatchTask] = useState<VariantBatchTaskStatus | null>(null);
  const [evaluations, setEvaluations] = useState<BidEvaluationSummary[]>([]);
  const [comparisonMatrix, setComparisonMatrix] = useState<VariantComparisonMatrixEntry[]>([]);
  const [modelPresets, setModelPresets] = useState<PublicModelPreset[]>([]);

  const [selectedEvalId, setSelectedEvalId] = useState('');
  const [selectedDetail, setSelectedDetail] = useState<BidEvaluationDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);

  // 弹窗与操作状态
  const [snapshotOpen, setSnapshotOpen] = useState(false);
  const [snapshotName, setSnapshotName] = useState('');
  const [snapshotNote, setSnapshotNote] = useState('');
  const [savingSnapshot, setSavingSnapshot] = useState(false);

  const [batchOpen, setBatchOpen] = useState(false);
  const [startingBatch, setStartingBatch] = useState(false);

  const [evalDialogOpen, setEvalDialogOpen] = useState(false);
  const [evalIncludeCurrent, setEvalIncludeCurrent] = useState(true);
  const [evalSelectedVariantIds, setEvalSelectedVariantIds] = useState<string[]>([]);
  const [startingEval, setStartingEval] = useState(false);

  const [activatingId, setActivatingId] = useState('');
  const [deleteTarget, setDeleteTarget] = useState<BidPlanVariantSummary | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [pendingFix, setPendingFix] = useState<PendingFixRequest | null>(null);
  const [fixCustomNote, setFixCustomNote] = useState('');
  const [submittingFix, setSubmittingFix] = useState(false);
  const [applyingItemId, setApplyingItemId] = useState('');
  const [recentAdjustedSectionId, setRecentAdjustedSectionId] = useState('');

  const selectedEvalIdRef = useRef(selectedEvalId);
  selectedEvalIdRef.current = selectedEvalId;

  const loadEvaluationDetail = useCallback(async (id: string, silent = false) => {
    if (!id) {
      setSelectedDetail(null);
      return;
    }
    if (!silent) setDetailLoading(true);
    try {
      const res = await window.milobid.evaluation.get(id);
      if (selectedEvalIdRef.current === id || !selectedEvalIdRef.current) {
        setSelectedDetail(res);
      }
    } catch (err) {
      if (!silent) {
        showToast(err instanceof Error ? err.message : '加载评标明细失败', 'error');
      }
    } finally {
      if (!silent) setDetailLoading(false);
    }
  }, [showToast]);

  const refreshAll = useCallback(async (opts?: { silent?: boolean; selectEvalId?: string }) => {
    try {
      const [remotePlan, variantRes, evalRes, accountRes] = await Promise.all([
        window.milobid.technicalPlan.loadState().catch(() => null),
        window.milobid.variants.list().catch(() => ({ items: [], batchTask: null })),
        window.milobid.evaluation.list().catch(() => ({ evaluations: [], comparisonMatrix: [] })),
        window.milobid.commercial?.getAccount().catch(() => null) ?? Promise.resolve(null),
      ]);
      if (remotePlan) setPlanState(remotePlan);
      if (accountRes?.modelPresets) setModelPresets(accountRes.modelPresets);
      setVariants(variantRes.items || []);
      setBatchTask(variantRes.batchTask ?? null);
      const nextEvaluations = evalRes.evaluations || [];
      setEvaluations(nextEvaluations);
      setComparisonMatrix(evalRes.comparisonMatrix || []);

      const targetEvalId =
        opts?.selectEvalId ||
        (selectedEvalIdRef.current && nextEvaluations.some((e) => e.id === selectedEvalIdRef.current)
          ? selectedEvalIdRef.current
          : nextEvaluations[0]?.id || '');

      if (targetEvalId) {
        setSelectedEvalId(targetEvalId);
        await loadEvaluationDetail(targetEvalId, Boolean(opts?.silent));
      } else {
        setSelectedEvalId('');
        setSelectedDetail(null);
      }
    } finally {
      setInitialLoading(false);
    }
  }, [loadEvaluationDetail]);

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  // 订阅 SSE 任务实时事件（多方案队列、模拟评标、评改章节修订）
  useEffect(() => {
    if (!window.milobid?.tasks?.onTaskEvent) return;
    return window.milobid.tasks.onTaskEvent((event) => {
      const task = event?.task;
      if (!task?.type) return;
      if (task.type === 'variant-batch-generation') {
        if (event.variantBatchTask) {
          setBatchTask(event.variantBatchTask);
        }
        if (task.status === 'success' || task.status === 'error') {
          showToast(
            task.status === 'success'
              ? task.message || '多策略候选方案批量生成完成'
              : task.message || '批量多方案生成部分异常',
            task.status === 'success' ? 'success' : 'error',
          );
          void refreshAll({ silent: true });
        }
        return;
      }

      if (task.type === 'bid-evaluation') {
        const evalId = Array.isArray(event.evaluationIds) ? event.evaluationIds[0] || '' : '';
        if (task.status === 'success' || task.status === 'error') {
          showToast(
            task.status === 'success'
              ? task.message || 'AI 模拟评标已完成'
              : task.message || '模拟评标未完成',
            task.status === 'success' ? 'success' : 'error',
          );
          void refreshAll({ silent: true, selectEvalId: evalId || selectedEvalIdRef.current });
        } else if (evalId && evalId === selectedEvalIdRef.current) {
          void loadEvaluationDetail(evalId, true);
        }
        return;
      }

      if (task.type === 'section-adjustment') {
        if (task.status === 'success' || task.status === 'error') {
          setApplyingItemId('');
          if (task.status === 'success') {
            const secId = event.contentSection?.id || 'done';
            setRecentAdjustedSectionId(secId);
            showToast(task.message || '对应章节已按评标建议完成 AI 优化', 'success');
            void refreshAll({ silent: true });
          } else {
            showToast(task.message || '章节 AI 优化失败', 'error');
          }
        }
      }
    });
  }, [loadEvaluationDetail, refreshAll, showToast]);

  const hasRunningEval = evaluations.some((e) => e.status === 'pending' || e.status === 'running');
  const hasRunningBatch = batchTask?.status === 'running';

  // 运行中的 3s 轮询兜底（防止 SSE 断线期间状态不刷新）
  useEffect(() => {
    if (!hasRunningEval && !hasRunningBatch && !applyingItemId) return;
    const timer = window.setInterval(() => {
      void refreshAll({ silent: true });
    }, 3000);
    return () => window.clearInterval(timer);
  }, [applyingItemId, hasRunningBatch, hasRunningEval, refreshAll]);

  const leafOptions = useMemo(
    () => collectOutlineLeaves(planState?.outlineData?.outline),
    [planState],
  );
  const currentContentWords = useMemo(
    () => countStateContentWords(planState),
    [planState],
  );
  const hasAnyContent = currentContentWords > 0 || variants.length > 0;
  const activeVariant = useMemo(
    () => variants.find((v) => v.isActive) || null,
    [variants],
  );
  const variantById = useMemo(
    () => new Map(variants.map((v) => [v.id, v])),
    [variants],
  );

  // 保存当前工作副本快照
  const handleSaveSnapshot = async () => {
    setSavingSnapshot(true);
    try {
      const res = await window.milobid.variants.snapshot({
        name: snapshotName.trim(),
        strategyNote: snapshotNote.trim(),
      });
      setSnapshotOpen(false);
      setSnapshotName('');
      setSnapshotNote('');
      showToast(`已保存候选方案快照「${res.variant.name}」`, 'success');
      await refreshAll({ silent: true });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '保存候选方案快照失败', 'error');
    } finally {
      setSavingSnapshot(false);
    }
  };

  // 提交多策略批量生成
  const handleSubmitBatchGenerate = async (payload: {
    strategies: VariantStrategySpec[];
    autoSnapshotCurrent: boolean;
  }) => {
    setStartingBatch(true);
    try {
      const res = await window.milobid.variants.batchGenerate(payload);
      setBatchTask(res.batchTask);
      setBatchOpen(false);
      showToast(`已提交 ${res.totalCount} 套策略方案到后台队列`, 'success');
      await refreshAll({ silent: true });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '提交多方案批量生成失败', 'error');
    } finally {
      setStartingBatch(false);
    }
  };

  // 快速/批量发起 AI 模拟评标
  const startEvaluation = useCallback(async (opts: { variantIds?: string[]; includeCurrent?: boolean }) => {
    setStartingEval(true);
    try {
      const res = await window.milobid.evaluation.start(opts);
      setEvalDialogOpen(false);
      setRecentAdjustedSectionId('');
      showToast(`已发起 ${res.evaluationIds.length} 项 AI 模拟评标任务`, 'success');
      await refreshAll({ silent: false, selectEvalId: res.evaluationIds[0] });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '发起模拟评标失败', 'error');
    } finally {
      setStartingEval(false);
    }
  }, [refreshAll, showToast]);

  const handleOpenEvalDialog = () => {
    setEvalIncludeCurrent(true);
    setEvalSelectedVariantIds(variants.map((v) => v.id));
    setEvalDialogOpen(true);
  };

  const handleConfirmActivate = async (variantId: string) => {
    setActivatingId(variantId);
    try {
      const res = await window.milobid.variants.activate(variantId);
      setPlanState(res.state);
      showToast(`已将「${res.variant.name}」设为主投标版本并写回工作副本`, 'success');
      await refreshAll({ silent: true });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '切换主投标版本失败', 'error');
    } finally {
      setActivatingId('');
    }
  };

  const handleDeleteVariant = async () => {
    if (!deleteTarget) return;
    setDeleting(true);
    try {
      await window.milobid.variants.delete(deleteTarget.id);
      showToast(`已删除候选方案「${deleteTarget.name}」`, 'success');
      setDeleteTarget(null);
      await refreshAll({ silent: true });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除候选方案失败', 'error');
    } finally {
      setDeleting(false);
    }
  };

  // 点击某条评分项「一键按评标建议优化对应章节」
  const handleRequestApplyFix = (item: BidEvaluationItem, targetSectionId: string) => {
    if (!selectedDetail || !targetSectionId) return;
    setFixCustomNote('');
    setPendingFix({
      evaluationId: selectedDetail.evaluation.id,
      evaluationVariantId: selectedDetail.evaluation.variantId,
      evaluationVariantName: selectedDetail.evaluation.variantName,
      item,
      sectionId: targetSectionId,
    });
  };

  const executeApplyFix = async (activateFirst: boolean) => {
    if (!pendingFix) return;
    setSubmittingFix(true);
    try {
      if (activateFirst && pendingFix.evaluationVariantId) {
        const activated = await window.milobid.variants.activate(pendingFix.evaluationVariantId);
        setPlanState(activated.state);
        showToast(`已切换「${activated.variant.name}」为主投标版，即将触发章节修订`, 'info');
      }
      setApplyingItemId(pendingFix.item.id);
      await window.milobid.evaluation.applyFix(pendingFix.evaluationId, {
        itemId: pendingFix.item.id,
        sectionId: pendingFix.sectionId,
        customNote: fixCustomNote.trim(),
      });
      setPendingFix(null);
      showToast('已启动章节 AI 定向优化任务，完成后可重新模拟评标', 'success');
    } catch (err) {
      setApplyingItemId('');
      showToast(err instanceof Error ? err.message : '触发章节优化失败', 'error');
    } finally {
      setSubmittingFix(false);
    }
  };

  const fixRequiresActivationChoice = Boolean(
    pendingFix?.evaluationVariantId && activeVariant?.id !== pendingFix.evaluationVariantId,
  );

  if (initialLoading) {
    return (
      <div className="mb-eval-page">
        <div className="mb-eval-detail-card mb-eval-loading-panel">
          <InlineSpinner />
          <span>正在加载候选方案版本库与 AI 模拟评标数据...</span>
        </div>
      </div>
    );
  }

  return (
    <div className="mb-eval-page">
      {/* 顶部英雄区与全局操作 */}
      <section className="mb-eval-hero">
        <div>
          <span className="section-kicker">AI 模拟评标 · 多方案对比择优</span>
          <h1>专家视角模拟打分与高分版本优选</h1>
          <p>
            依据阶段 2 提取的真实招标评分细则、施工图纸与工程量清单，对当前标书及各候选版本逐条预打分；识别扣分短板并支持一键定向修订对应章节。
          </p>
        </div>
        <div className="mb-eval-actions mb-eval-actions-wrap">
          <button
            type="button"
            className="secondary-action"
            onClick={() => {
              setSnapshotName(`候选快照 V${variants.length + 1}`);
              setSnapshotNote('');
              setSnapshotOpen(true);
            }}
            disabled={!currentContentWords}
          >
            保存当前稿为快照
          </button>
          <button
            type="button"
            className="secondary-action"
            onClick={() => setBatchOpen(true)}
            disabled={!leafOptions.length}
          >
            批量生成多策略方案
          </button>
          <button
            type="button"
            className="primary-action"
            onClick={handleOpenEvalDialog}
            disabled={!hasAnyContent || startingEval}
          >
            {startingEval ? '正在发起...' : '发起 AI 模拟评标'}
          </button>
        </div>
      </section>

      {!hasAnyContent && (
        <div className="mb-eval-notice is-warn">
          <span>
            当前项目尚未生成正文章节内容，暂无法执行快照与模拟评标。请先在工作台完成招标解析与章节生成。
          </span>
          {onOpenWorkbench && (
            <button type="button" className="mb-inline-btn is-primary" onClick={onOpenWorkbench}>
              前往标书工作台 →
            </button>
          )}
        </div>
      )}

      {/* 批量生成后台队列实时状态 */}
      {batchTask && (
        <section className={`mb-eval-detail-card mb-eval-batch-banner is-${batchTask.status}`}>
          <div className="mb-eval-batch-head">
            <div>
              <strong>多策略方案批量生成进度（{batchTask.completedCount}/{batchTask.totalCount}）</strong>
              <p>{batchTask.message || '后台串行队列处理中...'}</p>
            </div>
            <span className="mb-pill is-gold">{batchTask.progress}%</span>
          </div>
          <div className="mb-eval-batch-progress">
            <span style={{ width: `${Math.max(4, Math.min(100, batchTask.progress))}%` }} />
          </div>
          <div className="mb-eval-batch-items">
            {batchTask.items.map((item) => (
              <span key={item.index} className={`mb-eval-batch-chip is-${item.status}`}>
                {item.name} · {item.status === 'success' ? '完成' : item.status === 'error' ? '失败' : item.status === 'running' ? '生成中' : '排队'}
              </span>
            ))}
          </div>
        </section>
      )}

      {/* 多候选方案对比矩阵 */}
      <section className="mb-eval-matrix-section">
        <div className="mb-eval-section-head">
          <div>
            <span className="section-kicker">版本库与横向对比矩阵（不设数量上限）</span>
            <h3>当前工作副本与候选版本（已存 {variants.length} 套）</h3>
          </div>
        </div>

        <div className="mb-eval-grid">
          {comparisonMatrix.map((entry) => {
            const variantMeta = entry.variantId ? variantById.get(entry.variantId) : undefined;
            const isCurrentSelected = selectedDetail?.evaluation.id === entry.evaluationId && Boolean(entry.evaluationId);
            const hasScore = typeof entry.totalWeight === 'number' && entry.totalWeight > 0 && entry.status === 'completed';

            return (
              <article
                key={entry.targetKey}
                className={`mb-eval-card${isCurrentSelected ? ' is-selected' : ''}`}
              >
                <div className="mb-eval-card-top">
                  <strong title={entry.name}>{entry.name}</strong>
                  {entry.isActive ? (
                    <span className="mb-pill is-gold">主投标版本</span>
                  ) : entry.variantId ? (
                    <span className="mb-pill is-open">候选快照</span>
                  ) : (
                    <span className="mb-pill is-open">当前工作副本</span>
                  )}
                </div>

                <div className="mb-eval-score">
                  {entry.status === 'running' || entry.status === 'pending' ? (
                    <>
                      <span className="mb-eval-score-pending">评标中</span>
                      <small>正在核算总分</small>
                    </>
                  ) : hasScore ? (
                    <>
                      <span>{entry.totalScore?.toFixed(1)}</span>
                      <small>/ {entry.totalWeight?.toFixed(0)} 分（{entry.normalizedScore?.toFixed(1)}%）</small>
                    </>
                  ) : (
                    <>
                      <span className="mb-eval-score-empty">--</span>
                      <small>暂未完成模拟评标</small>
                    </>
                  )}
                </div>

                <div className="mb-eval-card-badges">
                  <span>{formatModelPresetLabel(entry.modelPresetId, modelPresets)}</span>
                  <span>{formatModeLabel(entry.bidFormatMode)}</span>
                  <span>{(entry.totalWords || 0).toLocaleString()} 字 / ~{entry.estimatedPages || 0} 页</span>
                  {variantMeta && (
                    <span className={variantMeta.highRiskCount > 0 ? 'is-risk' : 'is-safe'}>
                      高风险 {variantMeta.highRiskCount} / 总 {variantMeta.riskCount}
                    </span>
                  )}
                </div>

                <p className="mb-eval-card-summary">
                  {entry.overallComment || variantMeta?.strategyNote || '点击下方「模拟打分」获取专家视角逐条评分报告。'}
                </p>

                <div className="mb-eval-card-btn-row">
                  {entry.evaluationId && (
                    <button
                      type="button"
                      className="mb-inline-btn"
                      onClick={() => {
                        setSelectedEvalId(entry.evaluationId!);
                        void loadEvaluationDetail(entry.evaluationId!);
                      }}
                    >
                      查看报告
                    </button>
                  )}
                  <button
                    type="button"
                    className="mb-inline-btn is-primary"
                    disabled={startingEval || (!entry.variantId && !currentContentWords)}
                    onClick={() =>
                      void startEvaluation(
                        entry.variantId
                          ? { variantIds: [entry.variantId], includeCurrent: false }
                          : { variantIds: [], includeCurrent: true },
                      )
                    }
                  >
                    模拟打分
                  </button>
                  {entry.variantId && !entry.isActive && (
                    <button
                      type="button"
                      className="mb-inline-btn"
                      disabled={Boolean(activatingId)}
                      onClick={() => void handleConfirmActivate(entry.variantId!)}
                    >
                      {activatingId === entry.variantId ? '切换中...' : '设为主投标版'}
                    </button>
                  )}
                  {variantMeta && (
                    <button
                      type="button"
                      className="mb-inline-btn is-danger"
                      onClick={() => setDeleteTarget(variantMeta)}
                    >
                      删除
                    </button>
                  )}
                </div>
              </article>
            );
          })}
        </div>
      </section>

      {/* 历史评标记录切换条 */}
      {evaluations.length > 0 && (
        <section className="mb-eval-history-bar">
          <span>历史评标记录：</span>
          <div className="mb-eval-history-pills">
            {evaluations.map((ev) => (
              <button
                key={ev.id}
                type="button"
                className={`mb-inline-btn${selectedEvalId === ev.id ? ' is-active' : ''}`}
                onClick={() => {
                  setSelectedEvalId(ev.id);
                  void loadEvaluationDetail(ev.id);
                }}
              >
                {ev.variantName}
                {ev.status === 'completed'
                  ? ` · ${ev.totalScore.toFixed(1)}/${ev.totalWeight.toFixed(0)}`
                  : ev.status === 'running' || ev.status === 'pending'
                    ? ' · 评标中'
                    : ' · 异常'}
              </button>
            ))}
          </div>
        </section>
      )}

      {/* 选定评标报告逐条明细与工程合理性面板 */}
      <EvaluationDetailPanel
        detail={selectedDetail}
        loading={detailLoading}
        leafOptions={leafOptions}
        applyingItemId={applyingItemId}
        recentAdjustedSectionId={recentAdjustedSectionId}
        onRetryEvaluation={(ev) =>
          void startEvaluation(
            ev.variantId
              ? { variantIds: [ev.variantId], includeCurrent: false }
              : { variantIds: [], includeCurrent: true },
          )
        }
        onApplyFix={handleRequestApplyFix}
        onReEvaluateAfterFix={() =>
          void startEvaluation(
            selectedDetail?.evaluation.variantId
              ? { variantIds: [selectedDetail.evaluation.variantId], includeCurrent: false }
              : { variantIds: [], includeCurrent: true },
          )
        }
      />

      {/* 1. 保存当前稿快照弹窗 */}
      <AppDialog
        open={snapshotOpen}
        onOpenChange={setSnapshotOpen}
        preventClose={savingSnapshot}
        kicker="版本快照"
        title="保存当前工作副本为候选方案"
        description="保存当前目录树、正文与一致性风险统计；后续在工作台继续改稿时，可随时通过「设为主投标版」一键恢复本快照。"
        actions={
          <>
            <button
              type="button"
              className="secondary-action"
              onClick={() => setSnapshotOpen(false)}
              disabled={savingSnapshot}
            >
              取消
            </button>
            <button
              type="button"
              className="primary-action"
              onClick={() => void handleSaveSnapshot()}
              disabled={savingSnapshot}
            >
              {savingSnapshot ? '正在保存...' : '确认保存快照'}
            </button>
          </>
        }
      >
        <div className="mb-eval-dialog-form">
          <label>
            <span>候选方案名称</span>
            <input
              type="text"
              value={snapshotName}
              disabled={savingSnapshot}
              onChange={(e) => setSnapshotName(e.target.value)}
              placeholder="例如：初稿基线版 / 深化安全专篇版"
            />
          </label>
          <label>
            <span>策略备注（选填）</span>
            <textarea
              rows={3}
              value={snapshotNote}
              disabled={savingSnapshot}
              onChange={(e) => setSnapshotNote(e.target.value)}
              placeholder="记录本版本突出的施工部署思路、目标页数或评标重点..."
            />
          </label>
        </div>
      </AppDialog>

      {/* 2. 多策略批量生成弹窗 */}
      <BatchGenerateDialog
        open={batchOpen}
        onOpenChange={setBatchOpen}
        existingVariantCount={variants.length}
        maxVariants={MAX_VARIANTS}
        defaultFormatMode={planState?.bidFormatMode === 'blind' ? 'blind' : 'open'}
        defaultModelPresetId={planState?.modelPresetId || ''}
        modelPresets={modelPresets}
        submitting={startingBatch}
        onSubmit={handleSubmitBatchGenerate}
      />

      {/* 3. 发起 AI 模拟评标选择范围弹窗 */}
      <AppDialog
        open={evalDialogOpen}
        onOpenChange={setEvalDialogOpen}
        preventClose={startingEval}
        kicker="AI 模拟评标"
        title="选择本次需要参与模拟打分的版本"
        description="系统将抽取统一招标评分细则，结合施工图纸与工程量清单，依次为选中的全部版本逐项打分并生成横向对比矩阵。"
        actions={
          <>
            <button
              type="button"
              className="secondary-action"
              onClick={() => setEvalDialogOpen(false)}
              disabled={startingEval}
            >
              取消
            </button>
            <button
              type="button"
              className="primary-action"
              disabled={startingEval || (!evalIncludeCurrent && evalSelectedVariantIds.length === 0)}
              onClick={() =>
                void startEvaluation({
                  includeCurrent: evalIncludeCurrent,
                  variantIds: evalSelectedVariantIds,
                })
              }
            >
              {startingEval ? '正在发起...' : '开始模拟评标'}
            </button>
          </>
        }
      >
        <div className="mb-eval-dialog-checklist">
          <label className="mb-eval-checkbox-label">
            <input
              type="checkbox"
              checked={evalIncludeCurrent}
              disabled={startingEval || !currentContentWords}
              onChange={(e) => setEvalIncludeCurrent(e.target.checked)}
            />
            <span>当前工作副本（{(currentContentWords || 0).toLocaleString()} 字）</span>
          </label>
          {variants.map((variant) => (
            <label key={variant.id} className="mb-eval-checkbox-label">
              <input
                type="checkbox"
                checked={evalSelectedVariantIds.includes(variant.id)}
                disabled={startingEval}
                onChange={(e) => {
                  if (e.target.checked) {
                    setEvalSelectedVariantIds((prev) => [...prev, variant.id]);
                  } else {
                    setEvalSelectedVariantIds((prev) => prev.filter((id) => id !== variant.id));
                  }
                }}
              />
              <span>
                {variant.name}（{formatModelPresetLabel(variant.modelPresetId, modelPresets)} · {(variant.totalWords || 0).toLocaleString()} 字）
              </span>
            </label>
          ))}
        </div>
      </AppDialog>

      {/* 4. 采纳评标建议并修订章节确认弹窗（含非激活版本防护） */}
      <AppDialog
        open={Boolean(pendingFix)}
        onOpenChange={(open) => {
          if (!open && !submittingFix) setPendingFix(null);
        }}
        preventClose={submittingFix}
        kicker="评改闭环修订"
        title={`按评标建议优化：${pendingFix?.item.criterionTitle || ''}`}
        description="系统将把本次评标的扣分原因与提分建议自动注入小节 AI 修订任务，保留暗标/图表现状要求并精确补充工程定量指标。"
        actions={
          fixRequiresActivationChoice ? (
            <>
              <button
                type="button"
                className="secondary-action"
                onClick={() => setPendingFix(null)}
                disabled={submittingFix}
              >
                取消
              </button>
              <button
                type="button"
                className="secondary-action"
                onClick={() => void executeApplyFix(false)}
                disabled={submittingFix}
              >
                仅改当前工作副本
              </button>
              <button
                type="button"
                className="primary-action"
                onClick={() => void executeApplyFix(true)}
                disabled={submittingFix}
              >
                {submittingFix ? '正在切换并启动...' : '先设为主投标版再修订'}
              </button>
            </>
          ) : (
            <>
              <button
                type="button"
                className="secondary-action"
                onClick={() => setPendingFix(null)}
                disabled={submittingFix}
              >
                取消
              </button>
              <button
                type="button"
                className="primary-action"
                onClick={() => void executeApplyFix(false)}
                disabled={submittingFix}
              >
                {submittingFix ? '正在启动修订...' : '确认启动 AI 章节优化'}
              </button>
            </>
          )
        }
      >
        <div className="mb-eval-dialog-form">
          {fixRequiresActivationChoice && (
            <div className="mb-eval-warning-box">
              <strong>非当前激活版本提示：</strong>
              该报告所属版本为「{pendingFix?.evaluationVariantName}」，与当前激活版本（{activeVariant?.name || '当前工作副本'}）不同。
              建议先将其设为「主投标版本」，以确保待优化章节与评标上下文一致。
            </div>
          )}
          <label>
            <span>补充修订要求（选填）</span>
            <textarea
              rows={3}
              value={fixCustomNote}
              disabled={submittingFix}
              onChange={(e) => setFixCustomNote(e.target.value)}
              placeholder="例如：请重点补充基坑支护监测频率表格与雨季抽水机具体型号参数..."
            />
          </label>
        </div>
      </AppDialog>

      {/* 5. 删除候选方案二次确认 */}
      <AppDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open && !deleting) setDeleteTarget(null);
        }}
        preventClose={deleting}
        kicker="删除确认"
        title={`删除候选方案「${deleteTarget?.name || ''}」`}
        description="删除后该方案的目录正文快照及其关联历史评标记录将被永久清理（不影响当前正在编辑的工作副本）。"
        actions={
          <>
            <button
              type="button"
              className="secondary-action"
              onClick={() => setDeleteTarget(null)}
              disabled={deleting}
            >
              取消
            </button>
            <button
              type="button"
              className="primary-action"
              onClick={() => void handleDeleteVariant()}
              disabled={deleting}
            >
              {deleting ? '正在删除...' : '确认删除'}
            </button>
          </>
        }
      />
    </div>
  );
}

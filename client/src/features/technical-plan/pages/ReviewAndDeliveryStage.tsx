import { useCallback, useEffect, useMemo, useState } from 'react';
import type { BidEvaluationSummary, BidPlanVariantSummary, CommercialAccountView } from '../../../shared/types';
import { ProgressBar } from '../../../shared/ui';
import type { BidFormatMode, ContentConsistencyIssue, ResolvedConsistencyIssueRecord } from '../types';
import type { SectionId } from '../../../shared/types/navigation';
import { estimatePagesFromWords, formatWanWords } from '../services/milobidV2Helpers';

export interface ActiveConsistencyFixView {
  issueKeys: string[];
  taskId: string;
  taskType: 'section-adjustment' | 'bid-document-adjustment';
  progress: number;
  message: string;
  status: string;
}

interface ReviewAndDeliveryStageProps {
  checklist?: React.ReactNode;
  monochrome?: boolean;
  emailDisabled?: boolean;
  bidFormatMode: BidFormatMode;
  modelPresetId: string;
  totalWords: number;
  completedLeaves: number;
  totalLeaves: number;
  auditIssueDetails: ContentConsistencyIssue[];
  auditIssueFallbackTexts: string[];
  resolvedIssues?: Record<string, ResolvedConsistencyIssueRecord>;
  activeFix?: ActiveConsistencyFixView | null;
  lastFixErrors?: Record<string, string>;
  hasExportedAsset: boolean;
  exportedFileName?: string;
  exportDisabled: boolean;
  exporting: boolean;
  fixingIssueKey: string | null;
  onLocateSection: (sectionId: string) => void;
  onAiFixIssue: (issue: ContentConsistencyIssue, key: string) => Promise<void> | void;
  onAiBatchFixIssues?: (issues: Array<ContentConsistencyIssue & { key: string }>) => Promise<void> | void;
  onMarkIssueResolvedManually?: (issue: ContentConsistencyIssue & { key: string }) => Promise<void> | void;
  onNavigateSection?: (section: SectionId) => void;
  onExportWord: () => void;
  onDownloadWord?: () => void;
  onPreviewPdf: () => void;
  onOpenEmailDelivery: () => void;
  onOpenEngineerAssist?: () => void;
  onOpenMembership?: () => void;
  boundChartCount?: number;
  commercialAccount?: CommercialAccountView | null;
  unlockingExport?: boolean;
  onUnlockExport?: () => void;
  onOpenScheduleChart?: () => void;
  onOpenSiteLayoutChart?: () => void;
  onBackToContent: () => void;
}

const SEVERITY_LABELS: Record<'high' | 'medium' | 'low', string> = {
  high: '高风险',
  medium: '中风险',
  low: '低风险',
};

function formatResolvedTime(iso?: string) {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  return new Date(ts).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false });
}

export default function ReviewAndDeliveryStage({
  bidFormatMode, checklist, emailDisabled, monochrome,
  modelPresetId,
  totalWords,
  completedLeaves,
  totalLeaves,
  auditIssueDetails,
  auditIssueFallbackTexts,
  resolvedIssues = {},
  activeFix = null,
  lastFixErrors = {},
  hasExportedAsset,
  exportedFileName,
  exportDisabled,
  exporting,
  fixingIssueKey,
  onLocateSection,
  onAiFixIssue,
  onAiBatchFixIssues,
  onMarkIssueResolvedManually,
  onNavigateSection,
  onExportWord,
  onDownloadWord,
  onPreviewPdf,
  onOpenEmailDelivery,
  onOpenEngineerAssist,
  onOpenMembership,
  boundChartCount = 0,
  commercialAccount = null,
  unlockingExport = false,
  onUnlockExport,
  onOpenScheduleChart,
  onOpenSiteLayoutChart,
  onBackToContent,
}: ReviewAndDeliveryStageProps) {
  const [severityFilter, setSeverityFilter] = useState<'all' | 'high' | 'medium' | 'low' | 'resolved'>('all');
  const [variants, setVariants] = useState<BidPlanVariantSummary[]>([]);
  const [evaluations, setEvaluations] = useState<BidEvaluationSummary[]>([]);

  const loadStage5VariantStats = useCallback(async () => {
    try {
      const [varRes, evalRes] = await Promise.all([
        window.milobid?.variants?.list().catch(() => ({ items: [] })),
        window.milobid?.evaluation?.list().catch(() => ({ evaluations: [] })),
      ]);
      if (varRes?.items) setVariants(varRes.items);
      if (evalRes?.evaluations) setEvaluations(evalRes.evaluations);
    } catch {
      // 忽略首次加载静默异常
    }
  }, []);

  useEffect(() => {
    void loadStage5VariantStats();
  }, [loadStage5VariantStats, totalWords, completedLeaves]);

  useEffect(() => {
    if (!window.milobid?.tasks?.onTaskEvent) return;
    return window.milobid.tasks.onTaskEvent((event) => {
      const taskType = event?.task?.type;
      if (taskType === 'bid-evaluation' || taskType === 'variant-batch-generation') {
        void loadStage5VariantStats();
      }
    });
  }, [loadStage5VariantStats]);

  const activeVariant = useMemo(
    () => variants.find((v) => v.isActive) || null,
    [variants],
  );
  const latestEval = evaluations[0] || null;
  const evalRunning = evaluations.some((e) => e.status === 'pending' || e.status === 'running');

  const normalizedIssues = useMemo<Array<ContentConsistencyIssue & { key: string }>>(() => {
    if (auditIssueDetails.length > 0) {
      return auditIssueDetails.map((issue, idx) => ({
        ...issue,
        key: `${issue.severity}-${issue.subject}-${idx}`,
      }));
    }
    return auditIssueFallbackTexts.map((text, idx) => ({
      key: `fallback-${idx}`,
      type: 'consistency',
      severity: 'medium',
      subject: `一致性核对项 ${idx + 1}`,
      description: text,
      evidence: null,
    }));
  }, [auditIssueDetails, auditIssueFallbackTexts]);

  const unresolvedIssues = useMemo(
    () => normalizedIssues.filter((item) => !resolvedIssues[item.key]),
    [normalizedIssues, resolvedIssues],
  );
  const resolvedList = useMemo(
    () => normalizedIssues.filter((item) => Boolean(resolvedIssues[item.key])),
    [normalizedIssues, resolvedIssues],
  );
  const highRiskUnresolved = useMemo(
    () => unresolvedIssues.filter((item) => item.severity === 'high'),
    [unresolvedIssues],
  );

  const counts = useMemo(() => ({
    all: unresolvedIssues.length,
    high: highRiskUnresolved.length,
    medium: unresolvedIssues.filter((i) => i.severity === 'medium').length,
    low: unresolvedIssues.filter((i) => i.severity === 'low').length,
    resolved: resolvedList.length,
  }), [highRiskUnresolved.length, resolvedList.length, unresolvedIssues]);

  const filteredIssues = useMemo(() => {
    if (severityFilter === 'resolved') return resolvedList;
    if (severityFilter === 'all') return [...unresolvedIssues, ...resolvedList];
    return unresolvedIssues.filter((i) => i.severity === severityFilter);
  }, [resolvedList, severityFilter, unresolvedIssues]);

  const estimatedPages = estimatePagesFromWords(totalWords);
  const completionRate = totalLeaves > 0 ? Math.round((completedLeaves / totalLeaves) * 100) : 0;
  const anyFixRunning = Boolean(fixingIssueKey) || Boolean(activeFix);
  const isLockedExport = Boolean(commercialAccount?.requireUnlockPay && !commercialAccount.projectUnlocked);

  return (
    <div className="plan-step-body mb-stage5-page">
      {/* 顶部横幅：去除重复的导出主按钮，导出统一归口到右侧成品交付中心 */}
      <section className="mb-stage-banner">
        <div>
          <span className="section-kicker">质检校对与交付</span>
          <h2>检查与交付</h2>
          <p>
            先处理一致性问题，再合成检查稿。对照原文和实际成品复核后定稿。
          </p>
        </div>
        <div className="mb-stage-banner-actions">
          <button type="button" className="secondary-action" onClick={onBackToContent}>
            ← 返回正文编辑
          </button>
        </div>
      </section>

      {/* 顶部总览指标条 */}
      <section className="mb-delivery-kpi-strip" aria-label="成稿质量概览">
        <div className="mb-kpi-tile">
          <span>成稿完成度</span>
          <strong>{completedLeaves} / {totalLeaves} 节 ({completionRate}%)</strong>
        </div>
        <div className="mb-kpi-tile">
          <span>当前总篇幅</span>
          <strong>约 {estimatedPages} 页（{formatWanWords(totalWords)} 万字）</strong>
        </div>
        <div className="mb-kpi-tile">
          <span>一致性待核对项</span>
          <strong className={counts.high > 0 ? 'is-danger-text' : counts.all === 0 ? 'is-ok-text' : ''}>
            {counts.all === 0
              ? (counts.resolved > 0 ? `已全部修复 (${counts.resolved} 项)` : '暂无待处理记录')
              : `${counts.all} 项待处理（高风险 ${counts.high}）`}
          </strong>
        </div>
        <div className="mb-kpi-tile">
          <span>编制模式与模型</span>
          <strong>
            {bidFormatMode === 'blind' ? '暗标模式' : '明标模式'} ·{' '}
            {commercialAccount?.modelPresets?.find((p) => p.id === modelPresetId)?.label || '默认模型'}
          </strong>
        </div>
      </section>

      <div className="mb-stage5-grid">
        {/* 左侧主区：全文一致性与合规风控面板 */}
        <section className="mb-stage5-left">
          <article className="mb-delivery-card">
            <div className="mb-delivery-card-head">
              <div>
                <span className="section-kicker">全文一致性校对</span>
                <h3>工期、工程规模与参数一致性风控</h3>
              </div>
              <div className="mb-delivery-head-right">
                {onAiBatchFixIssues && (highRiskUnresolved.length > 0 || unresolvedIssues.length > 0) && (
                  <button
                    type="button"
                    className="primary-action mb-batch-fix-btn"
                    disabled={anyFixRunning}
                    onClick={() => void onAiBatchFixIssues(highRiskUnresolved.length > 0 ? highRiskUnresolved : unresolvedIssues.slice(0, 5))}
                  >
                    {activeFix && activeFix.issueKeys.length > 1
                      ? `批量修复中 (${activeFix.progress}%)...`
                      : highRiskUnresolved.length > 0
                        ? `✨ 一键批量修复高风险 (${highRiskUnresolved.length})`
                        : `✨ 一键修复前 ${Math.min(5, unresolvedIssues.length)} 项`}
                  </button>
                )}
              </div>
            </div>

            <div className="mb-severity-filters" role="tablist" aria-label="按风险等级筛选">
              {(['all', 'high', 'medium', 'low', 'resolved'] as const).map((level) => (
                <button
                  key={level}
                  type="button"
                  role="tab"
                  aria-selected={severityFilter === level}
                  className={`mb-filter-chip is-${level}${severityFilter === level ? ' is-active' : ''}`}
                  onClick={() => setSeverityFilter(level)}
                >
                  {level === 'all'
                    ? `全部 (${normalizedIssues.length})`
                    : level === 'resolved'
                      ? `已修复 (${counts.resolved})`
                      : `${SEVERITY_LABELS[level]} (${counts[level]})`}
                </button>
              ))}
            </div>

            {/* 批量/单条全局修复运行横幅 */}
            {activeFix && (
              <div className="mb-fix-live-banner" role="status">
                <div className="mb-fix-live-head">
                  <strong>AI 正在执行一致性修订（{activeFix.issueKeys.length > 1 ? `批量 ${activeFix.issueKeys.length} 项` : '定向修复'}）</strong>
                  <span>{Math.max(5, Math.min(99, activeFix.progress))}%</span>
                </div>
                <ProgressBar value={Math.max(5, Math.min(99, activeFix.progress))} active />
                <p>{activeFix.message || '正在定位受影响章节并按统一参数口径重写对应段落，完成后将自动核销并展示变更反馈...'}</p>
              </div>
            )}

            {filteredIssues.length > 0 ? (
              <div className="mb-audit-issue-list">
                {filteredIssues.map((issue) => {
                  const firstEvidence = issue.evidence?.[0];
                  const resolvedRecord = resolvedIssues[issue.key];
                  const isThisActive = Boolean(activeFix?.issueKeys.includes(issue.key));
                  const isSubmittingThis = fixingIssueKey === issue.key;
                  const fixError = lastFixErrors[issue.key];
                  return (
                    <div
                      key={issue.key}
                      className={`mb-audit-issue-card is-${resolvedRecord ? 'resolved' : issue.severity}${isThisActive ? ' is-fixing' : ''}`}
                    >
                      <div className="mb-audit-issue-head">
                        {resolvedRecord ? (
                          <span className="mb-severity-tag is-resolved">✓ 已修复</span>
                        ) : (
                          <span className={`mb-severity-tag is-${issue.severity}`}>{SEVERITY_LABELS[issue.severity]}</span>
                        )}
                        <strong>{issue.subject}</strong>
                        {resolvedRecord?.resolvedAt && (
                          <span className="mb-resolved-time">核销于 {formatResolvedTime(resolvedRecord.resolvedAt)}</span>
                        )}
                      </div>
                      <p className="mb-audit-issue-desc">{issue.description}</p>
                      {issue.suggestion && !resolvedRecord && (
                        <p className="mb-audit-issue-suggestion">建议修订：{issue.suggestion}</p>
                      )}

                      {/* 修复中：卡片内原地实时进度条与日志 */}
                      {isThisActive && activeFix && (
                        <div className="mb-issue-progress-box" role="status">
                          <div className="mb-issue-progress-row">
                            <span>AI 正在修订对应章节...</span>
                            <strong>{Math.max(5, Math.min(99, activeFix.progress))}%</strong>
                          </div>
                          <ProgressBar value={Math.max(5, Math.min(99, activeFix.progress))} active />
                          <small>{activeFix.message || '正在同步更新冲突段落与 Word 缓存'}</small>
                        </div>
                      )}

                      {/* 修复完成：原地反馈摘要 */}
                      {resolvedRecord && (
                        <div className="mb-issue-resolved-feedback" role="status">
                          <strong>修订反馈：</strong>
                          <span>{resolvedRecord.summary}</span>
                        </div>
                      )}

                      {/* 修复失败：清晰错误提示 */}
                      {!resolvedRecord && fixError && !isThisActive && (
                        <div className="mb-issue-error-feedback" role="alert">
                          上次修复未完成：{fixError}
                        </div>
                      )}

                      {issue.evidence && issue.evidence.length > 0 && (
                        <div className="mb-audit-evidence-list">
                          {issue.evidence.slice(0, 3).map((ev, idx) => (
                            <button
                              key={`${ev.sectionId}-${idx}`}
                              type="button"
                              className="mb-evidence-chip"
                              onClick={() => onLocateSection(ev.sectionId)}
                            >
                              定位：{ev.sectionTitle}{ev.quote ? ` — “${ev.quote.slice(0, 28)}${ev.quote.length > 28 ? '…' : ''}”` : ''}
                            </button>
                          ))}
                        </div>
                      )}

                      <div className="mb-audit-issue-actions">
                        {firstEvidence?.sectionId && (
                          <button
                            type="button"
                            className="secondary-action"
                            onClick={() => onLocateSection(firstEvidence.sectionId)}
                          >
                            {resolvedRecord ? '查看修订后原文' : '定位原文修订'}
                          </button>
                        )}
                        {!resolvedRecord && onMarkIssueResolvedManually && (
                          <button
                            type="button"
                            className="secondary-action"
                            disabled={anyFixRunning}
                            onClick={() => void onMarkIssueResolvedManually(issue)}
                          >
                            标记已核对
                          </button>
                        )}
                        {!resolvedRecord && (
                          <button
                            type="button"
                            className="primary-action mb-issue-fix-cta"
                            disabled={anyFixRunning}
                            onClick={() => void onAiFixIssue(issue, issue.key)}
                          >
                            {isSubmittingThis
                              ? '正在启动...'
                              : isThisActive
                                ? `修复中 ${Math.max(5, Math.min(99, activeFix?.progress || 10))}%`
                                : fixError
                                  ? '重试 AI 修复'
                                  : '✨ 一键 AI 修复'}
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            ) : (
              <div className="mb-audit-clean-state">
                <strong>
                  {counts.all === 0
                    ? (counts.resolved > 0 ? '全部一致性冲突已完成修复并核销' : '未发现全文一致性风险')
                    : severityFilter === 'resolved'
                      ? '暂无已修复记录'
                      : '当前风险级别下无待处理项'}
                </strong>
                <p>
                  {counts.all === 0
                    ? '未列出待处理问题。请对照最新招标要求复核成品。'
                    : '可切换上方筛选标签查看其他风险项或已修复记录。'}
                </p>
              </div>
            )}
          </article>

          {/* 合规快检卡片（废标项 + 暗标合规） */}
          <article className="mb-delivery-card">
            <div className="mb-delivery-card-head">
              <div>
                <span className="section-kicker">投前合规体检</span>
                <h3>专项复核工具</h3>
              </div>
            </div>
            <div className="mb-compliance-grid">
              <div className={`mb-compliance-tile${bidFormatMode === 'blind' ? ' is-highlighted' : ''}`}>
                <div className="mb-compliance-tile-head">
                  <strong>暗标合规检查</strong>
                  <span className={`mb-pill ${bidFormatMode === 'blind' ? 'is-dark' : 'is-neutral'}`}>
                    {bidFormatMode === 'blind' ? '需核对成品' : '可选核验'}
                  </span>
                </div>
                <p>
                  自动扫描投标人名称、Logo、彩色图元、页眉页脚及字体行距违禁项，支持一键合规清理。
                </p>
                {onNavigateSection && (
                  <button
                    type="button"
                    className="secondary-action"
                    onClick={() => onNavigateSection('blind-check')}
                  >
                    前往暗标合规检查 →
                  </button>
                )}
              </div>

              <div className="mb-compliance-tile">
                <div className="mb-compliance-tile-head">
                  <strong>废标项逐条排查</strong>
                  <span className="mb-pill is-indigo">强推荐</span>
                </div>
                <p>
                  对照招标文件“否决投标 / 废标条款”逐条核验签章、实质性响应、工期与质保期承诺。
                </p>
                {onNavigateSection && (
                  <button
                    type="button"
                    className="secondary-action"
                    onClick={() => onNavigateSection('rejection-check')}
                  >
                    前往废标项检查 →
                  </button>
                )}
              </div>
            </div>
          </article>
        </section>

        {/* 右侧主区：模拟评分择优与统一交付 */}
        <section className="mb-stage5-right">
          {/* 模拟评标得分卡 */}
          <article className="mb-delivery-card mb-eval-highlight-card">
            <div className="mb-delivery-card-head">
              <div>
                <span className="section-kicker">AI 模拟评标 · 多方案择优</span>
                <h3>评标专家视角预打分</h3>
              </div>
              <span className="mb-pill is-gold">
                {evalRunning
                  ? '评标中'
                  : latestEval?.status === 'completed'
                    ? `${latestEval.normalizedScore.toFixed(1)} 分（折合百分制）`
                    : '待评标'}
              </span>
            </div>
            <p className="mb-eval-card-desc">
              依据阶段 2 抽取的招标评分细则逐条模拟打分，对照图纸与工程量清单核查工程合理性，并支持多候选方案对比择优。
            </p>
            <div className="mb-eval-score-preview">
              <div>
                <span>最近模拟得分</span>
                <strong>
                  {latestEval?.status === 'completed'
                    ? `${latestEval.totalScore.toFixed(1)} / ${latestEval.totalWeight.toFixed(0)} 分`
                    : evalRunning
                      ? '正在核算评分细则...'
                      : '尚未完成模拟评标'}
                </strong>
              </div>
              <div>
                <span>候选方案 / 合理性结论</span>
                <strong>
                  {variants.length} 套候选
                  {activeVariant ? `（主版本：${activeVariant.name}）` : ''}
                  {latestEval?.status === 'completed' && latestEval.rationalityCheck?.overallVerdict
                    ? ` · ${
                        latestEval.rationalityCheck.overallVerdict === 'pass'
                          ? '指标自洽'
                          : latestEval.rationalityCheck.overallVerdict === 'risk'
                            ? '存在风险缺项'
                            : '需核对项'
                      }`
                    : ''}
                </strong>
              </div>
            </div>
            {onNavigateSection && (
              <div className="mb-eval-card-actions mb-eval-stage5-btn-group">
                <button
                  type="button"
                  className="secondary-action"
                  onClick={() => onNavigateSection('ai-evaluation')}
                >
                  前往 AI 模拟评标与择优中心 →
                </button>
              </div>
            )}
          </article>

          {/* 统一成品交付中心：合并 Word 导出与 PDF 预览的混淆流程，边界清晰 */}
          <article className="mb-delivery-card">
            <div className="mb-delivery-card-head">
              <div>
                <span className="section-kicker">成品交付中心</span>
                <h3>成品合成、排版预览与导出</h3>
              </div>
              <span className={`mb-pill ${hasExportedAsset ? 'is-stage-done' : 'is-neutral'}`}>
                {checklist ? (hasExportedAsset ? (emailDisabled ? '检查稿待复核' : '已定稿') : '待合成检查稿') : (hasExportedAsset ? '成品包已就绪' : '待合成成品')}
              </span>
            </div>

            <div className="mb-delivery-actions-stack">
              {(onOpenScheduleChart || onOpenSiteLayoutChart) && (
                <div className="mb-delivery-charts-status">
                  <div>
                    <strong>施工图件嵌入状态</strong>
                    <span>
                      {boundChartCount > 0
                        ? `已绑定 ${boundChartCount} 张图件，合成成品时自动插入对应章节（${monochrome ? '黑白或灰度' : '保留图件配色'}）。`
                        : '尚未绑定施工进度图或平面布置图，可在合成前快速编辑并绑定。'}
                    </span>
                  </div>
                  <div className="mb-delivery-chart-links">
                    {onOpenScheduleChart && (
                      <button type="button" className="mb-inline-btn" onClick={onOpenScheduleChart}>
                        施工进度图
                      </button>
                    )}
                    {onOpenSiteLayoutChart && (
                      <button type="button" className="mb-inline-btn" onClick={onOpenSiteLayoutChart}>
                        总平面布置图
                      </button>
                    )}
                  </div>
                </div>
              )}

              {hasExportedAsset ? (
                <>
                  <div className="mb-delivery-ready-box">
                    <div>
                      <strong>{checklist && emailDisabled ? '检查稿已生成，请复核后定稿' : '标书成品已生成'}</strong>
                      <span>{exportedFileName || '完整投标文件.docx'} · 支持直接下载 Word 或在线预览整本 PDF 排版</span>
                    </div>
                    <button
                      type="button"
                      className="mb-inline-btn"
                      disabled={exportDisabled || exporting}
                      onClick={onExportWord}
                      title="正文或图件有新修订后，点击重新合成最新标书成品"
                    >
                      {exporting ? '重新合成中...' : '重新合成'}
                    </button>
                  </div>

                  <div className="mb-delivery-split-primary">
                    {isLockedExport && onUnlockExport ? (
                      <button
                        type="button"
                        className="primary-action mb-delivery-primary-btn"
                        disabled={unlockingExport}
                        onClick={onUnlockExport}
                      >
                        {unlockingExport ? '正在解锁…' : `解锁并下载完整 Word（消耗 ${commercialAccount?.unlockCost ?? 1} 点）`}
                      </button>
                    ) : (
                      <button
                        type="button"
                        className="primary-action mb-delivery-primary-btn"
                        disabled={exportDisabled || exporting}
                        onClick={onDownloadWord || onExportWord}
                      >
                        下载可编辑 Word（.docx）
                      </button>
                    )}
                    <button
                      type="button"
                      className="secondary-action mb-delivery-preview-btn"
                      disabled={exportDisabled || exporting}
                      onClick={onPreviewPdf}
                    >
                      在线预览整本 PDF 排版
                    </button>
                  </div>
                </>
              ) : (
                <>
                  <button
                    type="button"
                    className="primary-action mb-delivery-primary-btn"
                    disabled={exportDisabled || exporting}
                    onClick={onExportWord}
                  >
                    {exporting
                      ? '正在合成标书成品包（Word + PDF 预览）...'
                      : isLockedExport
                        ? `合成试看版成品（开放前 ${commercialAccount?.previewPageLimit ?? 15} 页预览）`
                        : checklist ? '合成检查稿（Word + PDF 排版预览）' : '一键合成标书成品（Word + PDF 排版预览）'}
                  </button>
                  <p className="mb-delivery-package-hint">
                    {checklist ? "先预览或下载检查稿。未选专用模板时，使用默认排版叠加已确认的格式要求。定稿后可发送邮件。" : "合成后可预览 PDF 或下载可编辑 Word。"}
                  </p>
                </>
              )}

              {checklist}
              <div className="mb-delivery-secondary-grid">
                <button
                  type="button"
                  className="secondary-action"
                  disabled={emailDisabled} title={emailDisabled ? "请先复核本版成品并定稿" : undefined}
                  onClick={onOpenEmailDelivery}
                >
                  发送成品至邮箱
                </button>
                {onOpenEngineerAssist && (
                  <button
                    type="button"
                    className="secondary-action"
                    onClick={onOpenEngineerAssist}
                  >
                    请工程师把关修订
                  </button>
                )}
              </div>
            </div>

            {/* 会员解锁状态条 */}
            <div className={`mb-unlock-status-bar${isLockedExport ? ' is-locked' : ''}`}>
              <div>
                {commercialAccount?.requireUnlockPay ? (
                  commercialAccount.projectUnlocked ? (
                    <>
                      <strong>完整版下载已解锁 · 余额 {commercialAccount.creditsBalance} 点</strong>
                      <span>本项目已获永久完整 Word 下载与邮箱直发授权。</span>
                    </>
                  ) : (
                    <>
                      <strong>付费交付保护 · 当前开放前 {commercialAccount.previewPageLimit} 页预览</strong>
                      <span>余额 {commercialAccount.creditsBalance} 点，消耗 {commercialAccount.unlockCost} 点解锁完整无水印 DOCX。</span>
                    </>
                  )
                ) : (
                  <>
                    <strong>完整版下载已开放{commercialAccount ? `（余额 ${commercialAccount.creditsBalance} 点）` : ''}</strong>
                    <span>当前支持直接合成、预览并导出完整可编辑 Word 成品。</span>
                  </>
                )}
              </div>
              <div className="mb-unlock-actions">
                {onOpenMembership && (
                  <button type="button" className="mb-link-chip" onClick={onOpenMembership}>
                    账户与额度
                  </button>
                )}
              </div>
            </div>
          </article>
        </section>
      </div>
    </div>
  );
}

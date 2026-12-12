import { useCallback, useEffect, useMemo, useState } from 'react';
import type { BidEvaluationSummary, BidPlanVariantSummary, CommercialAccountView } from '../../../shared/types';
import { isClosed, type SpecialSummary } from '../../quality/deliveryStatus';
import '../../quality/delivery.css';
import type { BidFormatMode, DeliveryCheck, ContentConsistencyIssue, ResolvedConsistencyIssueRecord } from '../types';
import type { SectionId } from '../../../shared/types/navigation';
import { estimatePagesFromWords } from '../services/milobidV2Helpers';

export interface ActiveConsistencyFixView {
  issueKeys: string[];
  taskId: string;
  taskType: 'section-adjustment' | 'bid-document-adjustment';
  message: string;
  status: string;
}

interface ReviewAndDeliveryStageProps {
  fields?: React.ReactNode;
  check?: DeliveryCheck;
  special?: SpecialSummary;
  manualReady: boolean;
  targetPages?: number;
  limit?: number;
  requirementsReady: boolean;
  auditDone: boolean;
  onRequirements: () => void;
  onLaunchAll: () => void;
  checklist?: React.ReactNode;
  deliverySync?: 'checking' | 'ready' | 'error';
  retryDelivery?: () => void;
  quality?: React.ReactNode;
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
  blockingTask?: string;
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
  fields, check, special, manualReady, targetPages, limit, requirementsReady, auditDone, onRequirements, onLaunchAll,
  bidFormatMode, checklist, quality, emailDisabled, monochrome,
  deliverySync = 'ready', retryDelivery,
  modelPresetId,
  totalWords,
  completedLeaves,
  totalLeaves,
  auditIssueDetails,
  auditIssueFallbackTexts,
  resolvedIssues = {},
  blockingTask,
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
  }, [loadStage5VariantStats]);

  useEffect(() => {
    if (!window.milobid?.tasks?.onTaskEvent) return;
    return window.milobid.tasks.onTaskEvent((event) => {
      const taskType = event?.task?.type;
      if (event.task?.status !== 'running' && (taskType === 'bid-evaluation' || taskType === 'variant-batch-generation')) {
        void loadStage5VariantStats();
      }
    });
  }, [loadStage5VariantStats]);

  const activeVariant = useMemo(
    () => variants.find((v) => v.isActive) || null,
    [variants],
  );
  const latestEval = evaluations.find(item => item.status === 'completed') || null;
  const score = latestEval && Number.isFinite(latestEval.totalScore) && Number.isFinite(latestEval.totalWeight)
    ? `${latestEval.totalScore.toFixed(1)} / ${latestEval.totalWeight.toFixed(0)} 分`
    : latestEval && Number.isFinite(latestEval.normalizedScore) ? `${latestEval.normalizedScore.toFixed(1)} 分` : '分数待核实';
  const evalRunning = evaluations.some((e) => e.status === 'pending' || e.status === 'running');

  const normalizedIssues = useMemo<Array<ContentConsistencyIssue & { key: string }>>(() => {
    if (auditIssueDetails.length > 0) {
      return [...(check?.detectedIssues || []), ...auditIssueDetails.map((issue, idx) => ({
        ...issue,
        key: `${issue.severity}-${issue.subject}-${idx}`,
      }))];
    }
    return [...(check?.detectedIssues || []), ...auditIssueFallbackTexts.map<ContentConsistencyIssue & { key: string }>((text, idx) => ({
      key: `fallback-${idx}`,
      type: 'consistency',
      severity: 'medium',
      subject: `一致性核对项 ${idx + 1}`,
      description: text,
      evidence: null,
    }))];
  }, [auditIssueDetails, auditIssueFallbackTexts, check?.detectedIssues]);

  const unresolvedIssues = useMemo(
    () => normalizedIssues.filter((item) => !isClosed(resolvedIssues[item.key])),
    [normalizedIssues, resolvedIssues],
  );
  const resolvedList = useMemo(
    () => normalizedIssues.filter((item) => isClosed(resolvedIssues[item.key])),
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
    if (severityFilter === 'all') return unresolvedIssues;
    return unresolvedIssues.filter((i) => i.severity === severityFilter);
  }, [resolvedList, severityFilter, unresolvedIssues]);

  const estimatedPages = estimatePagesFromWords(totalWords);
  const completionRate = totalLeaves > 0 ? Math.round((completedLeaves / totalLeaves) * 100) : 0;
  const anyFixRunning = Boolean(fixingIssueKey) || Boolean(activeFix) || Boolean(blockingTask) || exportDisabled;
  const isLockedExport = Boolean(commercialAccount?.requireUnlockPay && !commercialAccount.projectUnlocked);

  const blind = bidFormatMode === 'blind';
  const missing = !totalLeaves || completedLeaves < totalLeaves;
  const current = !!check && hasExportedAsset && !check.stale;
  const measured = current ? check.pages : 0;
  const over = !!limit && measured > limit;
  const specialCurrent = current && special?.synced && special.assetId === check.assetId ? special : undefined;
  const other = (check?.fields?.length || 0) + (specialCurrent?.count || 0);
  const blockers = current ? check.blockers || [] : [];
  const fieldCount = check?.fields?.length || 0;
  const waitingForChecks = !specialCurrent?.rejectionDone || (blind && !specialCurrent.blindDone);
  const disabledReason = blockingTask ? `请等待${blockingTask}结束` : activeFix || fixingIssueKey ? '请等待当前修订结束' : exportDisabled ? '等待版本核对或当前操作结束' : '';
  const fullReason = disabledReason || (missing ? '请先完成正文' : exportDisabled ? '正在核对版本或处理其他任务'
    : !special?.synced ? '等待专项结果同步' : special.busy ? '专项检查进行中' : '');
  const status = deliverySync === 'error' ? '版本待确认' : !checklist ? hasExportedAsset ? '已生成文件' : '待合成检查稿'
    : !check || deliverySync === 'checking' && check.final ? '正在核对版本' : missing ? '正文未完成' : !requirementsReady ? '待确认招标要求'
    : counts.high ? '存在高风险' : fieldCount ? '存在待填写内容' : check.stale ? '检查稿已过期'
    : !current ? '待合成检查稿' : over || blockers.length ? '存在定稿阻碍' : counts.all ? '待处理一致性风险'
    : check.final ? isLockedExport || !commercialAccount ? '已定稿' : '可以交付' : manualReady ? '可以定稿'
    : waitingForChecks ? '待专项检查' : '待人工复核';
  const jump = (id: string) => {
    const target = document.getElementById(id);
    target?.scrollIntoView({ block: 'nearest' });
    target?.querySelector<HTMLElement>('button:not(:disabled),summary')?.focus({ preventScroll: true });
  };
  const rows = [
    { label: `正文编制 ${completedLeaves}/${totalLeaves} 节`, ok: !missing, action: onBackToContent },
    { label: requirementsReady ? '招标要求已确认' : '确认招标要求及标段', ok: requirementsReady, action: onRequirements },
    { label: !current ? check?.stale ? '重新合成过期检查稿' : '合成检查稿并核实篇幅' : over ? '超过强制页数上限' : measured ? `实测 ${measured} 页${limit ? '，未超上限' : ''}` : '人工核实计页范围', ok: current && !!measured && !over, optional: current && !measured, action: () => jump('qc-copy') },
    { label: counts.all ? `一致性 ${counts.all} 项待处理` : auditDone || counts.resolved ? '一致性已核对' : '一致性需人工核实', ok: !counts.all && (auditDone || !!counts.resolved), optional: !counts.all, action: () => { setSeverityFilter('all'); jump('qc-risks'); } },
    { label: check ? `待填写 ${fieldCount} 项` : '待填写检查待同步', ok: !!check && !fieldCount, action: () => jump('qc-fields') },
    ...(blind ? [{ label: `暗标 · ${specialCurrent?.blind || '待检查'}`, ok: !!specialCurrent?.blindDone && specialCurrent.blind === '未发现问题', optional: true, action: () => jump('qc-blind') }] : []),
    { label: `废标 · ${specialCurrent?.rejection || '待检查'}`, ok: !!specialCurrent?.rejectionDone && specialCurrent.rejection === '未发现问题', optional: true, action: () => jump('qc-rejection') },
    ...(blockers.length ? [{ label: `成品检查 ${blockers.length} 项阻碍`, ok: false, action: () => jump('qc-manual') }] : []),
    { label: check?.final ? '已复核并定稿' : current && manualReady ? '复核已勾选，待定稿' : '成品人工复核', ok: !!check?.final || current && manualReady, action: () => jump('qc-manual') },
  ];
  const batch = (highRiskUnresolved.length ? highRiskUnresolved : unresolvedIssues).slice(0, 5);
  function issueCard(issue: ContentConsistencyIssue & { key: string }) {
    const record = resolvedIssues[issue.key];
    const closed = isClosed(record);
    const active = activeFix?.issueKeys.includes(issue.key);
    const failed = !closed && (lastFixErrors[issue.key] || (record?.verification === 'failed' ? record.summary : ''));
    const label = active && activeFix ? activeFix.issueKeys.length > 1 ? '本批次修订中' : activeFix.message.includes('复核') ? '正在复核' : 'AI 修订中'
      : fixingIssueKey === issue.key ? '等待修复' : closed ? record.verification === 'verified' ? '已修复 · 复核通过' : '已人工核对'
      : failed ? '修复失败' : record ? 'AI 已修订，待复核' : '待处理';
    return <div key={issue.key} className={`mb-audit-issue-card is-${closed ? 'resolved' : issue.severity}${active ? ' is-fixing' : ''}`}>
      <div className="mb-audit-issue-head"><span className={`mb-severity-tag is-${issue.severity}`}>{SEVERITY_LABELS[issue.severity]}</span>
        <strong>{issue.subject}</strong><small title={formatResolvedTime(record?.resolvedAt)}>{label}</small>
      </div>
      <p className="mb-audit-issue-desc">{issue.description}</p>
      {issue.suggestion && !closed && <p className="mb-audit-issue-suggestion">建议修订 · {issue.suggestion}</p>}
      {!active && (failed || record) && <div className={failed ? 'mb-issue-error-feedback' : 'qc-note'}>{failed || record.summary}</div>}
      {!!issue.evidence?.length && <div className="mb-audit-evidence-list">{issue.evidence.map((ev, i) =>
        <button type="button" key={i} title={ev.quote} disabled={!ev.sectionId} className="mb-evidence-chip" onClick={() => onLocateSection(ev.sectionId)}>
          {closed ? '查看修订后正文' : '定位原文'} · {ev.sectionTitle || `章节 ${i + 1}`}
        </button>)}</div>}
      {!closed && <div className="mb-audit-issue-actions">
        {onMarkIssueResolvedManually && <button type="button" className="text-button" title={disabledReason} disabled={anyFixRunning} onClick={() => void onMarkIssueResolvedManually(issue)}>标记已核对</button>}
        <button type="button" className="secondary-action" title={disabledReason} disabled={anyFixRunning} onClick={() => void onAiFixIssue(issue, issue.key)}>{failed ? '重试 AI 修复' : 'AI 单项修复'}</button>
      </div>}
    </div>;
  }
  return (
    <div className="plan-step-body mb-stage5-page">
      <header className="qc-heading"><h2>质检与交付</h2><small>{blind ? '暗标' : '明标'} · {commercialAccount?.modelPresets?.find(p => p.id === modelPresetId)?.label || '默认模型'}</small>
        <button type="button" className="text-button" onClick={onBackToContent}>返回正文编辑</button>
      </header>
      <section className="mb-delivery-kpi-strip" aria-label="质量概览">
        <div className="mb-kpi-tile"><span>正文编制完成度</span><strong>{completedLeaves}/{totalLeaves} 节 · {completionRate}%</strong><small>仅统计正文编写</small></div>
        <div className="mb-kpi-tile"><span>标书篇幅</span><strong className={over ? 'is-danger-text' : ''}>{measured ? `实测 ${measured}` : `预计 ${estimatedPages}`} 页{targetPages ? ` / 目标 ${targetPages} 页` : ''}</strong><small>{totalWords.toLocaleString('zh-CN')} 字{limit ? ` · 强制上限 ${limit} 页` : ''}</small></div>
        <button type="button" className="mb-kpi-tile" onClick={() => { setSeverityFilter('all'); jump(counts.all ? 'qc-risks' : fieldCount ? 'qc-fields' : 'qc-special'); }}><span>待处理风险 ›</span><strong className={counts.high ? 'is-danger-text' : ''}>{counts.all + other} 项待处理</strong><small>高 {counts.high} · 中 {counts.medium} · 低 {counts.low} · 其他 {other}</small></button>
        <button type="button" className="mb-kpi-tile qc-status" onClick={() => jump('qc-prep')}><span>交付准备状态 ›</span><strong>{status}</strong><small>{checklist ? `已完成 ${rows.filter(x => x.ok).length}/${rows.length} 项` : '查看成品操作'}</small></button>
      </section>
      <div className="mb-stage5-grid">
        <section className="mb-stage5-left">
          <article className="mb-delivery-card" id="qc-risks">
            <div className="mb-delivery-card-head"><h3>全文一致性校对</h3>
              {!!batch.length && onAiBatchFixIssues && <button type="button" className="primary-action" disabled={anyFixRunning} title={disabledReason} onClick={() => void onAiBatchFixIssues(batch)}>批量修复{counts.high ? '高风险' : ''}（{batch.length}）</button>}
            </div>
            <div className="mb-severity-filters" aria-label="按风险等级筛选">
              {(['all', 'high', 'medium', 'low', 'resolved'] as const).map(level => <button type="button" key={level} aria-pressed={level === severityFilter} className={`mb-filter-chip is-${level}${severityFilter === level ? ' is-active' : ''}`} onClick={() => setSeverityFilter(level)}>
                {level === 'all' ? `全部 ${normalizedIssues.length}` : level === 'resolved' ? `已处理 ${counts.resolved}` : `${SEVERITY_LABELS[level]} ${counts[level]}`}
              </button>)}
            </div>
            <div className="mb-audit-issue-list">{filteredIssues.map(issueCard)}
              {!filteredIssues.length && <small>{counts.all || severityFilter !== 'all' ? '当前筛选下暂无项目' : !auditDone && !counts.resolved ? '暂无完整的一致性审计结果，请核实正文参数。' : '暂无待处理的一致性风险'}</small>}
            </div>
            {severityFilter === 'all' && !!counts.resolved && <details className="qc-resolved"><summary>已修复及已核对（{counts.resolved}）</summary>{resolvedList.map(issueCard)}</details>}
          </article>
          {fields}
          {quality}
        </section>
        <section className="mb-stage5-right" id="qc-prep">
          {checklist && <article className="mb-delivery-card qc-prep">
            <div className="mb-delivery-card-head"><h3>交付准备 · {rows.filter(x => x.ok).length}/{rows.length}</h3>
              <button className="primary-action" type="button" title={fullReason} disabled={!!fullReason} onClick={onLaunchAll}>一键全面质检</button>
            </div>
            <div className="qc-rows">{rows.map((row, i) => <button type="button" key={i} onClick={row.action} className={row.ok ? 'done' : row.optional ? 'optional' : 'blocking'}>
              <b>{row.ok ? '✓' : row.optional ? '○' : '!'}</b><span>{row.label}</span><small>{row.ok ? '' : row.optional ? '需核实' : '阻止定稿'}</small>
            </button>)}</div>
            {fullReason && <small>{fullReason}</small>}
          </article>}
          {/* 统一成品交付中心：合并 Word 导出与 PDF 预览的混淆流程，边界清晰 */}
          <article className="mb-delivery-card" id="qc-copy">
            <div className="mb-delivery-card-head">
              <div>
                <h3>成品合成与交付</h3>
              </div>
              <span className={`mb-pill ${hasExportedAsset && (!checklist || check?.final) && deliverySync === 'ready' ? 'is-stage-done' : 'is-neutral'}`}>
                {checklist ? status : (hasExportedAsset ? '成品包已就绪' : '待合成成品')}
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
                        : '尚未绑定图件'}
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

              {deliverySync === 'error' && (
                <div role="alert" className="mb-review-alert">
                  检查稿版本核对失败，已暂停交付。请重新核对后继续。
                  <button type="button" className="text-button" onClick={retryDelivery}>重新核对版本</button>
                </div>
              )}
              {hasExportedAsset ? (
                <>
                  <div className={`mb-delivery-ready-box${checklist && !check?.final ? ' is-draft' : ''}`}>
                    <div>
                      <strong>{checklist && emailDisabled ? '检查稿已生成，请复核后定稿' : '标书成品已生成'}</strong>
                      <span>{exportedFileName || '完整投标文件.docx'}</span>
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
                        disabled={unlockingExport || exportDisabled}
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
                        下载 Word
                      </button>
                    )}
                    <button
                      type="button"
                      className="secondary-action mb-delivery-preview-btn"
                      disabled={exportDisabled || exporting}
                      onClick={onPreviewPdf}
                    >
                      PDF 排版预览
                    </button>
                  </div>
                </>
              ) : deliverySync === 'checking' ? (
                <small>正在核对检查稿版本…</small>
              ) : deliverySync === 'ready' && (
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
                        : checklist ? '合成 Word 检查稿' : '一键合成标书成品（Word + PDF 排版预览）'}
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
                  disabled={emailDisabled || exportDisabled} title={emailDisabled ? "请先复核本版成品并定稿" : undefined}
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
                    <strong>{commercialAccount ? '完整版下载已开放' : '下载权限待同步'}{commercialAccount?.creditsBalance != null ? `（余额 ${commercialAccount.creditsBalance} 点）` : ''}</strong>
                    <span>{commercialAccount ? '支持合成、预览及导出可编辑 Word。' : '请以账户实际授权为准。'}</span>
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
          <details className="mb-delivery-card qc-eval"><summary>AI 模拟评标与多方案择优 · 建议项
            <small>{evalRunning ? '评标中' : latestEval ? `${score} · ${latestEval.rationalityCheck?.overallVerdict === 'pass' ? '指标自洽' : latestEval.rationalityCheck?.overallVerdict === 'risk' ? '存在风险缺项' : '需核对'}` : '待评标'}</small>
          </summary>
            <div className="mb-eval-score-preview">
              <div>
                <span>最近模拟得分</span>
                <strong>
                  {latestEval?.status === 'completed'
                    ? score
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
          </details>
        </section>
      </div>
    </div>
  );
}

import { useMemo, useState } from 'react';
import type {
  BidEvaluationDetail,
  BidEvaluationItem,
  MatchedBidSection,
} from '../../../shared/types';
import { AppSelect, InlineSpinner } from '../../../shared/ui';

export interface OutlineLeafOption {
  id: string;
  title: string;
}

interface EvaluationDetailPanelProps {
  detail: BidEvaluationDetail | null;
  loading: boolean;
  leafOptions: OutlineLeafOption[];
  applyingItemId: string;
  recentAdjustedSectionId?: string;
  onRetryEvaluation: (evalItem: BidEvaluationDetail['evaluation']) => void;
  onApplyFix: (item: BidEvaluationItem, targetSectionId: string) => void;
  onReEvaluateAfterFix: () => void;
}

const VERDICT_META: Record<string, { label: string; className: string }> = {
  pass: { label: '工程指标自洽', className: 'is-success' },
  warning: { label: '存在需核对项', className: 'is-warning' },
  risk: { label: '发现高风险缺项', className: 'is-danger' },
};

export default function EvaluationDetailPanel({
  detail,
  loading,
  leafOptions,
  applyingItemId,
  recentAdjustedSectionId,
  onRetryEvaluation,
  onApplyFix,
  onReEvaluateAfterFix,
}: EvaluationDetailPanelProps) {
  const [onlyDeductions, setOnlyDeductions] = useState(false);
  const [selectedSectionByItem, setSelectedSectionByItem] = useState<Record<string, string>>({});

  const items = detail?.items || [];
  const deductionItems = useMemo(
    () => items.filter((item) => item.maxScore - item.awardedScore > 0.05 || (item.deductionReasons?.length ?? 0) > 0),
    [items],
  );
  const visibleItems = onlyDeductions ? deductionItems : items;

  if (loading) {
    return (
      <section className="mb-eval-detail-card mb-eval-loading-panel">
        <InlineSpinner />
        <span>正在加载模拟评标明细与工程合理性报告...</span>
      </section>
    );
  }

  if (!detail) {
    return (
      <section className="mb-eval-detail-card mb-eval-empty-detail">
        <h3>尚未选择模拟评标报告</h3>
        <p>请点击上方「发起 AI 模拟评标」，或在左侧候选方案与历史记录中选择一次已完成的评标报告查看逐条打分详情。</p>
      </section>
    );
  }

  const { evaluation, rationalityCheck } = detail;
  const verdict = VERDICT_META[rationalityCheck?.overallVerdict || 'warning'] || VERDICT_META.warning;

  if (evaluation.status === 'pending' || evaluation.status === 'running') {
    return (
      <section className="mb-eval-detail-card mb-eval-running-panel">
        <div className="mb-eval-running-head">
          <InlineSpinner />
          <div>
            <strong>正在对「{evaluation.variantName}」执行 AI 模拟评标</strong>
            <p>系统正在对照真实招标评分细则、施工图纸要点与工程量清单对全书章节逐条核分，请稍候...</p>
          </div>
        </div>
      </section>
    );
  }

  if (evaluation.status === 'error') {
    return (
      <section className="mb-eval-detail-card mb-eval-error-panel">
        <div>
          <strong>本次模拟评标未完成（{evaluation.variantName}）</strong>
          <p>{evaluation.errorMessage || '评标引擎调用失败，请检查模型配置或稍后重试。'}</p>
        </div>
        <button
          type="button"
          className="primary-action"
          onClick={() => onRetryEvaluation(evaluation)}
        >
          重新发起模拟评标
        </button>
      </section>
    );
  }

  const getCandidateSections = (item: BidEvaluationItem): MatchedBidSection[] => {
    if (item.matchedSections && item.matchedSections.length > 0) {
      return item.matchedSections;
    }
    return leafOptions.map((opt) => ({ sectionId: opt.id, sectionTitle: opt.title }));
  };

  return (
    <div className="mb-eval-report-stack">
      {recentAdjustedSectionId && (
        <div className="mb-eval-notice is-reverify">
          <span>
            章节 AI 修订已完成，建议重新发起一次模拟评标以验证最新得分提升效果。
          </span>
          <button type="button" className="mb-inline-btn is-primary" onClick={onReEvaluateAfterFix}>
            立即复评验证 →
          </button>
        </div>
      )}

      {/* 得分总览卡 */}
      <section className="mb-eval-detail-card mb-eval-summary-banner">
        <div className="mb-eval-summary-score">
          <span className="section-kicker">{evaluation.variantName} · 模拟评标总览</span>
          <div className="mb-eval-big-score">
            <strong>{evaluation.totalScore.toFixed(1)}</strong>
            <span>/ {evaluation.totalWeight.toFixed(1)} 分</span>
            <em>折算百分制 {evaluation.normalizedScore.toFixed(1)} 分</em>
          </div>
          <p className="mb-eval-overall-comment">
            {evaluation.overallComment || '已完成全量评分细则核查与汇总。'}
          </p>
        </div>
        <div className="mb-eval-summary-meta">
          <div>
            <span>评审模型</span>
            <strong>{evaluation.modelName || '默认文本模型'}</strong>
          </div>
          <div>
            <span>扣分项数量</span>
            <strong>{deductionItems.length} / {items.length} 条</strong>
          </div>
          <div>
            <span>完成时间</span>
            <strong>
              {evaluation.completedAt
                ? new Date(evaluation.completedAt).toLocaleString('zh-CN', { hour12: false })
                : '刚刚'}
            </strong>
          </div>
        </div>
      </section>

      {/* 工程合理性核查面板 */}
      <section className="mb-eval-detail-card">
        <div className="mb-eval-section-head">
          <div>
            <span className="section-kicker">图纸 · 清单 · 工期交叉核验</span>
            <h3>工程合理性与指标自洽检查</h3>
          </div>
          <span className={`mb-pill ${verdict.className}`}>{verdict.label}</span>
        </div>

        <div className="mb-eval-rationality-grid">
          <div className="mb-eval-rationality-cell">
            <strong>施工图纸契合度</strong>
            <p>{rationalityCheck?.drawingAlignment || '未提供施工图纸或暂无显著偏差。'}</p>
          </div>
          <div className="mb-eval-rationality-cell">
            <strong>工程量清单衔接度</strong>
            <p>{rationalityCheck?.boqAlignment || '未提供工程量清单或核心分项基本覆盖。'}</p>
          </div>
          <div className="mb-eval-rationality-cell">
            <strong>工期与资源一致性</strong>
            <p>{rationalityCheck?.scheduleConsistency || '总工期与资源配置描述基本闭环。'}</p>
          </div>
        </div>

        {((rationalityCheck?.riskFlags?.length ?? 0) > 0 || (rationalityCheck?.highlights?.length ?? 0) > 0) && (
          <div className="mb-eval-findings-split">
            {(rationalityCheck?.riskFlags?.length ?? 0) > 0 && (
              <div className="mb-eval-finding-box is-risk">
                <strong>需重点整改的风险提示</strong>
                <ul>
                  {rationalityCheck.riskFlags.map((flag, i) => (
                    <li key={i}>{flag}</li>
                  ))}
                </ul>
              </div>
            )}
            {(rationalityCheck?.highlights?.length ?? 0) > 0 && (
              <div className="mb-eval-finding-box is-highlight">
                <strong>主要亮点与加分优势</strong>
                <ul>
                  {rationalityCheck.highlights.map((hl, i) => (
                    <li key={i}>{hl}</li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        )}
      </section>

      {/* 逐条评分明细 */}
      <section className="mb-eval-detail-card">
        <div className="mb-eval-section-head">
          <div>
            <span className="section-kicker">评标专家逐条打分台账</span>
            <h3>评分细则得分与评改建议（{visibleItems.length} 条）</h3>
          </div>
          <div className="mb-eval-filter-tabs">
            <button
              type="button"
              className={`mb-inline-btn${!onlyDeductions ? ' is-active' : ''}`}
              onClick={() => setOnlyDeductions(false)}
            >
              全部 ({items.length})
            </button>
            <button
              type="button"
              className={`mb-inline-btn${onlyDeductions ? ' is-active' : ''}`}
              onClick={() => setOnlyDeductions(true)}
            >
              仅看扣分项 ({deductionItems.length})
            </button>
          </div>
        </div>

        {visibleItems.length === 0 ? (
          <p className="mb-eval-remark">当前筛选条件下无扣分项。</p>
        ) : (
          <div className="mb-eval-item-list">
            {visibleItems.map((item) => {
              const ratio = item.maxScore > 0 ? Math.min(100, Math.max(0, (item.awardedScore / item.maxScore) * 100)) : 0;
              const deduction = Math.max(0, item.maxScore - item.awardedScore);
              const candidateSections = getCandidateSections(item);
              const chosenSectionId = selectedSectionByItem[item.id] || candidateSections[0]?.sectionId || '';
              const isApplying = applyingItemId === item.id;
              const toneClass = ratio >= 90 ? 'is-high' : ratio >= 70 ? 'is-mid' : 'is-low';

              return (
                <article key={item.id} className="mb-eval-item-card">
                  <div className="mb-eval-item-top">
                    <div className="mb-eval-item-title-block">
                      <span className="mb-eval-item-index">#{item.sortOrder + 1}</span>
                      <div>
                        <h4>{item.criterionTitle}</h4>
                        {item.criterionDetail && (
                          <p className="mb-eval-criterion-detail">{item.criterionDetail}</p>
                        )}
                      </div>
                    </div>
                    <div className="mb-eval-item-score-col">
                      <div className="mb-eval-item-score-num">
                        <strong>{item.awardedScore.toFixed(1)}</strong>
                        <span>/ {item.maxScore.toFixed(1)}</span>
                        {deduction > 0.05 && (
                          <em className="is-deduct">-{deduction.toFixed(1)}</em>
                        )}
                      </div>
                      <div className="mb-eval-mini-bar">
                        <span className={toneClass} style={{ width: `${ratio}%` }} />
                      </div>
                    </div>
                  </div>

                  <div className="mb-eval-item-details">
                    {(item.deductionReasons?.length ?? 0) > 0 && (
                      <div className="mb-eval-reason-block is-deduction">
                        <strong>扣分原因：</strong>
                        <ul>
                          {item.deductionReasons.map((reason, idx) => (
                            <li key={idx}>{reason}</li>
                          ))}
                        </ul>
                      </div>
                    )}
                    {(item.improvementTips?.length ?? 0) > 0 && (
                      <div className="mb-eval-reason-block is-tip">
                        <strong>提分建议：</strong>
                        <ul>
                          {item.improvementTips.map((tip, idx) => (
                            <li key={idx}>{tip}</li>
                          ))}
                        </ul>
                      </div>
                    )}
                  </div>

                  <div className="mb-eval-item-footer">
                    <div className="mb-eval-matched-sections">
                      <span>对应章节：</span>
                      {candidateSections.length > 0 ? (
                        item.matchedSections && item.matchedSections.length === 1 ? (
                          <span className="mb-eval-section-pill">
                            {item.matchedSections[0].sectionTitle}
                          </span>
                        ) : (
                          <AppSelect
                            size="sm"
                            className="mb-doc-role-select"
                            aria-label="选择对应章节"
                            value={chosenSectionId}
                            disabled={isApplying}
                            onValueChange={(val) =>
                              setSelectedSectionByItem((prev) => ({
                                ...prev,
                                [item.id]: val,
                              }))
                            }
                          >
                            {candidateSections.map((sec) => (
                              <option key={sec.sectionId} value={sec.sectionId}>
                                {sec.sectionTitle}
                              </option>
                            ))}
                          </AppSelect>
                        )
                      ) : (
                        <span className="mb-eval-remark">暂未匹配到已生成正文章节</span>
                      )}
                    </div>

                    <button
                      type="button"
                      className="primary-action mb-eval-fix-btn"
                      disabled={!chosenSectionId || Boolean(applyingItemId)}
                      onClick={() => onApplyFix(item, chosenSectionId)}
                    >
                      {isApplying ? '正在触发 AI 修订...' : '一键按评标建议优化对应章节'}
                    </button>
                  </div>
                </article>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}

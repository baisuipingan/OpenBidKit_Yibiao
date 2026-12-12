import type { ComponentProps } from 'react';
import BidAnalysisPage from './BidAnalysisPage';
import GlobalFactsPage from './GlobalFactsPage';

export type Stage2Subview = 'bid-analysis' | 'global-facts';

interface AnalysisAndFactsStageProps {
  activeSubview: Stage2Subview;
  onSubviewChange: (subview: Stage2Subview) => void;
  scoringDoneCount: number;
  scoringTotalCount: number;
  factsCount: number;
  hasLockedMetrics: boolean;
  canProceedToOutline: boolean;
  onProceedToOutline?: () => void;
  bidAnalysisProps: ComponentProps<typeof BidAnalysisPage>;
  globalFactsProps: ComponentProps<typeof GlobalFactsPage>;
}

/**
 * Stage 2 顺序式双步引导壳：
 * 2.1 招标要点与评分办法（必做） → 2.2 核心工程指标与现场条件（引导核对，防新用户漏看）。
 */
export default function AnalysisAndFactsStage({
  activeSubview,
  onSubviewChange,
  scoringDoneCount,
  scoringTotalCount,
  factsCount,
  hasLockedMetrics,
  canProceedToOutline,
  onProceedToOutline,
  bidAnalysisProps,
  globalFactsProps,
}: AnalysisAndFactsStageProps) {
  const factsReviewed = hasLockedMetrics || factsCount > 0;
  const shouldGuideToFacts = activeSubview === 'bid-analysis' && canProceedToOutline && !factsReviewed;

  return (
    <div className="mb-stage2-shell">
      <section className="mb-stage2-header" aria-label="阶段 2 顺序子步骤">
        <div className="mb-segment-tabs mb-stage2-stepper" role="tablist" aria-label="评分解析与现场参数">
          <button
            type="button"
            role="tab"
            aria-selected={activeSubview === 'bid-analysis'}
            className={`mb-segment-tab${activeSubview === 'bid-analysis' ? ' is-active' : ''}${canProceedToOutline ? ' is-done' : ''}`}
            onClick={() => onSubviewChange('bid-analysis')}
          >
            <span className="mb-segment-tab-index">{canProceedToOutline ? '✓' : '2.1'}</span>
            <div>
              <strong>第一步 · 招标要点与评分办法</strong>
              <small>必做 · 已完成 {scoringDoneCount}/{scoringTotalCount} 项解析</small>
            </div>
          </button>

          <span className="mb-stage2-arrow" aria-hidden="true">→</span>

          <button
            type="button"
            role="tab"
            aria-selected={activeSubview === 'global-facts'}
            className={`mb-segment-tab${activeSubview === 'global-facts' ? ' is-active' : ''}${factsReviewed ? ' is-done' : ''}`}
            onClick={() => onSubviewChange('global-facts')}
          >
            <span className="mb-segment-tab-index">{factsReviewed ? '✓' : '2.2'}</span>
            <div>
              <strong>第二步 · 核心指标与现场条件</strong>
              <small>
                {hasLockedMetrics
                  ? `基准已锁定 · ${factsCount} 组事实`
                  : factsCount > 0
                    ? `已提取 ${factsCount} 组事实`
                    : '推荐核对 · 锁定工期、规模与现场工况'}
              </small>
            </div>
          </button>
        </div>

        <div className="mb-stage2-header-actions">
          {shouldGuideToFacts ? (
            <>
              {onProceedToOutline && (
                <button
                  type="button"
                  className="secondary-action"
                  onClick={onProceedToOutline}
                  title="暂不录入现场条件，直接按招标评分生成大纲"
                >
                  跳过，直接生成大纲
                </button>
              )}
              <button
                type="button"
                className="primary-action mb-stage-cta"
                onClick={() => onSubviewChange('global-facts')}
              >
                下一步：核对核心指标与现场条件 →
              </button>
            </>
          ) : (
            <>
              {activeSubview === 'global-facts' && (
                <button
                  type="button"
                  className="secondary-action"
                  onClick={() => onSubviewChange('bid-analysis')}
                >
                  ← 返回评分办法
                </button>
              )}
              {onProceedToOutline && (
                <button
                  type="button"
                  className={`${canProceedToOutline ? 'primary-action' : 'secondary-action'} mb-stage-cta`}
                  disabled={!canProceedToOutline}
                  onClick={onProceedToOutline}
                  title={canProceedToOutline ? '进入阶段 3：评分大纲与版式预览' : '请先在第一步完成必填招标评分项解析'}
                >
                  下一步：生成评分大纲 →
                </button>
              )}
            </>
          )}
        </div>
      </section>

      {activeSubview === 'bid-analysis' ? (
        <BidAnalysisPage {...bidAnalysisProps} />
      ) : (
        <GlobalFactsPage {...globalFactsProps} />
      )}
    </div>
  );
}

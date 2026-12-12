import { useMemo, useState } from 'react';
import { AppDialog, useToast } from '../../../shared/ui';
import type { TechnicalPlanOutlineItem as OutlineItem } from '../../../shared/types';
import type { ScoringPointItem } from '../types';
import {
  computeScoringCoverage,
  estimatePagesFromWords,
  formatWanWords,
  WORDS_PER_STANDARD_PAGE,
} from '../services/milobidV2Helpers';

interface PageBudgetTrimDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  outline: OutlineItem[];
  sectionWords: Record<string, number>;
  currentTotalWords: number;
  scoringPoints: ScoringPointItem[];
  submitting: boolean;
  onConfirmTrim: (payload: {
    targetPages: number;
    targetWords: number;
    requirement: string;
  }) => Promise<void>;
}

function collectChapterActualWords(item: OutlineItem, sectionWords: Record<string, number>): number {
  if (!item.children?.length) {
    return sectionWords[item.id] || item.content?.length || 0;
  }
  return item.children.reduce((sum, child) => sum + collectChapterActualWords(child, sectionWords), 0);
}

function collectIds(item: OutlineItem, set = new Set<string>()) {
  set.add(item.id);
  item.children?.forEach((c) => collectIds(c, set));
  return set;
}

export default function PageBudgetTrimDialog({
  open,
  onOpenChange,
  outline,
  sectionWords,
  currentTotalWords,
  scoringPoints,
  submitting,
  onConfirmTrim,
}: PageBudgetTrimDialogProps) {
  const { showToast } = useToast();
  const currentPages = Math.max(1, estimatePagesFromWords(currentTotalWords));
  const defaultTarget = Math.max(20, Math.round(currentPages * 0.6));
  const [targetPagesInput, setTargetPagesInput] = useState(String(defaultTarget));

  const targetPages = Math.max(10, Math.min(2000, Math.round(Number(targetPagesInput) || defaultTarget)));
  const targetWords = targetPages * WORDS_PER_STANDARD_PAGE;
  const isTrim = targetPages < currentPages;

  const chapterPlans = useMemo(() => {
    const coverage = computeScoringCoverage(scoringPoints, outline);
    const rows = outline.map((chapter) => {
      const words = collectChapterActualWords(chapter, sectionWords);
      const ids = collectIds(chapter);
      const weight = coverage
        .filter((cov) => cov.matchedNodes.some((n) => ids.has(n.id)))
        .reduce((sum, cov) => sum + (Number(cov.point.weight) || 0), 0);
      return {
        id: chapter.id,
        number: chapter.number,
        title: chapter.title,
        currentWords: words,
        currentPages: estimatePagesFromWords(words),
        weight: Math.round(weight * 10) / 10,
      };
    });

    // 高分值章节保留更高占比（权重加成因子），低分/无分章节承担更多精简比例
    const weightedScores = rows.map((row) => {
      const base = Math.max(row.currentWords, WORDS_PER_STANDARD_PAGE);
      const bonus = row.weight > 0 ? 1 + Math.min(0.6, row.weight / 40) : 0.85;
      return base * bonus;
    });
    const weightedTotal = weightedScores.reduce((sum, v) => sum + v, 0) || 1;

    return rows.map((row, idx) => {
      const nextWords = Math.max(500, Math.round((targetWords * weightedScores[idx]) / weightedTotal));
      const nextPages = Math.max(1, estimatePagesFromWords(nextWords));
      const deltaPercent = row.currentWords > 0
        ? Math.round(((nextWords - row.currentWords) / row.currentWords) * 100)
        : 0;
      return {
        ...row,
        targetWords: nextWords,
        targetPages: nextPages,
        deltaPercent,
      };
    });
  }, [outline, scoringPoints, sectionWords, targetWords]);

  const quickPresets = useMemo(() => {
    const candidates = [
      { label: '极限精简 42 页', pages: 42 },
      { label: '精简 50 页', pages: 50 },
      { label: '压缩至 70%', pages: Math.max(20, Math.round(currentPages * 0.7)) },
      { label: '标准 120 页', pages: 120 },
    ];
    const seen = new Set<number>();
    return candidates.filter((item) => {
      if (seen.has(item.pages)) return false;
      seen.add(item.pages);
      return true;
    });
  }, [currentPages]);

  const handleConfirm = async () => {
    const parsed = Number(targetPagesInput);
    if (!Number.isFinite(parsed) || parsed < 10 || parsed > 2000) {
      showToast('请输入 10 至 2000 之间的目标页数', 'info');
      return;
    }
    const actionVerb = parsed < currentPages ? '精简压缩' : '扩写充实';
    const planLines = chapterPlans
      .map((row) => `- ${row.number} ${row.title}：当前约 ${row.currentPages} 页（${row.currentWords} 字）→ 目标约 ${row.targetPages} 页（约 ${row.targetWords} 字${row.weight > 0 ? `，关联评分权重 ${row.weight} 分，优先保留得分核心措施与参数表` : ''}）`)
      .join('\n');

    const requirement = [
      `请将整本技术标从当前约 ${currentPages} 页（${currentTotalWords} 字）按评分权重${actionVerb}至目标约 ${parsed} 页（目标总字数约 ${targetWords} 字，按标准图文页 ${WORDS_PER_STANDARD_PAGE} 字/页核算）。`,
      `核心原则：保留全部实质性响应条款、锁定工期/工程指标与关键评分点证据，删除重复套话与冗余铺陈。`,
      `各一级章节目标篇幅分配清单：\n${planLines}`,
    ].join('\n\n');

    await onConfirmTrim({
      targetPages: parsed,
      targetWords,
      requirement,
    });
  };

  return (
    <AppDialog
      open={open}
      onOpenChange={(next) => {
        if (!submitting) onOpenChange(next);
      }}
      kicker="按页数精准控篇"
      title="按目标页数一键精简 / 调整篇幅"
      description={`当前成稿约 ${currentPages} 页（${formatWanWords(currentTotalWords)} 万字）。输入目标页数后，系统将按各章评分权重自动计算压缩/扩写比例，保护高分章节得分密度。`}
      cardClassName="mb-page-trim-dialog"
      preventClose={submitting}
      actions={(
        <>
          <button type="button" className="secondary-action" disabled={submitting} onClick={() => onOpenChange(false)}>
            取消
          </button>
          <button type="button" className="primary-action" disabled={submitting || !outline.length} onClick={() => void handleConfirm()}>
            {submitting ? '正在提交调整任务...' : isTrim ? `确认精简至约 ${targetPages} 页` : `确认调整至约 ${targetPages} 页`}
          </button>
        </>
      )}
    >
      <div className="mb-trim-body">
        <div className="mb-trim-input-bar">
          <div className="mb-trim-current">
            <span>当前实时篇幅</span>
            <strong>约 {currentPages} 页 · {formatWanWords(currentTotalWords)} 万字</strong>
          </div>
          <span className="mb-trim-arrow" aria-hidden="true">→</span>
          <label className="mb-trim-target-field">
            <span>目标页数（页）</span>
            <input
              type="number"
              min={10}
              max={2000}
              value={targetPagesInput}
              disabled={submitting}
              onChange={(e) => setTargetPagesInput(e.target.value)}
            />
            <small>预计约 {formatWanWords(targetWords)} 万字</small>
          </label>
        </div>

        <div className="mb-trim-presets">
          {quickPresets.map((preset) => (
            <button
              key={preset.label}
              type="button"
              className={`mb-cond-tag${targetPages === preset.pages ? ' is-selected' : ''}`}
              disabled={submitting}
              onClick={() => setTargetPagesInput(String(preset.pages))}
            >
              {preset.label}
            </button>
          ))}
        </div>

        <div className="mb-trim-table-wrap">
          <table className="mb-scoring-table">
            <thead>
              <tr>
                <th>一级章节</th>
                <th>评分权重</th>
                <th>当前篇幅</th>
                <th>调整目标</th>
                <th>幅度</th>
              </tr>
            </thead>
            <tbody>
              {chapterPlans.map((row) => (
                <tr key={row.id}>
                  <td><strong>{row.number} {row.title}</strong></td>
                  <td>{row.weight > 0 ? <span className="mb-weight-badge">{row.weight} 分</span> : <span className="mb-muted-text">通用</span>}</td>
                  <td>约 {row.currentPages} 页</td>
                  <td><strong>约 {row.targetPages} 页</strong></td>
                  <td>
                    <span className={`mb-delta-pill ${row.deltaPercent < 0 ? 'is-trim' : row.deltaPercent > 0 ? 'is-expand' : ''}`}>
                      {row.deltaPercent > 0 ? `+${row.deltaPercent}%` : `${row.deltaPercent}%`}
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </AppDialog>
  );
}

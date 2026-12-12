import { AppDialog } from '../../../shared/ui';
import type { ScoringPointItem, TechnicalScoringReview } from '../types';

interface ScoringReviewDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  current: ScoringPointItem[];
  review: TechnicalScoringReview;
  disabled: boolean;
  onApply: (points: ScoringPointItem[]) => void;
}

export function formatScoringWeight(weight: number | null | undefined) {
  return weight == null ? '未单列分值' : `${weight} 分`;
}

export function ScoringReviewDialog({ open, onOpenChange, current, review, disabled, onApply }: ScoringReviewDialogProps) {
  const currentByTitle = new Map(current.map(point => [point.title.trim(), point]));
  const incomingTitles = new Set(review.points.map(point => point.title.trim()));
  const next = review.points.map(point => {
    const previous = currentByTitle.get(point.title.trim());
    return previous ? { ...point, id: previous.id, linkedNodeIds: previous.linkedNodeIds } : point;
  });
  const removed = current.filter(point => !incomingTitles.has(point.title.trim()));

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      title="核对重抽结果"
      description="使用这批评分点会更新当前草稿。保存后，新评分表生效。"
      cardClassName="mb-scoring-review-dialog"
      actions={(
        <>
          <button type="button" className="secondary-action" onClick={() => onOpenChange(false)}>保留当前</button>
          <button type="button" className="primary-action" disabled={disabled} onClick={() => onApply(next)}>应用到草稿</button>
        </>
      )}
    >
      <div className="mb-scoring-review-body">
        {review.warning && <p className="mb-scoring-warning" role="status">{review.warning}</p>}
        <div className="mb-scoring-table-wrap">
          <table className="mb-scoring-table" aria-label="重抽评分点差异">
            <thead>
              <tr><th>评分项与细则</th><th>当前分值</th><th>重抽分值</th><th>变化</th></tr>
            </thead>
            <tbody>
              {next.map(point => {
                const previous = currentByTitle.get(point.title.trim());
                const change = !previous ? '新增'
                  : previous.weight !== point.weight ? '分值变化'
                    : previous.requirement !== point.requirement ? '细则变化' : '一致';
                return (
                  <tr key={point.id}>
                    <td>
                      <strong>{point.title}</strong>
                      {point.requirement && <p>{point.requirement}</p>}
                      {previous?.requirement && previous.requirement !== point.requirement && (
                        <details><summary>查看当前细则</summary><p>{previous.requirement}</p></details>
                      )}
                      {point.reference && <small className="mb-scoring-reference">{point.reference}</small>}
                    </td>
                    <td>{previous ? formatScoringWeight(previous.weight) : '—'}</td>
                    <td>{formatScoringWeight(point.weight)}</td>
                    <td>{change}</td>
                  </tr>
                );
              })}
              {removed.map(point => (
                <tr key={`removed-${point.id}`}>
                  <td>{point.title}</td><td>{formatScoringWeight(point.weight)}</td><td>—</td><td>删除</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </AppDialog>
  );
}

import { useEffect, useState } from 'react';
import type { PublicModelPreset, VariantStrategySpec } from '../../../shared/types';
import { AppDialog, AppSelect } from '../../../shared/ui';

interface BatchGenerateDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  existingVariantCount: number;
  maxVariants: number;
  defaultFormatMode: 'open' | 'blind';
  defaultModelPresetId?: string;
  modelPresets: PublicModelPreset[];
  submitting: boolean;
  onSubmit: (payload: { strategies: VariantStrategySpec[]; autoSnapshotCurrent: boolean }) => Promise<void>;
}

const DEFAULT_STRATEGY_TEMPLATES: VariantStrategySpec[] = [
  {
    name: '方案 V1 · 综合均衡版',
    modelPresetId: '',
    focusPrompt: '全面响应招标评分细则，平衡工艺细节、工期保障与质量安全体系',
    targetPages: 0,
  },
  {
    name: '方案 V2 · 重难点工艺深化版',
    modelPresetId: '',
    focusPrompt: '重点深化施工重难点工序、关键工艺参数、图纸与工程量清单衔接细节',
    targetPages: 0,
  },
  {
    name: '方案 V3 · 工期与资源保障版',
    modelPresetId: '',
    focusPrompt: '突出关键线路工期控制、劳动力机械动态调配与现场交通环保应急预案',
    targetPages: 0,
  },
  {
    name: '方案 V4 · 精简提炼高分版',
    modelPresetId: '',
    focusPrompt: '精简冗余描述，用量化指标、对比表格与要点清单直击评分点',
    targetPages: 45,
  },
  {
    name: '方案 V5 · 精炼初稿版',
    modelPresetId: '',
    focusPrompt: '结构完整、表达精炼，快速形成可直接评审的候选稿',
    targetPages: 0,
  },
];

function createStrategiesForCount(
  count: number,
  formatMode: 'open' | 'blind',
  defaultModelPresetId = '',
): VariantStrategySpec[] {
  const safeCount = Math.max(1, Math.min(10, count));
  return Array.from({ length: safeCount }, (_, index) => {
    const preset = DEFAULT_STRATEGY_TEMPLATES[index];
    if (preset) {
      return { ...preset, modelPresetId: defaultModelPresetId, bidFormatMode: formatMode };
    }
    return {
      name: `方案 V${index + 1} · 策略增强版`,
      modelPresetId: defaultModelPresetId,
      bidFormatMode: formatMode,
      focusPrompt: `策略维度 ${index + 1}：强化工程定量指标、质量控制标准与现场特殊工况响应措施`,
      targetPages: 0,
    };
  });
}

export default function BatchGenerateDialog({
  open,
  onOpenChange,
  existingVariantCount,
  maxVariants,
  defaultFormatMode,
  defaultModelPresetId = '',
  modelPresets,
  submitting,
  onSubmit,
}: BatchGenerateDialogProps) {
  const remainingSlots = Math.max(0, maxVariants - existingVariantCount);
  const initialCount = Math.max(1, Math.min(3, remainingSlots || 1));

  const [strategies, setStrategies] = useState<VariantStrategySpec[]>(() =>
    createStrategiesForCount(initialCount, defaultFormatMode, defaultModelPresetId),
  );
  const [autoSnapshotCurrent, setAutoSnapshotCurrent] = useState(true);

  useEffect(() => {
    if (!open) return;
    const targetCount = Math.max(1, Math.min(3, remainingSlots || 1));
    setStrategies(createStrategiesForCount(targetCount, defaultFormatMode, defaultModelPresetId));
  }, [open, defaultFormatMode, defaultModelPresetId, remainingSlots]);

  const applyPresetCount = (count: number) => {
    setStrategies(createStrategiesForCount(count, defaultFormatMode, defaultModelPresetId));
  };

  const updateRow = (index: number, patch: Partial<VariantStrategySpec>) => {
    setStrategies((prev) => prev.map((item, idx) => (idx === index ? { ...item, ...patch } : item)));
  };

  const addRow = () => {
    if (strategies.length >= maxVariants) return;
    setStrategies((prev) => [
      ...prev,
      createStrategiesForCount(prev.length + 1, defaultFormatMode, defaultModelPresetId)[prev.length],
    ]);
  };

  const removeRow = (index: number) => {
    if (strategies.length <= 1) return;
    setStrategies((prev) => prev.filter((_, idx) => idx !== index));
  };

  const handleConfirm = async () => {
    const sanitized = strategies.map((item, index) => ({
      ...item,
      name: item.name.trim() || `候选方案 V${index + 1}`,
      focusPrompt: item.focusPrompt.trim(),
      targetPages: Math.max(0, Math.round(Number(item.targetPages) || 0)),
    }));
    await onSubmit({ strategies: sanitized, autoSnapshotCurrent });
  };

  const estimatedNeeded = strategies.length + (autoSnapshotCurrent ? 1 : 0);
  const willExceedLimit = existingVariantCount + estimatedNeeded > maxVariants;

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      preventClose={submitting}
      kicker="多策略批量生成"
      title="按不同策略生成候选投标方案"
      description="系统将在后台串行队列中逐套重绘 AI 章节正文，并自动保存为独立候选快照，供后续模拟评标横向对比择优。"
      cardClassName="mb-eval-batch-dialog"
      actions={
        <>
          <button
            type="button"
            className="secondary-action"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            取消
          </button>
          <button
            type="button"
            className="primary-action"
            onClick={() => void handleConfirm()}
            disabled={submitting || remainingSlots === 0 || willExceedLimit}
          >
            {submitting ? '正在提交排队...' : `开始串行生成 ${strategies.length} 套方案`}
          </button>
        </>
      }
    >
      <div className="mb-eval-dialog-body">
        <div className="mb-eval-warning-box">
          <strong>费用与耗时提醒：</strong>
          每增加 1 套方案都会重新生成全部 AI 正文章节，大模型 Token 消耗与耗时均按方案数倍增（单套通常需数分钟）。
          任务进入后台队列后可切换页面查看其他模块，进度将实时同步。
        </div>

        <div className="mb-eval-dialog-toolbar">
          <div className="mb-eval-preset-pills">
            <span>快速配置：</span>
            {[2, 3, 5].map((cnt) => (
              <button
                key={cnt}
                type="button"
                className={`mb-inline-btn${strategies.length === cnt ? ' is-active' : ''}`}
                disabled={submitting}
                onClick={() => applyPresetCount(cnt)}
              >
                {cnt} 套策略
              </button>
            ))}
          </div>
          <span className="mb-eval-slot-hint">
            当前已存 {existingVariantCount}/{maxVariants} 个版本（剩余可用 {remainingSlots} 个）
          </span>
        </div>

        {willExceedLimit && (
          <div className="mb-eval-error-inline">
            当前项目最多保留 {maxVariants} 个候选方案（当前 {existingVariantCount} 个 + 本次拟新增 {estimatedNeeded} 个超出上限），请先删除旧方案或减少生成数量/关闭自动快照。
          </div>
        )}

        <div className="mb-eval-strategy-list">
          {strategies.map((item, idx) => (
            <div key={idx} className="mb-eval-strategy-row">
              <div className="mb-eval-strategy-row-head">
                <strong>策略 #{idx + 1}</strong>
                {strategies.length > 1 && (
                  <button
                    type="button"
                    className="mb-inline-btn is-danger"
                    disabled={submitting}
                    onClick={() => removeRow(idx)}
                  >
                    移除
                  </button>
                )}
              </div>
              <div className="mb-eval-strategy-fields">
                <label>
                  <span>方案名称</span>
                  <input
                    type="text"
                    value={item.name}
                    disabled={submitting}
                    onChange={(e) => updateRow(idx, { name: e.target.value })}
                    placeholder={`方案 V${idx + 1}`}
                  />
                </label>
                <label>
                  <span>生成模型</span>
                  <AppSelect
                    value={item.modelPresetId || ''}
                    disabled={submitting}
                    aria-label="生成模型"
                    onValueChange={(val) => updateRow(idx, { modelPresetId: val })}
                  >
                    <option value="">跟随项目 / 工作区默认模型</option>
                    {modelPresets.map((preset) => (
                      <option key={preset.id} value={preset.id} disabled={!preset.available}>
                        {preset.label}{!preset.available ? '（未配 Key）' : ''}
                      </option>
                    ))}
                  </AppSelect>
                </label>
                <label>
                  <span>目标页数（0=不限）</span>
                  <input
                    type="number"
                    min={0}
                    max={500}
                    value={item.targetPages}
                    disabled={submitting}
                    onChange={(e) => updateRow(idx, { targetPages: Number(e.target.value) || 0 })}
                  />
                </label>
                <label className="is-full">
                  <span>差异化侧重点</span>
                  <textarea
                    rows={2}
                    value={item.focusPrompt}
                    disabled={submitting}
                    onChange={(e) => updateRow(idx, { focusPrompt: e.target.value })}
                    placeholder="填写希望此版本强化的评分维度、技术重点或篇幅偏好..."
                  />
                </label>
              </div>
            </div>
          ))}
        </div>

        <div className="mb-eval-dialog-footer-controls">
          <button
            type="button"
            className="secondary-action"
            onClick={addRow}
            disabled={submitting || strategies.length >= Math.max(1, remainingSlots)}
          >
            + 增加策略行
          </button>
          <label className="mb-eval-checkbox-label">
            <input
              type="checkbox"
              checked={autoSnapshotCurrent}
              disabled={submitting}
              onChange={(e) => setAutoSnapshotCurrent(e.target.checked)}
            />
            <span>生成前先将当前工作副本自动存为保护快照</span>
          </label>
        </div>
      </div>
    </AppDialog>
  );
}

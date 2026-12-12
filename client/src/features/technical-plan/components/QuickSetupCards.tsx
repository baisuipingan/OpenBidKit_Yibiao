import { useState } from 'react';
import { AppField, AppInput, AppSelect, AppTextarea, useToast } from '../../../shared/ui';
import type { OutlineWordControlOptions, PublicModelPreset } from '../../../shared/types';
import type { BidFormatMode, SchemeReview, TechnicalPlanState } from '../types';
import { buildWordControlFromTargetPages } from '../services/milobidV2Helpers';

interface Props {
  state: TechnicalPlanState;
  modelPresets: PublicModelPreset[];
  configLocked: boolean;
  onSaveBidFormatMode: (mode: BidFormatMode) => Promise<void>;
  onSaveTargetPages: (pages: number, words: OutlineWordControlOptions) => Promise<void>;
  onSaveModelPresetId: (id: string) => Promise<void>;
  onSaveReview: (patch: Partial<SchemeReview>) => Promise<void>;
}

export default function QuickSetupCards({ state, modelPresets, configLocked, onSaveBidFormatMode, onSaveTargetPages, onSaveModelPresetId, onSaveReview }: Props) {
  const { showToast } = useToast();
  const rules = state.projectFoundation?.rules;
  const [busy, setBusy] = useState(false);
  const [pages, setPages] = useState(String(state.targetPages || ''));
  const [duration, setDuration] = useState(String(state.schemeReview?.duration || ''));
  const [focus, setFocus] = useState(state.schemeReview?.focus || '');
  const save = async (action: () => Promise<void>) => {
    setBusy(true);
    try { await action(); showToast('方案设置已保存', 'success'); }
    catch (e) { showToast(e instanceof Error ? e.message : '保存失败', 'error'); }
    finally { setBusy(false); }
  };
  const submit = () => {
    const n = Number(pages);
    const days = Number(duration);
    if (!Number.isInteger(n) || n < 0 || n > (rules?.pageLimit || 2000)) return showToast('目标页数超出允许范围', 'error');
    if (!Number.isInteger(days) || days < 0 || days > 36500 || (rules?.duration && days && (days > rules.duration || (!rules.durationLimit && days !== rules.duration)))) return showToast('请核对本标段工期要求', 'error');
    void save(async () => {
      if (n !== (state.targetPages || 0)) await onSaveTargetPages(n, buildWordControlFromTargetPages(n, state.outlineWordControlOptions.sectionWords));
      await onSaveReview({ duration: days, focus });
      setPages(String(n || rules?.pageLimit || ''));
    });
  };
  const changed = Number(pages) !== (state.targetPages || 0) || Number(duration) !== (state.schemeReview?.duration || 0) || focus !== (state.schemeReview?.focus || '');
  return <section className="mb-requirements">
    <strong>本方案目标</strong>
    <div className="mb-review-line">
      <AppField label="评审方式"><AppSelect value={state.bidFormatMode || 'open'} disabled={!!rules || configLocked || busy}
        options={[{ value: 'open', label: '明标' }, { value: 'blind', label: '暗标' }]}
        onValueChange={v => void save(() => onSaveBidFormatMode(v === 'blind' ? 'blind' : 'open'))} /></AppField>
      <AppField label={rules?.pageLimit ? '目标页数 · 上限 ' + rules.pageLimit : '目标页数'}>
        <AppInput type="number" disabled={configLocked || busy} value={pages} placeholder="自动分配" min={1} max={rules?.pageLimit || 2000} onChange={e => setPages(e.target.value)} />
      </AppField>
      <AppField label="承诺工期（日历天）">
        <AppInput type="number" disabled={busy} value={duration} placeholder={rules?.duration ? String(rules.duration) + ' 天' : '待核实'} min={1} max={rules?.duration || 36500} onChange={e => setDuration(e.target.value)} />
      </AppField>
    </div>
    <AppField label="编写重点"><AppTextarea rows={3} value={focus} disabled={busy || configLocked} maxLength={3000} placeholder="本方案的施工部署、重点工序、资源安排或现场限制" onChange={e => setFocus(e.target.value)} /></AppField>
    <div className="mb-review-line mb-review-footer">
      <span>{changed ? '修改待保存' : '目标页数用于估算篇幅，最终页数以成品为准。'}</span>
      <button type="button" className="secondary-action" disabled={busy || !changed} onClick={submit}>保存方案目标</button>
    </div>
    {!!modelPresets.length && <details><summary>生成模型</summary>
      <AppSelect value={state.modelPresetId || 'default'} disabled={busy || configLocked}
        options={[{ value: 'default', label: '工作区默认' }, ...modelPresets.map(m => ({ value: m.id, label: m.label }))]}
        onValueChange={v => void save(() => onSaveModelPresetId(v === 'default' ? '' : v))} />
    </details>}
  </section>;
}

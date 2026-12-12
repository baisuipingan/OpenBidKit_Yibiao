import { WebSessionContext } from '../../../shared/bridge/webSession';
import { getProjectId } from '../../../shared/bridge/web';
import { useContext, useEffect, useState } from 'react';
import { AppSwitch, useToast } from '../../../shared/ui';
import type { DeliveryCheck, TechnicalPlanState, ScoringPointItem } from '../types';

interface Props {
  onReady: (ready: boolean) => void;
  retry: () => void;
  state: TechnicalPlanState;
  points: ScoringPointItem[];
  check?: DeliveryCheck;
  disabled: boolean;
  onUpdate: (check: DeliveryCheck) => void;
  onLocate: (id: string) => void;
}

export default function DeliveryChecklist({ retry, onReady, state, points, check, disabled, onUpdate, onLocate }: Props) {
  const { showToast } = useToast();
  const session = useContext(WebSessionContext);
  const draftKey = check?.assetId && !check.stale && !check.final
    ? ['milobid-review', session?.tenantId, session?.id, getProjectId(), state.documentId, state.projectFoundation?.sectionId, check.assetId, check.revision].join(':') : '';
  const [verified, setVerified] = useState<Record<string, boolean>>(() => {
    try { return draftKey && JSON.parse(sessionStorage.getItem(draftKey) || 'null') || {}; } catch { return {}; }
  });
  useEffect(() => {
    if (draftKey) { try { sessionStorage.setItem(draftKey, JSON.stringify(verified)); } catch { /* session storage unavailable */ } }
  }, [draftKey, verified]);
  const [busy, setBusy] = useState(false);
  const rules = state.projectFoundation?.rules;
  const items = [
    ...(rules?.risks || []).filter(r => r.scope !== '不适用').map((r, i) => ({
      id: 'risk' + i, label: r.scope + ' · ' + r.effect + ' · ' + r.text + (r.reference ? '（' + r.reference + '）' : ''),
    })),
    ...(check?.warnings || []).map((label, i) => ({ id: 'warning' + i, label })),
    { id: 'layout', label: '已核对实际分册、计页范围、模板、图件和正文承诺' },
    ...(state.bidFormatMode === 'blind' ? [{ id: 'blind', label: '已复核正文、图像、页眉页脚、批注及属性中的身份信息' }] : []),
  ];
  const pending = [...items, ...points.map(p => ({ id: 'score:' + p.id }))].filter(row => !verified[row.id]).length;
  const current = !!check?.assetId && !check.stale;
  useEffect(() => { onReady(current && (!!check?.final || pending === 0)); }, [current, check?.final, pending, onReady]);
  const toggle = (id: string, label: string) => <label key={id}><AppSwitch disabled={!current || check?.final || busy} checked={!!check?.final || !!verified[id]} onCheckedChange={v => setVerified(old => ({ ...old, [id]: v }))} />{label}</label>;
  const confirm = async () => {
    if (!current || !state.documentId || !check) return;
    setBusy(true);
    try {
      const result = await window.milobid.technicalPlan.reviewDelivery({ documentId: state.documentId, confirmAsset: check.assetId, verified: Object.keys(verified).filter(id => verified[id]) });
      onUpdate(result);
      showToast('已记录本版成品的人工复核，方案已定稿', 'success');
    } catch (e) {
      showToast(e instanceof Error ? e.message : '确认失败，请重新核对检查稿', 'error');
      retry();
    } finally { setBusy(false); }
  };
  return <section className="mb-checklist" id="qc-manual">
    <div className="mb-review-line mb-review-footer">
      <strong>人工复核 · {check?.stale ? '旧检查稿已失效' : check?.final ? '已人工复核并定稿' : current ? '待人工复核 ' + pending + ' 项' : '待合成检查稿'}</strong>
      {current && !!check?.pages && <span>实测整本 {check.pages} 页</span>}
    </div>
    {!current && <p>合成后检查实际 Word 文件。更改正文、图件、模板或招标要求后，请重新合成。</p>}
    {current && !!check?.blockers?.length && <div role="alert" className="mb-review-alert">{check.blockers.map((x, i) => <div key={i}>{x}</div>)}</div>}
    <details>
      <summary>评分响应 · {points.length} 项</summary>
      <p>关联章节有正文时列出位置。请逐项核实评分细则需要的措施、参数及图件。</p>
      {points.map(point => <div key={point.id}>
        {toggle("score:" + point.id, point.title + (point.weight == null ? '' : ' · ' + point.weight + ' 分'))}
        <p>{point.requirement}</p>
        <span>{current && check?.evidence?.[point.id]?.join('、') || '待核实正文证据'}</span>
        {point.linkedNodeIds?.map((node, i) => <button type="button" className="text-button" key={node} onClick={() => onLocate(node)}>查看关联章节 {i + 1}</button>)}
      </div>)}
    </details>
    <details open={current && !check?.final}>
      <summary>条款、格式与成品检查 · {items.length} 项</summary>
      {rules?.layout && <pre>{rules.layout}</pre>}
      {items.map(item => toggle(item.id, item.label))}
    </details>
    {current && !check?.final && <div className="mb-review-line mb-review-footer">
      <span>{disabled ? '请先完成编写、处理风险及待填写内容' : '定稿仅针对当前检查稿。'}</span>
      <button type="button" className="primary-action" disabled={busy || disabled || pending > 0 || !!check?.blockers?.length} onClick={() => void confirm()}>确认复核并定稿</button>
    </div>}
  </section>;
}

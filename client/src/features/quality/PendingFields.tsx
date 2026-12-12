import { useEffect, useRef, useState } from 'react';
import { AppDialog, AppInput, useToast } from '../../shared/ui';
import type { DeliveryField, FieldSuggestions, TechnicalPlanState } from '../technical-plan/types';
import { checkScope } from './ProjectFilePicker';

interface Props {
  fields?: DeliveryField[]; documentId: string; lot: string; disabled: boolean;
  onSaved: (state: TechnicalPlanState) => void; retry: () => void;
  onBusy: (busy: boolean) => void;
}

export default function PendingFields({ fields, documentId, lot, disabled, onSaved, onBusy, retry }: Props) {
  const [showAll, setShowAll] = useState(false);
  const [selected, select] = useState<DeliveryField>();
  const [value, setValue] = useState('');
  const [suggestions, setSuggestions] = useState<FieldSuggestions>();
  const [pending, setPending] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const { showToast } = useToast();
  const seq = useRef(0);
  const submitting = useRef(false);
  useEffect(() => () => { seq.current++; }, []);
  const list = fields || [];
  async function lookup(item: DeliveryField, rank = false) {
    const cur = ++seq.current;
    if (!rank) { select(item); setValue(''); setSuggestions(undefined); }
    setError('');
    if (!item.editable) return;
    setPending(true);
    try {
      const guard = checkScope();
      const result = await window.milobid.technicalPlan.deliveryField({ documentId, lot, fieldId: item.id, rank });
      guard();
      if (cur === seq.current) setSuggestions(result);
    } catch (e) {
      if (cur === seq.current) setError(e instanceof Error ? e.message : '读取资料失败');
    } finally { if (cur === seq.current) setPending(false); }
  }
  async function save() {
    if (!selected?.editable || !value.trim() || submitting.current || disabled) return;
    submitting.current = true;
    setSaving(true); onBusy(true); setError('');
    const guard = checkScope();
    try {
      const latest = await window.milobid.technicalPlan.fillDeliveryField({ documentId, lot, fieldId: selected.id, value: value.trim() });
      guard();
      if (latest.documentId !== documentId) throw new Error('方案已切换，请重新检查');
      onSaved(latest); select(undefined);
      showToast('已保存到源正文，正在重新检查。原检查稿及关联专项结果需更新。', 'success');
    } catch (e) { setError(e instanceof Error ? e.message : '保存失败，请重试'); }
    finally { submitting.current = false; setSaving(false); onBusy(false); }
  }
  return <article className="mb-delivery-card" id="qc-fields">
    <div className="mb-delivery-card-head"><h3>待填写内容检查</h3><span className="mb-pill">{fields ? `${list.length} 项待处理` : '待同步'}</span></div>
    {fields && !list.length && <small>当前版本未检出明确的待填写标记。</small>}
    {list.length > 0 && <div className="qc-field-list">{list.slice(0, showAll ? undefined : 3).map(item =>
      <button type="button" key={item.id} onClick={() => void lookup(item)}>
        <span><strong>{item.name}</strong><small>{item.title} · {item.location}</small></span>
        <span>{item.editable ? item.current.includes('待确认') ? '待确认' : '待填写' : '人工处理'} ›</span>
      </button>)}</div>}
    <div className="qc-actions">
      {list.length > 3 && <button type="button" className="text-button" onClick={() => setShowAll(!showAll)}>{showAll ? '收起' : `查看全部 ${list.length} 项`}</button>}
      <button type="button" className="text-button" disabled={disabled} onClick={retry}>重新检查</button>
    </div>
    <AppDialog open={!!selected} onOpenChange={open => { if (!open) { seq.current++; select(undefined); setPending(false); } }} preventClose={saving}
      title={selected?.name} kicker="待填写内容 · 定位原文" description={[selected?.title, selected?.location].join(' · ')} actions={<>
        <button type="button" className="secondary-action" disabled={saving} onClick={() => { seq.current++; select(undefined); setPending(false); }}>关闭</button>
        {selected?.editable && <button type="button" className="primary-action" disabled={pending || saving || disabled || !value.trim() || !list.some(f => f.id === selected.id)} onClick={() => void save()}>{saving ? '正在保存' : '确认写入并重新检查'}</button>}
      </>}>
      {selected && <div className="qc-field-editor">
        <blockquote>{selected.before !== undefined || selected.after !== undefined || selected.context === selected.current ? <>{selected.before}<mark>{selected.current || '空白'}</mark>{selected.after}</> : selected.context}</blockquote>
        {selected.wordLocation && selected.editable && <small>{selected.wordLocation}</small>}
        {!selected.editable ? <p>无法安全映射到可编辑正文。请按上方位置和原文在对应底稿或下载的 Word 副本中核实。离线修改不会同步至本方案，需修正源文件后重新合成。</p> : <>
          <div className="mb-delivery-card-head"><strong>已有资料</strong><button type="button" className="text-button" disabled={disabled || saving || pending || !suggestions?.choices.length} onClick={() => void lookup(selected, true)}>AI 辅助补充</button></div>
          {pending ? <small>正在匹配资料…</small> : suggestions?.choices.length ? <>
            {suggestions.note && <small>{suggestions.note}</small>}
            {suggestions.choices.map((item, i) => <button type="button" className="qc-choice" key={i} disabled={saving} onClick={() => setValue(item.value)}>
              <strong>{suggestions.best === i ? 'AI 推荐 · ' : ''}{item.value}</strong><small>{item.source}</small></button>)}
          </> : <small>未找到可靠依据，需要人工填写。</small>}
          <AppInput aria-label="填写内容" value={value} maxLength={500} placeholder="选择来源或输入已核实的内容" disabled={saving} onChange={e => setValue(e.target.value)} />
          <small>请核实资料及投标承诺。确认后仅修改这一处，暗标不得包含身份信息。</small>
        </>}
        {error && <div role="alert" className="mb-review-alert">{error}</div>}
      </div>}
    </AppDialog>
  </article>;
}

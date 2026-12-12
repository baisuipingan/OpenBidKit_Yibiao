import { useState, type ReactNode } from 'react';
import { AppField, AppInput, AppSelect, AppSwitch, AppTextarea, useToast } from '../../../shared/ui';
import type { BidRisk, CompilationRules, ProjectFoundation, TechnicalPlanState } from '../../technical-plan/types';
import { buildProjectFoundationDraft, MAX_PROJECT_FACTS_LENGTH } from '../../technical-plan/services/projectFoundation';

const panels = ['技术评分', '否决与扣分', '编制格式', '工程信息'];
const options = (values: string[]) => values.map(value => ({ value, label: value }));
const emptyRisk = (): BidRisk => ({ text: '', effect: '需复核', scope: '技术标', reference: '' });
function extractRisks(text: string): BidRisk[] {
  return text.split('\n').map(line => line.replace(/^[-*#\s]+/, '').trim())
    .filter(line => line.length > 4 && !/^(?:未提取到|未提及|未发现|没有提及|未明确)/.test(line) && /否决|废标|无效|拒绝|不予受理|不得|归零|扣分|扣\s*\d|零分|不通过|不合格/.test(line))
    .map(line => ({ ...emptyRisk(), text: line, effect: /技术.{0,8}(?:归零|零分|得0分)/.test(line) ? '技术分归零' : /否决|废标|投标无效/.test(line) ? '否决投标' : /扣分|扣\s*\d/.test(line) ? '扣分' : '需复核' }));
}

function suggest(state: TechnicalPlanState, foundation: ProjectFoundation) {
  const tasks = state.bidAnalysisTasks;
  const facts = buildProjectFoundationDraft(tasks);
  const risks = tasks.discardedBids?.content || '';
  const layout = [tasks.responseFileRequirements?.content, state.technicalScoring?.rules, risks].filter(Boolean).join('\n');
  const relevant = layout.split('\n').filter(line => /暗标|明标|匿名|字号|字体|页眉|页脚|页边距|行距|黑白|彩色|页数|\d\s*页/.test(line)).join('\n');
  const durations = [...new Set(Array.from(facts.matchAll(/(?:工期|施工周期|履约期限|实施周期)[^\d\n]{0,20}(\d{1,5})\s*(?:个)?(?:日历)?天/g), m => Number(m[1])))];
  const limits = [...new Set(Array.from(relevant.matchAll(/(?:不得超过|不超过|限|最多|上限)[^\d\n]{0,6}(\d{1,4})\s*页/g), m => Number(m[1])))];
  const blind = /暗标|匿名评审/.test(relevant);
  const rules: CompilationRules = {
    format: blind ? 'blind' : 'open', monochrome: /黑白|不得.{0,6}彩色/.test(relevant) || (blind && !/允许彩色/.test(relevant)),
    bodyFont: relevant.match(/正文.{0,12}?(仿宋|宋体|黑体|楷体)/)?.[1],
    bodySize: relevant.match(/正文.{0,18}?(小四|四号|小三|三号|五号|小五)/)?.[1],
    linePoints: Number(relevant.match(/(?:行距|固定值)[^\d\n]{0,8}(\d{1,2})\s*(?:磅|pt)/i)?.[1] || 0),
    noHeader: /(?:不设|禁止|不得|不允许|无).{0,6}页眉/.test(relevant),
    noFooter: /(?:不设|禁止|不得|不允许|无).{0,8}页脚/.test(relevant),
    noNumber: /(?:不设|禁止|不得|不允许|无).{0,8}页码/.test(relevant),
    pageLimit: limits.length === 1 ? limits[0] : 0, duration: durations.length === 1 ? durations[0] : 0,
    durationLimit: /工期.{0,8}(?:不超过|上限|以内)/.test(facts), layout: relevant.slice(0, 10000), source: '', risks: extractRisks(risks),
  };
  return { facts, risks, relevant, durations, limits, rules: foundation.rules || rules };
}

type Props = {
  state: TechnicalPlanState;
  foundation: ProjectFoundation;
  scoring: ReactNode;
  disabled: boolean;
  dirty: boolean;
  onConfirmed: (state: TechnicalPlanState) => void;
};

export default function RequirementsReview({ state, foundation, scoring, disabled, dirty, onConfirmed }: Props) {
  const { showToast } = useToast();
  const [basis] = useState(() => suggest(state, foundation));
  const [tab, setTab] = useState(0);
  const [rules, setRules] = useState(basis.rules);
  const [facts, setFacts] = useState(foundation.facts || basis.facts);
  const [saving, setSaving] = useState(false);
  const [verified, setVerified] = useState(false);
  const [source, setSource] = useState('');
  const [query, setQuery] = useState('');
  const [file, setFile] = useState(state.tenderFiles?.find(f => f.docRole === 'tender')?.id || '');
  const [loading, setLoading] = useState(false);
  const patch = (change: Partial<CompilationRules>) => setRules(old => ({ ...old, ...change }));
  const riskPatch = (i: number, change: Partial<BidRisk>) => patch({ risks: rules.risks.map((v, j) => i === j ? { ...v, ...change } : v) });
  const uncertain = foundation.reviewRequired || basis.durations.length > 1 || basis.limits.length > 1 ||
    !rules.risks.length || /暗标/.test(basis.relevant) === /明标/.test(basis.relevant) ||
    !((state.scoringPoints ?? state.technicalScoring?.points)?.length);
  const warning = dirty ? '请先保存评分点修改' : !facts.trim() ? '请补充工程信息' :
    rules.risks.some(r => !r.text.trim()) ? '请补充风险条款或移除空行' :
    !Number.isInteger(rules.pageLimit) || rules.pageLimit < 0 || rules.pageLimit > 2000 ? '请核对页数限制' :
    !Number.isInteger(rules.duration) || rules.duration < 0 || rules.duration > 36500 ? '请核对工期' :
    uncertain && !verified ? '请核实待确认事项' : '';
  const confirm = async () => {
    if (warning || saving || disabled) return;
    setSaving(true);
    try {
      const next = await window.milobid.technicalPlan.saveProjectFoundation({
        revision: foundation.revision, confirm: true, confirmAnalysis: true, facts: facts.trim(), rules,
      });
      onConfirmed(next);
    } catch (e) { showToast(e instanceof Error ? e.message : '确认失败，请刷新后重试', 'error'); }
    finally { setSaving(false); }
  };
  const lookup = async () => {
    setLoading(true);
    try {
      setSource(await (file ? window.milobid.technicalPlan.readTenderSourceMarkdown(file) : window.milobid.technicalPlan.readTenderMarkdown()));
    } catch (e) { showToast(e instanceof Error ? e.message : '读取原文失败', 'error'); }
    finally { setLoading(false); }
  };
  const index = source.indexOf(query.trim());
  return <section className="mb-requirements">
    <div className="mb-review-line">
      <strong>{foundation.sectionTitle || '本项目'}</strong>
      <span>{state.technicalScoring?.declaredTotal != null ? '技术总分 ' + state.technicalScoring.declaredTotal : '技术评分以原文为准'}</span>
      <span>{rules.risks.length} 条风险</span>
      <span>{rules.format === 'blind' ? '暗标' : '明标'}{rules.monochrome ? ' · 黑白' : ''}</span>
      <span>{rules.pageLimit ? '上限 ' + rules.pageLimit + ' 页' : '未设页数上限'}</span>
      <span>{rules.duration ? (rules.durationLimit ? '工期上限 ' : '工期 ') + rules.duration + ' 天' : '工期未指定'}</span>
    </div>
    <div className="mb-review-tabs">{panels.map((label, i) => <button type="button" key={label} aria-pressed={tab === i} onClick={() => setTab(i)}>{label}</button>)}</div>
    {tab === 0 && <>{scoring}{state.technicalScoring?.rules && <pre>{state.technicalScoring.rules}</pre>}</>}
    {tab === 1 && <>
      <p>逐条核对实际后果与适用范围。商务或线下事项会保留为交付待办。</p>
      <details open={!rules.risks.length || foundation.reviewRequired}><summary>查看最新无效标与废标条款摘录</summary><pre>{basis.risks || '没有有效摘录，请对照原文补充。'}</pre></details>
      {rules.risks.map((r, i) => <div key={i} className="mb-risk-item">
        <AppTextarea aria-label={'条款 ' + (i + 1)} rows={2} value={r.text} onChange={e => riskPatch(i, { text: e.target.value })} />
        <div className="mb-review-line">
          <AppSelect aria-label="条款后果" value={r.effect} options={options(['需复核', '否决投标', '技术分归零', '扣分'])} onValueChange={effect => riskPatch(i, { effect })} />
          <AppSelect aria-label="适用范围" value={r.scope} options={options(['技术标', '商务或线下', '不适用'])} onValueChange={scope => riskPatch(i, { scope })} />
          <AppInput placeholder="原文条款 / 页码" aria-label="风险出处" value={r.reference} onChange={e => riskPatch(i, { reference: e.target.value })} />
          <button type="button" className="text-button" onClick={() => patch({ risks: rules.risks.filter((_, j) => i !== j) })}>移除</button>
        </div>
      </div>)}
      <button type="button" className="secondary-action" onClick={() => patch({ risks: [...rules.risks, emptyRisk()] })}>＋ 补充条款</button>
    </>}
    {tab === 2 && <>
      <p>根据原文核实技术册的匿名与颜色要求。下列已指定的正文格式和禁用项将覆盖模板。其他文字要求需在成品中复核。</p>
      <div className="mb-review-line">
        <AppField label="评审方式"><AppSelect value={rules.format} options={[{ value: 'blind', label: '暗标 · 隐去身份' }, { value: 'open', label: '明标' }]} onValueChange={v => patch({ format: v === 'blind' ? 'blind' : 'open', monochrome: v === 'blind' || /黑白/.test(rules.layout) })} /></AppField>
        <AppField label="技术标页数上限"><AppInput type="number" min={1} max={2000} placeholder="不限" value={rules.pageLimit || ''} onChange={e => patch({ pageLimit: Number(e.target.value) })} /></AppField>
        <label><AppSwitch checked={rules.monochrome} onCheckedChange={monochrome => patch({ monochrome })} /> 黑白 / 灰度</label>
      </div>
      <div className="mb-review-line">
        <AppField label="正文字体"><AppInput placeholder="跟随模板" value={rules.bodyFont || ''} maxLength={30} onChange={e => patch({ bodyFont: e.target.value })} /></AppField>
        <AppField label="正文字号"><AppSelect value={rules.bodySize || '跟随模板'} options={options(['跟随模板','三号','小三','四号','小四','五号','小五'])} onValueChange={v => patch({ bodySize: v === '跟随模板' ? '' : v })} /></AppField>
        <AppField label="固定行距（磅）"><AppInput type="number" placeholder="跟随模板" value={rules.linePoints || ''} min={1} max={200} onChange={e => patch({ linePoints: Number(e.target.value) })} /></AppField>
      </div>
      <div className="mb-review-line">
        <label><AppSwitch checked={!!rules.noHeader} onCheckedChange={noHeader => patch({ noHeader })} /> 禁用页眉</label>
        <label><AppSwitch checked={!!rules.noFooter} onCheckedChange={noFooter => patch({ noFooter })} /> 禁用页脚（含页码）</label>
        <label><AppSwitch disabled={rules.noFooter} checked={!!rules.noNumber || !!rules.noFooter} onCheckedChange={noNumber => patch({ noNumber })} /> 禁用页码</label>
      </div>
      {basis.limits.length > 1 && <p role="alert">存在多个页数要求，请核实适用范围。{basis.limits.join('、')} 页</p>}
      <AppField label="排版和分册要求"><AppTextarea rows={5} value={rules.layout} onChange={e => patch({ layout: e.target.value })} /></AppField>
      {foundation.reviewRequired && <pre>{basis.relevant}</pre>}
    </>}
    {tab === 3 && <>
      {basis.durations.length > 1 && <p role="alert">工期有多个候选值，请对照补遗核实。{basis.durations.join('、')} 天</p>}
      <div className="mb-review-line">
        <AppField label="招标工期（日历天）"><AppInput type="number" min={1} max={36500} placeholder="未明确" value={rules.duration || ''} onChange={e => patch({ duration: Number(e.target.value) })} /></AppField>
        <AppField label="工期要求"><AppSelect value={rules.durationLimit ? 'limit' : 'fixed'} options={[{ value: 'fixed', label: '固定工期' }, { value: 'limit', label: '工期上限' }]} onValueChange={v => patch({ durationLimit: v === 'limit' })} /></AppField>
      </div>
      <AppField label="工程范围、质量目标、规模和现场约束"><AppTextarea rows={10} value={facts} maxLength={MAX_PROJECT_FACTS_LENGTH} onChange={e => setFacts(e.target.value)} /></AppField>
      {basis.facts !== facts && <details open={foundation.reviewRequired}><summary>对照最新提取结果</summary><pre>{basis.facts}</pre></details>}
    </>}
    <details className="mb-analysis-details"><summary>对照招标文件原文</summary>
      <div className="mb-review-line">
        {!!state.tenderFiles?.length && <AppSelect aria-label="来源文件" value={file} disabled={loading} options={state.tenderFiles.map(f => ({ value: f.id, label: f.fileName }))} onValueChange={v => { setFile(v); setSource(''); }} />}
        <AppInput aria-label="原文关键词" placeholder="查找关键词或条款号" value={query} onChange={e => setQuery(e.target.value)} />
        <button type="button" className="secondary-action" disabled={loading} onClick={() => void lookup()}>{loading ? '读取中…' : '读取原文'}</button>
      </div>
      {source && <pre>{index < 0 ? '未找到该关键词' : query.trim() ? source.slice(Math.max(index - 350, 0), index + 650) : source}</pre>}
      <AppInput aria-label="核对依据" placeholder="记录依据文件、页码及补遗处理意见" value={rules.source} onChange={e => patch({ source: e.target.value })} />
    </details>
    {uncertain && <label className="mb-review-alert"><AppSwitch checked={verified} onCheckedChange={setVerified} /> 已核对原文及下列待确认事项
      <span>{[foundation.reviewRequired && '资料变更，需复核旧值', !rules.risks.length && '无风险条目', !((state.scoringPoints ?? state.technicalScoring?.points)?.length) && '无量化技术评分', basis.durations.length > 1 && '多个工期', basis.limits.length > 1 && '多个页数', /暗标/.test(basis.relevant) === /明标/.test(basis.relevant) && '明暗标未唯一识别'].filter(Boolean).join(' · ')}</span>
    </label>}
    <div className="mb-review-line mb-review-footer">
      <span role="status">{warning || '确认后，本标段的技术方案将共用以上要求。'}</span>
      <button type="button" className="primary-action" disabled={disabled || !!warning || saving} onClick={() => void confirm()}>{saving ? '正在保存…' : '确认要求，进入技术标 →'}</button>
    </div>
  </section>;
}

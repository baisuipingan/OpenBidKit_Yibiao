import { useEffect, useRef, useState } from 'react';
import { AppDialog, AppSwitch, useToast } from '../../shared/ui';
import { beginOperation, BridgeError } from '../../shared/bridge/web';
import type { SectionId } from '../../shared/types/navigation';
import type { BlindCheckWorkspaceState } from '../blind-check/types';
import type { RejectionCheckWorkspaceState } from '../rejection-check/types';
import type { DeliveryCheck } from '../technical-plan/types';
import { checkScope, currentCheckCopy } from './ProjectFilePicker';

import type { SpecialSummary } from './deliveryStatus';

type Mode = 'blind' | 'rejection' | 'all';
interface Props {
  launchAll: number;
  onSummary: (summary: SpecialSummary) => void;
  blind: boolean;
  assetId?: string;
  fileName?: string;
  stale?: boolean;
  disabled: boolean;
  missing: number;
  issues: number;
  running: boolean;
  setRunning: (value: boolean) => void;
  onCheck: (value: DeliveryCheck) => void;
  navigate?: (section: SectionId) => void;
}

function statusText(status: string | undefined, count: number) {
  if (status === 'running') return '检查中';
  if (status === 'success') return count ? `${count} 项待核对` : '未发现问题';
  if (status === 'error') return '检查失败';
  return '待检查';
}

export default function DeliveryQuality({ launchAll, onSummary, blind, assetId, fileName, stale, disabled, missing, issues, running, setRunning, onCheck, navigate }: Props) {
  const { showToast } = useToast();
  const [mode, setMode] = useState<Mode>();
  const [extract, setExtract] = useState(blind);
  const [a, setA] = useState<BlindCheckWorkspaceState>();
  const [r, setR] = useState<RejectionCheckWorkspaceState>();
  const [syncError, setSyncError] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [notice, setNotice] = useState('');
  const noticeAsset = useRef(assetId);
  useEffect(() => { if (assetId !== noticeAsset.current) setNotice(''); }, [assetId]);
  const [phase, setPhase] = useState('');
  const lastLaunch = useRef(launchAll);
  useEffect(() => {
    if (launchAll !== lastLaunch.current) setMode('all');
    lastLaunch.current = launchAll;
  }, [launchAll]);
  const submitting = useRef(false);
  const mounted = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  useEffect(() => {
    let live = true;
    let timer: number | undefined;
    const load = async () => {
      try {
        const [blindState, rejectionState] = await Promise.all([
          window.milobid.blindCheck.loadState(), window.milobid.rejectionCheck.loadState(),
        ]);
        if (!live) return;
        setSyncError(false);
        setA(blindState);
        setR(rejectionState);
        const active = [blindState.extractionTask, blindState.result, blindState.review, blindState.fixResult,
          rejectionState.invalidBidAndRejectionItems, rejectionState.rejectionCheckResult, rejectionState.logicCheckResult, rejectionState.typoCheckResult]
          .some(item => item?.status === 'running');
        if (active) timer = window.setTimeout(load, 15000);
      } catch {
        if (live) { setSyncError(true); timer = window.setTimeout(load, 10000); }
      }
    };
    void load();
    const update = () => setRefresh(n => n + 1);
    window.addEventListener('focus', update);
    window.addEventListener('milobid-quality-changed', update);
    return () => {
      live = false;
      window.clearTimeout(timer);
      window.removeEventListener('focus', update);
      window.removeEventListener('milobid-quality-changed', update);
    };
  }, [refresh]);

  const blindMatch = !!assetId && assetId === a?.file?.assetId;
  const bidMatch = !!assetId && r?.bidDocuments?.some(doc => doc.assetId === assetId);
  const blindBusy = [a?.extractionTask, a?.result, a?.review, a?.fixResult].some(v => v?.status === 'running');
  const rejectionBusy = [r?.invalidBidAndRejectionItems, r?.rejectionCheckResult, r?.typoCheckResult, r?.logicCheckResult].some(v => v?.status === 'running');
  const pending = disabled || running || !!missing || !r || !a || syncError;
  const aResult = a?.result;
  const rResult = r?.rejectionCheckResult;
  const blindText = blindBusy ? '处理中' : !blindMatch ? (a?.file ? '需重新检查' : '待检查')
    : a?.extractionTask?.error || a?.review?.error || aResult?.ruleErrors?.length ? '需复核' : statusText(aResult?.status, a?.issues?.length || aResult?.summary?.total || 0);
  const rejectionText = rejectionBusy ? '处理中' : !bidMatch ? (r?.bidDocuments?.length ? '需重新检查' : '待检查')
    : r?.invalidBidAndRejectionItems?.error ? '解析失败' : statusText(rResult?.status, rResult?.findings?.length || 0);
  const blindDone = blindMatch && !blindBusy && !a?.extractionTask?.error && !a?.review?.error && !aResult?.ruleErrors?.length && aResult?.status === 'success';
  const rejectionDone = !!bidMatch && !rejectionBusy && !r?.invalidBidAndRejectionItems?.error && rResult?.status === 'success';
  const count = (blind && blindDone ? a?.issues?.length || aResult?.summary?.total || 0 : 0) + (rejectionDone ? rResult?.findings?.length || 0 : 0);
  const synced = !!r && !!a && !syncError;
  useEffect(() => {
    onSummary({ assetId, blind: blindText, rejection: rejectionText, blindDone, rejectionDone, synced, busy: (blind && blindBusy) || rejectionBusy, count });
  }, [assetId, blind, blindText, rejectionText, synced, blindBusy, rejectionBusy, blindDone, rejectionDone, count, onSummary]);
  const doBlind = mode === 'blind' || (mode === 'all' && blind);
  const doRejection = mode === 'rejection' || mode === 'all';

  async function view(kind: 'blind' | 'rejection', results: boolean) {
    try {
      if (kind === 'blind') await window.milobid.blindCheck.saveUiState({ step: results ? 'results' : 'upload' });
      else await window.milobid.rejectionCheck.saveUiState({ step: results ? 'results' : 'documents', activeCheckResultTab: 'rejection' });
      navigate?.(kind === 'blind' ? 'blind-check' : 'rejection-check');
    } catch (error) { showToast(error instanceof Error ? error.message : '页面切换失败', 'error'); }
  }

  async function launch() {
    if (!mode || submitting.current || pending) return;
    submitting.current = true;
    setRunning(true);
    setNotice('');
    const guard = checkScope();
    const end = beginOperation(mode === 'all' ? '全面质检 · 核对正文与检查稿' : '准备专项质检');
    const full = mode === 'all';
    setMode(undefined);
    try {
      setPhase(assetId ? '核对检查稿版本' : '合成最新检查稿');
      const check = await currentCheckCopy();
      guard();
      noticeAsset.current = check.assetId;
      onCheck(check);
      const id = check.assetId;
      const errors: string[] = [];
      const completed = ['正文完整性', `一致性 ${check.openIssues ?? issues} 项待核对`, `待填写 ${check.fields?.length || 0} 项`, `${id === assetId ? '复用' : '新合成'}检查稿${check.pages ? ` · 实测 ${check.pages} 页` : ' · 页数待核实'}`];
      const reuseBlind = full && id === assetId && blindDone;
      const reuseRejection = full && id === assetId && rejectionDone && r?.bidDocuments?.length === 1;
      if (doBlind && reuseBlind) completed.push('复用暗标结果');
      if (doRejection && reuseRejection) completed.push('复用废标结果');
      const run = async (label: string, work: () => Promise<void>) => {
        guard();
        setPhase(label);
        try { await work(); if (full) completed.push(label.includes('暗标') ? '已提交暗标检查' : '已提交废标排查'); } catch (error) {
          if (error instanceof BridgeError && error.code === 'TASK_RUNNING') window.dispatchEvent(new Event('milobid-task-center'));
          errors.push(label + ' · ' + (error instanceof Error ? error.message : '无法启动'));
        }
      };
      const jobs: Promise<void>[] = [];
      if (doBlind && !reuseBlind) jobs.push(run('准备暗标合规检查', async () => {
        if (a?.file?.assetId !== id || a.extractionTask?.error) await window.milobid.blindCheck.importProjectBid(id);
        guard();
        await window.milobid.blindCheck.saveUiState({ step: full ? 'results' : 'preset' });
        guard();
        if (full && extract) await window.milobid.tasks.startBlindCheckPresetExtraction({ source: 'technical-plan', checkAsset: id });
        else if (full) await window.milobid.tasks.startBlindCheck({ aiReview: false, expectedAsset: id });
        else if (mounted.current) navigate?.('blind-check');
      }));
      if (doRejection && !reuseRejection) jobs.push(run('关联项目招标文件和废标条款', async () => {
        await window.milobid.rejectionCheck.importProjectBids([id], true);
        guard();
        await window.milobid.rejectionCheck.importTenderFromTechnicalPlan();
        guard();
        await window.milobid.rejectionCheck.saveUiState({ step: full ? 'results' : 'documents', activeCheckResultTab: 'rejection' });
        guard();
        if (full) await window.milobid.tasks.startRejectionCheck({
          runOptions: { rejectionCheck: true, logicCheck: false, typoCheck: false }, expectedAssets: [id],
        });
        else if (mounted.current) navigate?.('rejection-check');
      }));
      await Promise.all(jobs);
      guard();
      if (errors.length) throw new Error(`已完成 ${completed.join('、')}。可在下方重试：${errors.join('；')}`);
      if (full) {
        setNotice(completed.join(' · '));
        showToast(jobs.length ? '已提交专项检查，结果将在清单中更新' : '本版检查已完成，已复用有效结果', 'success');
      }
    } catch (error) {
      const conflict = error instanceof BridgeError && error.code === 'TASK_RUNNING';
      const message = error instanceof Error ? error.message : '启动检查失败';
      setNotice(message);
      showToast(message, conflict ? 'info' : 'error');
      if (conflict) window.dispatchEvent(new Event('milobid-task-center'));
    } finally {
      submitting.current = false;
      setRunning(false);
      setPhase('');
      end();
      window.dispatchEvent(new Event('milobid-quality-changed'));
    }
  }

  return <article id="qc-special" className="mb-delivery-card">
    <div className="mb-delivery-card-head"><h3>专项检查</h3><small>{missing ? `还有 ${missing} 节正文未完成` : assetId ? '已关联本版检查稿' : stale ? '检查稿已过期' : '待合成检查稿'}</small></div>
    {notice && <p role="status" className="qc-note">{notice}</p>}
    {syncError && <p>专项结果同步失败 <button type="button" className="text-button" onClick={() => setRefresh(n => n + 1)}>重新读取</button></p>}
    {running && <div role="status">{phase}</div>}
    <div className="mb-compliance-grid">
      <div id="qc-blind" className={`mb-compliance-tile${blind ? ' is-highlighted' : ''}`}>
        <div className="mb-compliance-tile-head"><strong>暗标合规检查</strong><span className="mb-pill">{!blind ? '明标 · 可选' : !synced ? '待同步' : blindText}</span></div>
        <p>{blindMatch && aResult?.presetName ? `检查依据 · ${aResult.presetName}` : '检查身份信息、字体、行距、页眉页脚和彩色图元。'}</p>
        {blindMatch && <small>{a?.extractionTask?.error || aResult?.error || a?.review?.error || (aResult?.ruleErrors?.length ? '部分规则执行失败，需人工核对' : '')}</small>}
        <div className="qc-actions">
          <button type="button" className="secondary-action" disabled={pending || blindBusy} onClick={() => setMode('blind')}>{assetId ? '用本版检查' : '合成并检查'}</button>
          <button type="button" className="text-button" disabled={running} onClick={() => void view('blind', false)}>选择文件</button>
          {blindMatch && aResult && aResult.status !== 'idle' && <button type="button" className="text-button" onClick={() => void view('blind', true)}>查看结果</button>}
        </div>
      </div>
      <div id="qc-rejection" className="mb-compliance-tile">
        <div className="mb-compliance-tile-head"><strong>废标项逐条排查</strong><span className="mb-pill">{!synced ? '待同步' : rejectionText}</span></div>
        <p>{bidMatch ? `本次已关联 ${r?.bidDocuments.length} 份投标文件。` : '复用项目招标文件和已有废标条款，可追加商务标与资格文件。'}</p>
        {bidMatch && <small>{r?.invalidBidAndRejectionItems?.error || rResult?.error}</small>}
        <div className="qc-actions">
          <button type="button" className="secondary-action" disabled={pending || rejectionBusy} onClick={() => setMode('rejection')}>{assetId ? '用本版排查' : '合成并排查'}</button>
          <button type="button" className="text-button" disabled={running} onClick={() => void view('rejection', false)}>选择文件</button>
          {bidMatch && rResult && <button type="button" className="text-button" onClick={() => void view('rejection', true)}>查看结果</button>}
        </div>
      </div>
    </div>
    <AppDialog open={!!mode} onOpenChange={open => { if (!open) setMode(undefined); }}
      title={mode === 'all' ? '全面质检当前方案' : mode === 'blind' ? '使用本版进行暗标检查' : '使用本版排查废标项'}
      description={assetId ? fileName : '先合成最新 Word，再使用副本检查。'}
      actions={<>
        <button type="button" className="secondary-action" onClick={() => setMode(undefined)}>取消</button>
        <button type="button" className="primary-action" disabled={pending || (doBlind && blindBusy) || (doRejection && rejectionBusy)} onClick={() => void launch()}>{mode === 'all' ? '开始质检' : '使用本版并继续'}</button>
      </>}>
      <div className="qc-list">
        {mode === 'all' && <small>核对正文完整性、历史一致性证据及当前工期、日期等明确字段的冲突、待填写内容和实测排版。本版有效专项结果将直接复用，不改写正文或投标承诺。</small>}
        {issues > 0 && <strong>全文一致性仍有 {issues} 项待处理，本次保留原文。</strong>}
        {doBlind && <div className="qc-row">
          <strong>暗标合规检查</strong>
          {mode === 'all' && blindDone ? <small>复用本版结果</small> : mode === 'all' ? <><div className="qc-actions"><AppSwitch checked={extract} onCheckedChange={setExtract} aria-label="从项目招标文件提取格式要求" />从项目招标文件提取格式要求</div>
            <small>{extract ? '提取成功后自动执行程序检查。' : '使用暗标工作区当前预设执行程序检查，请核对预设是否适用。'}</small></> : <small>下一步可核对预设并选择是否启用 AI 复核。</small>}
        </div>}
        {doRejection && <div className="qc-row"><strong>废标项逐条排查</strong>
          <small>使用项目招标文件及已有条款，缺少条款时由 AI 提取。{mode === 'all' ? '只检查当前分册，其他分册需单独补充核验。' : '进入后可追加其他投标文件。'}</small>
        </div>}
        <small>新启动的专项检查会替换对应检查页的文件和结果，保留项目原稿。{mode === 'all' && '模拟评标、人工复核及定稿需单独操作。'}</small>
      </div>
    </AppDialog>
  </article>;
}

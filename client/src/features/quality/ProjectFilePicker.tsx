import { useEffect, useRef, useState } from 'react';
import { AppDialog, useToast } from '../../shared/ui';
import { BridgeError, getDocumentId, getProjectId } from '../../shared/bridge/web';
import type { AssetItem } from '../../shared/types/ipc';
import type { TechnicalPlanOutlineItem } from '../../shared/types';
import { getLeafContentStatus } from '../technical-plan/services/contentProgress';

export function checkScope() {
  const pid = getProjectId();
  const did = getDocumentId();
  return () => {
    if (!pid || getProjectId() !== pid || getDocumentId() !== did) throw new Error('项目或方案已切换，请重新选择文件');
  };
}

function leaves(nodes: TechnicalPlanOutlineItem[]): TechnicalPlanOutlineItem[] {
  return nodes.flatMap(node => node.children?.length ? leaves(node.children) : [node]);
}

export async function currentCheckCopy() {
  const guard = checkScope();
  const plan = await window.milobid.technicalPlan.loadState();
  guard();
  const documentId = plan.documentId;
  if (getDocumentId() && getDocumentId() !== documentId) throw new Error('当前方案已切换，请刷新后重试');
  if (!documentId || plan.documentType !== 'technical_plan') throw new Error('请先打开技术标方案');
  const current = await window.milobid.technicalPlan.reviewDelivery({ documentId });
  guard();
  if (current.assetId && !current.stale) return current;
  const nodes = leaves(plan.outlineData?.outline || []);
  if (!nodes.length) throw new Error('请先完成标书大纲和正文');
  const missing = nodes.filter(node => node.content_mode === 'ai-generate' && getLeafContentStatus(node, plan.contentGenerationSections) !== 'success');
  if (missing.length) throw new Error(`还有 ${missing.length} 节正文未完成，请先返回正文编辑`);
  const result = await window.milobid.export.exportWord({ source: 'technical-plan', checkOnly: true, requestId: `qc-${Date.now()}` });
  guard();
  if (!result.success || !result.assetId) throw new Error(result.message || '未生成检查稿，请在质检与交付查看合成问题');
  const check = await window.milobid.technicalPlan.reviewDelivery({ documentId });
  guard();
  if (check.stale || check.assetId !== result.assetId) throw new Error('检查稿与方案版本不一致，请复核编制依据后重新合成');
  return check;
}

interface Props {
  multiple?: boolean;
  disabled?: boolean;
  onPick: (ids: string[]) => Promise<void>;
}

export default function ProjectFilePicker({ multiple, disabled, onPick }: Props) {
  const { showToast } = useToast();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [files, setFiles] = useState<AssetItem[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [current, setCurrent] = useState('');
  const [stale, setStale] = useState('');
  const [message, setMessage] = useState('');
  const [loading, setLoading] = useState(false);
  const guard = useRef<() => void>(() => undefined);

  useEffect(() => {
    if (!open) return;
    let live = true;
    setLoading(true);
    setMessage('');
    setSelected([]);
    setFiles([]);
    setCurrent('');
    setStale('');
    guard.current = checkScope();
    const documentId = getDocumentId();
    void Promise.all([
      window.milobid.assets.list({ kind: 'export', limit: 200 }),
      window.milobid.technicalPlan.reviewDelivery({ documentId }).catch(() => undefined),
    ]).then(([result, check]) => {
      if (!live) return;
      guard.current();
      const available = result.assets.filter(a => a.source === 'export' && /\.docx$/i.test(a.name));
      setFiles(check?.assetId ? [...available.filter(a => a.id === check.assetId), ...available.filter(a => a.id !== check.assetId)] : available);
      if (check?.stale) setStale(check.assetId);
      else if (check?.assetId && available.some(a => a.id === check.assetId)) {
        setCurrent(check.assetId);
        setSelected([check.assetId]);
      }
    }).catch(error => { if (live) setMessage(error.message); }).finally(() => { if (live) setLoading(false); });
    return () => { live = false; };
  }, [open]);

  async function submit(generate = false) {
    if (busy || disabled) return;
    setBusy(true);
    setMessage('');
    try {
      guard.current();
      const ids = generate ? [(await currentCheckCopy()).assetId] : selected;
      guard.current();
      await onPick(ids);
      setOpen(false);
      showToast(`已选择 ${ids.length} 份项目文件`, 'success');
    } catch (error) {
      setMessage(error instanceof Error ? error.message : '读取文件失败');
      if (error instanceof BridgeError && error.code === 'TASK_RUNNING') window.dispatchEvent(new Event('milobid-operations'));
    } finally { setBusy(false); }
  }
  if (window.milobid.platform !== 'web') return null;
  return <>
    <button className="primary-action" type="button" disabled={disabled} onClick={() => setOpen(true)}>从项目选择</button>
    <AppDialog open={open} onOpenChange={setOpen} preventClose={busy} title={multiple ? '选择项目投标文件' : '选择暗标检查稿'}
      description={multiple ? '可勾选多份分册追加检查。请勿混选同一方案的新旧版本。' : '每次检查一份 Word 副本，原文件保持不变。'}
      actions={<>
        <button type="button" className="secondary-action" disabled={busy} onClick={() => setOpen(false)}>取消</button>
        {!current && !loading && <button type="button" className="secondary-action" disabled={busy || disabled} onClick={() => void submit(true)}>合成并选用当前方案</button>}
        <button type="button" className="primary-action" disabled={disabled || busy || !selected.length} onClick={() => void submit()}>使用所选文件（{selected.length}）</button>
      </>}>
      {(loading || busy) && <small role="status">{busy ? '正在准备文件…' : '正在读取项目文件…'}</small>}
      {message && <p role="alert">{message}</p>}
      {!current && !loading && <p className="qc-note">{stale ? '当前方案已修改，请合成新版。' : '暂无本方案的最新检查稿，可直接合成，或指定已有 Word。'}</p>}
      <div className="qc-list">
        {files.map(file => {
          const checked = selected.includes(file.id);
          return <label key={file.id} className={`qc-row${checked ? ' is-selected' : ''}`}>
            <span className="qc-actions">
              <input type={multiple ? 'checkbox' : 'radio'} name="project-bids" checked={checked} disabled={busy || file.id === stale || (!checked && selected.length >= 20)}
                onChange={() => setSelected(prev => !multiple ? [file.id] : checked ? prev.filter(id => id !== file.id) : [...prev, file.id])} />
              <strong>{file.documentName || '项目检查稿'}</strong>
              {file.id === current ? '当前方案 · 最新' : file.id === stale ? '已过期' : '指定版本'}
            </span>
            <small>{file.name} · {new Date(file.createdAt).toLocaleString('zh-CN')} · {Math.ceil(file.sizeBytes / 1024)} KB</small>
          </label>;
        })}
      </div>
    </AppDialog>
  </>;
}

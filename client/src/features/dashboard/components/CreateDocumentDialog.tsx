import { useEffect, useState, type FormEvent } from 'react';
import type {
  ActivateBidDocumentResponse,
  BidDocumentSummary,
  BidDocumentType,
  CreateBidDocumentRequest,
} from '../../../shared/types';
import { AppDialog, AppSelect, useToast } from '../../../shared/ui';

export const DOC_TYPE_OPTIONS: Array<{
  value: BidDocumentType;
  label: string;
  shortLabel: string;
  desc: string;
}> = [
  {
    value: 'technical_plan',
    label: '技术标 / 施工组织设计',
    shortLabel: '技术标',
    desc: '按招标评分细则拆解目录、编写正文与施工图件',
  },
  {
    value: 'business_response',
    label: '商务与资信响应',
    shortLabel: '商务/资信',
    desc: '响应资格条款、业绩人员与商务偏离表',
  },
  {
    value: 'special_scheme',
    label: '专项施工方案',
    shortLabel: '专项方案',
    desc: '针对危大工程或关键分部分项编制专项方案',
  },
  {
    value: 'feasibility_report',
    label: '可行性研究报告',
    shortLabel: '可研报告',
    desc: '复用项目背景编制立项/投资可行性研究报告',
  },
  {
    value: 'clarification',
    label: '投标澄清 / 答疑回复',
    shortLabel: '澄清/答疑',
    desc: '响应评标委员会澄清函或招标补遗答疑文件',
  },
  {
    value: 'custom_text',
    label: '自定义工程文本',
    shortLabel: '自定义文本',
    desc: '汇报材料、述标讲稿、项目策划书等其他文本',
  },
];

export function getDocTypeShortLabel(docType: BidDocumentType | string): string {
  return DOC_TYPE_OPTIONS.find((item) => item.value === docType)?.shortLabel || '技术标';
}

interface CreateDocumentDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  projectName: string;
  existingDocs: BidDocumentSummary[];
  initialMode?: 'blank' | 'clone';
  initialSourceDocId?: string;
  onCreated: (res: ActivateBidDocumentResponse) => void;
}

export default function CreateDocumentDialog({
  open,
  onOpenChange,
  projectName,
  existingDocs,
  initialMode = 'blank',
  initialSourceDocId = '',
  onCreated,
}: CreateDocumentDialogProps) {
  const { showToast } = useToast();
  const [mode, setMode] = useState<'blank' | 'clone'>(initialMode);
  const [docType, setDocType] = useState<BidDocumentType>('technical_plan');
  const [sourceDocId, setSourceDocId] = useState(initialSourceDocId);
  const [copyContent, setCopyContent] = useState(true);
  const [name, setName] = useState('');
  const [bidFormatMode, setBidFormatMode] = useState<'open' | 'blind'>('open');
  const [targetPages, setTargetPages] = useState('');
  const [strategyNote, setStrategyNote] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const cloneableDocs = existingDocs.filter((d) => d.docType !== 'feasibility_report');

  useEffect(() => {
    if (!open) return;
    const nextMode = initialMode === 'clone' && cloneableDocs.length > 0 ? 'clone' : 'blank';
    setMode(nextMode);
    const defaultSource =
      (initialSourceDocId && cloneableDocs.find((d) => d.id === initialSourceDocId)?.id) ||
      cloneableDocs.find((d) => d.isActive)?.id ||
      cloneableDocs[0]?.id ||
      '';
    setSourceDocId(defaultSource);
    setCopyContent(true);

    if (nextMode === 'clone' && defaultSource) {
      const src = cloneableDocs.find((d) => d.id === defaultSource);
      setDocType(src?.docType || 'technical_plan');
      setBidFormatMode(src?.bidFormatMode || 'open');
      setTargetPages(src?.targetPages ? String(src.targetPages) : '');
      setName(src ? `${src.name} · 派生版` : `技术标 · 派生方案 V${existingDocs.length + 1}`);
      setStrategyNote('');
    } else {
      setDocType('technical_plan');
      setBidFormatMode('open');
      setTargetPages('');
      setName(`技术标 · 方案 V${existingDocs.length + 1}`);
      setStrategyNote('');
    }
  }, [open, initialMode, initialSourceDocId, existingDocs.length]);

  const handleSelectDocType = (nextType: BidDocumentType) => {
    setDocType(nextType);
    const opt = DOC_TYPE_OPTIONS.find((item) => item.value === nextType);
    const sameTypeCount = existingDocs.filter((d) => d.docType === nextType).length;
    if (opt) {
      setName(sameTypeCount === 0 ? opt.label : `${opt.shortLabel} · 方案 V${sameTypeCount + 1}`);
    }
  };

  const handleSelectSource = (nextId: string) => {
    setSourceDocId(nextId);
    const src = cloneableDocs.find((d) => d.id === nextId);
    if (src) {
      setDocType(src.docType);
      setBidFormatMode(src.bidFormatMode);
      setTargetPages(src.targetPages ? String(src.targetPages) : '');
      setName(`${src.name} · 派生版`);
    }
  };

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault();
    const trimmedName = name.trim();
    if (!trimmedName) {
      showToast('请输入方案或文本名称', 'info');
      return;
    }
    if (!window.milobid?.documents?.create) {
      showToast('当前环境不支持项目内多方案接口', 'error');
      return;
    }

    const parsedPages = Number.parseInt(targetPages, 10);
    const payload: CreateBidDocumentRequest = {
      mode,
      name: trimmedName,
      docType,
      bidFormatMode: docType === 'technical_plan' ? undefined : bidFormatMode,
      targetPages: docType === 'technical_plan' ? undefined : Number.isFinite(parsedPages) && parsedPages > 0 ? parsedPages : 0,
      strategyNote: strategyNote.trim(),
      focusPrompt: strategyNote.trim(),
      activate: true,
      ...(mode === 'clone'
        ? {
            sourceDocId,
            copyContent,
          }
        : {}),
    };

    try {
      setSubmitting(true);
      const res = await window.milobid.documents.create(payload);
      showToast(`已在项目内创建「${res.document.name}」`, 'success');
      onOpenChange(false);
      onCreated(res);
    } catch (error) {
      showToast(error instanceof Error ? error.message : '创建方案失败', 'error');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      cardClassName="mb-doc-create-dialog"
      kicker={`当前工程 · ${projectName || '未命名工程'}`}
      title="在本项目内新建方案或文本"
      description="直接复用本项目的招标文件、评分细则与全局工程事实，无需重复上传解析，且不设数量上限。"
      actions={
        <>
          <button type="button" className="secondary-action" onClick={() => onOpenChange(false)} disabled={submitting}>
            取消
          </button>
          <button
            type="submit"
            form="mb-create-doc-form"
            className="primary-action"
            disabled={submitting}
          >
            {submitting ? '正在创建...' : '创建并进入编制'}
          </button>
        </>
      }
    >
      <form id="mb-create-doc-form" className="mb-doc-create-form" onSubmit={(e) => void handleSubmit(e)}>
        <div className="mb-doc-mode-switch" role="radiogroup" aria-label="创建方式">
          <button
            type="button"
            className={`mb-doc-mode-btn${mode === 'blank' ? ' is-active' : ''}`}
            onClick={() => setMode('blank')}
          >
            <strong>从项目底料新建</strong>
            <span>新建独立方案、分册或专项文本</span>
          </button>
          <button
            type="button"
            className={`mb-doc-mode-btn${mode === 'clone' ? ' is-active' : ''}`}
            disabled={cloneableDocs.length === 0}
            onClick={() => {
              setMode('clone');
              if (!sourceDocId && cloneableDocs[0]) {
                handleSelectSource(cloneableDocs[0].id);
              }
            }}
          >
            <strong>从已有方案克隆派生</strong>
            <span>沿用标段要求，复制为独立方案</span>
          </button>
        </div>

        {mode === 'blank' ? (
          <div className="mb-doc-field">
            <span className="mb-doc-field-label">文档类型（6 类）</span>
            <div className="mb-doc-type-grid">
              {DOC_TYPE_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  type="button"
                  className={`mb-doc-type-card${docType === opt.value ? ' is-selected' : ''}`}
                  onClick={() => handleSelectDocType(opt.value)}
                >
                  <strong>{opt.label}</strong>
                  <small>{opt.desc}</small>
                </button>
              ))}
            </div>
          </div>
        ) : (
          <div className="mb-doc-clone-box">
            <label className="mb-form-field">
              <span>选择源方案 *</span>
              <AppSelect
                value={sourceDocId}
                onValueChange={(val) => handleSelectSource(val)}
                aria-label="选择源方案"
                placeholder="请选择源方案"
              >
                {cloneableDocs.map((doc) => (
                  <option key={doc.id} value={doc.id}>
                    {doc.name}（{doc.aiSectionCount > 0 ? `${doc.contentCount}/${doc.aiSectionCount} 节` : '待生成大纲'}）
                  </option>
                ))}
              </AppSelect>
            </label>

            <div className="mb-doc-copy-depth">
              <label className="mb-radio-row">
                <input
                  type="radio"
                  name="copyDepth"
                  checked={copyContent}
                  onChange={() => setCopyContent(true)}
                />
                <span>
                  <strong>复制完整目录与正文</strong>（适合微调改稿、调整侧重或定向润色）
                </span>
              </label>
              <label className="mb-radio-row">
                <input
                  type="radio"
                  name="copyDepth"
                  checked={!copyContent}
                  onChange={() => setCopyContent(false)}
                />
                <span>
                  <strong>仅复制目录骨架，清空正文</strong>（沿用高分目录，按新策略重写全文）
                </span>
              </label>
            </div>
          </div>
        )}

        <label className="mb-form-field">
          <span>方案 / 文本名称 *</span>
          <input
            type="text"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：技术标 · 暗标精简 300 页版"
            required
          />
        </label>

        {docType !== 'feasibility_report' && docType !== 'technical_plan' ? (
          <div className="mb-doc-row-2">
            <div className="mb-form-field">
              <span>版式模式</span>
              <div className="mb-segmented">
                <button
                  type="button"
                  className={bidFormatMode === 'open' ? 'is-active' : ''}
                  onClick={() => setBidFormatMode('open')}
                >
                  明标
                </button>
                <button
                  type="button"
                  className={bidFormatMode === 'blind' ? 'is-active' : ''}
                  onClick={() => setBidFormatMode('blind')}
                >
                  暗标（去标识）
                </button>
              </div>
            </div>

            <label className="mb-form-field">
              <span>目标篇幅（页，选填）</span>
              <input
                type="number"
                min={0}
                max={3000}
                value={targetPages}
                onChange={(e) => setTargetPages(e.target.value)}
                placeholder="例如 300，留空不限"
              />
            </label>
          </div>
        ) : null}

        <label className="mb-form-field">
          <span>策略说明 / 编写侧重（选填）</span>
          <textarea
            rows={2}
            value={strategyNote}
            onChange={(e) => setStrategyNote(e.target.value)}
            placeholder="例如：重点强化雨季施工保证措施、交通导改方案与智慧工地量化指标..."
          />
        </label>
      </form>
    </AppDialog>
  );
}

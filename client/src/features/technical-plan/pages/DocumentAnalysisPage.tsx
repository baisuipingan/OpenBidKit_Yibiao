import { useEffect, useRef, useState } from 'react';
import { AppSelect, isLibreOfficeRequiredMessage, MarkdownFullscreenViewer, MarkdownRenderer, UploadRow, useDocumentParseNotice, useToast } from '../../../shared/ui';
import type { TechnicalPlanState, TechnicalPlanTenderFile, TechnicalPlanTenderSourceFile, TenderDocRole } from '../types';
import {
  resolveTenderDocRole,
  resolveTenderDocumentCategory,
  tenderDocRoleOptions,
  type TenderDocumentCategory,
} from '../services/milobidV2Helpers';

type TechnicalPlanUploadBusy = 'tender' | null;

const categoryToneClass: Record<TenderDocumentCategory, string> = {
  '招标文件': 'is-tender',
  '工程量清单': 'is-boq',
  '施工图纸': 'is-drawing',
  '补充资料': 'is-supplement',
};

function resolveImportToastType(message: string, success: boolean) {
  if (message.includes('失败')) return 'error' as const;
  if (success) return 'success' as const;
  if (message === '已取消选择' || message.startsWith('已跳过')) return 'info' as const;
  return 'error' as const;
}

interface DocumentAnalysisPageProps {
  tenderFile: TechnicalPlanTenderFile | null;
  tenderFiles: TechnicalPlanTenderSourceFile[];
  hasMainTender: boolean;
  tenderMarkdown: string;
  onFileImported: (state: TechnicalPlanState, markdown: string) => void;
  onProceedNext?: () => void;
}

function DocumentAnalysisPage({
  tenderFile,
  tenderFiles,
  hasMainTender,
  tenderMarkdown,
  onFileImported,
  onProceedNext,
}: DocumentAnalysisPageProps) {
  const [busy, setBusy] = useState<TechnicalPlanUploadBusy>(null);
  const [activeDocumentTab, setActiveDocumentTab] = useState('tender');
  const [tenderSourceMarkdowns, setTenderSourceMarkdowns] = useState<Record<string, string>>({});
  const [loadingTenderSourceId, setLoadingTenderSourceId] = useState('');
  const [updatingRoleId, setUpdatingRoleId] = useState('');
  const [readerExpanded, setReaderExpanded] = useState(false);
  const readerRef = useRef<HTMLElement | null>(null);
  const { showToast } = useToast();
  const { showDocumentParseNotice } = useDocumentParseNotice();
  const isBusy = busy !== null;
  const firstTenderSourceId = tenderFiles[0]?.id || '';

  useEffect(() => {
    if (!firstTenderSourceId) {
      setActiveDocumentTab('tender');
      return;
    }
    const activeTenderSourceId = activeDocumentTab.startsWith('tender:') ? activeDocumentTab.slice('tender:'.length) : '';
    if (!activeTenderSourceId || !tenderFiles.some((file) => file.id === activeTenderSourceId)) {
      setActiveDocumentTab(`tender:${firstTenderSourceId}`);
    }
  }, [activeDocumentTab, firstTenderSourceId, tenderFiles]);

  useEffect(() => {
    if (!activeDocumentTab.startsWith('tender:')) return;
    const sourceId = activeDocumentTab.slice('tender:'.length);
    if (!sourceId || tenderSourceMarkdowns[sourceId] !== undefined) return;
    let mounted = true;
    setLoadingTenderSourceId(sourceId);
    window.milobid?.technicalPlan.readTenderSourceMarkdown(sourceId).then((markdown) => {
      if (mounted) {
        setTenderSourceMarkdowns((prev) => ({ ...prev, [sourceId]: markdown || '' }));
      }
    }).catch((error) => {
      if (mounted) showToast(error instanceof Error ? error.message : '读取招标文件正文失败', 'error');
    }).finally(() => {
      if (mounted) setLoadingTenderSourceId((current) => (current === sourceId ? '' : current));
    });
    return () => {
      mounted = false;
    };
  }, [activeDocumentTab, showToast, tenderSourceMarkdowns]);

  const resolveDroppedFilePaths = (files: FileList) =>
    Array.from(files).map((file) => window.milobid?.file.getPathForFile(file) || '').filter(Boolean);

  const importTenderDocument = async (filePaths?: string[]) => {
    try {
      setBusy('tender');
      const result = await window.milobid?.technicalPlan.importTenderDocument(filePaths);

      if (!result?.success) {
        const message = result?.message || '未导入文件';
        if (isLibreOfficeRequiredMessage(message)) {
          showDocumentParseNotice(message);
          return;
        }
        showToast(message, resolveImportToastType(message, false));
        return;
      }

      if (!result.markdown) {
        showToast('招标文件解析结果为空', 'error');
        return;
      }

      const state = await window.milobid.technicalPlan.loadState();
      onFileImported(state, result.markdown);
      const lastSource = state.tenderFiles?.[state.tenderFiles.length - 1];
      if (lastSource) {
        setTenderSourceMarkdowns(state.tenderFiles.length === 1 ? { [lastSource.id]: result.markdown } : {});
        setActiveDocumentTab(`tender:${lastSource.id}`);
      }
      const message = result.message || '招标文件已导入';
      showToast(message, resolveImportToastType(message, true));
    } catch (error) {
      const message = error instanceof Error ? error.message : '文件解析失败';
      if (isLibreOfficeRequiredMessage(message)) {
        showDocumentParseNotice(message);
        return;
      }
      showToast(message, 'error');
    } finally {
      setBusy(null);
    }
  };

  const removeTenderDocument = async (sourceId: string) => {
    try {
      setBusy('tender');
      const result = await window.milobid?.technicalPlan.removeTenderDocument(sourceId);
      if (!result?.success) {
        showToast(result?.message || '移除招标文件失败', 'error');
        return;
      }
      const state = await window.milobid.technicalPlan.loadState();
      onFileImported(state, result.markdown || '');
      const firstSource = state.tenderFiles?.[0];
      if (firstSource) {
        setTenderSourceMarkdowns(state.tenderFiles.length === 1 ? { [firstSource.id]: result.markdown || '' } : {});
        setActiveDocumentTab(`tender:${firstSource.id}`);
      } else {
        setTenderSourceMarkdowns({});
        setActiveDocumentTab('tender');
      }
      showToast(result.message || '已移除招标文件', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '移除招标文件失败', 'error');
    } finally {
      setBusy(null);
    }
  };

  const previewTenderSource = (sourceId: string) => {
    setActiveDocumentTab(`tender:${sourceId}`);
    setReaderExpanded(true);
    window.setTimeout(() => {
      readerRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }, 60);
  };

  const selectedSectionTitle = tenderFile?.selectedSectionTitle;
  const hasSectionHint = Boolean(selectedSectionTitle);
  const activeTenderSource = activeDocumentTab.startsWith('tender:')
    ? tenderFiles.find((file) => file.id === activeDocumentTab.slice('tender:'.length)) || null
    : null;
  const activeFile = activeTenderSource || tenderFile;
  const activeMarkdown = activeTenderSource
    ? tenderSourceMarkdowns[activeTenderSource.id] || ''
    : tenderMarkdown;
  const documentTabs = [
    ...(tenderFiles.length
      ? tenderFiles.map((file, index) => ({
          id: `tender:${file.id}`,
          label: `${resolveTenderDocumentCategory(file)} ${index + 1}`,
          fileName: file.fileName,
        }))
      : [{ id: 'tender', label: '招标文件', fileName: '' }]),
  ];
  const hasDocumentTabs = tenderFiles.length > 1;
  const activeTenderSourceLoading = activeTenderSource && loadingTenderSourceId === activeTenderSource.id;
  const hasMaterials = Boolean(tenderFile || tenderFiles.length);

  return (
    <div className={`plan-step-body document-analysis-page technical-document-page mb-stage1-page${hasSectionHint ? ' has-section-hint' : ''}${hasDocumentTabs ? ' has-document-tabs' : ''}`}>
      <UploadRow
        className={`mb-project-materials-upload${hasMaterials ? '' : ' is-empty'}`}
        title={hasMainTender ? '已上传资料' : hasMaterials ? '还需上传主招标文件' : '上传招标资料'}
        note={hasMainTender
          ? '可拖入清单、图纸和补遗继续上传。'
          : hasMaterials
            ? '请上传主招标文件，解析完成后即可核对评分与废标项。'
            : '请先上传主招标文件。工程量清单、施工图纸和补遗可一并拖入，也可稍后补充。'}
        onDropFiles={(files) => {
          const paths = resolveDroppedFilePaths(files);
          if (paths.length) void importTenderDocument(paths);
        }}
        dropDisabled={isBusy}
        actions={(
          <>
            <button
              type="button"
              className={hasMainTender ? 'secondary-action' : 'primary-action'}
              onClick={() => void importTenderDocument()}
              disabled={isBusy}
            >
              {isBusy ? '正在解析…' : hasMainTender ? '添加资料' : '选择文件上传'}
            </button>
            {onProceedNext && (
              <button type="button" className="primary-action" disabled={isBusy} onClick={onProceedNext}>
                核对评分与废标项
              </button>
            )}
          </>
        )}
      >
        {!hasMainTender && (
          <p className="mb-project-materials-formats">支持 DOCX、DOC、WPS、PDF、XLSX、PNG、JPG 等格式，支持批量拖入。</p>
        )}
        {tenderFiles.length > 0 && (
          <div className="mb-uploaded-file-grid">
            {tenderFiles.map((file) => {
              const category = resolveTenderDocumentCategory(file);
              const roleValue = resolveTenderDocRole(file);
              const isPreviewing = activeDocumentTab === `tender:${file.id}` && readerExpanded;
              const roleBusy = updatingRoleId === file.id;
              return (
                <div key={file.id} className={`mb-uploaded-file-row${isPreviewing ? ' is-active' : ''}`}>
                  <div className="mb-uploaded-file-main">
                    <span className={`mb-doc-type-badge ${categoryToneClass[category]}`}>{category}</span>
                    <strong className="mb-uploaded-file-name" title={file.fileName}>{file.fileName}</strong>
                    <span className="mb-uploaded-file-meta">
                      {[file.parserLabel, `${(file.markdownChars || 0).toLocaleString()} 字`].filter(Boolean).join(' · ')}
                    </span>
                  </div>
                  <div className="mb-uploaded-file-actions">
                    <AppSelect
                      size="sm"
                      className="mb-doc-role-select"
                      aria-label={`设置 ${file.fileName} 资料角色`}
                      value={roleValue}
                      disabled={isBusy || roleBusy}
                      onValueChange={async (val) => {
                        const nextRole = val as TenderDocRole;
                        setUpdatingRoleId(file.id);
                        try {
                          const nextState = await window.milobid.technicalPlan.updateTenderDocRole(file.id, nextRole);
                          onFileImported(nextState, tenderMarkdown);
                          showToast(`已将「${file.fileName}」设为${tenderDocRoleOptions.find((o) => o.value === nextRole)?.label || nextRole}`, 'success');
                        } catch (err) {
                          showToast(err instanceof Error ? err.message : '更新资料角色失败', 'error');
                        } finally {
                          setUpdatingRoleId('');
                        }
                      }}
                    >
                      {tenderDocRoleOptions.map((opt) => (
                        <option key={opt.value} value={opt.value}>
                          {opt.label}
                        </option>
                      ))}
                    </AppSelect>
                    <button
                      type="button"
                      className="mb-inline-btn"
                      onClick={() => previewTenderSource(file.id)}
                      disabled={isBusy}
                    >
                      预览
                    </button>
                    <button
                      type="button"
                      className="mb-inline-btn is-danger"
                      onClick={() => void removeTenderDocument(file.id)}
                      disabled={isBusy}
                    >
                      删除
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </UploadRow>

      {selectedSectionTitle && (
        <section className="analysis-section-hint">
          <strong>当前已锁定投标标段：</strong>
          <span>{selectedSectionTitle}</span>
        </section>
      )}

      {hasMaterials && (
        <section
          ref={readerRef}
          className={`technical-document-reader-card analysis-markdown-card mb-collapsible-reader${readerExpanded ? ' is-open' : ''}`}
          role={hasDocumentTabs ? 'tabpanel' : undefined}
          id={hasDocumentTabs ? `technical-document-panel-${activeDocumentTab}` : undefined}
          aria-labelledby={hasDocumentTabs ? `document-switch-tab-${activeDocumentTab}` : undefined}
        >
          <div className="analysis-result-head technical-document-reader-head">
            <div className="mb-reader-head-left">
              <strong>已解析招标原文预览</strong>
              <span>{activeFile ? `${activeFile.fileName} · ${(activeFile.markdownChars || 0).toLocaleString()} 字` : '等待上传'}</span>
            </div>
            <div className="mb-reader-head-actions">
              {hasDocumentTabs && (
                <div className="mb-reader-mini-tabs" role="tablist" aria-label="切换预览文件">
                  {documentTabs.map((tab) => (
                    <button
                      key={tab.id}
                      type="button"
                      role="tab"
                      aria-selected={tab.id === activeDocumentTab}
                      className={`mb-mini-tab${tab.id === activeDocumentTab ? ' is-active' : ''}`}
                      onClick={() => {
                        setActiveDocumentTab(tab.id);
                        setReaderExpanded(true);
                      }}
                      title={tab.fileName}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              )}
              <button
                type="button"
                className="secondary-action"
                onClick={() => setReaderExpanded((prev) => !prev)}
                disabled={!activeFile}
              >
                {readerExpanded ? '收起原文预览' : '展开查看解析原文'}
              </button>
            </div>
          </div>

          {readerExpanded && (
            activeTenderSourceLoading ? (
              <div className="markdown-empty-state">
                <strong>正在读取招标文件正文...</strong>
                <p>文件较大时需要稍等片刻。</p>
              </div>
            ) : activeMarkdown ? (
              <MarkdownFullscreenViewer title="招标文件全屏预览">
                <MarkdownRenderer allowRawHtml={false}>
                  {activeMarkdown}
                </MarkdownRenderer>
              </MarkdownFullscreenViewer>
            ) : (
              <div className="markdown-empty-state">
                <strong>尚未导入招标文件</strong>
              </div>
            )
          )}
        </section>
      )}

    </div>
  );
}

export default DocumentAnalysisPage;

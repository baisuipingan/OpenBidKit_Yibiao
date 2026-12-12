import { useEffect, useState } from 'react';
import { loadWordExportPdfWithMeta } from '../bridge/web';

interface WordExportPreviewProps {
  assetId: string;
  locked?: boolean;
  unlockCost?: number;
  unlocking?: boolean;
  onUnlock?: () => void;
}

export default function WordExportPreview({
  assetId,
  locked = false,
  unlockCost = 1,
  unlocking = false,
  onUnlock,
}: WordExportPreviewProps) {
  const [preview, setPreview] = useState<
    { url: string; truncated: boolean; limit?: number; totalPages?: number } | { error: string }
  >();
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const request = new AbortController();
    let url: string | undefined;
    setPreview(undefined);
    void loadWordExportPdfWithMeta(assetId, request.signal).then((data) => {
      if (request.signal.aborted) return;
      url = URL.createObjectURL(data.blob);
      setPreview({
        url,
        truncated: data.truncated || locked,
        limit: data.limit,
        totalPages: data.totalPages,
      });
    }).catch((error: unknown) => {
      if (request.signal.aborted) return;
      setPreview({ error: error instanceof Error ? error.message : '无法生成分页预览' });
    });
    return () => {
      request.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [assetId, attempt, locked]);

  if (!preview) return <p className="word-export-preview-status" role="status">正在生成整本分页预览…</p>;
  if ('error' in preview) {
    return (
      <div className="word-export-preview-status">
        <p role="alert">{preview.error}</p>
        <button type="button" className="secondary-action" onClick={() => setAttempt((value) => value + 1)}>重试预览</button>
      </div>
    );
  }

  const isLockedPreview = locked || preview.truncated;
  return (
    <div className="word-export-preview">
      {isLockedPreview && (
        <div className="mb-preview-lock-banner" role="status">
          <div>
            <strong>
              试看预览模式（仅开放前 {preview.limit ?? 5} 页
              {preview.totalPages ? ` / 全文共 ${preview.totalPages} 页` : ''}）
            </strong>
            <span>当前工作区已开启商业化交付保护，解锁后可立即下载完整无水印 Word（.docx）及发送至邮箱。</span>
          </div>
          {onUnlock && (
            <button
              type="button"
              className="primary-action"
              disabled={unlocking}
              onClick={onUnlock}
            >
              {unlocking ? '正在解锁…' : `消耗 ${unlockCost} 点额度解锁完整版`}
            </button>
          )}
        </div>
      )}
      <iframe src={preview.url} title="整本排版预览" />
      {!isLockedPreview && (
        <div className="word-export-preview-actions">
          <a className="secondary-action" href={preview.url} target="_blank" rel="noopener">在新标签页打开 PDF</a>
          <a className="secondary-action" href={preview.url} download="整本排版.pdf">下载排版 PDF</a>
        </div>
      )}
    </div>
  );
}

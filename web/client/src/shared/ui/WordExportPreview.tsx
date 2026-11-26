import { useEffect, useState } from 'react';
import { loadWordExportPdf } from '../bridge/web';

export default function WordExportPreview({ assetId }: { assetId: string }) {
  const [preview, setPreview] = useState<{ url: string } | { error: string }>();
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const request = new AbortController();
    let url: string | undefined;
    setPreview(undefined);
    void loadWordExportPdf(assetId, request.signal).then(blob => {
      if (request.signal.aborted) return;
      url = URL.createObjectURL(blob);
      setPreview({ url });
    }).catch((error: unknown) => {
      if (request.signal.aborted) return;
      setPreview({ error: error instanceof Error ? error.message : '无法生成分页预览' });
    });
    return () => {
      request.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [assetId, attempt]);

  if (!preview) return <p className="word-export-preview-status" role="status">正在生成整本分页预览…</p>;
  if ('error' in preview) {
    return (
      <div className="word-export-preview-status">
        <p role="alert">{preview.error}</p>
        <button type="button" className="secondary-action" onClick={() => setAttempt(value => value + 1)}>重试预览</button>
      </div>
    );
  }
  return (
    <div className="word-export-preview">
      <iframe src={preview.url} title="整本排版预览" />
      <div className="word-export-preview-actions">
        <a className="secondary-action" href={preview.url} target="_blank" rel="noopener">在新标签页打开 PDF</a>
        <a className="secondary-action" href={preview.url} download="整本排版.pdf">下载排版 PDF</a>
      </div>
    </div>
  );
}

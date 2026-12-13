import { useEffect, useState } from 'react';
import { downloadWebSource, getWebSourceStatus } from '../bridge/web';
import { useToast } from './ToastProvider';
import { useCanManageWorkspace } from '../bridge/webSession';

export default function WebSourceLink() {
  const canManageWorkspace = useCanManageWorkspace();
  const [fileName, setFileName] = useState('');
  const [downloading, setDownloading] = useState(false);
  const { showToast } = useToast();

  useEffect(() => {
    if (!canManageWorkspace) return;
    const controller = new AbortController();
    void getWebSourceStatus(controller.signal).then((result) => {
      if (result.available) setFileName(result.fileName);
    }).catch(() => {});
    return () => controller.abort();
  }, [canManageWorkspace]);

  if (!canManageWorkspace || !fileName) return null;

  return (
    <button type="button" className="secondary-action" disabled={downloading} onClick={async () => {
      setDownloading(true);
      try {
        await downloadWebSource(fileName);
      } catch (error) {
        showToast(error instanceof Error ? error.message : '下载源码失败', 'error');
      } finally {
        setDownloading(false);
      }
    }}>{downloading ? '下载中…' : '下载此版本源码'}</button>
  );
}

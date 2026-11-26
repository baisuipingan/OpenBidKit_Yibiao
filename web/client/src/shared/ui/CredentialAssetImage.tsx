import { useEffect, useState } from 'react';

export default function CredentialAssetImage({ assetId, src, alt }: { assetId?: string; src?: string; alt: string }) {
  const [objectUrl, setObjectUrl] = useState('');
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (!assetId) return;
    const controller = new AbortController();
    let previewUrl = '';
    setObjectUrl('');
    setFailed(false);
    void import('../bridge/web')
      .then(({ loadCredentialImage }) => loadCredentialImage(assetId, controller.signal))
      .then((blob) => {
        if (controller.signal.aborted) return;
        previewUrl = URL.createObjectURL(blob);
        setObjectUrl(previewUrl);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => {
      controller.abort();
      if (previewUrl) URL.revokeObjectURL(previewUrl);
    };
  }, [assetId]);

  if (failed) return <small>图片加载失败</small>;
  return <img src={(assetId ? objectUrl : src) || undefined} alt={alt} />;
}

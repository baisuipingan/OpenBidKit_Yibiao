import { trackChangelogOpen } from '../../shared/analytics/analytics';
import { EntryBrowserDialog } from '../../shared/ui';
import { webReleaseNotes, type WebReleaseNote } from './webReleaseNotes';

interface WebChangelogDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

async function loadWebReleaseNotes() {
  return webReleaseNotes;
}

export default function WebChangelogDialog({ open, onOpenChange }: WebChangelogDialogProps) {
  return (
    <EntryBrowserDialog<WebReleaseNote>
      open={open}
      onOpenChange={onOpenChange}
      kicker="Web 版更新日志"
      fallbackTitle="更新日志"
      cardClassName="changelog-dialog"
      loadingText="正在加载更新日志…"
      errorTitle="更新日志加载失败"
      emptyTitle="暂无更新日志"
      selectLabel="选择版本"
      newerLabel="较新版本"
      olderLabel="较旧版本"
      load={loadWebReleaseNotes}
      onOpen={trackChangelogOpen}
      getKey={(entry) => entry.version}
      getOptionLabel={(entry) => entry.version}
      getTitle={(entry) => entry.version}
      renderContent={(entry) => (
        <div className="changelog-content">
          <ul>{entry.changes.map((change) => <li key={change}>{change}</li>)}</ul>
        </div>
      )}
    />
  );
}

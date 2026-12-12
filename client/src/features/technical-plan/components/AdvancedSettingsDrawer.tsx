import * as Dialog from '@radix-ui/react-dialog';
import type { ComponentProps } from 'react';
import GenerationSettingsPage from '../pages/GenerationSettingsPage';

interface AdvancedSettingsDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  settingsProps: ComponentProps<typeof GenerationSettingsPage>;
}

/**
 * 右侧滑出 720px 编制方案抽屉：无损复用完整的 7 页签 GenerationSettingsPage。
 */
export default function AdvancedSettingsDrawer({
  open,
  onOpenChange,
  settingsProps,
}: AdvancedSettingsDrawerProps) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="mb-drawer-overlay" />
        <Dialog.Content className="mb-drawer-panel" aria-describedby={undefined}>
          <div className="mb-drawer-header">
            <div>
              <span className="section-kicker">技术标</span>
              <Dialog.Title className="mb-drawer-title">编制方案</Dialog.Title>
              <p className="mb-drawer-subtitle">
                先确定篇幅与工期。参考资料、配图和排版可按需调整。
              </p>
            </div>
            <Dialog.Close asChild>
              <button type="button" className="secondary-action mb-drawer-close" aria-label="关闭编制方案">
                返回工作台
              </button>
            </Dialog.Close>
          </div>
          <div className="mb-drawer-body">
            <GenerationSettingsPage {...settingsProps} />
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}

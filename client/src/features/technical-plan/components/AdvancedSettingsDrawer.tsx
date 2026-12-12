import * as Dialog from '@radix-ui/react-dialog';
import type { ComponentProps } from 'react';
import GenerationSettingsPage from '../pages/GenerationSettingsPage';

interface AdvancedSettingsDrawerProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  settingsProps: ComponentProps<typeof GenerationSettingsPage>;
}

/**
 * 右侧滑出 720px 高级编制偏好抽屉：无损复用完整的 7 页签 GenerationSettingsPage。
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
              <span className="section-kicker">专家级精细控制 · 全功能保留</span>
              <Dialog.Title className="mb-drawer-title">高级编制偏好</Dialog.Title>
              <p className="mb-drawer-subtitle">
                涵盖原方案扩写导入、知识库文档勾选、精确字数控制、配图比例与 1/2/3/4 图布局、方案口径策略及导出模板细选。
              </p>
            </div>
            <Dialog.Close asChild>
              <button type="button" className="secondary-action mb-drawer-close" aria-label="关闭高级编制偏好">
                完成并返回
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

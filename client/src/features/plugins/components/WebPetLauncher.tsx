import { ArrowRightIcon, Cross2Icon, ReaderIcon } from '@radix-ui/react-icons';
import * as Popover from '@radix-ui/react-popover';
import { useEffect, useId, useState } from 'react';
import type { SectionId } from '../../../shared/types/navigation';
import { useWebPetState, WEB_PET_OPEN_EVENT } from '../webPetState';

interface WebPetLauncherProps {
  onSectionChange: (section: SectionId) => void;
  projectSelected: boolean;
  taskStatusLoaded: boolean;
  taskCount: number;
  task?: {
    title: string;
    detail: string;
    progress?: number;
    section: SectionId;
  };
}

const workbenchLabels: Partial<Record<SectionId, string>> = {
  'technical-plan': '技术标工作台',
  'feasibility-report': '可研工作台',
};

export default function WebPetLauncher({ onSectionChange, projectSelected, taskStatusLoaded, taskCount, task }: WebPetLauncherProps) {
  const { enabled, placement } = useWebPetState();
  const [open, setOpen] = useState(false);
  const titleId = useId();

  useEffect(() => {
    const openPanel = () => setOpen(true);
    window.addEventListener(WEB_PET_OPEN_EVENT, openPanel);
    return () => window.removeEventListener(WEB_PET_OPEN_EVENT, openPanel);
  }, []);

  useEffect(() => {
    if (!enabled) setOpen(false);
  }, [enabled]);

  if (!enabled) return null;

  const goToWorkbench = (section: SectionId) => {
    setOpen(false);
    onSectionChange(section);
  };

  const idleText = projectSelected
    ? taskStatusLoaded ? '当前项目暂无进行中的任务' : '正在读取当前项目任务'
    : '打开工作台并选择项目后，可在这里查看后台任务。';

  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger
        className={`web-pet-trigger is-${placement}`}
        aria-label={task ? `工作台助手，${task.title}` : '工作台助手'}
        title={task ? `工作台助手 · ${task.title}` : '工作台助手'}
      >
        <ReaderIcon aria-hidden="true" width={26} height={26} />
        {task && <span className="web-pet-task-dot" aria-hidden="true" />}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          className="web-pet-panel"
          side="top"
          align={placement === 'left' ? 'start' : 'end'}
          sideOffset={12}
          collisionPadding={12}
          aria-labelledby={titleId}
        >
          <header className="web-pet-panel-head">
            <ReaderIcon aria-hidden="true" width={22} height={22} />
            <h2 id={titleId}>工作台助手</h2>
            <Popover.Close className="web-pet-close" aria-label="关闭助手面板">
              <Cross2Icon aria-hidden="true" />
            </Popover.Close>
          </header>
          <div className="web-pet-task" role="status">
            {task ? (
              <>
                <strong>{task.title}</strong>
                <span>{task.detail}{taskCount > 1 ? ` · 共 ${taskCount} 项任务` : ''}</span>
                {task.progress !== undefined && (
                  <div className="web-pet-progress">
                    <progress aria-label={`${task.title}进度`} value={task.progress} max={100} />
                    <span>{task.progress}%</span>
                  </div>
                )}
              </>
            ) : <span>{idleText}</span>}
          </div>
          <div className="web-pet-actions">
            {task ? (
              <button type="button" onClick={() => goToWorkbench(task.section)}>
                打开{workbenchLabels[task.section] || '任务页面'}<ArrowRightIcon aria-hidden="true" />
              </button>
            ) : (
              <>
                <button type="button" onClick={() => goToWorkbench('technical-plan')}>{workbenchLabels['technical-plan']}</button>
                <button type="button" onClick={() => goToWorkbench('feasibility-report')}>{workbenchLabels['feasibility-report']}</button>
              </>
            )}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

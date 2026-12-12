import * as Popover from '@radix-ui/react-popover';
import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { onWebProjectChange, setProjectId } from '../shared/bridge/web';
import type { ProjectItem } from '../shared/types/ipc';
import { AppDialog, useToast } from '../shared/ui';

/**
 * 工程项目快速切换器（轻量 Popover）。
 *
 * 仅负责任意页面下的“快速切换工程”、“新建工程”与跳转“管理全部工程”；
 * 通过「工程项目」中的「全部工程项目」视图改名、搜索和删除工程。
 */

interface ProjectSwitcherProps {
  /** 切换工程项目后回调 */
  onSwitch?: (project: ProjectItem) => void;
  /** 点击“管理全部工程”后回调 */
  onManageAllProjects?: () => void;
}

export default function ProjectSwitcher({ onSwitch, onManageAllProjects }: ProjectSwitcherProps) {
  const [projects, setProjects] = useState<ProjectItem[]>([]);
  const [current, setCurrent] = useState<ProjectItem | null>(null);
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [newName, setNewName] = useState('');
  const { showToast } = useToast();

  const load = useCallback(async () => {
    try {
      const [cur, listResult] = await Promise.all([
        window.milobid.projects.current({}),
        window.milobid.projects.list(),
      ]);
      setCurrent(cur);
      setProjects(listResult?.items || []);
    } catch (error) {
      console.warn('[项目] 加载失败', error);
    }
  }, []);

  useEffect(() => {
    void load();
    return onWebProjectChange(() => {
      void load();
    });
  }, [load]);

  useEffect(() => {
    if (open) {
      void load();
    }
  }, [open, load]);

  const handleSelect = async (project: ProjectItem) => {
    if (project.id === current?.id) {
      setOpen(false);
      return;
    }
    setLoading(true);
    try {
      await window.milobid.projects.select({ projectId: project.id });
      setProjectId(project.id);
      setCurrent(project);
      setOpen(false);
      showToast(`已切换工程「${project.name}」`, 'success');
      onSwitch?.(project);
    } catch (error) {
      showToast(`切换失败：${error instanceof Error ? error.message : String(error)}`, 'error');
    } finally {
      setLoading(false);
    }
  };

  const openCreateDialog = () => {
    setOpen(false);
    setNewName('');
    setCreateOpen(true);
  };

  const submitCreate = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = newName.trim();
    if (!trimmed) {
      showToast('请输入工程项目名称', 'info');
      return;
    }
    setLoading(true);
    try {
      const created = await window.milobid.projects.create({ name: trimmed });
      setProjectId(created.id);
      setCreateOpen(false);
      setNewName('');
      showToast(`已创建并进入工程「${created.name}」`, 'success');
      await load();
      onSwitch?.(created);
    } catch (error) {
      showToast(`创建失败：${error instanceof Error ? error.message : String(error)}`, 'error');
    } finally {
      setLoading(false);
    }
  };

  if (!current) return null;

  return (
    <div className="project-switcher">
      <Popover.Root open={open} onOpenChange={setOpen}>
        <Popover.Trigger asChild>
          <button
            type="button"
            className="project-switcher-trigger"
            title={`当前工程项目：${current.name}`}
            aria-label="切换工程项目"
          >
            <span className="project-switcher-icon" aria-hidden>
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
              </svg>
            </span>
            <span className="project-switcher-name">{current.name}</span>
            <span className="project-switcher-caret" aria-hidden>
              <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round">
                <path d="M6 9l6 6 6-6" />
              </svg>
            </span>
          </button>
        </Popover.Trigger>

        <Popover.Portal>
          <Popover.Content
            className="mb-project-popover"
            side="bottom"
            align="start"
            sideOffset={6}
            collisionPadding={12}
          >
            <div className="mb-project-popover-head">
              <span>切换工程项目</span>
              <span className="mb-project-popover-count">{projects.length}</span>
            </div>

            <div className="mb-project-popover-list" role="listbox" aria-label="工程项目列表">
              {projects.map((project) => {
                const isCurrent = project.id === current.id;
                return (
                  <button
                    key={project.id}
                    type="button"
                    role="option"
                    aria-selected={isCurrent}
                    className={`mb-project-popover-item${isCurrent ? ' is-current' : ''}`}
                    disabled={loading}
                    onClick={() => void handleSelect(project)}
                  >
                    <div className="mb-project-popover-item-main">
                      <span className="mb-project-popover-item-name" title={project.name}>
                        {project.name}
                      </span>
                      <span className="mb-project-popover-item-meta">
                        {project.documentCount || 1} 份方案
                        {project.runningTasks > 0 ? ' · 进行中' : ''}
                      </span>
                    </div>
                    {isCurrent ? (
                      <svg
                        className="mb-project-popover-check"
                        width="14"
                        height="14"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2.4"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                        aria-hidden="true"
                      >
                        <polyline points="20 6 9 17 4 12" />
                      </svg>
                    ) : null}
                  </button>
                );
              })}
            </div>

            <div className="mb-project-popover-foot">
              <button
                type="button"
                className="mb-project-popover-action"
                onClick={openCreateDialog}
                disabled={loading}
              >
                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <line x1="12" y1="5" x2="12" y2="19" />
                  <line x1="5" y1="12" x2="19" y2="12" />
                </svg>
                <span>新建独立工程项目</span>
              </button>
              {onManageAllProjects ? (
                <button
                  type="button"
                  className="mb-project-popover-action is-subtle"
                  onClick={() => {
                    setOpen(false);
                    onManageAllProjects();
                  }}
                >
                  <span>管理全部工程 ({projects.length})</span>
                  <span aria-hidden="true">→</span>
                </button>
              ) : null}
            </div>
          </Popover.Content>
        </Popover.Portal>
      </Popover.Root>

      <AppDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        kicker="新建独立工程项目"
        title="为全新招标工程建立独立工作区"
        description="不同工程之间的招标资料、全局事实与方案集合完全隔离；如果只是为当前工程写新版本或新分册，请在看板使用「新建方案 / 文本」。"
        actions={
          <>
            <button type="button" className="secondary-action" onClick={() => setCreateOpen(false)} disabled={loading}>
              取消
            </button>
            <button type="submit" form="mb-switcher-create-project-form" className="primary-action" disabled={loading}>
              {loading ? '创建中...' : '创建并进入工程'}
            </button>
          </>
        }
      >
        <form id="mb-switcher-create-project-form" onSubmit={(e) => void submitCreate(e)}>
          <label className="mb-form-field">
            <span>工程项目名称 *</span>
            <input
              type="text"
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="例如：合肥高新区市政道路升级改造工程"
              autoFocus
              required
            />
          </label>
        </form>
      </AppDialog>
    </div>
  );
}

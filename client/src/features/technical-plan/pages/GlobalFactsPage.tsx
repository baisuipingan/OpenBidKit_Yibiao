import { useEffect, useMemo, useState } from 'react';
import { AppInput, MarkdownEditor, MarkdownFullscreenViewer, MarkdownRenderer, ProgressBar, useToast } from '../../../shared/ui';
import type { OutlineData } from '../../../shared/types';
import type { BackgroundTaskState, GlobalFactGroupState, GlobalFactsMode } from '../types';

interface GlobalFactsPageProps {
  stepNumber: string;
  outlineData: OutlineData | null;
  globalFacts: GlobalFactGroupState[];
  globalFactsMode: GlobalFactsMode;
  task?: BackgroundTaskState;
  aiAdjustmentRunning?: boolean;
  contentTaskStatus?: BackgroundTaskState['status'];
  /** 正文页单独“重新编制”规则和页码的任务状态；运行时不能保存，避免清掉正在编制的结果。 */
  rulePageCompileStatus?: BackgroundTaskState['status'];
  hasGeneratedBody: boolean;
  focusGroupRequest?: { groupId: string } | null;
  onGlobalFactsSaved: (globalFacts: GlobalFactGroupState[]) => Promise<void> | void;
}

const statusLabels: Record<string, string> = {
  idle: '未开始',
  running: '生成中',
  success: '已完成',
  error: '失败',
};

function createFactId() {
  const randomId = window.crypto?.randomUUID?.() || `${Date.now()}-${Math.random().toString(36).slice(2)}`;
  return `manual_${randomId.replace(/[^a-zA-Z0-9_-]/g, '_')}`.toLowerCase();
}

function formatUpdatedAt(value?: string) {
  if (!value) return '';
  const timestamp = Date.parse(value);
  if (!Number.isFinite(timestamp)) return '';
  return new Date(timestamp).toLocaleString('zh-CN', { hour12: false });
}

function getProgress(task: BackgroundTaskState | undefined, hasFacts: boolean) {
  if (task?.status === 'running') return Math.max(5, Math.min(99, task.progress || 5));
  if (task?.status === 'error') return Math.max(0, Math.min(99, task.progress || 0));
  return hasFacts ? 100 : 0;
}

function GlobalFactsPage({
  outlineData,
  globalFacts,
  globalFactsMode,
  task,
  aiAdjustmentRunning = false,
  contentTaskStatus,
  rulePageCompileStatus,
  focusGroupRequest,
  onGlobalFactsSaved,
}: GlobalFactsPageProps) {
  const { showToast } = useToast();
  const [selectedGroupId, setSelectedGroupId] = useState<string | null>(globalFacts[0]?.id || null);
  const [draftTitle, setDraftTitle] = useState('');
  const [draftContent, setDraftContent] = useState('');
  const [starting, setStarting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [progressCollapsed, setProgressCollapsed] = useState(false);
  const hasOutline = Boolean(outlineData?.outline?.length);
  const running = starting || task?.status === 'running';
  const rulePageCompiling = ['running', 'pausing', 'paused'].includes(rulePageCompileStatus || '');
  const mutationLocked = running || aiAdjustmentRunning || rulePageCompiling || ['running', 'pausing', 'paused'].includes(contentTaskStatus || '');
  const taskFailed = task?.status === 'error';
  const activeGroup = globalFacts.find((group) => group.id === selectedGroupId) || globalFacts[0] || null;
  const progress = getProgress(task, globalFacts.length > 0);
  const statusKey = running ? 'running' : taskFailed ? 'error' : globalFacts.length ? 'success' : 'idle';
  const latestLog = task?.logs?.[task.logs.length - 1] || '';
  const totalChars = useMemo(() => globalFacts.reduce((sum, group) => sum + group.content.length, 0), [globalFacts]);
  const dirty = Boolean(activeGroup && (draftTitle !== activeGroup.title || draftContent !== activeGroup.content));

  const startGeneration = async () => {
    if (mutationLocked) {
      showToast(aiAdjustmentRunning
        ? '方案口径正在 AI 调整，请等待结束后再重新拟定'
        : rulePageCompiling
          ? '规则和页码正在编制，请结束后再操作'
          : '方案口径生成任务正在运行，请等待任务结束后再操作', 'info');
      return;
    }
    if (!hasOutline) {
      showToast('请先生成目录，再进行方案口径生成', 'info');
      return;
    }

    try {
      setStarting(true);
      await window.milobid?.tasks.startGlobalFactsGeneration({ globalFactsMode });
      showToast('方案口径生成任务已在后台启动', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '启动方案口径生成失败', 'error');
    } finally {
      setStarting(false);
    }
  };

  useEffect(() => {
    if (!globalFacts.length) {
      setSelectedGroupId(null);
      return;
    }

    setSelectedGroupId((prev) => globalFacts.some((group) => group.id === prev) ? prev : globalFacts[0].id);
  }, [globalFacts]);

  useEffect(() => {
    if (focusGroupRequest) {
      setSelectedGroupId(focusGroupRequest.groupId);
    }
  }, [focusGroupRequest]);

  useEffect(() => {
    if (!activeGroup) {
      setDraftTitle('');
      setDraftContent('');
      return;
    }

    setDraftTitle(activeGroup.title);
    setDraftContent(activeGroup.content);
  }, [activeGroup?.id, activeGroup?.title, activeGroup?.content]);

  const saveFacts = async (nextFacts: GlobalFactGroupState[], message = '方案编写口径已保存') => {
    if (mutationLocked) {
      showToast(aiAdjustmentRunning
        ? '方案口径正在 AI 调整，请等待结束后再修改'
        : rulePageCompiling
          ? '规则和页码正在编制，请结束后再修改'
          : '方案口径生成任务正在运行，请等待任务结束后再修改', 'info');
      return;
    }
    try {
      setSaving(true);
      await onGlobalFactsSaved(nextFacts);
      if (nextFacts.length > globalFacts.length) setSelectedGroupId(nextFacts[nextFacts.length - 1].id);
      showToast(message, 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存方案口径失败', 'error');
    } finally {
      setSaving(false);
    }
  };

  const saveActiveGroup = async () => {
    if (!activeGroup) return;
    const title = draftTitle.trim();
    const content = draftContent.trim();
    if (!title || !content) {
      showToast('标题和内容不能为空', 'info');
      return;
    }

    await saveFacts(globalFacts.map((group) => (
      group.id === activeGroup.id
        ? { ...group, title, content, updated_at: new Date().toISOString() }
        : group
    )));
  };

  const addFactGroup = async () => {
    const nextGroup: GlobalFactGroupState = {
      id: createFactId(),
      title: '新增口径大项',
      content: '- 在此填写本方案的统一承诺。',
      updated_at: new Date().toISOString(),
    };
    await saveFacts([...globalFacts, nextGroup], '已新增口径大项');
  };

  const deleteActiveGroup = async () => {
    if (!activeGroup) return;
    await saveFacts(globalFacts.filter((group) => group.id !== activeGroup.id), '已删除口径大项');
  };

  const copyActiveGroup = async () => {
    if (!draftContent.trim()) {
      showToast('当前没有可复制的内容', 'info');
      return;
    }
    await navigator.clipboard.writeText(draftContent);
    showToast('方案口径内容已复制', 'success');
  };

  return (
    <div className="plan-step-body global-facts-page">
      <section className="global-facts-command-bar">
        <div>
          <strong>方案编写口径</strong>
          <p>为当前方案统一资源配置、施工组织和响应承诺。已有章节可按更新后的口径逐节核对。</p>
        </div>
        {globalFacts.length > 0 && (
          <div className="global-facts-stats">
            <span><strong>{globalFacts.length}</strong> 个大项</span>
            <span><strong>{totalChars}</strong> 字</span>
          </div>
        )}
        <div className="global-facts-command-actions">
          {hasOutline ? (
            <button
              type="button"
              className={globalFacts.length ? 'secondary-action' : 'primary-action'}
              onClick={() => void startGeneration()}
              disabled={mutationLocked}
            >
              {running ? 'AI 拟定中…' : globalFacts.length ? '重新拟定方案口径' : 'AI 拟定方案口径'}
            </button>
          ) : (
            <span className="mb-pill is-neutral" title="根据已生成的大纲拟定方案口径">
              生成大纲后可用 AI 拟定口径
            </span>
          )}
        </div>
      </section>

      <section className="global-facts-workspace">
        <aside className="global-facts-panel" aria-label="全局口径大项列表">
          <div className="analysis-result-head global-facts-panel-head">
            <strong>口径大项</strong>
            <span className={`content-status-badge is-${statusKey}`}>{statusLabels[statusKey]}</span>
          </div>
          <div className={`content-outline-stats global-facts-progress${progressCollapsed ? ' is-collapsed' : ''}`}>
            <button type="button" onClick={() => setProgressCollapsed((prev) => !prev)} aria-expanded={!progressCollapsed}>
              <span>设定进度</span>
              <strong>{progress}%</strong>
              <em>{progressCollapsed ? '展开' : '折叠'}</em>
            </button>
            {!progressCollapsed && (
              <div className="content-outline-stats-body">
                <ProgressBar value={progress} active={running} label={`方案口径生成进度 ${progress}%`} />
                <p>{taskFailed ? task?.error || latestLog || '方案口径生成失败，请重新拟定。' : latestLog || '点击“AI 拟定方案口径”后，后台会生成方案编写口径。'}</p>
                {taskFailed && <small>失败后不会自动重试，可点击“重新拟定”。</small>}
              </div>
            )}
          </div>
          <div className="global-facts-list">
            {globalFacts.length ? globalFacts.map((group) => (
              <button
                type="button"
                className={`global-facts-item${group.id === activeGroup?.id ? ' is-active' : ''}`}
                key={group.id}
                onClick={() => setSelectedGroupId(group.id)}
              >
                <strong>{group.title}</strong>
                <small>{group.content.length} 字{group.updated_at ? ` · ${formatUpdatedAt(group.updated_at)}` : ''}</small>
              </button>
            )) : (
              <div className="global-facts-empty-list">
                <strong>{running ? '正在拟定方案口径' : '暂无方案口径'}</strong>
                <p>{hasOutline ? '点击“AI 拟定方案口径”后，等待后台任务返回口径大项。' : '请先完成目录生成。'}</p>
              </div>
            )}
          </div>
          <div className="global-facts-panel-actions">
            <button type="button" className="secondary-action" onClick={addFactGroup} disabled={mutationLocked || saving}>新增大项</button>
          </div>
        </aside>

        <article className="global-facts-reader">
          <div className="global-facts-reader-head">
            <div>
              <span className="section-kicker">事实内容</span>
              <strong>{activeGroup?.title || '等待方案口径'}</strong>
              <p>{activeGroup ? '保存后，后续生成会使用新的方案口径。' : '可在这里核对和编辑方案口径。'}</p>
            </div>
            <div className="global-facts-reader-actions">
              <button type="button" className="secondary-action" onClick={copyActiveGroup} disabled={!activeGroup || !draftContent}>复制</button>
              <button type="button" className="danger-action" onClick={deleteActiveGroup} disabled={!activeGroup || mutationLocked || saving}>删除</button>
              <button type="button" className="primary-action" onClick={saveActiveGroup} disabled={!activeGroup || !dirty || mutationLocked || saving}>保存</button>
            </div>
          </div>

          {activeGroup ? (
            <div className="global-facts-editor-grid">
              <div className="global-facts-edit-pane">
                <label>
                  <span>大项标题</span>
                  <AppInput value={draftTitle} onChange={(event) => setDraftTitle(event.target.value)} disabled={mutationLocked || saving} />
                </label>
                <MarkdownEditor
                  value={draftContent}
                  onChange={setDraftContent}
                  disabled={mutationLocked || saving}
                  placeholder="填写后续正文需要统一使用的事实变量，例如人员、时间、型号、服务承诺等..."
                />
              </div>
              <MarkdownFullscreenViewer className="global-facts-preview-pane markdown-viewer" title={`${activeGroup.title}全屏预览`}>
                {draftContent.trim() ? (
                  <MarkdownRenderer allowRawHtml={false}>{draftContent}</MarkdownRenderer>
                ) : (
                  <p className="content-editor-empty">暂无预览内容</p>
                )}
              </MarkdownFullscreenViewer>
            </div>
          ) : (
            <div className="markdown-empty-state global-facts-empty">
              <strong>{hasOutline ? '等待方案口径生成' : '请先生成目录'}</strong>
              <p>{hasOutline ? '点击“AI 拟定方案口径”后，AI 会基于目录提前生成正文可能反复用到的编写口径。' : '目录生成完成后，点击“AI 拟定方案口径”拟定方案口径。'}</p>
            </div>
          )}
        </article>
      </section>


    </div>
  );
}

export default GlobalFactsPage;

import { useEffect, useState, useSyncExternalStore } from 'react';

import {
  BridgeError,
  getAccessToken,
  getProjectId,
  loadAgentMonitor,
  loadAgentMonitorTask,
  downloadAgentMonitorOutput,
  projectStorageKey,
  subscribeAgentMonitor,
  type AgentMonitorTaskDetail,
  type AgentMonitorTimelineEvent,
  type WebAgentMonitorSnapshot,
} from '../../../shared/bridge/web';
import { AppDialog, EmptyState, InlineSpinner } from '../../../shared/ui';

const taskLabels: Record<string, string> = {
  'bid-analysis': '招标文件分析',
  'outline-generation': '目录生成',
  'outline-adjustment': '目录调整',
  'global-facts-generation': '全局事实生成',
  'global-facts-adjustment': '全局事实调整',
  'content-generation': '正文生成',
  'section-adjustment': '小节正文调整',
  'bid-document-adjustment': '整本投标文件调整',
  'credential-analysis': '资信材料分析',
  'knowledge-extract': '知识库文档解析',
  'rejection-check': '废标检查',
  'rejection-extract': '废标规则提取',
};

const statusLabels: Record<string, string> = {
  running: '执行中',
  success: '已完成',
  error: '失败',
  paused: '已暂停',
  interrupted: '已中断',
};

const outputLabels: Record<string, string> = {
  'bid-items': '招标分析',
  outline: '目录',
  'global-facts': '全局事实',
  content: '正文',
  image: '配图',
  knowledge: '知识库文档',
};

const byteFormat = new Intl.NumberFormat('zh-CN');

const timelineLabels: Record<string, string> = {
  stage_start: '阶段开始',
  stage_end: '阶段完成',
  stage_failed: '阶段失败',
  stage_blocked: '阶段验收未通过',
  turn_start: '模型轮次开始',
  turn_end: '模型轮次结束',
  model_retry_start: '模型请求重试',
  model_retry_end: '模型请求重试结束',
  execution_retry: '阶段执行重试',
  submission_retry: '提交修复重试',
  tool_start: '开始调用工具',
  tool_end: '工具调用结束',
  compaction_start: '开始压缩上下文',
  compaction_end: '上下文压缩完成',
  idle_timeout: '长时间无活动',
  stream_error: '事件流中断',
  task_end: 'Agent 执行结束',
};

const timelineStatusLabels = {
  success: '成功',
  error: '失败',
  canceled: '已取消',
};

const timelineLimit = 120;

function mergeTimeline(previous: AgentMonitorTimelineEvent[], incoming: AgentMonitorTimelineEvent[]) {
  const events = new Map<string, AgentMonitorTimelineEvent>();
  for (const item of [...previous, ...incoming]) {
    if (Object.hasOwn(timelineLabels, item.type)) events.set(item.id, item);
  }
  return [...events.values()].sort((first, second) => second.id.localeCompare(first.id)).slice(0, timelineLimit);
}

function Timeline({ items, singleTask = false }: { items: AgentMonitorTimelineEvent[]; singleTask?: boolean }) {
  const heading = singleTask ? '任务执行时间线' : '执行时间线';
  const headingId = singleTask ? 'monitor-task-timeline' : 'monitor-timeline';
  return (
    <section className={singleTask ? undefined : 'panel web-agent-monitor-section'} aria-labelledby={headingId}>
      <h2 id={headingId}>{heading}</h2>
      {items.length === 0 ? (
        <p className="web-agent-monitor-feedback">{singleTask ? '暂无该任务的执行记录。' : '开始执行任务后，这里会显示阶段、模型轮次和工具调用。'}</p>
      ) : (
        <div className="web-agent-monitor-table">
          <table aria-labelledby={headingId}>
            <thead>
              <tr><th scope="col">时间</th>{!singleTask && <th scope="col">任务</th>}<th scope="col">事件</th><th scope="col">阶段与工具</th></tr>
            </thead>
            <tbody>
              {items.map((item) => (
                <tr key={item.id}>
                  <td>{monitorDateTime(item.at)}</td>
                  {!singleTask && <td>{taskLabels[item.kind] ?? item.kind}</td>}
                  <td>
                    {timelineLabels[item.type]}
                    {item.status ? `（${timelineStatusLabels[item.status]}）` : ''}
                    {item.attempt ? ` · 第 ${item.attempt} 次` : ''}
                  </td>
                  <td>{[item.stageId, item.tool].filter(Boolean).join(' · ')}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function MonitorTaskDialog({ projectId, taskId, checkedAt, items, onClose }: {
  projectId: string;
  taskId: string;
  checkedAt: string;
  items: AgentMonitorTimelineEvent[];
  onClose: () => void;
}) {
  const [detail, setDetail] = useState<AgentMonitorTaskDetail>();
  const [timeline, setTimeline] = useState<AgentMonitorTimelineEvent[]>([]);
  const [error, setError] = useState('');
  const [downloadError, setDownloadError] = useState('');
  const [downloadingOutputId, setDownloadingOutputId] = useState('');

  async function downloadOutput(assetId: string) {
    setDownloadingOutputId(assetId);
    setDownloadError('');
    try {
      await downloadAgentMonitorOutput(projectId, taskId, assetId);
    } catch (reason) {
      setDownloadError(reason instanceof Error ? reason.message : '下载任务产物失败');
    } finally {
      setDownloadingOutputId('');
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    loadAgentMonitorTask(projectId, taskId, controller.signal).then((result) => {
      if (controller.signal.aborted || getProjectId() !== projectId) return;
      setDetail(result);
      setTimeline((previous) => mergeTimeline(previous, result.timeline));
      setError('');
    }, (reason: unknown) => {
      if (controller.signal.aborted || getProjectId() !== projectId) return;
      setDetail(undefined);
      setTimeline([]);
      setError(reason instanceof BridgeError ? reason.message : '无法读取任务详情。');
    });
    return () => controller.abort();
  }, [projectId, taskId, checkedAt]);

  return (
    <AppDialog
      open
      onOpenChange={(open) => { if (!open) onClose(); }}
      title={detail ? `${taskLabels[detail.task.kind] ?? detail.task.kind} · 任务详情` : '任务详情'}
      cardClassName="web-agent-monitor-task-dialog"
      actions={<button type="button" className="secondary-action" onClick={onClose}>关闭</button>}
    >
      {error && <p role="alert">{error}</p>}
      {!error && !detail && <p role="status"><InlineSpinner /> 正在读取任务详情…</p>}
      {detail && (
        <div className="web-agent-monitor-task-details">
          <dl className="web-agent-monitor-task-meta">
            <div><dt>任务 ID</dt><dd><code>{detail.task.taskId}</code></dd></div>
            <div><dt>状态</dt><dd>{detail.active && detail.task.status !== 'running' ? '正在收尾' : (statusLabels[detail.task.status] ?? detail.task.status)}</dd></div>
            <div><dt>开始时间</dt><dd>{monitorDateTime(detail.task.startedAt)}</dd></div>
            {detail.task.finishedAt && <div><dt>结束时间</dt><dd>{monitorDateTime(detail.task.finishedAt)}</dd></div>}
          </dl>
          {detail.task.error && <p className="web-agent-monitor-task-error" role="alert">{detail.task.error}</p>}

          <section aria-labelledby="monitor-task-outputs">
            <h2 id="monitor-task-outputs">已登记产物</h2>
            {downloadError && <p className="web-agent-monitor-download-error" role="alert">{downloadError}</p>}
            {detail.outputs.length === 0 ? <p className="web-agent-monitor-feedback">暂无已登记产物。</p> : (
              <div className="web-agent-monitor-table">
                <table aria-labelledby="monitor-task-outputs">
                  <thead><tr><th scope="col">文件</th><th scope="col">类别</th><th scope="col">版本</th><th scope="col">字节</th><th scope="col">登记时间</th><th scope="col">操作</th></tr></thead>
                  <tbody>
                    {detail.outputs.map((file) => (
                      <tr key={file.id}>
                        <td>{file.name}</td><td>{outputLabels[file.kind] ?? file.kind}</td><td>{file.version}</td><td>{byteFormat.format(file.sizeBytes)}</td><td>{monitorDateTime(file.createdAt)}</td>
                        <td>
                          <button
                            type="button"
                            className="web-agent-monitor-download"
                            aria-label={`下载 ${file.name}`}
                            title={`下载 ${file.name}`}
                            disabled={Boolean(downloadingOutputId)}
                            onClick={() => void downloadOutput(file.id)}
                          >
                            <span>{downloadingOutputId === file.id ? '下载中' : '下载'}</span>
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            {detail.hasMoreOutputs && <p className="web-agent-monitor-feedback">已显示最近登记的 200 项产物。</p>}
          </section>

          <Timeline items={mergeTimeline(timeline, items.filter((item) => item.taskId === taskId))} singleTask />
        </div>
      )}
    </AppDialog>
  );
}

const runtimeLabels = {
  idle: '就绪',
  running: '执行中',
  unhealthy: '暂不可用',
};

const dateTime = new Intl.DateTimeFormat('zh-CN', {
  dateStyle: 'short',
  timeStyle: 'medium',
});

function monitorDateTime(value: string) {
  return <time dateTime={value}>{dateTime.format(new Date(value))}</time>;
}

function watchProject(onChange: () => void) {
  const onStorage = (event: StorageEvent) => {
    if (event.key === 'yb_user' || event.key === null) {
      window.location.reload();
      return;
    }
    if (event.key === projectStorageKey()) onChange();
  };
  window.addEventListener('storage', onStorage);
  return () => window.removeEventListener('storage', onStorage);
}

function MonitorProject({ projectId }: { projectId: string }) {
  const [snapshot, setSnapshot] = useState<WebAgentMonitorSnapshot>();
  const [timeline, setTimeline] = useState<AgentMonitorTimelineEvent[]>([]);
  const [error, setError] = useState('');
  const [refreshCount, setRefreshCount] = useState(0);
  const [selectedTaskId, setSelectedTaskId] = useState<string>();

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let loading = false;
    let refreshPending = false;
    let streamToken = getAccessToken();
    let unsubscribe: () => void;
    const onTimeline = (event: AgentMonitorTimelineEvent) => {
      if (signal.aborted || getProjectId() !== projectId) return;
      setTimeline((items) => mergeTimeline(items, [event]));
    };

    const refresh = async () => {
      if (signal.aborted || getProjectId() !== projectId) return;
      if (loading) {
        refreshPending = true;
        return;
      }
      loading = true;
      try {
        const result = await loadAgentMonitor(projectId, signal);
        if (!signal.aborted && getProjectId() === projectId) {
          setSnapshot(result);
          const recentEvents = result.timeline;
          if (recentEvents?.length) setTimeline((items) => mergeTimeline(items, recentEvents));
          setError('');
          const currentToken = getAccessToken();
          if (currentToken !== streamToken) {
            streamToken = currentToken;
            unsubscribe();
            unsubscribe = subscribeAgentMonitor(projectId, refresh, onTimeline);
          }
        }
      } catch (error) {
        if (!signal.aborted && getProjectId() === projectId) {
          setSnapshot(undefined);
          if (error instanceof BridgeError && ['FORBIDDEN', 'NOT_FOUND', 'UNAUTHORIZED'].includes(error.code)) {
            setTimeline([]);
          }
          setError(error instanceof BridgeError ? error.message : '无法读取项目状态，请稍后重试。');
        }
      } finally {
        loading = false;
        if (refreshPending) {
          refreshPending = false;
          void refresh();
        }
      }
    };

    unsubscribe = subscribeAgentMonitor(projectId, refresh, onTimeline);
    void refresh();
    const poll = window.setInterval(refresh, 15_000);
    return () => {
      controller.abort();
      unsubscribe();
      window.clearInterval(poll);
    };
  }, [projectId, refreshCount]);

  if (error) {
    return (
      <EmptyState title="读取监视器失败" hint={error} tone="error">
        <button
          type="button"
          className="secondary-action"
          onClick={() => {
            setError('');
            setRefreshCount((count) => count + 1);
          }}
        >
          重试
        </button>
      </EmptyState>
    );
  }

  if (!snapshot) {
    return <p className="web-agent-monitor-feedback" role="status"><InlineSpinner /> 正在读取项目状态…</p>;
  }

  return (
    <>
      <section className="panel web-agent-monitor-runtime" aria-labelledby="monitor-runtime">
        <div>
          <h2 id="monitor-runtime">{snapshot.projectName}</h2>
          <p>当前项目 · {snapshot.message}</p>
        </div>
        <div className="web-agent-monitor-runtime-status">
          <span className={'web-agent-monitor-status is-' + snapshot.phase}>{runtimeLabels[snapshot.phase]}</span>
          <span>更新于 {monitorDateTime(snapshot.checkedAt)}</span>
        </div>
      </section>

      <section className="panel web-agent-monitor-section" aria-labelledby="monitor-active">
        <h2 id="monitor-active">活动会话 <span className="web-agent-monitor-count">{snapshot.activeSessions.length}</span></h2>
        {snapshot.activeSessions.length === 0 ? (
          <p className="web-agent-monitor-feedback">当前没有活动会话</p>
        ) : (
          <ul className="web-agent-monitor-active">
            {snapshot.activeSessions.map((session) => (
              <li key={session.taskId}>
                <button type="button" className="text-button" onClick={() => setSelectedTaskId(session.taskId)}>{taskLabels[session.kind] ?? session.kind}</button>
                <span>开始于 {monitorDateTime(session.startedAt)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <Timeline items={timeline} />

      <section className="panel web-agent-monitor-section" aria-labelledby="monitor-history">
        <h2 id="monitor-history">近期任务</h2>
        {snapshot.recentTasks.length === 0 ? (
          <p className="web-agent-monitor-feedback">当前项目暂无任务记录</p>
        ) : (
          <div className="web-agent-monitor-table">
            <table aria-labelledby="monitor-history">
              <thead>
                <tr><th scope="col">任务</th><th scope="col">状态</th><th scope="col">开始时间</th><th scope="col">结束时间</th></tr>
              </thead>
              <tbody>
                {snapshot.recentTasks.map((task) => (
                  <tr key={task.taskId}>
                    <td><button type="button" className="text-button" onClick={() => setSelectedTaskId(task.taskId)}>{taskLabels[task.kind] ?? task.kind}</button></td>
                    <td><span className={'web-agent-monitor-status is-' + task.status}>{statusLabels[task.status] ?? task.status}</span></td>
                    <td>{monitorDateTime(task.startedAt)}</td>
                    <td>{task.finishedAt ? monitorDateTime(task.finishedAt) : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {selectedTaskId && (
        <MonitorTaskDialog
          key={selectedTaskId}
          projectId={projectId}
          taskId={selectedTaskId}
          checkedAt={snapshot.checkedAt}
          items={timeline}
          onClose={() => setSelectedTaskId(undefined)}
        />
      )}
    </>
  );
}

export default function WebAgentMonitorWindow() {
  const projectId = useSyncExternalStore(watchProject, getProjectId);
  const workbenchUrl = new URL(window.location.href);
  workbenchUrl.searchParams.delete('window');

  return (
    <main className="web-agent-monitor">
      <div className="web-agent-monitor-content">
        <header className="web-agent-monitor-header">
          <h1>Pi Agent 执行监视器</h1>
          <a className="text-button" href={workbenchUrl.href}>返回工作台</a>
        </header>

        {projectId ? (
          <MonitorProject key={projectId} projectId={projectId} />
        ) : (
          <EmptyState title="尚未选择项目" hint="请返回工作台选择项目，再打开执行监视器。" />
        )}
      </div>
    </main>
  );
}

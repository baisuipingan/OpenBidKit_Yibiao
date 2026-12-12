import { useEffect, useState, useSyncExternalStore } from 'react';
import WebPetLauncher from '../features/plugins/components/WebPetLauncher';
import { BridgeError, getProjectId, loadWebProjectTasks, onWebEventReconnect, onWebProjectChange, type WebProjectTaskStatus } from '../shared/bridge/web';
import type { AgentRuntimeStatus } from '../shared/types';
import type { SectionId } from '../shared/types/navigation';

interface RuntimeStatusProps {
  onSectionChange: (section: SectionId) => void;
}

const phaseLabels: Record<string, string> = {
  stopped: 'Agent 已停止',
  starting: 'Agent 正在启动',
  idle: 'Agent 空闲',
  running: 'Agent 任务运行中',
  aborting: 'Agent 正在停止任务',
  unhealthy: 'Agent 服务异常',
  restarting: 'Agent 正在重启',
  closing: 'Agent 正在关闭',
};

function shouldShowStatus(status: AgentRuntimeStatus | null) {
  if (!status) return false;
  return Boolean(
    status.active_tasks?.length
    || status.restart_pending
    || status.phase === 'starting'
    || status.phase === 'running'
    || status.phase === 'aborting'
    || status.phase === 'unhealthy'
    || status.phase === 'restarting'
    || status.phase === 'closing'
    || status.last_health_error
  );
}

function getTone(status: AgentRuntimeStatus) {
  if (status.phase === 'unhealthy') return 'error';
  if (status.restart_pending || status.last_health_error) return 'warning';
  if (status.active_tasks?.length || status.phase === 'running') return 'running';
  return 'info';
}

function RuntimeStatusBar() {
  const [status, setStatus] = useState<AgentRuntimeStatus | null>(null);

  useEffect(() => {
    let disposed = false;
    const refresh = () => {
      void window.milobid?.agent.getStatus()
        .then((nextStatus) => {
          if (!disposed) setStatus(nextStatus);
        })
        .catch(() => undefined);
    };
    refresh();
    const poll = window.milobid.platform === 'web' ? window.setInterval(refresh, 5000) : undefined;

    const unsubscribe = window.milobid?.agent.onStatus((nextStatus) => {
      setStatus(nextStatus);
    });

    return () => {
      disposed = true;
      window.clearInterval(poll);
      unsubscribe?.();
    };
  }, []);

  if (!shouldShowStatus(status)) return null;

  const activeTasks = status?.active_tasks || [];
  const activeTask = activeTasks.find((task) => task.is_primary) || activeTasks[0] || null;
  const runtimeName = status?.runtime_name || '智能体';
  const title = activeTask?.title
    ? `${runtimeName} · ${activeTask.title}${activeTasks.length > 1 ? ` 等 ${activeTasks.length} 个 Session` : ''}`
    : `${runtimeName} · ${phaseLabels[status?.phase || ''] || '运行状态'}`;
  const message = activeTask?.progress_text || status?.message || '等待 Agent 真实进度';
  const elapsedText = activeTask ? `已运行 ${activeTask.elapsed_seconds}s` : '';
  const idleText = activeTask ? `空闲 ${activeTask.idle_seconds}s` : '';
  const sessionText = activeTasks.length > 1 ? `活动 Session ${activeTasks.length} 个` : '';
  const proxyText = status?.proxy ? `模型队列 ${status.proxy.active}/${status.proxy.queued}/${status.proxy.limit}` : '';
  const warningText = status?.last_health_error || (status?.restart_pending ? `${runtimeName} 将在空闲后自动重启` : '');

  return (
    <div className={`agent-runtime-status-bar is-${getTone(status as AgentRuntimeStatus)}`} role="status" aria-live="polite">
      <span className="agent-runtime-status-dot" aria-hidden="true" />
      <div className="agent-runtime-status-copy">
        <strong>{title}</strong>
        <span>{warningText || message}</span>
      </div>
      <div className="agent-runtime-status-meta">
        {elapsedText && <em>{elapsedText}</em>}
        {idleText && <em>{idleText}</em>}
        {sessionText && <em>{sessionText}</em>}
        {proxyText && <em>{proxyText}</em>}
      </div>
    </div>
  );
}

const taskLabels: Record<string, string> = {
  'bid-section-extraction': '标段识别',
  'bid-analysis': '招标文件解析',
  'outline-generation': '目录生成',
  'outline-adjustment': '目录 AI 调整',
  'bid-template-extraction': '投标模版提取',
  'rule-page-compile': '规则和页码编制',
  'global-facts-generation': '全局事实设定',
  'global-facts-adjustment': '全局事实 AI 调整',
  'content-generation': '正文生成',
  'section-adjustment': '小节正文调整',
  'bid-document-adjustment': '整本投标文件调整',
  'feasibility-analysis': '可研 · 资料分析',
  'feasibility-outline': '可研 · 目录生成',
  'feasibility-outline-adjustment': '可研 · 目录调整',
  'feasibility-parameters': '可研 · 关键参数生成',
  'feasibility-content': '可研 · 正文生成',
  'feasibility-human-writing': '可研 · 自然化审校',
};

const contentPhaseLabels: Record<string, string> = {
  planning: '正文编排',
  restoring: '原方案还原',
  generating: '正文生成',
  'business-filling': '商务字段填写',
  'layout-checking': '格式自检',
  auditing: '正文校验',
  'table-cleaning': '表格整理',
  'word-converting': '转换 Word',
  'export-repair': '导出修复',
};

const taskStatusLabels: Record<string, string> = {
  running: '执行中',
  pausing: '正在暂停',
  paused: '已暂停',
  waiting: '等待处理',
  pending: '等待开始',
};

function WebRuntimeStatusBar({ onSectionChange }: RuntimeStatusProps) {
  const projectId = useSyncExternalStore(onWebProjectChange, getProjectId);
  const [snapshot, setSnapshot] = useState<{ projectId: string; tasks: WebProjectTaskStatus[] }>();

  useEffect(() => {
    if (!projectId) return;
    const controller = new AbortController();
    let timer: number | undefined;
    let loading = false;
    let pending = false;

    const refresh = async () => {
      timer = undefined;
      if (loading) {
        pending = true;
        return;
      }
      loading = true;
      try {
        const tasks = await loadWebProjectTasks(projectId, controller.signal);
        if (!controller.signal.aborted && getProjectId() === projectId) setSnapshot({ projectId, tasks });
      } catch (error) {
        if (error instanceof BridgeError && ['NOT_FOUND', 'FORBIDDEN', 'UNAUTHORIZED'].includes(error.code)
          && !controller.signal.aborted && getProjectId() === projectId) {
          setSnapshot({ projectId, tasks: [] });
        }
      } finally {
        loading = false;
        if (pending && !controller.signal.aborted) {
          pending = false;
          schedule();
        }
      }
    };
    function schedule() {
      if (!controller.signal.aborted && timer === undefined) timer = window.setTimeout(refresh, 300);
    }

    const unsubscribeTask = window.milobid.tasks.onTaskEvent(schedule);
    const unsubscribeReconnect = onWebEventReconnect(schedule);
    void refresh();
    const poll = window.setInterval(schedule, 5000);
    return () => {
      controller.abort();
      unsubscribeTask();
      unsubscribeReconnect();
      window.clearTimeout(timer);
      window.clearInterval(poll);
    };
  }, [projectId]);

  const projectSnapshot = snapshot?.projectId === projectId ? snapshot : undefined;
  const tasks = projectSnapshot?.tasks || [];
  const task = tasks[0];
  const title = taskLabels[task?.type] || '项目任务';
  const phase = task?.phase && contentPhaseLabels[task.phase];
  const status = taskStatusLabels[task?.status] || '执行中';
  const tone = task?.status === 'running' ? 'running' : 'info';
  const detail = phase && phase !== title ? `${status} · ${phase}` : status;

  return (
    <>
      {task ? (
        <div className={`agent-runtime-status-bar has-project-task is-${tone}`} role="status" aria-live="polite">
          <span className="agent-runtime-status-dot" aria-hidden="true" />
          <div className="agent-runtime-status-copy">
            <strong>{title}</strong>
            <span>{detail}</span>
          </div>
          <div className="agent-runtime-status-meta">
            {task.progress !== undefined && <em>任务 {task.progress}%</em>}
            {phase && task.phaseProgress !== undefined && <em>当前阶段 {task.phaseProgress}%</em>}
            {tasks.length > 1 && <em>共 {tasks.length} 项任务</em>}
          </div>
        </div>
      ) : <RuntimeStatusBar key={projectId} />}
      <WebPetLauncher
        onSectionChange={onSectionChange}
        projectSelected={Boolean(projectId)}
        taskStatusLoaded={Boolean(projectSnapshot)}
        taskCount={tasks.length}
        task={task && {
          title,
          detail,
          progress: task.progress,
          section: task.type.startsWith('feasibility-') ? 'feasibility-report' : 'technical-plan',
        }}
      />
    </>
  );
}

export default function AgentRuntimeStatusBar(props: RuntimeStatusProps) {
  return window.milobid.platform === 'web' ? <WebRuntimeStatusBar {...props} /> : <RuntimeStatusBar />;
}

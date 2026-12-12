import { useEffect, useState, useSyncExternalStore } from 'react';
import { AppDialog, ProgressBar, useToast } from '../shared/ui';
import { loadWebProjectHistory, webOperations } from '../shared/bridge/web';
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
        {activeTask && <ProgressBar active value={100} className="qc-progress is-indeterminate" label="任务执行中" />}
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
  'blind-check': '暗标合规检查',
  'blind-fix': '暗标合规修复',
  'blind-check-preset-extraction': '提取暗标要求',
  'rejection-extract': '提取废标条款',
  'rejection-check': '废标项逐条排查',
  'rejection-logic': '逻辑检查',
  'rejection-typo': '错别字检查',
  'duplicate-check': '标书查重',
  'ai-evaluation': 'AI 模拟评标',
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
  adjusting: '修订正文',
  verifying: '校验修订结果',
  saving: '保存修订',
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
  success: '已完成', error: '失败', interrupted: '已中断', canceled: '已取消',
  running: '执行中',
  pausing: '正在暂停',
  paused: '已暂停',
  waiting: '等待处理',
  pending: '等待开始',
};

function taskTitle(task: WebProjectTaskStatus) {
  if (task.fix) return task.fix === 'batch' ? 'AI 批量修复一致性风险' : 'AI 修复一致性风险';
  return task.type === 'request' ? task.message! : taskLabels[task.type] || '项目任务';
}
function taskSection(type: string): SectionId {
  if (type.startsWith('blind-')) return 'blind-check';
  if (type.startsWith('rejection-')) return 'rejection-check';
  if (type === 'duplicate-check' || type === 'ai-evaluation') return type;
  return type.startsWith('feasibility-') ? 'feasibility-report' : 'technical-plan';
}
function elapsed(task: WebProjectTaskStatus, now: number) {
  const started = Date.parse(task.startedAt || '');
  if (!Number.isFinite(started)) return '';
  const seconds = Math.max(0, Math.floor((now - started) / 1000));
  const hours = Math.floor(seconds / 3600);
  return `已运行 ${hours ? hours + ':' : ''}${String(Math.floor(seconds / 60) % 60).padStart(2, '0')}:${String(seconds % 60).padStart(2, '0')}`;
}
function isModelWait(task: WebProjectTaskStatus) {
  return ['bid-document-adjustment','section-adjustment'].includes(task.type) && task.status === 'running';
}
function TaskProgress({ task }: {task: WebProjectTaskStatus}) {
  const known = task.progress !== undefined && task.progress > 0 && !isModelWait(task);
  return <ProgressBar active={known && task.status === 'running'} value={known ? task.progress! : 0}
    className={known ? 'qc-progress' : 'qc-progress is-indeterminate'} label={known ? `进度 ${task.progress}%` : '正在处理，进度待回报'} />;
}

function WebRuntimeStatusBar({ onSectionChange }: RuntimeStatusProps) {
  const projectId = useSyncExternalStore(onWebProjectChange, getProjectId);
  const { showToast } = useToast();
  const [open, setOpen] = useState(false);
  const [action, setAction] = useState('');
  const [history, setHistory] = useState<WebProjectTaskStatus[]>([]);
  const [now, setNow] = useState(Date.now);
  const [, updateRequests] = useState(0);
  const [offline, setOffline] = useState(false);
  const [snapshot, setSnapshot] = useState<{ projectId: string; tasks: WebProjectTaskStatus[] }>();

  useEffect(() => {
    if (!open || !projectId) return;
    const controller = new AbortController();
    setHistory([]);
    void loadWebProjectHistory(projectId, controller.signal).then(setHistory).catch(() => {
      if (!controller.signal.aborted) showToast('读取最近任务失败', 'error');
    });
    return () => controller.abort();
  }, [open, projectId, showToast, snapshot?.tasks.length]);

  useEffect(() => {
    if (!projectId) return;
    const controller = new AbortController();
    let timer: number | undefined;
    let loading = false;
    let pending = false;
    let lastChecks: string | undefined;
    let lastAdjustment: string | undefined;

    const refresh = async () => {
      timer = undefined;
      if (loading) {
        pending = true;
        return;
      }
      loading = true;
      try {
        const tasks = await loadWebProjectTasks(projectId, controller.signal);
        if (!controller.signal.aborted && getProjectId() === projectId) {
          const checks = tasks.filter(task => /^(blind|rejection)-/.test(task.type)).map(task => task.taskId).sort().join(',');
          if (lastChecks !== undefined && lastChecks !== checks) window.dispatchEvent(new Event('milobid-quality-changed'));
          lastChecks = checks;
          const adjustment = tasks.find(task => ['section-adjustment','bid-document-adjustment'].includes(task.type))?.taskId || '';
          window.dispatchEvent(new CustomEvent('milobid-adjustment-pulse', { detail: adjustment }));
          if (adjustment !== lastAdjustment && (lastAdjustment || adjustment)) {
            window.dispatchEvent(new CustomEvent('milobid-adjustment-changed', { detail: adjustment }));
          }
          lastAdjustment = adjustment;
          setSnapshot({ projectId, tasks });
          setOffline(false);
        }
      } catch (error) {
        if (!controller.signal.aborted) setOffline(true);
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

    const requestsChanged = () => { updateRequests(v => v + 1); schedule(); };
    const showCenter = () => { setOpen(true); schedule(); };
    window.addEventListener('milobid-operations', requestsChanged);
    window.addEventListener('milobid-task-center', showCenter);
    const unsubscribeTask = window.milobid.tasks.onTaskEvent(schedule);
    const unsubscribeReconnect = onWebEventReconnect(schedule);
    void refresh();
    const poll = window.setInterval(schedule, 5000);
    return () => {
      controller.abort();
      window.removeEventListener('milobid-operations', requestsChanged);
      window.removeEventListener('milobid-task-center', showCenter);
      unsubscribeTask();
      unsubscribeReconnect();
      window.clearTimeout(timer);
      window.clearInterval(poll);
    };
  }, [projectId]);

  const projectSnapshot = snapshot?.projectId === projectId ? snapshot : undefined;
  const tasks = [...(projectSnapshot?.tasks || []), ...webOperations(projectId).reverse()];
  const count = tasks.length;
  useEffect(() => {
    if (!count) return;
    const ticker = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(ticker);
  }, [count]);
  const handleAction = async (item: WebProjectTaskStatus, retry: boolean) => {
    if (action) return;
    setAction(item.taskId);
    try {
      if (retry) {
        await window.milobid.tasks.startBidDocumentAdjustment?.({ resume: true, retryTaskId: item.taskId });
      } else {
        await window.milobid.tasks.stopAdjustment({ taskId: item.taskId });
      }
      showToast(retry ? '已重新提交调整' : '已请求停止，正在同步结果', 'info');
      window.dispatchEvent(new Event('milobid-operations'));
    } catch (error) {
      showToast(error instanceof Error ? error.message : '任务操作失败', error instanceof BridgeError && error.code === 'TASK_RUNNING' ? 'info' : 'error');
    } finally { setAction(''); }
  };
  const task = tasks[0];
  const title = task ? taskTitle(task) : '项目任务';
  const phase = task?.phase && contentPhaseLabels[task.phase] || (task?.fix ? '修订正文' : '');
  const status = taskStatusLabels[task?.status] || '执行中';
  const tone = task?.status === 'running' ? 'running' : 'info';
  const detail = [status, phase !== title && phase, task?.message !== title && task?.message, offline && '连接中断，正在重试'].filter(Boolean).join(' · ');

  return (
    <>
      {task ? (
        <div className={`agent-runtime-status-bar has-project-task is-${tone}`} role="status" aria-live="polite">
          <span className="agent-runtime-status-dot" aria-hidden="true" />
          <div className="agent-runtime-status-copy">
            <strong>{title}</strong>
            <span title={detail}>{detail}</span>
            <TaskProgress task={task} />
          </div>
          <div className="agent-runtime-status-meta">
            {task.startedAt && <em>{elapsed(task, now)}</em>}
            {task.progress !== undefined && !isModelWait(task) && <em>任务 {task.progress}%</em>}
            {phase && task.phaseProgress !== undefined && <em>当前阶段 {task.phaseProgress}%</em>}
            {['bid-document-adjustment', 'section-adjustment'].includes(task.type) && <button type="button" className="text-button" disabled={!!action || offline} onClick={() => void handleAction(task, false)}>停止任务</button>}
            <button type="button" className="text-button" onClick={() => setOpen(true)}>查看任务（{tasks.length}）</button>
          </div>
        </div>
      ) : <RuntimeStatusBar key={projectId} />}
      <AppDialog open={open} onOpenChange={setOpen} title="项目任务" description="查看当前进度和各类任务最近一次执行结果"
        actions={<button type="button" className="secondary-action" onClick={() => setOpen(false)}>关闭</button>}>
        <div className="qc-list">
          {offline && <p>任务状态同步中断，正在重试。</p>}
          {!count && <p>当前没有运行中的任务</p>}
          {[tasks, history].map((items, index) => <div key={index}>
            {index === 1 && <strong>最近记录</strong>}
            {items.map(item => <article key={item.taskId} className="qc-row">
              <strong>{taskTitle(item)} · {taskStatusLabels[item.status] || item.status}</strong>
              {index === 0 && <><small>{elapsed(item, now)} {item.progress != null && !isModelWait(item) && ` · ${item.progress}%`}</small></>}
              {item.message && item.type !== 'request' && <small>{item.message}</small>}
              <div className="qc-actions">
                {item.type !== 'request' && <button className="text-button" type="button" onClick={() => {setOpen(false); onSectionChange(taskSection(item.type));}}>前往处理</button>}
                {index === 0 && ['bid-document-adjustment','section-adjustment'].includes(item.type) &&
                  <button className="inline-action is-danger" type="button" disabled={!!action} onClick={() => void handleAction(item,false)}>停止任务</button>}
                {index === 1 && ['error','interrupted'].includes(item.status) && item.type === 'bid-document-adjustment' &&
                  <button className="text-button" type="button" disabled={!!action || !!count} onClick={() => void handleAction(item,true)}>重试调整</button>}
              </div>
            </article>)}
          </div>)}
        </div>
      </AppDialog>
      <WebPetLauncher
        onSectionChange={onSectionChange}
        projectSelected={Boolean(projectId)}
        taskStatusLoaded={Boolean(projectSnapshot)}
        taskCount={tasks.length}
        task={task && {
          title,
          detail,
          progress: task.progress,
          section: taskSection(task.type),
        }}
      />
    </>
  );
}

export default function AgentRuntimeStatusBar(props: RuntimeStatusProps) {
  return window.milobid.platform === 'web' ? <WebRuntimeStatusBar {...props} /> : <RuntimeStatusBar />;
}

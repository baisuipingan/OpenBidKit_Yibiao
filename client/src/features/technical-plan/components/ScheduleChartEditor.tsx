import { useCallback, useEffect, useMemo, useState } from 'react';
import { withAuthAssetUrl } from '../../../shared/bridge/web';
import type {
  EngineeringChartOutlineSection,
  EngineeringChartSummary,
  ScheduleChartSpec,
  ScheduleTaskItem,
} from '../../../shared/types';
import { AppDialog, AppSelect, useToast } from '../../../shared/ui';
import type { BidFormatMode } from '../types';
import {
  autoSuggestSectionId,
  buildAOAGraph,
  computeCPM,
  DEFAULT_SCHEDULE_TASKS,
  defaultTaskCode,
  normalizeDurationToTarget,
  wouldCreateCycle,
} from '../services/cpm';

interface ScheduleChartEditorProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bidFormatMode: BidFormatMode;
  fallbackSections?: EngineeringChartOutlineSection[];
  onChartsChanged?: () => void;
}

type ScheduleChartType = 'schedule_gantt' | 'schedule_network';
type PreviewTab = 'gantt' | 'network' | 'rendered';

function todayIso(): string {
  const d = new Date();
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  return `${d.getFullYear()}-${mm}-${dd}`;
}

function defaultTitleFor(chartType: ScheduleChartType): string {
  return chartType === 'schedule_network' ? '施工进度双代号网络计划图' : '施工总进度计划横道图';
}

function truncateText(text: string, maxLen: number): string {
  const chars = [...(text || '').trim()];
  if (chars.length <= maxLen) return chars.join('');
  return `${chars.slice(0, Math.max(1, maxLen - 1)).join('')}…`;
}

export default function ScheduleChartEditor({
  open,
  onOpenChange,
  bidFormatMode,
  fallbackSections = [],
  onChartsChanged,
}: ScheduleChartEditorProps) {
  const { showToast } = useToast();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [rendering, setRendering] = useState(false);
  const [aiInitializing, setAiInitializing] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const [savedCharts, setSavedCharts] = useState<EngineeringChartSummary[]>([]);
  const [sections, setSections] = useState<EngineeringChartOutlineSection[]>(fallbackSections);
  const [lockedDurationDays, setLockedDurationDays] = useState(0);

  const [activeChartId, setActiveChartId] = useState<string>('');
  const [chartType, setChartType] = useState<ScheduleChartType>('schedule_gantt');
  const [previewTab, setPreviewTab] = useState<PreviewTab>('gantt');
  const [title, setTitle] = useState(defaultTitleFor('schedule_gantt'));
  const [sectionId, setSectionId] = useState('');
  const [startDate, setStartDate] = useState(todayIso);
  const [grayscale, setGrayscale] = useState(bidFormatMode === 'blind');
  const [tasks, setTasks] = useState<ScheduleTaskItem[]>(() => DEFAULT_SCHEDULE_TASKS.map((t) => ({ ...t })));
  const [renderedAssetId, setRenderedAssetId] = useState('');
  const [thumbnailUrl, setThumbnailUrl] = useState('');
  const [zoom, setZoom] = useState(1);
  const [editingPredTaskId, setEditingPredTaskId] = useState<string | null>(null);

  const cpm = useMemo(() => computeCPM(tasks), [tasks]);
  const aoaGraph = useMemo(() => buildAOAGraph(cpm), [cpm]);

  const applyChartRecord = useCallback(
    (chart: EngineeringChartSummary) => {
      const cType: ScheduleChartType =
        chart.chartType === 'schedule_network' ? 'schedule_network' : 'schedule_gantt';
      const rawSpec = (chart.spec || {}) as Partial<ScheduleChartSpec>;
      const loadedTasks = Array.isArray(rawSpec.tasks) && rawSpec.tasks.length > 0
        ? rawSpec.tasks.map((t, idx) => ({
            id: t.id || `T${idx + 1}`,
            code: t.code || defaultTaskCode(idx),
            name: t.name || `工序 ${idx + 1}`,
            duration: Math.max(1, Number(t.duration) || 1),
            predecessors: Array.isArray(t.predecessors) ? [...t.predecessors] : [],
            group: t.group || '',
          }))
        : DEFAULT_SCHEDULE_TASKS.map((t) => ({ ...t }));

      setActiveChartId(chart.id);
      setChartType(cType);
      setPreviewTab(cType === 'schedule_network' ? 'network' : 'gantt');
      setTitle(chart.title || defaultTitleFor(cType));
      setSectionId(chart.sectionId || '');
      setStartDate(rawSpec.startDate || todayIso());
      setGrayscale(Boolean(chart.grayscale || bidFormatMode === 'blind'));
      setTasks(loadedTasks);
      setRenderedAssetId(chart.renderedAssetId || '');
      setThumbnailUrl(chart.thumbnailUrl || '');
      setEditingPredTaskId(null);
    },
    [bidFormatMode],
  );

  const startNewChartDraft = useCallback(
    (nextType: ScheduleChartType, availSections: EngineeringChartOutlineSection[], lockedDays: number) => {
      const baseTasks = DEFAULT_SCHEDULE_TASKS.map((t) => ({ ...t, predecessors: [...t.predecessors] }));
      const scaled = lockedDays > 0 ? normalizeDurationToTarget(baseTasks, lockedDays) : baseTasks;
      setActiveChartId('');
      setChartType(nextType);
      setPreviewTab(nextType === 'schedule_network' ? 'network' : 'gantt');
      setTitle(defaultTitleFor(nextType));
      setSectionId(autoSuggestSectionId(availSections, 'schedule'));
      setStartDate(todayIso());
      setGrayscale(bidFormatMode === 'blind');
      setTasks(scaled);
      setRenderedAssetId('');
      setThumbnailUrl('');
      setEditingPredTaskId(null);
    },
    [bidFormatMode],
  );

  const loadCharts = useCallback(
    async (preferChartId?: string) => {
      if (!window.milobid?.charts) return;
      setLoading(true);
      try {
        const res = await window.milobid.charts.list();
        const availSections = res.outlineSections?.length ? res.outlineSections : fallbackSections;
        setSections(availSections);
        setLockedDurationDays(res.lockedDurationDays || 0);

        const scheduleItems = (res.items || []).filter(
          (item) => item.chartType === 'schedule_gantt' || item.chartType === 'schedule_network',
        );
        setSavedCharts(scheduleItems);

        const targetId = preferChartId || activeChartId;
        const matched = targetId ? scheduleItems.find((item) => item.id === targetId) : undefined;
        if (matched) {
          applyChartRecord(matched);
        } else if (scheduleItems.length > 0 && !preferChartId) {
          applyChartRecord(scheduleItems[0]);
        } else if (scheduleItems.length === 0) {
          startNewChartDraft('schedule_gantt', availSections, res.lockedDurationDays || 0);
        }
      } catch (err) {
        showToast(err instanceof Error ? err.message : '读取施工进度图件失败', 'error');
      } finally {
        setLoading(false);
      }
    },
    [activeChartId, applyChartRecord, fallbackSections, showToast, startNewChartDraft],
  );

  useEffect(() => {
    if (open) {
      void loadCharts();
    } else {
      setEditingPredTaskId(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const handleViewSwitch = (nextTab: PreviewTab) => {
    setPreviewTab(nextTab);
    if (nextTab === 'gantt' || nextTab === 'network') {
      const nextType: ScheduleChartType = nextTab === 'network' ? 'schedule_network' : 'schedule_gantt';
      setChartType(nextType);
      if (title === defaultTitleFor('schedule_gantt') || title === defaultTitleFor('schedule_network')) {
        setTitle(defaultTitleFor(nextType));
      }
    }
  };

  const handleTaskChange = (idx: number, patch: Partial<ScheduleTaskItem>) => {
    setTasks((prev) =>
      prev.map((item, i) => (i === idx ? { ...item, ...patch } : item)),
    );
  };

  const handleTogglePredecessor = (taskId: string, predId: string) => {
    setTasks((prev) =>
      prev.map((item) => {
        if (item.id !== taskId) return item;
        const exists = item.predecessors.includes(predId);
        if (exists) {
          return { ...item, predecessors: item.predecessors.filter((id) => id !== predId) };
        }
        if (wouldCreateCycle(prev, taskId, predId)) {
          showToast('不能选择会造成循环依赖的紧前工序', 'info');
          return item;
        }
        return { ...item, predecessors: [...item.predecessors, predId] };
      }),
    );
  };

  const handleAddTask = () => {
    setTasks((prev) => {
      const nextNum = prev.length + 1;
      let nextId = `T${nextNum}`;
      const usedIds = new Set(prev.map((t) => t.id));
      let counter = nextNum;
      while (usedIds.has(nextId)) {
        counter += 1;
        nextId = `T${counter}`;
      }
      const lastTask = prev[prev.length - 1];
      return [
        ...prev,
        {
          id: nextId,
          code: defaultTaskCode(prev.length),
          name: `新增施工工序 ${nextNum}`,
          duration: 15,
          predecessors: lastTask ? [lastTask.id] : [],
          group: lastTask?.group || '主体工程',
        },
      ];
    });
  };

  const handleMoveTask = (idx: number, dir: -1 | 1) => {
    const target = idx + dir;
    if (target < 0 || target >= tasks.length) return;
    setTasks((prev) => {
      const copy = [...prev];
      const [moved] = copy.splice(idx, 1);
      copy.splice(target, 0, moved);
      return copy;
    });
  };

  const handleDeleteTask = (taskId: string) => {
    if (tasks.length <= 1) {
      showToast('至少保留 1 条施工工序', 'info');
      return;
    }
    setTasks((prev) =>
      prev
        .filter((t) => t.id !== taskId)
        .map((t) => ({
          ...t,
          predecessors: t.predecessors.filter((pid) => pid !== taskId),
        })),
    );
    if (editingPredTaskId === taskId) setEditingPredTaskId(null);
  };

  const handleAlignLockedDuration = () => {
    if (lockedDurationDays <= 0) {
      showToast('当前项目尚未在阶段 2 锁定合同工期', 'info');
      return;
    }
    const aligned = normalizeDurationToTarget(tasks, lockedDurationDays);
    setTasks(aligned);
    showToast(`已将关键线路总工期对齐至锁定工期 ${lockedDurationDays} 天`, 'success');
  };

  const handleAiInitSchedule = async () => {
    if (!window.milobid?.charts || aiInitializing) return;
    setAiInitializing(true);
    try {
      const res = await window.milobid.charts.aiInitSchedule({
        totalDurationDays: lockedDurationDays > 0 ? lockedDurationDays : undefined,
        startDate,
      });
      if (res.tasks?.length) {
        setTasks(res.tasks);
        if (res.lockedDurationDays > 0) setLockedDurationDays(res.lockedDurationDays);
        if (res.startDate) setStartDate(res.startDate);
        showToast(
          `AI 已生成 ${res.tasks.length} 条施工工序，关键线路总工期 ${res.totalDurationDays} 天`,
          'success',
        );
      }
    } catch (err) {
      showToast(err instanceof Error ? err.message : 'AI 生成施工工序表失败', 'error');
    } finally {
      setAiInitializing(false);
    }
  };

  const persistChart = async (andRender: boolean) => {
    if (!window.milobid?.charts) return;
    if (!tasks.length) {
      showToast('请至少保留 1 条施工工序', 'info');
      return;
    }
    if (cpm.hasCycle) {
      showToast('存在循环紧前依赖，请先修正紧前关系后再保存', 'error');
      return;
    }
    const cleanTitle = title.trim() || defaultTitleFor(chartType);
    const spec: ScheduleChartSpec = {
      totalDurationDays: cpm.totalDurationDays,
      startDate,
      viewMode: chartType === 'schedule_network' ? 'network' : 'gantt',
      tasks,
    };

    if (andRender) setRendering(true);
    else setSaving(true);

    try {
      const saveRes = await window.milobid.charts.save({
        id: activeChartId || undefined,
        chartType,
        title: cleanTitle,
        sectionId,
        grayscale,
        spec,
      });
      const chart = saveRes.chart;
      setActiveChartId(chart.id);

      if (andRender) {
        const renRes = await window.milobid.charts.render(chart.id, { grayscale });
        setRenderedAssetId(renRes.assetId);
        setThumbnailUrl(renRes.imageUrl);
        setPreviewTab('rendered');
        showToast(
          sectionId
            ? `已渲染高清 PNG（${renRes.width}×${renRes.height}）并绑定至目标章节，导出 Word 时将自动嵌入`
            : `已渲染高清 PNG（${renRes.width}×${renRes.height}）并存入资产库`,
          'success',
        );
      } else {
        showToast('施工进度图件草稿已保存', 'success');
      }
      onChartsChanged?.();
      await loadCharts(chart.id);
    } catch (err) {
      showToast(err instanceof Error ? err.message : andRender ? '渲染高清图件失败' : '保存图件失败', 'error');
    } finally {
      setSaving(false);
      setRendering(false);
    }
  };

  const handleDeleteChart = async () => {
    if (!activeChartId || !window.milobid?.charts || deleting) return;
    if (!window.confirm(`确定删除图件「${title}」吗？`)) return;
    setDeleting(true);
    try {
      await window.milobid.charts.delete(activeChartId);
      showToast('已删除施工进度图件', 'success');
      onChartsChanged?.();
      setActiveChartId('');
      await loadCharts();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除图件失败', 'error');
    } finally {
      setDeleting(false);
    }
  };

  // ---------- 颜色与对比度令牌（支持暗标黑白高对比模式） ----------
  const palette = useMemo(
    () =>
      grayscale
        ? {
            fg: '#000000',
            muted: '#262626',
            border: '#171717',
            grid: '#d4d4d4',
            headBg: '#f5f5f5',
            crit: '#000000',
            norm: '#525252',
            float: '#404040',
            nodeCritBg: '#f5f5f5',
          }
        : {
            fg: '#0f172a',
            muted: '#475569',
            border: '#cbd5e1',
            grid: '#e2e8f0',
            headBg: '#f1f5f9',
            crit: '#dc2626',
            norm: '#4f46e5',
            float: '#94a3b8',
            nodeCritBg: '#fef2f2',
          },
    [grayscale],
  );

  // ---------- 甘特图 SVG 尺寸计算 ----------
  const ganttLayout = useMemo(() => {
    const canvasW = 1160;
    const leftMargin = 20;
    const colNoW = 44;
    const colNameW = 248;
    const colDurW = 68;
    const colRangeW = 92;
    const rightPad = 24;
    const tableW = colNoW + colNameW + colDurW + colRangeW;
    const chartX = leftMargin + tableW;
    const chartW = canvasW - chartX - rightPad;
    const headerH = 56;
    const subHeadH = 36;
    const rowH = 36;
    const legendH = 44;
    const rows = Math.max(1, cpm.tasks.length);
    const height = headerH + subHeadH + rows * rowH + legendH + 14;
    const totalDays = Math.max(1, cpm.totalDurationDays);
    const ticks = totalDays <= 30 ? 5 : totalDays > 180 ? 8 : 6;
    return {
      canvasW,
      leftMargin,
      colNoW,
      colNameW,
      colDurW,
      colRangeW,
      rightPad,
      chartX,
      chartW,
      headerH,
      subHeadH,
      rowH,
      height,
      totalDays,
      ticks,
    };
  }, [cpm.tasks.length, cpm.totalDurationDays]);

  const durationDiff = lockedDurationDays > 0 ? cpm.totalDurationDays - lockedDurationDays : 0;

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      cardClassName="mb-chart-workspace-dialog"
      kicker="MiloBid · 施工进度计划工作台"
      title="施工进度计划编辑器（甘特图 + 双代号网络图）"
      description="支持 AI 一键按锁定工期初始化工序表、人工编辑紧前逻辑、实时计算 CPM 关键线路，并支持 Chromium 2x 高清出图（暗标自动黑白高对比）自动嵌入标书。"
      actions={
        <div className="mb-chart-dialog-footer">
          <div className="mb-chart-footer-left">
            {activeChartId && (
              <button
                type="button"
                className="secondary-action mb-danger-outline-btn"
                disabled={deleting || saving || rendering}
                onClick={() => void handleDeleteChart()}
              >
                {deleting ? '删除中...' : '删除此图件'}
              </button>
            )}
            {renderedAssetId && thumbnailUrl ? (
              <a
                className="mb-inline-btn"
                href={withAuthAssetUrl(thumbnailUrl)}
                target="_blank"
                rel="noopener noreferrer"
              >
                新窗口查看 2x 高清 PNG
              </a>
            ) : (
              <span className="mb-chart-footer-hint">提示：点击右侧按钮渲染高清 PNG 后，导出 DOCX 将自动插入绑定章节</span>
            )}
          </div>
          <div className="mb-chart-footer-right">
            <button type="button" className="secondary-action" onClick={() => onOpenChange(false)}>
              关闭
            </button>
            <button
              type="button"
              className="secondary-action"
              disabled={saving || rendering || loading}
              onClick={() => void persistChart(false)}
            >
              {saving ? '保存中...' : '保存草稿'}
            </button>
            <button
              type="button"
              className="primary-action"
              disabled={saving || rendering || loading}
              onClick={() => void persistChart(true)}
            >
              {rendering ? '正在高清渲染并入库...' : '保存并嵌入标书'}
            </button>
          </div>
        </div>
      }
    >
      <div className="mb-chart-editor-shell">
        {/* 顶部已保存图件切换条 */}
        <div className="mb-chart-switcher-bar">
          <div className="mb-chart-switcher-pills">
            {savedCharts.map((item) => (
              <button
                key={item.id}
                type="button"
                className={`mb-inline-btn${activeChartId === item.id ? ' is-active' : ''}`}
                onClick={() => applyChartRecord(item)}
              >
                <span>{item.chartType === 'schedule_network' ? '网络图' : '甘特图'}</span>
                <strong>{item.title}</strong>
                {item.renderedAssetId ? <em className="mb-dot-ok" title="已渲染高清图">●</em> : null}
              </button>
            ))}
            <button
              type="button"
              className={`mb-inline-btn${!activeChartId && chartType === 'schedule_gantt' ? ' is-active' : ''}`}
              onClick={() => startNewChartDraft('schedule_gantt', sections, lockedDurationDays)}
            >
              + 新建甘特图
            </button>
            <button
              type="button"
              className={`mb-inline-btn${!activeChartId && chartType === 'schedule_network' ? ' is-active' : ''}`}
              onClick={() => startNewChartDraft('schedule_network', sections, lockedDurationDays)}
            >
              + 新建双代号网络图
            </button>
          </div>
          <div className="mb-chart-quick-actions">
            <button
              type="button"
              className="secondary-action"
              disabled={aiInitializing || loading}
              onClick={() => void handleAiInitSchedule()}
            >
              {aiInitializing ? 'AI 编制工序中...' : '✨ AI 一键生成工序表'}
            </button>
            {lockedDurationDays > 0 && durationDiff !== 0 && (
              <button type="button" className="secondary-action" onClick={handleAlignLockedDuration}>
                对齐锁定工期 ({lockedDurationDays}天)
              </button>
            )}
          </div>
        </div>

        {/* 图件元信息配置条 */}
        <div className="mb-chart-meta-bar">
          <label className="mb-chart-field is-grow">
            <span>图件标题（Word 图注）</span>
            <input
              type="text"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="例如：施工总进度计划横道图"
            />
          </label>
          <label className="mb-chart-field">
            <span>图件类型</span>
            <AppSelect
              size="sm"
              aria-label="图件类型"
              value={chartType}
              onValueChange={(val) => {
                const next = val as ScheduleChartType;
                setChartType(next);
                setPreviewTab(next === 'schedule_network' ? 'network' : 'gantt');
                if (title === defaultTitleFor('schedule_gantt') || title === defaultTitleFor('schedule_network')) {
                  setTitle(defaultTitleFor(next));
                }
              }}
              options={[
                { value: 'schedule_gantt', label: '横道甘特图' },
                { value: 'schedule_network', label: '双代号网络图' },
              ]}
            />
          </label>
          <label className="mb-chart-field is-section">
            <span>绑定嵌入章节</span>
            <AppSelect
              size="sm"
              aria-label="绑定嵌入章节"
              searchable={sections.length > 8}
              value={sectionId}
              onValueChange={(val) => setSectionId(val)}
            >
              <option value="">不自动嵌入章节（仅保存图件）</option>
              {sections.map((sec) => (
                <option key={sec.id} value={sec.id}>
                  {sec.number ? `${sec.number} ` : ''}{sec.title}
                </option>
              ))}
            </AppSelect>
          </label>
          <label className="mb-chart-field is-date">
            <span>基准开工日</span>
            <input type="date" value={startDate} onChange={(e) => setStartDate(e.target.value)} />
          </label>
          <label className="mb-chart-checkbox" title="暗标项目建议始终保持黑白高对比度">
            <input
              type="checkbox"
              checked={grayscale}
              onChange={(e) => setGrayscale(e.target.checked)}
            />
            <span>暗标黑白高对比</span>
            {bidFormatMode === 'blind' ? <em className="mb-pill is-dark">暗标模式</em> : null}
          </label>
        </div>

        {/* 左右分栏主工作区 */}
        <div className="mb-schedule-split">
          {/* 左侧：工序表编辑与实时 CPM */}
          <section className="mb-schedule-left" aria-label="施工工序编辑表">
            <div className="mb-schedule-pane-head">
              <div>
                <strong>施工工序与紧前逻辑表（{tasks.length} 项）</strong>
                <span className="mb-schedule-kpi-inline">
                  计算工期 <strong>{cpm.totalDurationDays}</strong> 天
                  {lockedDurationDays > 0 ? (
                    <em className={durationDiff === 0 ? 'is-match' : 'is-warn'}>
                      （锁定 {lockedDurationDays} 天{durationDiff === 0 ? ' · 一致' : ` · 偏差 ${durationDiff > 0 ? '+' : ''}${durationDiff}天`}）
                    </em>
                  ) : null}
                </span>
              </div>
              <button type="button" className="mb-inline-btn is-primary" onClick={handleAddTask}>
                + 新增工序
              </button>
            </div>

            {cpm.hasCycle && (
              <div className="mb-eval-error-inline">
                检测到紧前关系存在循环引用，请检查下方红色标记或取消多余紧前勾选项。
              </div>
            )}

            <div className="mb-schedule-table-wrap">
              <table className="mb-schedule-table">
                <thead>
                  <tr>
                    <th style={{ width: 46 }}>代号</th>
                    <th>工序名称 / 分部</th>
                    <th style={{ width: 64 }}>工期(天)</th>
                    <th style={{ width: 112 }}>紧前工序</th>
                    <th style={{ width: 78 }}>ES~EF / TF</th>
                    <th style={{ width: 74 }}>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {cpm.tasks.map((ct, idx) => {
                    const t = ct.task;
                    const predCodes = t.predecessors
                      .map((pid) => tasks.find((item) => item.id === pid)?.code || pid)
                      .join(',');
                    const isPopoverOpen = editingPredTaskId === t.id;
                    return (
                      <tr key={t.id} className={ct.isCritical ? 'is-critical-row' : ''}>
                        <td>
                          <input
                            type="text"
                            className="mb-cell-input is-code"
                            value={t.code}
                            maxLength={4}
                            onChange={(e) => handleTaskChange(idx, { code: e.target.value })}
                            aria-label={`工序 ${t.id} 代号`}
                          />
                        </td>
                        <td>
                          <div className="mb-task-name-cell">
                            <input
                              type="text"
                              className="mb-cell-input"
                              value={t.name}
                              onChange={(e) => handleTaskChange(idx, { name: e.target.value })}
                              placeholder="工序名称"
                            />
                            <input
                              type="text"
                              className="mb-cell-subinput"
                              value={t.group || ''}
                              onChange={(e) => handleTaskChange(idx, { group: e.target.value })}
                              placeholder="所属分部（如 主体工程）"
                            />
                          </div>
                        </td>
                        <td>
                          <input
                            type="number"
                            min={1}
                            max={3650}
                            className="mb-cell-input is-num"
                            value={t.duration}
                            onChange={(e) =>
                              handleTaskChange(idx, { duration: Math.max(1, parseInt(e.target.value, 10) || 1) })
                            }
                            aria-label={`工序 ${t.name} 持续天数`}
                          />
                        </td>
                        <td className="mb-pred-cell">
                          <button
                            type="button"
                            className={`mb-pred-trigger${isPopoverOpen ? ' is-open' : ''}`}
                            onClick={() => setEditingPredTaskId(isPopoverOpen ? null : t.id)}
                          >
                            {predCodes || '无紧前'}
                          </button>
                          {isPopoverOpen && (
                            <div className="mb-pred-popover" role="dialog" aria-label="选择紧前工序">
                              <div className="mb-pred-popover-head">
                                <span>选择 {t.code} 的紧前工序</span>
                                <button type="button" onClick={() => setEditingPredTaskId(null)}>完成</button>
                              </div>
                              <div className="mb-pred-list">
                                {tasks
                                  .filter((cand) => cand.id !== t.id)
                                  .map((cand) => {
                                    const checked = t.predecessors.includes(cand.id);
                                    const cyclic = !checked && wouldCreateCycle(tasks, t.id, cand.id);
                                    return (
                                      <label
                                        key={cand.id}
                                        className={`mb-pred-option${cyclic ? ' is-disabled' : ''}`}
                                      >
                                        <input
                                          type="checkbox"
                                          checked={checked}
                                          disabled={cyclic}
                                          onChange={() => handleTogglePredecessor(t.id, cand.id)}
                                        />
                                        <span>
                                          <strong>{cand.code}</strong> · {cand.name}
                                        </span>
                                      </label>
                                    );
                                  })}
                              </div>
                            </div>
                          )}
                        </td>
                        <td>
                          <div className="mb-cpm-cell">
                            <span>D{ct.es}~D{ct.ef}</span>
                            <em className={ct.isCritical ? 'is-critical-badge' : 'is-float-badge'}>
                              {ct.isCritical ? '关键 · TF:0' : `TF:${ct.tf}`}
                            </em>
                          </div>
                        </td>
                        <td>
                          <div className="mb-row-ops">
                            <button
                              type="button"
                              title="上移"
                              disabled={idx === 0}
                              onClick={() => handleMoveTask(idx, -1)}
                            >
                              ↑
                            </button>
                            <button
                              type="button"
                              title="下移"
                              disabled={idx === tasks.length - 1}
                              onClick={() => handleMoveTask(idx, 1)}
                            >
                              ↓
                            </button>
                            <button
                              type="button"
                              title="删除工序"
                              className="is-del"
                              onClick={() => handleDeleteTask(t.id)}
                            >
                              ×
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>

            <div className="mb-schedule-cpm-footer">
              <span>
                关键线路：<strong>{cpm.criticalPathCodes.join(' → ') || '—'}</strong>
              </span>
              <span>
                关键工序：{cpm.criticalPathIds.length} / {cpm.tasks.length} 项
              </span>
            </div>
          </section>

          {/* 右侧：横道甘特图 / 双代号网络图 SVG 一键切换 */}
          <section className="mb-schedule-right" aria-label="施工进度计划可视化画布">
            <div className="mb-schedule-pane-head">
              <div className="mb-view-switch-tabs" role="tablist">
                <button
                  type="button"
                  role="tab"
                  aria-selected={previewTab === 'gantt'}
                  className={`mb-inline-btn${previewTab === 'gantt' ? ' is-active' : ''}`}
                  onClick={() => handleViewSwitch('gantt')}
                >
                  横道甘特图 (SVG)
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={previewTab === 'network'}
                  className={`mb-inline-btn${previewTab === 'network' ? ' is-active' : ''}`}
                  onClick={() => handleViewSwitch('network')}
                >
                  双代号网络图 (SVG)
                </button>
                {thumbnailUrl ? (
                  <button
                    type="button"
                    role="tab"
                    aria-selected={previewTab === 'rendered'}
                    className={`mb-inline-btn${previewTab === 'rendered' ? ' is-active' : ''}`}
                    onClick={() => setPreviewTab('rendered')}
                  >
                    2x 高清落库图
                  </button>
                ) : null}
              </div>

              {previewTab !== 'rendered' && (
                <div className="mb-zoom-controls">
                  {[0.75, 1, 1.25].map((z) => (
                    <button
                      key={z}
                      type="button"
                      className={`mb-inline-btn${zoom === z ? ' is-active' : ''}`}
                      onClick={() => setZoom(z)}
                    >
                      {Math.round(z * 100)}%
                    </button>
                  ))}
                </div>
              )}
            </div>

            <div className="mb-schedule-canvas-viewport">
              {previewTab === 'rendered' && thumbnailUrl ? (
                <div className="mb-rendered-img-wrap">
                  <img src={withAuthAssetUrl(thumbnailUrl)} alt={title} />
                </div>
              ) : previewTab === 'gantt' ? (
                <svg
                  xmlns="http://www.w3.org/2000/svg"
                  width={ganttLayout.canvasW * zoom}
                  height={ganttLayout.height * zoom}
                  viewBox={`0 0 ${ganttLayout.canvasW} ${ganttLayout.height}`}
                  className="mb-engineering-svg"
                >
                  <rect x={0} y={0} width={ganttLayout.canvasW} height={ganttLayout.height} fill="#ffffff" />
                  <text x={ganttLayout.leftMargin} y={26} fontSize={17} fontWeight={700} fill={palette.fg}>
                    {title || '施工总进度计划横道图'}
                  </text>
                  <text x={ganttLayout.leftMargin} y={45} fontSize={12} fill={palette.muted}>
                    总工期：{cpm.totalDurationDays} 天 ｜ 开工日期：{startDate || '第 1 天'} ｜ 关键线路：{cpm.criticalPathCodes.join(' → ') || '—'}
                    {grayscale ? ' ｜ 暗标高对比黑白版' : ''}
                  </text>

                  {/* 表头与网格框 */}
                  <rect
                    x={ganttLayout.leftMargin}
                    y={ganttLayout.headerH}
                    width={ganttLayout.canvasW - ganttLayout.leftMargin - ganttLayout.rightPad}
                    height={ganttLayout.subHeadH}
                    fill={palette.headBg}
                    stroke={palette.border}
                    strokeWidth={1.2}
                  />
                  <rect
                    x={ganttLayout.leftMargin}
                    y={ganttLayout.headerH}
                    width={ganttLayout.canvasW - ganttLayout.leftMargin - ganttLayout.rightPad}
                    height={ganttLayout.subHeadH + Math.max(1, cpm.tasks.length) * ganttLayout.rowH}
                    fill="none"
                    stroke={palette.border}
                    strokeWidth={1.2}
                  />

                  {[
                    { x: ganttLayout.leftMargin, w: ganttLayout.colNoW, label: '代号' },
                    { x: ganttLayout.leftMargin + ganttLayout.colNoW, w: ganttLayout.colNameW, label: '工序名称' },
                    { x: ganttLayout.leftMargin + ganttLayout.colNoW + ganttLayout.colNameW, w: ganttLayout.colDurW, label: '工期' },
                    { x: ganttLayout.leftMargin + ganttLayout.colNoW + ganttLayout.colNameW + ganttLayout.colDurW, w: ganttLayout.colRangeW, label: '起止天' },
                  ].map((col) => (
                    <g key={col.label}>
                      <line
                        x1={col.x + col.w}
                        y1={ganttLayout.headerH}
                        x2={col.x + col.w}
                        y2={ganttLayout.headerH + ganttLayout.subHeadH + Math.max(1, cpm.tasks.length) * ganttLayout.rowH}
                        stroke={palette.border}
                        strokeWidth={1}
                      />
                      <text
                        x={col.x + col.w / 2}
                        y={ganttLayout.headerH + 23}
                        textAnchor="middle"
                        fontSize={12}
                        fontWeight={700}
                        fill={palette.fg}
                      >
                        {col.label}
                      </text>
                    </g>
                  ))}

                  {/* 时间刻度线 */}
                  {Array.from({ length: ganttLayout.ticks + 1 }, (_, t) => {
                    const day = Math.round((ganttLayout.totalDays * t) / ganttLayout.ticks);
                    const tx = ganttLayout.chartX + ganttLayout.chartW * (day / ganttLayout.totalDays);
                    const anchor = t === 0 ? 'start' : t === ganttLayout.ticks ? 'end' : 'middle';
                    const lx = t === 0 ? tx + 4 : t === ganttLayout.ticks ? tx - 4 : tx;
                    return (
                      <g key={t}>
                        {t > 0 && t < ganttLayout.ticks && (
                          <line
                            x1={tx}
                            y1={ganttLayout.headerH + ganttLayout.subHeadH}
                            x2={tx}
                            y2={ganttLayout.headerH + ganttLayout.subHeadH + Math.max(1, cpm.tasks.length) * ganttLayout.rowH}
                            stroke={palette.grid}
                            strokeDasharray="3,3"
                          />
                        )}
                        <text x={lx} y={ganttLayout.headerH + 23} textAnchor={anchor} fontSize={11} fontWeight={600} fill={palette.muted}>
                          D{day}
                        </text>
                      </g>
                    );
                  })}

                  {/* 工序行与横道 */}
                  {cpm.tasks.map((ct, i) => {
                    const ry = ganttLayout.headerH + ganttLayout.subHeadH + i * ganttLayout.rowH;
                    const bx = ganttLayout.chartX + ganttLayout.chartW * (ct.es / ganttLayout.totalDays);
                    const bw = Math.max(6, ganttLayout.chartW * (ct.duration / ganttLayout.totalDays));
                    const by = ry + 9;
                    const bh = 18;
                    const fx2 = ganttLayout.chartX + ganttLayout.chartW * ((ct.ef + ct.tf) / ganttLayout.totalDays);
                    const labelX = (ct.tf > 0 ? fx2 : bx + bw) + 6;
                    return (
                      <g key={ct.task.id}>
                        {i % 2 === 1 && (
                          <rect
                            x={ganttLayout.leftMargin}
                            y={ry}
                            width={ganttLayout.canvasW - ganttLayout.leftMargin - ganttLayout.rightPad}
                            height={ganttLayout.rowH}
                            fill="#fafafa"
                          />
                        )}
                        <line
                          x1={ganttLayout.leftMargin}
                          y1={ry + ganttLayout.rowH}
                          x2={ganttLayout.canvasW - ganttLayout.rightPad}
                          y2={ry + ganttLayout.rowH}
                          stroke={palette.grid}
                        />
                        <text
                          x={ganttLayout.leftMargin + ganttLayout.colNoW / 2}
                          y={ry + 23}
                          textAnchor="middle"
                          fontSize={12}
                          fontWeight={700}
                          fill={ct.isCritical ? palette.crit : palette.fg}
                        >
                          {ct.task.code}{ct.isCritical ? '*' : ''}
                        </text>
                        <text
                          x={ganttLayout.leftMargin + ganttLayout.colNoW + 8}
                          y={ry + 23}
                          fontSize={12}
                          fontWeight={ct.isCritical ? 700 : 500}
                          fill={palette.fg}
                        >
                          {truncateText(ct.task.name, 18)}
                        </text>
                        <text
                          x={ganttLayout.leftMargin + ganttLayout.colNoW + ganttLayout.colNameW + ganttLayout.colDurW / 2}
                          y={ry + 23}
                          textAnchor="middle"
                          fontSize={12}
                          fontWeight={ct.isCritical ? 700 : 500}
                          fill={palette.fg}
                        >
                          {ct.duration}d
                        </text>
                        <text
                          x={ganttLayout.leftMargin + ganttLayout.colNoW + ganttLayout.colNameW + ganttLayout.colDurW + ganttLayout.colRangeW / 2}
                          y={ry + 23}
                          textAnchor="middle"
                          fontSize={11}
                          fill={palette.muted}
                        >
                          D{ct.es}~{ct.ef}
                        </text>

                        {grayscale && !ct.isCritical ? (
                          <rect x={bx} y={by} width={bw} height={bh} rx={3} fill="#ffffff" stroke={palette.fg} strokeWidth={1.6} />
                        ) : (
                          <rect x={bx} y={by} width={bw} height={bh} rx={3} fill={ct.isCritical ? palette.crit : palette.norm} />
                        )}

                        {ct.tf > 0 && (
                          <g>
                            <line
                              x1={bx + bw}
                              y1={by + bh / 2}
                              x2={fx2}
                              y2={by + bh / 2}
                              stroke={palette.float}
                              strokeWidth={1.6}
                              strokeDasharray="4,3"
                            />
                            <line x1={fx2} y1={by + 4} x2={fx2} y2={by + bh - 4} stroke={palette.float} strokeWidth={1.4} />
                          </g>
                        )}

                        {labelX + 66 < ganttLayout.canvasW - ganttLayout.rightPad && (
                          <text x={labelX} y={by + 13} fontSize={11} fill={palette.muted}>
                            {ct.tf > 0 ? `${ct.duration}d (TF:${ct.tf})` : `${ct.duration}d`}
                          </text>
                        )}
                      </g>
                    );
                  })}

                  {/* 图例 */}
                  {(() => {
                    const ly = ganttLayout.headerH + ganttLayout.subHeadH + Math.max(1, cpm.tasks.length) * ganttLayout.rowH + 26;
                    return (
                      <g>
                        <rect x={ganttLayout.leftMargin} y={ly - 9} width={18} height={10} rx={2} fill={palette.crit} />
                        <text x={ganttLayout.leftMargin + 24} y={ly} fontSize={12} fontWeight={600} fill={palette.fg}>
                          关键工序（TF=0，标*）
                        </text>
                        {grayscale ? (
                          <rect x={ganttLayout.leftMargin + 184} y={ly - 9} width={18} height={10} rx={2} fill="#ffffff" stroke={palette.fg} strokeWidth={1.5} />
                        ) : (
                          <rect x={ganttLayout.leftMargin + 184} y={ly - 9} width={18} height={10} rx={2} fill={palette.norm} />
                        )}
                        <text x={ganttLayout.leftMargin + 208} y={ly} fontSize={12} fill={palette.fg}>
                          非关键工序
                        </text>
                        <line x1={ganttLayout.leftMargin + 292} y1={ly - 4} x2={ganttLayout.leftMargin + 318} y2={ly - 4} stroke={palette.float} strokeWidth={1.8} strokeDasharray="4,3" />
                        <text x={ganttLayout.leftMargin + 324} y={ly} fontSize={12} fill={palette.fg}>
                          总时差（TF 机动时间）
                        </text>
                      </g>
                    );
                  })()}
                </svg>
              ) : (
                /* 双代号网络图 (AOA SVG) */
                (() => {
                  const headerH = 64;
                  const legendH = 48;
                  const totalW = Math.max(1080, aoaGraph.width);
                  const totalH = headerH + aoaGraph.height + legendH;
                  const nodeMap = new Map(aoaGraph.nodes.map((n) => [n.id, n]));
                  const critNodes = new Set<number>();
                  aoaGraph.edges.forEach((e) => {
                    if (e.isCritical) {
                      critNodes.add(e.from);
                      critNodes.add(e.to);
                    }
                  });
                  const rNode = 22;
                  const ly = totalH - 20;

                  return (
                    <svg
                      xmlns="http://www.w3.org/2000/svg"
                      width={totalW * zoom}
                      height={totalH * zoom}
                      viewBox={`0 0 ${totalW} ${totalH}`}
                      className="mb-engineering-svg"
                    >
                      <defs>
                        <marker id="mb-arr-crit" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
                          <path d="M 0 1 L 10 5 L 0 9 z" fill={palette.crit} />
                        </marker>
                        <marker id="mb-arr-norm" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse">
                          <path d="M 0 1 L 10 5 L 0 9 z" fill={palette.norm} />
                        </marker>
                      </defs>

                      <rect x={10} y={8} width={totalW - 20} height={totalH - 16} rx={6} fill="#ffffff" stroke={palette.border} strokeWidth={1.2} />
                      <text x={24} y={34} fontSize={17} fontWeight={700} fill={palette.fg}>
                        {title || '施工进度双代号网络计划图'}
                      </text>
                      <text x={24} y={53} fontSize={12} fill={palette.muted}>
                        双代号网络计划（AOA） ｜ 计算总工期：{cpm.totalDurationDays} 天 ｜ 关键线路：{cpm.criticalPathCodes.join(' → ') || '—'}
                        {grayscale ? ' ｜ 暗标高对比黑白版' : ''}
                      </text>

                      {aoaGraph.edges.map((e, eIdx) => {
                        const u = nodeMap.get(e.from);
                        const v = nodeMap.get(e.to);
                        if (!u || !v) return null;
                        const ux = u.x;
                        const uy = u.y + headerH;
                        const vx = v.x;
                        const vy = v.y + headerH;
                        const dx = vx - ux;
                        const dy = vy - uy;
                        const dist = Math.hypot(dx, dy);
                        if (dist < 1) return null;
                        const sx = ux + (dx / dist) * rNode;
                        const sy = uy + (dy / dist) * rNode;
                        const ex = vx - (dx / dist) * (rNode + 3);
                        const ey = vy - (dy / dist) * (rNode + 3);
                        const mx = (sx + ex) / 2;
                        const my = (sy + ey) / 2;
                        let angle = (Math.atan2(dy, dx) * 180) / Math.PI;
                        if (angle > 65 || angle < -65) angle = 0;

                        const stroke = e.isCritical ? palette.crit : palette.norm;
                        const strokeW = e.isCritical ? 3 : e.isDummy ? 1.4 : 1.7;
                        const nx = (-dy / dist) * 2.5;
                        const ny = (dx / dist) * 2.5;

                        return (
                          <g key={`${e.from}-${e.to}-${eIdx}`}>
                            <line
                              x1={sx}
                              y1={sy}
                              x2={ex}
                              y2={ey}
                              stroke={stroke}
                              strokeWidth={strokeW}
                              strokeDasharray={e.isDummy ? '6,4' : undefined}
                              markerEnd={e.isCritical ? 'url(#mb-arr-crit)' : 'url(#mb-arr-norm)'}
                            />
                            {e.isCritical && grayscale && !e.isDummy && (
                              <line x1={sx + nx} y1={sy + ny} x2={ex + nx} y2={ey + ny} stroke={palette.crit} strokeWidth={1.1} />
                            )}
                            {!e.isDummy && (
                              <g transform={`translate(${mx},${my}) rotate(${angle})`}>
                                <rect x={-62} y={-22} width={124} height={17} rx={3} fill="#ffffff" fillOpacity={0.92} />
                                <text
                                  x={0}
                                  y={-9}
                                  textAnchor="middle"
                                  fontSize={11.5}
                                  fontWeight={e.isCritical ? 700 : 600}
                                  fill={e.isCritical ? palette.crit : palette.fg}
                                >
                                  {e.code}·{truncateText(e.name, 9)}
                                </text>
                                <rect x={-26} y={4} width={52} height={15} rx={3} fill="#ffffff" fillOpacity={0.92} />
                                <text
                                  x={0}
                                  y={15}
                                  textAnchor="middle"
                                  fontSize={11}
                                  fontWeight={e.isCritical ? 700 : 500}
                                  fill={e.isCritical ? palette.crit : palette.muted}
                                >
                                  {e.duration} 天
                                </text>
                              </g>
                            )}
                          </g>
                        );
                      })}

                      {aoaGraph.nodes.map((node) => {
                        const isCrit = critNodes.has(node.id);
                        return (
                          <g key={node.id}>
                            <circle
                              cx={node.x}
                              cy={node.y + headerH}
                              r={rNode}
                              fill={isCrit ? palette.nodeCritBg : '#ffffff'}
                              stroke={isCrit ? palette.crit : palette.norm}
                              strokeWidth={isCrit ? 2.4 : 1.6}
                            />
                            <text
                              x={node.x}
                              y={node.y + headerH + 5}
                              textAnchor="middle"
                              fontSize={13.5}
                              fontWeight={700}
                              fill={isCrit ? palette.crit : palette.fg}
                            >
                              {node.label}
                            </text>
                            <text
                              x={node.x}
                              y={node.y + headerH + rNode + 13}
                              textAnchor="middle"
                              fontSize={10}
                              fill={palette.muted}
                            >
                              ET:{node.et} / LT:{node.lt}
                            </text>
                          </g>
                        );
                      })}

                      <line x1={24} y1={ly - 4} x2={60} y2={ly - 4} stroke={palette.crit} strokeWidth={3} markerEnd="url(#mb-arr-crit)" />
                      <text x={68} y={ly} fontSize={12} fontWeight={600} fill={palette.fg}>关键线路实工作</text>
                      <line x1={182} y1={ly - 4} x2={218} y2={ly - 4} stroke={palette.norm} strokeWidth={1.7} markerEnd="url(#mb-arr-norm)" />
                      <text x={226} y={ly} fontSize={12} fill={palette.fg}>非关键实工作</text>
                      <line x1={332} y1={ly - 4} x2={368} y2={ly - 4} stroke={palette.norm} strokeWidth={1.5} strokeDasharray="6,4" markerEnd="url(#mb-arr-norm)" />
                      <text x={376} y={ly} fontSize={12} fill={palette.fg}>虚箭线（逻辑关系）</text>
                      <circle cx={526} cy={ly - 4} r={9} fill="#ffffff" stroke={palette.norm} strokeWidth={1.6} />
                      <text x={526} y={ly} textAnchor="middle" fontSize={10} fontWeight={700} fill={palette.fg}>i</text>
                      <text x={542} y={ly} fontSize={12} fill={palette.fg}>事件节点（ET/LT）</text>
                    </svg>
                  );
                })()
              )}
            </div>
          </section>
        </div>
      </div>
    </AppDialog>
  );
}

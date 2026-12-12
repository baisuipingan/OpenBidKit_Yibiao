import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type DragEvent,
  type PointerEvent as ReactPointerEvent,
} from 'react';
import { withAuthAssetUrl } from '../../../shared/bridge/web';
import type {
  EngineeringChartOutlineSection,
  EngineeringChartSummary,
  SiteLayoutBackground,
  SiteLayoutElement,
  SiteLayoutElementCategory,
  SiteLayoutElementKind,
  SiteLayoutSpec,
} from '../../../shared/types';
import { AppDialog, AppSelect, useToast } from '../../../shared/ui';
import type { BidFormatMode } from '../types';
import { autoSuggestSectionId } from '../services/cpm';

interface SiteLayoutEditorProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bidFormatMode: BidFormatMode;
  fallbackSections?: EngineeringChartOutlineSection[];
  onChartsChanged?: () => void;
}

interface SymbolDef {
  kind: SiteLayoutElementKind;
  category: SiteLayoutElementCategory;
  label: string;
  shortLabel: string;
  defaultW: number;
  defaultH: number;
  defaultRadius?: number;
  color: string;
}

const CANVAS_W = 1200;
const CANVAS_H = 760;

const SYMBOL_LIBRARY: SymbolDef[] = [
  // 设施类
  { kind: 'office', category: 'facility', label: '项目部/临建办公区', shortLabel: '临建办公区', defaultW: 136, defaultH: 64, color: '#2563eb' },
  { kind: 'processing', category: 'facility', label: '材料加工区', shortLabel: '材料加工区', defaultW: 120, defaultH: 58, color: '#0d9488' },
  { kind: 'storage', category: 'facility', label: '材料堆场', shortLabel: '材料堆场', defaultW: 118, defaultH: 56, color: '#0f766e' },
  { kind: 'rebar_shed', category: 'facility', label: '钢筋棚', shortLabel: '钢筋棚', defaultW: 108, defaultH: 52, color: '#0d9488' },
  { kind: 'car_wash', category: 'facility', label: '洗车槽/沉淀池', shortLabel: '洗车槽', defaultW: 96, defaultH: 44, color: '#4f46e5' },
  { kind: 'power_room', category: 'facility', label: '配电房', shortLabel: '配电房', defaultW: 84, defaultH: 44, color: '#6366f1' },
  { kind: 'entrance', category: 'facility', label: '主出入口', shortLabel: '主出入口', defaultW: 92, defaultH: 42, color: '#1d4ed8' },
  // 机械类
  { kind: 'tower_crane', category: 'machinery', label: '塔吊（含覆盖半径圆）', shortLabel: '1#塔吊', defaultW: 48, defaultH: 48, defaultRadius: 135, color: '#d97706' },
  { kind: 'hoist', category: 'machinery', label: '施工电梯', shortLabel: '施工电梯', defaultW: 72, defaultH: 42, color: '#ea580c' },
  { kind: 'pump_truck', category: 'machinery', label: '混凝土泵车', shortLabel: '混凝土泵车', defaultW: 104, defaultH: 44, color: '#b45309' },
  // 线条与区域类
  { kind: 'fence', category: 'line', label: '施工围挡线', shortLabel: '施工围挡', defaultW: 220, defaultH: 26, color: '#475569' },
  { kind: 'temp_road', category: 'line', label: '临时便道', shortLabel: '临时施工便道', defaultW: 240, defaultH: 36, color: '#64748b' },
  { kind: 'traffic_arrow', category: 'line', label: '交通导改流向箭头', shortLabel: '交通导改流向', defaultW: 150, defaultH: 34, color: '#059669' },
  { kind: 'red_line', category: 'line', label: '红线/用地边界', shortLabel: '工程红线边界', defaultW: 240, defaultH: 26, color: '#dc2626' },
  // 风险警示类
  { kind: 'high_voltage', category: 'warning', label: '高压线安全警示区', shortLabel: '高压线警示区', defaultW: 156, defaultH: 52, color: '#dc2626' },
  { kind: 'river_flood', category: 'warning', label: '河道/防汛警戒线', shortLabel: '河道防汛警戒线', defaultW: 230, defaultH: 30, color: '#0284c7' },
  { kind: 'underground_pipe', category: 'warning', label: '既有地下管线标注', shortLabel: '既有地下管线', defaultW: 200, defaultH: 28, color: '#7c3aed' },
];

const CATEGORY_TITLES: Record<SiteLayoutElementCategory, string> = {
  facility: '设施类',
  machinery: '机械类',
  line: '线条与区域',
  warning: '风险警示类',
};

const SYMBOL_MAP = new Map<SiteLayoutElementKind, SymbolDef>(
  SYMBOL_LIBRARY.map((item) => [item.kind, item]),
);

function starterLayoutElements(): SiteLayoutElement[] {
  return [
    { id: 'el-1', kind: 'red_line', category: 'line', label: '用地红线边界', x: 600, y: 80, width: 920, height: 26, rotation: 0 },
    { id: 'el-2', kind: 'fence', category: 'line', label: '标准化封闭围挡', x: 600, y: 650, width: 920, height: 26, rotation: 0 },
    { id: 'el-3', kind: 'entrance', category: 'facility', label: '主出入口/门禁', x: 230, y: 635, width: 108, height: 42, rotation: 0 },
    { id: 'el-4', kind: 'car_wash', category: 'facility', label: '洗车槽/三级沉淀池', x: 360, y: 600, width: 112, height: 42, rotation: 0 },
    { id: 'el-5', kind: 'office', category: 'facility', label: '项目部临建办公区', x: 220, y: 210, width: 150, height: 68, rotation: 0 },
    { id: 'el-6', kind: 'processing', category: 'facility', label: '钢筋材料加工区', x: 460, y: 210, width: 140, height: 62, rotation: 0 },
    { id: 'el-7', kind: 'storage', category: 'facility', label: '周转材料堆场', x: 880, y: 220, width: 140, height: 64, rotation: 0 },
    { id: 'el-8', kind: 'tower_crane', category: 'machinery', label: '1#塔吊 (R=55m)', x: 630, y: 380, width: 48, height: 48, rotation: 0, radius: 165 },
    { id: 'el-9', kind: 'temp_road', category: 'line', label: '6m 宽场内临时便道', x: 580, y: 540, width: 420, height: 34, rotation: 0 },
    { id: 'el-10', kind: 'traffic_arrow', category: 'line', label: '材料运输及导改流向', x: 840, y: 540, width: 150, height: 34, rotation: 0 },
    { id: 'el-11', kind: 'high_voltage', category: 'warning', label: '北侧 10kV 高压线警示区', x: 960, y: 120, width: 190, height: 46, rotation: 0 },
  ];
}

function elementStrokeColor(kind: SiteLayoutElementKind, grayscale: boolean): string {
  if (grayscale) {
    if (kind === 'high_voltage' || kind === 'red_line' || kind === 'tower_crane' || kind === 'entrance') return '#000000';
    if (kind === 'river_flood' || kind === 'underground_pipe' || kind === 'traffic_arrow') return '#262626';
    return '#404040';
  }
  return SYMBOL_MAP.get(kind)?.color || '#334155';
}

function loadImage(src: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => resolve(img);
    img.onerror = () => reject(new Error('加载图像失败'));
    img.src = src;
  });
}

async function fetchAsProcessedDataUrl(
  url: string,
  grayscale: boolean,
  contrast: number,
): Promise<string> {
  const res = await fetch(url);
  if (!res.ok) throw new Error('读取底图失败');
  const blob = await res.blob();
  const objUrl = URL.createObjectURL(blob);
  try {
    const img = await loadImage(objUrl);
    const canvas = document.createElement('canvas');
    canvas.width = img.naturalWidth || 1200;
    canvas.height = img.naturalHeight || 760;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 不可用');
    if (grayscale) {
      ctx.filter = `grayscale(100%) contrast(${Math.round(contrast * 100)}%)`;
    } else if (contrast !== 1) {
      ctx.filter = `contrast(${Math.round(contrast * 100)}%)`;
    }
    ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
    return canvas.toDataURL('image/png');
  } finally {
    URL.revokeObjectURL(objUrl);
  }
}

async function exportSiteLayoutSvgToPngDataUrl(
  svgEl: SVGSVGElement,
  bgUrl: string,
  bgGrayscale: boolean,
  bgContrast: number,
): Promise<string> {
  const clone = svgEl.cloneNode(true) as SVGSVGElement;
  clone.querySelectorAll('[data-editor-ui="true"]').forEach((node) => node.remove());
  clone.setAttribute('width', String(CANVAS_W));
  clone.setAttribute('height', String(CANVAS_H));

  const imgNode = clone.querySelector('image[data-basemap-img="true"]');
  if (imgNode && bgUrl) {
    const inlineBg = await fetchAsProcessedDataUrl(bgUrl, bgGrayscale, bgContrast);
    imgNode.setAttribute('href', inlineBg);
    imgNode.removeAttribute('style');
  }

  const xml = new XMLSerializer().serializeToString(clone);
  const svgBlob = new Blob([xml], { type: 'image/svg+xml;charset=utf-8' });
  const svgUrl = URL.createObjectURL(svgBlob);
  try {
    const img = await loadImage(svgUrl);
    const scale = 2;
    const canvas = document.createElement('canvas');
    canvas.width = CANVAS_W * scale;
    canvas.height = CANVAS_H * scale;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 2D 上下文不可用');
    ctx.fillStyle = '#ffffff';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.scale(scale, scale);
    ctx.drawImage(img, 0, 0, CANVAS_W, CANVAS_H);
    return canvas.toDataURL('image/png');
  } finally {
    URL.revokeObjectURL(svgUrl);
  }
}

type DragInteraction =
  | { mode: 'move-element'; id: string; startSvgX: number; startSvgY: number; origX: number; origY: number }
  | { mode: 'resize-element'; id: string; startSvgX: number; startSvgY: number; origW: number; origH: number }
  | { mode: 'rotate-element'; id: string; centerX: number; centerY: number }
  | { mode: 'resize-radius'; id: string; centerX: number; centerY: number }
  | { mode: 'move-basemap'; startSvgX: number; startSvgY: number; origOffX: number; origOffY: number };

export default function SiteLayoutEditor({
  open,
  onOpenChange,
  bidFormatMode,
  fallbackSections = [],
  onChartsChanged,
}: SiteLayoutEditorProps) {
  const { showToast } = useToast();
  const svgRef = useRef<SVGSVGElement | null>(null);
  const basemapInputRef = useRef<HTMLInputElement | null>(null);

  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [rendering, setRendering] = useState(false);
  const [uploadingBasemap, setUploadingBasemap] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const [savedCharts, setSavedCharts] = useState<EngineeringChartSummary[]>([]);
  const [sections, setSections] = useState<EngineeringChartOutlineSection[]>(fallbackSections);

  const [activeChartId, setActiveChartId] = useState('');
  const [title, setTitle] = useState('施工现场总平面布置图');
  const [sectionId, setSectionId] = useState('');
  const [grayscale, setGrayscale] = useState(bidFormatMode === 'blind');
  const [scaleLabel, setScaleLabel] = useState('1:500');
  const [showLegend, setShowLegend] = useState(true);
  const [showNorthArrow, setShowNorthArrow] = useState(true);
  const [snapToGrid, setSnapToGrid] = useState(true);
  const [dragBasemapMode, setDragBasemapMode] = useState(false);

  const [background, setBackground] = useState<SiteLayoutBackground>({
    opacity: 0.85,
    scale: 1,
    offsetX: 0,
    offsetY: 0,
    contrast: 1.2,
    grayscale: bidFormatMode === 'blind',
    fit: 'contain',
  });
  const [elements, setElements] = useState<SiteLayoutElement[]>(starterLayoutElements);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [renderedAssetId, setRenderedAssetId] = useState('');
  const [thumbnailUrl, setThumbnailUrl] = useState('');
  const [dragState, setDragState] = useState<DragInteraction | null>(null);

  const selectedElement = useMemo(
    () => elements.find((el) => el.id === selectedId) || null,
    [elements, selectedId],
  );

  const applyChartRecord = useCallback(
    (chart: EngineeringChartSummary) => {
      const spec = (chart.spec || {}) as Partial<SiteLayoutSpec>;
      const bg = spec.background || {};
      setActiveChartId(chart.id);
      setTitle(chart.title || '施工现场总平面布置图');
      setSectionId(chart.sectionId || '');
      setGrayscale(Boolean(chart.grayscale || bidFormatMode === 'blind'));
      setScaleLabel(spec.scaleLabel || '1:500');
      setShowLegend(spec.showLegend !== false);
      setShowNorthArrow(spec.showNorthArrow !== false);
      setBackground({
        assetId: bg.assetId || '',
        fileName: bg.fileName || '',
        imageUrl: bg.imageUrl || (bg.assetId ? `/api/assets/${bg.assetId}/download?inline=1` : ''),
        width: bg.width || 0,
        height: bg.height || 0,
        opacity: typeof bg.opacity === 'number' ? bg.opacity : 0.85,
        scale: typeof bg.scale === 'number' ? bg.scale : 1,
        offsetX: typeof bg.offsetX === 'number' ? bg.offsetX : 0,
        offsetY: typeof bg.offsetY === 'number' ? bg.offsetY : 0,
        contrast: typeof bg.contrast === 'number' ? bg.contrast : 1.2,
        grayscale: Boolean(bg.grayscale || chart.grayscale || bidFormatMode === 'blind'),
        fit: bg.fit === 'cover' ? 'cover' : 'contain',
      });
      setElements(Array.isArray(spec.elements) ? spec.elements : []);
      setSelectedId(null);
      setRenderedAssetId(chart.renderedAssetId || '');
      setThumbnailUrl(chart.thumbnailUrl || '');
    },
    [bidFormatMode],
  );

  const startNewDraft = useCallback(
    (availSections: EngineeringChartOutlineSection[]) => {
      setActiveChartId('');
      setTitle('施工现场总平面布置图');
      setSectionId(autoSuggestSectionId(availSections, 'site_layout'));
      setGrayscale(bidFormatMode === 'blind');
      setScaleLabel('1:500');
      setShowLegend(true);
      setShowNorthArrow(true);
      setBackground({
        opacity: 0.85,
        scale: 1,
        offsetX: 0,
        offsetY: 0,
        contrast: 1.2,
        grayscale: bidFormatMode === 'blind',
        fit: 'contain',
      });
      setElements(starterLayoutElements());
      setSelectedId(null);
      setRenderedAssetId('');
      setThumbnailUrl('');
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
        const siteItems = (res.items || []).filter((item) => item.chartType === 'site_layout');
        setSavedCharts(siteItems);

        const targetId = preferChartId || activeChartId;
        const matched = targetId ? siteItems.find((item) => item.id === targetId) : undefined;
        if (matched) {
          applyChartRecord(matched);
        } else if (siteItems.length > 0 && !preferChartId) {
          applyChartRecord(siteItems[0]);
        } else if (siteItems.length === 0) {
          startNewDraft(availSections);
        }
      } catch (err) {
        showToast(err instanceof Error ? err.message : '读取平面布置图件失败', 'error');
      } finally {
        setLoading(false);
      }
    },
    [activeChartId, applyChartRecord, fallbackSections, showToast, startNewDraft],
  );

  useEffect(() => {
    if (open) {
      void loadCharts();
    } else {
      setDragState(null);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // 键盘 Delete 删除选中图元
  useEffect(() => {
    if (!open || !selectedId) return;
    const onKeyDown = (e: KeyboardEvent) => {
      const tag = (e.target as HTMLElement | null)?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      if (e.key === 'Delete' || e.key === 'Backspace') {
        e.preventDefault();
        setElements((prev) => prev.filter((el) => el.id !== selectedId));
        setSelectedId(null);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, selectedId]);

  const clientToSvgCoords = useCallback((clientX: number, clientY: number) => {
    const svg = svgRef.current;
    if (!svg) return { x: CANVAS_W / 2, y: CANVAS_H / 2 };
    const rect = svg.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return { x: CANVAS_W / 2, y: CANVAS_H / 2 };
    return {
      x: ((clientX - rect.left) / rect.width) * CANVAS_W,
      y: ((clientY - rect.top) / rect.height) * CANVAS_H,
    };
  }, []);

  const addSymbolAt = (kind: SiteLayoutElementKind, x: number, y: number) => {
    const def = SYMBOL_MAP.get(kind);
    if (!def) return;
    const id = `el-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
    const nextEl: SiteLayoutElement = {
      id,
      kind: def.kind,
      category: def.category,
      label: def.shortLabel,
      x: Math.max(40, Math.min(CANVAS_W - 40, Math.round(x))),
      y: Math.max(40, Math.min(CANVAS_H - 40, Math.round(y))),
      width: def.defaultW,
      height: def.defaultH,
      rotation: 0,
      ...(def.defaultRadius ? { radius: def.defaultRadius } : {}),
    };
    setElements((prev) => [...prev, nextEl]);
    setSelectedId(id);
    setDragBasemapMode(false);
  };

  const handlePaletteDragStart = (e: DragEvent<HTMLButtonElement>, kind: SiteLayoutElementKind) => {
    e.dataTransfer.setData('application/x-milobid-symbol', kind);
    e.dataTransfer.effectAllowed = 'copy';
  };

  const handleCanvasDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    const kind = e.dataTransfer.getData('application/x-milobid-symbol') as SiteLayoutElementKind;
    if (!kind || !SYMBOL_MAP.has(kind)) return;
    const pt = clientToSvgCoords(e.clientX, e.clientY);
    addSymbolAt(kind, pt.x, pt.y);
  };

  const handleSvgPointerMove = (e: ReactPointerEvent<SVGSVGElement>) => {
    if (!dragState) return;
    const pt = clientToSvgCoords(e.clientX, e.clientY);
    const snap = (v: number) => (snapToGrid ? Math.round(v / 10) * 10 : Math.round(v));

    if (dragState.mode === 'move-basemap') {
      const dx = pt.x - dragState.startSvgX;
      const dy = pt.y - dragState.startSvgY;
      setBackground((prev) => ({
        ...prev,
        offsetX: Math.round(dragState.origOffX + dx),
        offsetY: Math.round(dragState.origOffY + dy),
      }));
      return;
    }

    if (dragState.mode === 'move-element') {
      const dx = pt.x - dragState.startSvgX;
      const dy = pt.y - dragState.startSvgY;
      setElements((prev) =>
        prev.map((el) =>
          el.id === dragState.id
            ? {
                ...el,
                x: Math.max(20, Math.min(CANVAS_W - 20, snap(dragState.origX + dx))),
                y: Math.max(20, Math.min(CANVAS_H - 20, snap(dragState.origY + dy))),
              }
            : el,
        ),
      );
    } else if (dragState.mode === 'resize-element') {
      const dx = pt.x - dragState.startSvgX;
      const dy = pt.y - dragState.startSvgY;
      setElements((prev) =>
        prev.map((el) =>
          el.id === dragState.id
            ? {
                ...el,
                width: Math.max(36, Math.min(1120, snap(dragState.origW + dx * 2))),
                height: Math.max(22, Math.min(640, snap(dragState.origH + dy * 2))),
              }
            : el,
        ),
      );
    } else if (dragState.mode === 'rotate-element') {
      const rad = Math.atan2(pt.y - dragState.centerY, pt.x - dragState.centerX);
      const deg = Math.round(((rad * 180) / Math.PI + 90 + 360) % 360);
      setElements((prev) =>
        prev.map((el) => (el.id === dragState.id ? { ...el, rotation: deg } : el)),
      );
    } else if (dragState.mode === 'resize-radius') {
      const r = Math.max(50, Math.min(420, Math.round(Math.hypot(pt.x - dragState.centerX, pt.y - dragState.centerY))));
      setElements((prev) =>
        prev.map((el) => (el.id === dragState.id ? { ...el, radius: r } : el)),
      );
    }
  };

  const handleSvgPointerUp = () => {
    setDragState(null);
  };

  const handleBasemapFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !window.milobid?.charts) return;
    setUploadingBasemap(true);
    try {
      const res = await window.milobid.charts.uploadBasemap(file);
      setBackground((prev) => ({
        ...prev,
        assetId: res.assetId,
        fileName: res.fileName,
        imageUrl: res.imageUrl,
        width: res.width,
        height: res.height,
        offsetX: 0,
        offsetY: 0,
        scale: 1,
      }));
      showToast(`已导入底图「${res.fileName}」（${res.width}×${res.height}）`, 'success');
    } catch (err) {
      showToast(err instanceof Error ? err.message : '导入底图失败', 'error');
    } finally {
      setUploadingBasemap(false);
    }
  };

  const updateSelectedElement = (patch: Partial<SiteLayoutElement>) => {
    if (!selectedId) return;
    setElements((prev) => prev.map((el) => (el.id === selectedId ? { ...el, ...patch } : el)));
  };

  const moveSelectedLayer = (dir: 'up' | 'down') => {
    if (!selectedId) return;
    setElements((prev) => {
      const idx = prev.findIndex((el) => el.id === selectedId);
      if (idx < 0) return prev;
      const target = dir === 'up' ? idx + 1 : idx - 1;
      if (target < 0 || target >= prev.length) return prev;
      const copy = [...prev];
      const [item] = copy.splice(idx, 1);
      copy.splice(target, 0, item);
      return copy;
    });
  };

  const duplicateSelected = () => {
    if (!selectedElement) return;
    const id = `el-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`;
    const copy: SiteLayoutElement = {
      ...selectedElement,
      id,
      x: Math.min(CANVAS_W - 40, selectedElement.x + 28),
      y: Math.min(CANVAS_H - 40, selectedElement.y + 28),
    };
    setElements((prev) => [...prev, copy]);
    setSelectedId(id);
  };

  const persistLayout = async (andRender: boolean) => {
    if (!window.milobid?.charts) return;
    const cleanTitle = title.trim() || '施工现场总平面布置图';
    const spec: SiteLayoutSpec = {
      canvasWidth: CANVAS_W,
      canvasHeight: CANVAS_H,
      background: {
        ...background,
        grayscale: Boolean(background.grayscale || grayscale),
      },
      elements,
      showLegend,
      showNorthArrow,
      showScaleBar: true,
      scaleLabel: scaleLabel.trim() || '1:500',
    };

    if (andRender) setRendering(true);
    else setSaving(true);

    try {
      const saveRes = await window.milobid.charts.save({
        id: activeChartId || undefined,
        chartType: 'site_layout',
        title: cleanTitle,
        sectionId,
        grayscale,
        spec,
      });
      const chart = saveRes.chart;
      setActiveChartId(chart.id);

      if (andRender) {
        let pngBase64: string | undefined;
        if (svgRef.current) {
          try {
            const resolvedBgUrl = background.imageUrl ? withAuthAssetUrl(background.imageUrl) : '';
            pngBase64 = await exportSiteLayoutSvgToPngDataUrl(
              svgRef.current,
              resolvedBgUrl,
              Boolean(grayscale || background.grayscale),
              background.contrast ?? 1.2,
            );
          } catch {
            // 若浏览器端 SVG->Canvas 导出受限，回退服务端 Chromium 无头渲染
            pngBase64 = undefined;
          }
        }
        const renRes = await window.milobid.charts.render(chart.id, {
          pngBase64,
          grayscale,
        });
        setRenderedAssetId(renRes.assetId);
        setThumbnailUrl(renRes.imageUrl);
        showToast(
          sectionId
            ? `总平面布置图高清 PNG（${renRes.width}×${renRes.height}）已落库并绑定章节，导出 Word 时将自动嵌入`
            : `总平面布置图高清 PNG（${renRes.width}×${renRes.height}）已存入资产库`,
          'success',
        );
      } else {
        showToast('现场总平面布置图草稿已保存', 'success');
      }
      onChartsChanged?.();
      await loadCharts(chart.id);
    } catch (err) {
      showToast(err instanceof Error ? err.message : andRender ? '导出高清平面图失败' : '保存平面图失败', 'error');
    } finally {
      setSaving(false);
      setRendering(false);
    }
  };

  const handleDeleteChart = async () => {
    if (!activeChartId || !window.milobid?.charts || deleting) return;
    if (!window.confirm(`确定删除总平面图「${title}」吗？`)) return;
    setDeleting(true);
    try {
      await window.milobid.charts.delete(activeChartId);
      showToast('已删除平面布置图件', 'success');
      onChartsChanged?.();
      setActiveChartId('');
      await loadCharts();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除平面图失败', 'error');
    } finally {
      setDeleting(false);
    }
  };

  const legendItems = useMemo(() => {
    const seen = new Set<SiteLayoutElementKind>();
    const out: SymbolDef[] = [];
    for (const el of elements) {
      if (seen.has(el.kind)) continue;
      seen.add(el.kind);
      const def = SYMBOL_MAP.get(el.kind);
      if (def) out.push(def);
    }
    return out;
  }, [elements]);

  const bgIsGray = Boolean(grayscale || background.grayscale);
  const bgUrl = background.imageUrl ? withAuthAssetUrl(background.imageUrl) : '';
  const fg = grayscale ? '#000000' : '#0f172a';
  const frameBorder = grayscale ? '#000000' : '#334155';
  const gridStroke = grayscale ? '#d4d4d4' : '#e2e8f0';

  return (
    <AppDialog
      open={open}
      onOpenChange={onOpenChange}
      cardClassName="mb-chart-workspace-dialog"
      kicker="MiloBid · 现场总平面布置图工作台"
      title="现场总平面布置图编辑器（底图 + 矢量施工图元）"
      description="支持上传地形图 / 卫星截屏 / PDF 总平图作为底图，调节透明度与暗标灰度高对比度，拖拽放置 17 类标准工程图元并自动生成图例与指北针，导出 2x 高清 PNG 嵌入标书。"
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
                新窗口查看已落库 2x 高清 PNG
              </a>
            ) : (
              <span className="mb-chart-footer-hint">支持从左侧图元库拖拽或点击放到画布，选中后可直接拖动、缩放、旋转</span>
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
              onClick={() => void persistLayout(false)}
            >
              {saving ? '保存中...' : '保存草稿'}
            </button>
            <button
              type="button"
              className="primary-action"
              disabled={saving || rendering || loading}
              onClick={() => void persistLayout(true)}
            >
              {rendering ? '正在导出 2x 高清 PNG...' : '导出高清 PNG 并嵌入标书'}
            </button>
          </div>
        </div>
      }
    >
      <div className="mb-chart-editor-shell">
        {/* 顶部已保存平面图切换条 */}
        <div className="mb-chart-switcher-bar">
          <div className="mb-chart-switcher-pills">
            {savedCharts.map((item) => (
              <button
                key={item.id}
                type="button"
                className={`mb-inline-btn${activeChartId === item.id ? ' is-active' : ''}`}
                onClick={() => applyChartRecord(item)}
              >
                <strong>{item.title}</strong>
                {item.renderedAssetId ? <em className="mb-dot-ok" title="已渲染高清图">●</em> : null}
              </button>
            ))}
            <button
              type="button"
              className={`mb-inline-btn${!activeChartId ? ' is-active' : ''}`}
              onClick={() => startNewDraft(sections)}
            >
              + 新建平面布置图
            </button>
          </div>
          <div className="mb-chart-quick-actions">
            <button
              type="button"
              className="secondary-action"
              onClick={() => {
                setElements(starterLayoutElements());
                setSelectedId(null);
              }}
            >
              一键载入标准布置示范
            </button>
            <button
              type="button"
              className="secondary-action"
              onClick={() => {
                setElements([]);
                setSelectedId(null);
              }}
            >
              清空图元
            </button>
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
              placeholder="例如：施工现场总平面布置图"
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
          <label className="mb-chart-field is-small">
            <span>比例尺</span>
            <input
              type="text"
              value={scaleLabel}
              onChange={(e) => setScaleLabel(e.target.value)}
              placeholder="1:500"
            />
          </label>
          <label className="mb-chart-checkbox">
            <input type="checkbox" checked={showLegend} onChange={(e) => setShowLegend(e.target.checked)} />
            <span>自动图例</span>
          </label>
          <label className="mb-chart-checkbox">
            <input type="checkbox" checked={showNorthArrow} onChange={(e) => setShowNorthArrow(e.target.checked)} />
            <span>指北针</span>
          </label>
          <label className="mb-chart-checkbox">
            <input type="checkbox" checked={grayscale} onChange={(e) => setGrayscale(e.target.checked)} />
            <span>暗标黑白高对比</span>
          </label>
        </div>

        {/* 三栏总平面工作台：左图元底图库 + 中SVG交互画布 + 右属性面板 */}
        <div className="mb-site-layout-grid">
          {/* 左侧：底图上传调节 & 17类标准工程施工图元库 */}
          <aside className="mb-site-palette" aria-label="底图与标准施工图元库">
            <div className="mb-site-panel-block">
              <div className="mb-site-block-head">
                <strong>底图层设置</strong>
                <input
                  ref={basemapInputRef}
                  type="file"
                  accept=".png,.jpg,.jpeg,.webp,.bmp,.pdf"
                  style={{ display: 'none' }}
                  onChange={(e) => void handleBasemapFileChange(e)}
                />
                <button
                  type="button"
                  className="mb-inline-btn is-primary"
                  disabled={uploadingBasemap}
                  onClick={() => basemapInputRef.current?.click()}
                >
                  {uploadingBasemap ? '导入中...' : '上传底图'}
                </button>
              </div>
              <p className="mb-site-help-text">支持本地地形图、卫星截屏或 PDF 总平图（自动转高分底图）。</p>
              {bgUrl ? (
                <div className="mb-basemap-controls">
                  <div className="mb-basemap-file-row">
                    <span title={background.fileName || '已加载底图'}>{background.fileName || '已加载底图'}</span>
                    <button
                      type="button"
                      className="mb-inline-btn is-danger"
                      onClick={() => setBackground((prev) => ({ ...prev, assetId: '', fileName: '', imageUrl: '' }))}
                    >
                      移除
                    </button>
                  </div>
                  <label className="mb-slider-row">
                    <span>透明度 {Math.round((background.opacity ?? 0.85) * 100)}%</span>
                    <input
                      type="range"
                      min={0.1}
                      max={1}
                      step={0.05}
                      value={background.opacity ?? 0.85}
                      onChange={(e) => setBackground((prev) => ({ ...prev, opacity: Number(e.target.value) }))}
                    />
                  </label>
                  <label className="mb-slider-row">
                    <span>缩放 {Math.round((background.scale ?? 1) * 100)}%</span>
                    <input
                      type="range"
                      min={0.4}
                      max={2}
                      step={0.05}
                      value={background.scale ?? 1}
                      onChange={(e) => setBackground((prev) => ({ ...prev, scale: Number(e.target.value) }))}
                    />
                  </label>
                  <label className="mb-slider-row">
                    <span>对比度 {Math.round((background.contrast ?? 1.2) * 100)}%</span>
                    <input
                      type="range"
                      min={0.8}
                      max={2.2}
                      step={0.05}
                      value={background.contrast ?? 1.2}
                      onChange={(e) => setBackground((prev) => ({ ...prev, contrast: Number(e.target.value) }))}
                    />
                  </label>
                  <div className="mb-basemap-btn-row">
                    <label className="mb-chart-checkbox">
                      <input
                        type="checkbox"
                        checked={bgIsGray}
                        onChange={(e) => setBackground((prev) => ({ ...prev, grayscale: e.target.checked }))}
                      />
                      <span>底图灰度去色</span>
                    </label>
                    <button
                      type="button"
                      className={`mb-inline-btn${dragBasemapMode ? ' is-active' : ''}`}
                      onClick={() => setDragBasemapMode((v) => !v)}
                    >
                      {dragBasemapMode ? '正在拖拽底图' : '拖拽调整位置'}
                    </button>
                    <button
                      type="button"
                      className="mb-inline-btn"
                      onClick={() => setBackground((prev) => ({ ...prev, offsetX: 0, offsetY: 0, scale: 1 }))}
                    >
                      居中
                    </button>
                  </div>
                </div>
              ) : null}
            </div>

            <div className="mb-site-panel-block mb-symbol-scroll">
              <div className="mb-site-block-head">
                <strong>标准工程施工图元库</strong>
                <span className="mb-muted-tag">拖拽或点击放置</span>
              </div>
              {(['facility', 'machinery', 'line', 'warning'] as const).map((cat) => (
                <div key={cat} className="mb-symbol-group">
                  <div className="mb-symbol-group-title">{CATEGORY_TITLES[cat]}</div>
                  <div className="mb-symbol-grid">
                    {SYMBOL_LIBRARY.filter((s) => s.category === cat).map((sym) => (
                      <button
                        key={sym.kind}
                        type="button"
                        draggable
                        className="mb-symbol-chip"
                        onDragStart={(e) => handlePaletteDragStart(e, sym.kind)}
                        onClick={() =>
                          addSymbolAt(
                            sym.kind,
                            CANVAS_W / 2 + ((elements.length % 5) - 2) * 32,
                            CANVAS_H / 2 + ((elements.length % 4) - 1.5) * 28,
                          )
                        }
                      >
                        <span
                          className="mb-symbol-swatch"
                          style={{ borderColor: grayscale ? '#111111' : sym.color }}
                        />
                        <span>{sym.label}</span>
                      </button>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          </aside>

          {/* 中央：交互式 SVG 画布 */}
          <section
            className="mb-site-canvas-stage"
            onDragOver={(e) => {
              e.preventDefault();
              e.dataTransfer.dropEffect = 'copy';
            }}
            onDrop={handleCanvasDrop}
          >
            <div className="mb-site-canvas-toolbar">
              <span>画布尺寸：{CANVAS_W}×{CANVAS_H}（导出 2x = 2400×1520） · 已放置 {elements.length} 个图元</span>
              <label className="mb-chart-checkbox">
                <input type="checkbox" checked={snapToGrid} onChange={(e) => setSnapToGrid(e.target.checked)} />
                <span>网格吸附 (10px)</span>
              </label>
            </div>

            <div className="mb-site-svg-frame">
              <svg
                ref={svgRef}
                xmlns="http://www.w3.org/2000/svg"
                viewBox={`0 0 ${CANVAS_W} ${CANVAS_H}`}
                className="mb-site-svg"
                onPointerMove={handleSvgPointerMove}
                onPointerUp={handleSvgPointerUp}
                onPointerLeave={handleSvgPointerUp}
                onPointerDown={(e) => {
                  if (dragBasemapMode && bgUrl) {
                    const pt = clientToSvgCoords(e.clientX, e.clientY);
                    setDragState({
                      mode: 'move-basemap',
                      startSvgX: pt.x,
                      startSvgY: pt.y,
                      origOffX: background.offsetX ?? 0,
                      origOffY: background.offsetY ?? 0,
                    });
                    return;
                  }
                  if (e.target === e.currentTarget || (e.target as Element).getAttribute('data-canvas-bg') === 'true') {
                    setSelectedId(null);
                  }
                }}
              >
                <defs>
                  <pattern id="mb-site-grid" width="40" height="40" patternUnits="userSpaceOnUse">
                    <path d="M 40 0 L 0 0 0 40" fill="none" stroke={gridStroke} strokeWidth="0.8" />
                  </pattern>
                </defs>

                <rect x={0} y={0} width={CANVAS_W} height={CANVAS_H} fill="#ffffff" data-canvas-bg="true" />
                <rect
                  x={12}
                  y={12}
                  width={CANVAS_W - 24}
                  height={CANVAS_H - 24}
                  fill="url(#mb-site-grid)"
                  stroke={frameBorder}
                  strokeWidth={1.8}
                  data-canvas-bg="true"
                />

                {/* 底图层 */}
                {bgUrl ? (
                  <g
                    opacity={background.opacity ?? 0.85}
                    transform={`translate(${background.offsetX ?? 0},${background.offsetY ?? 0}) scale(${background.scale ?? 1})`}
                    style={{ pointerEvents: dragBasemapMode ? 'all' : 'none' }}
                  >
                    <image
                      data-basemap-img="true"
                      href={bgUrl}
                      x={16}
                      y={16}
                      width={CANVAS_W - 32}
                      height={CANVAS_H - 32}
                      preserveAspectRatio={background.fit === 'cover' ? 'xMidYMid slice' : 'xMidYMid meet'}
                      style={{
                        filter: `${bgIsGray ? 'grayscale(100%) ' : ''}contrast(${Math.round((background.contrast ?? 1.2) * 100)}%)`,
                      }}
                    />
                  </g>
                ) : null}

                {/* 工程施工矢量图元层 */}
                {elements.map((el) => {
                  const color = elementStrokeColor(el.kind, grayscale);
                  const w = Math.max(32, el.width || 96);
                  const h = Math.max(20, el.height || 44);
                  const rad = el.radius || 135;
                  const isSel = selectedId === el.id;

                  return (
                    <g
                      key={el.id}
                      transform={`translate(${el.x},${el.y}) rotate(${el.rotation || 0})`}
                      style={{ cursor: dragBasemapMode ? 'default' : 'move' }}
                      onPointerDown={(e) => {
                        if (dragBasemapMode) return;
                        e.stopPropagation();
                        setSelectedId(el.id);
                        const pt = clientToSvgCoords(e.clientX, e.clientY);
                        setDragState({
                          mode: 'move-element',
                          id: el.id,
                          startSvgX: pt.x,
                          startSvgY: pt.y,
                          origX: el.x,
                          origY: el.y,
                        });
                      }}
                    >
                      {el.kind === 'tower_crane' ? (
                        <>
                          <circle
                            cx={0}
                            cy={0}
                            r={rad}
                            fill={color}
                            fillOpacity={0.06}
                            stroke={color}
                            strokeWidth={1.8}
                            strokeDasharray="7,4"
                          />
                          <line x1={0} y1={0} x2={rad * 0.86} y2={-18} stroke={color} strokeWidth={3.2} />
                          <rect x={-11} y={-11} width={22} height={22} fill="#ffffff" stroke={color} strokeWidth={2.2} />
                          <line x1={-11} y1={-11} x2={11} y2={11} stroke={color} strokeWidth={1.6} />
                          <line x1={11} y1={-11} x2={-11} y2={11} stroke={color} strokeWidth={1.6} />
                          <text x={0} y={26} textAnchor="middle" fontSize={12} fontWeight={700} fill={fg}>
                            {el.label}
                          </text>
                        </>
                      ) : el.kind === 'fence' || el.kind === 'red_line' || el.kind === 'river_flood' || el.kind === 'underground_pipe' ? (
                        <>
                          <line
                            x1={-w / 2}
                            y1={0}
                            x2={w / 2}
                            y2={0}
                            stroke={color}
                            strokeWidth={3.4}
                            strokeDasharray={
                              el.kind === 'red_line'
                                ? '12,4,3,4'
                                : el.kind === 'underground_pipe'
                                  ? '6,4'
                                  : el.kind === 'fence'
                                    ? '10,4'
                                    : undefined
                            }
                          />
                          <rect x={-56} y={-24} width={112} height={18} rx={3} fill="#ffffff" fillOpacity={0.92} />
                          <text x={0} y={-11} textAnchor="middle" fontSize={11.5} fontWeight={700} fill={color}>
                            {el.label}
                          </text>
                        </>
                      ) : el.kind === 'temp_road' ? (
                        <>
                          <rect x={-w / 2} y={-h / 2} width={w} height={h} rx={4} fill="#e2e8f0" stroke={color} strokeWidth={1.6} />
                          <line x1={-w / 2 + 8} y1={0} x2={w / 2 - 8} y2={0} stroke={fg} strokeWidth={1.6} strokeDasharray="8,6" />
                          <text x={0} y={4} textAnchor="middle" fontSize={11.5} fontWeight={700} fill={fg}>
                            {el.label}
                          </text>
                        </>
                      ) : el.kind === 'traffic_arrow' ? (
                        <>
                          <line x1={-w / 2} y1={0} x2={w / 2 - 14} y2={0} stroke={color} strokeWidth={4} />
                          <polygon points={`${w / 2 - 14},-8 ${w / 2},0 ${w / 2 - 14},8`} fill={color} />
                          <text x={0} y={-11} textAnchor="middle" fontSize={11.5} fontWeight={700} fill={color}>
                            {el.label}
                          </text>
                        </>
                      ) : (
                        <>
                          <rect
                            x={-w / 2}
                            y={-h / 2}
                            width={w}
                            height={h}
                            rx={5}
                            fill={el.kind === 'high_voltage' ? (grayscale ? '#f5f5f5' : '#fef2f2') : '#ffffff'}
                            stroke={color}
                            strokeWidth={2.2}
                            strokeDasharray={el.kind === 'high_voltage' ? '6,3' : undefined}
                          />
                          <text x={0} y={4} textAnchor="middle" fontSize={12} fontWeight={700} fill={fg}>
                            {el.label}
                          </text>
                        </>
                      )}

                      {/* 选中态缩放/旋转/覆盖半径手柄（导出 PNG 时自动剔除） */}
                      {isSel && (
                        <g data-editor-ui="true">
                          <rect
                            x={-w / 2 - 6}
                            y={-h / 2 - 6}
                            width={w + 12}
                            height={h + 12}
                            fill="none"
                            stroke="#4f46e5"
                            strokeWidth={1.4}
                            strokeDasharray="4,3"
                          />
                          {/* 顶部旋转手柄 */}
                          <line x1={0} y1={-h / 2 - 6} x2={0} y2={-h / 2 - 24} stroke="#4f46e5" strokeWidth={1.4} />
                          <circle
                            cx={0}
                            cy={-h / 2 - 26}
                            r={6}
                            fill="#4f46e5"
                            stroke="#ffffff"
                            strokeWidth={1.5}
                            style={{ cursor: 'grab' }}
                            onPointerDown={(e) => {
                              e.stopPropagation();
                              setDragState({
                                mode: 'rotate-element',
                                id: el.id,
                                centerX: el.x,
                                centerY: el.y,
                              });
                            }}
                          />
                          {/* 右下缩放手柄 */}
                          <rect
                            x={w / 2 + 1}
                            y={h / 2 + 1}
                            width={10}
                            height={10}
                            rx={2}
                            fill="#4f46e5"
                            stroke="#ffffff"
                            strokeWidth={1.5}
                            style={{ cursor: 'nwse-resize' }}
                            onPointerDown={(e) => {
                              e.stopPropagation();
                              const pt = clientToSvgCoords(e.clientX, e.clientY);
                              setDragState({
                                mode: 'resize-element',
                                id: el.id,
                                startSvgX: pt.x,
                                startSvgY: pt.y,
                                origW: w,
                                origH: h,
                              });
                            }}
                          />
                          {el.kind === 'tower_crane' && (
                            <circle
                              cx={rad}
                              cy={0}
                              r={6}
                              fill="#d97706"
                              stroke="#ffffff"
                              strokeWidth={1.5}
                              style={{ cursor: 'ew-resize' }}
                              onPointerDown={(e) => {
                                e.stopPropagation();
                                setDragState({
                                  mode: 'resize-radius',
                                  id: el.id,
                                  centerX: el.x,
                                  centerY: el.y,
                                });
                              }}
                            />
                          )}
                        </g>
                      )}
                    </g>
                  );
                })}

                {/* 指北针 */}
                {showNorthArrow && (
                  <g transform={`translate(${CANVAS_W - 56},62)`}>
                    <circle cx={0} cy={0} r={24} fill="#ffffff" fillOpacity={0.94} stroke={frameBorder} strokeWidth={1.4} />
                    <polygon points="0,-18 -7,10 0,4" fill={fg} />
                    <polygon points="0,-18 7,10 0,4" fill="#ffffff" stroke={fg} strokeWidth={1.2} />
                    <text x={0} y={-27} textAnchor="middle" fontSize={12} fontWeight={800} fill={fg}>N</text>
                  </g>
                )}

                {/* 左下角图签与比例尺 */}
                <rect x={24} y={CANVAS_H - 76} width={330} height={52} rx={4} fill="#ffffff" fillOpacity={0.94} stroke={frameBorder} strokeWidth={1.4} />
                <text x={36} y={CANVAS_H - 52} fontSize={14} fontWeight={700} fill={fg}>
                  {title || '施工现场总平面布置图'}
                </text>
                <text x={36} y={CANVAS_H - 33} fontSize={11.5} fill={fg}>
                  比例尺 {scaleLabel || '1:500'}
                  {grayscale ? ' ｜ 暗标高对比黑白版' : ''}
                </text>

                {/* 右下角自动生成图例 */}
                {showLegend && legendItems.length > 0 && (() => {
                  const cols = legendItems.length <= 4 ? 1 : 2;
                  const rows = Math.ceil(legendItems.length / cols);
                  const lw = cols * 154 + 24;
                  const lh = rows * 24 + 34;
                  const lx = CANVAS_W - lw - 24;
                  const ly = CANVAS_H - lh - 24;
                  return (
                    <g>
                      <rect x={lx} y={ly} width={lw} height={lh} rx={5} fill="#ffffff" fillOpacity={0.94} stroke={frameBorder} strokeWidth={1.4} />
                      <text x={lx + 12} y={ly + 20} fontSize={12.5} fontWeight={700} fill={fg}>图 例</text>
                      {legendItems.map((def, idx) => {
                        const col = Math.floor(idx / rows);
                        const row = idx % rows;
                        const ix = lx + 14 + col * 154;
                        const iy = ly + 40 + row * 24;
                        return (
                          <g key={def.kind}>
                            <rect
                              x={ix}
                              y={iy - 9}
                              width={14}
                              height={10}
                              rx={2}
                              fill="#ffffff"
                              stroke={elementStrokeColor(def.kind, grayscale)}
                              strokeWidth={2}
                            />
                            <text x={ix + 20} y={iy} fontSize={11.5} fill={fg}>
                              {def.label}
                            </text>
                          </g>
                        );
                      })}
                    </g>
                  );
                })()}
              </svg>
            </div>
          </section>

          {/* 右侧：图元属性编辑栏 */}
          <aside className="mb-site-inspector" aria-label="图元属性调节">
            <div className="mb-site-panel-block">
              <div className="mb-site-block-head">
                <strong>选中图元属性</strong>
              </div>
              {selectedElement ? (
                <div className="mb-inspector-form">
                  <div className="mb-inspector-kind">
                    类型：{SYMBOL_MAP.get(selectedElement.kind)?.label || selectedElement.kind}
                  </div>
                  <label className="mb-chart-field">
                    <span>图元标注文字</span>
                    <input
                      type="text"
                      value={selectedElement.label}
                      onChange={(e) => updateSelectedElement({ label: e.target.value })}
                    />
                  </label>
                  <div className="mb-inspector-2col">
                    <label className="mb-chart-field">
                      <span>宽度 (px)</span>
                      <input
                        type="number"
                        min={32}
                        max={1120}
                        value={Math.round(selectedElement.width)}
                        onChange={(e) => updateSelectedElement({ width: Math.max(32, Number(e.target.value) || 32) })}
                      />
                    </label>
                    <label className="mb-chart-field">
                      <span>高度 (px)</span>
                      <input
                        type="number"
                        min={20}
                        max={640}
                        value={Math.round(selectedElement.height)}
                        onChange={(e) => updateSelectedElement({ height: Math.max(20, Number(e.target.value) || 20) })}
                      />
                    </label>
                  </div>
                  <label className="mb-slider-row">
                    <span>旋转角度 {Math.round(selectedElement.rotation || 0)}°</span>
                    <input
                      type="range"
                      min={0}
                      max={359}
                      value={Math.round(selectedElement.rotation || 0)}
                      onChange={(e) => updateSelectedElement({ rotation: Number(e.target.value) })}
                    />
                  </label>
                  {selectedElement.kind === 'tower_crane' && (
                    <label className="mb-slider-row">
                      <span>覆盖半径 {Math.round(selectedElement.radius || 135)} px</span>
                      <input
                        type="range"
                        min={50}
                        max={400}
                        value={Math.round(selectedElement.radius || 135)}
                        onChange={(e) => updateSelectedElement({ radius: Number(e.target.value) })}
                      />
                    </label>
                  )}
                  <label className="mb-chart-field">
                    <span>施工说明备注</span>
                    <textarea
                      rows={2}
                      value={selectedElement.note || ''}
                      onChange={(e) => updateSelectedElement({ note: e.target.value })}
                      placeholder="可选补充该区域尺寸或安全参数"
                    />
                  </label>
                  <div className="mb-inspector-actions">
                    <button type="button" className="mb-inline-btn" onClick={() => moveSelectedLayer('up')}>
                      上移一层
                    </button>
                    <button type="button" className="mb-inline-btn" onClick={() => moveSelectedLayer('down')}>
                      下移一层
                    </button>
                    <button type="button" className="mb-inline-btn" onClick={duplicateSelected}>
                      复制图元
                    </button>
                    <button
                      type="button"
                      className="mb-inline-btn is-danger"
                      onClick={() => {
                        setElements((prev) => prev.filter((el) => el.id !== selectedElement.id));
                        setSelectedId(null);
                      }}
                    >
                      删除图元
                    </button>
                  </div>
                </div>
              ) : (
                <div className="mb-inspector-empty">
                  <p>在画布中点击任意图元即可调节：</p>
                  <ul>
                    <li>拖动图元调整平面位置</li>
                    <li>拖动右下角蓝点缩放宽高</li>
                    <li>拖动上方圆点任意角度旋转</li>
                    <li>塔吊可拖动橙色圆点调覆盖半径</li>
                    <li>修改标注文字实时更新图件与图例</li>
                  </ul>
                </div>
              )}
            </div>
          </aside>
        </div>
      </div>
    </AppDialog>
  );
}

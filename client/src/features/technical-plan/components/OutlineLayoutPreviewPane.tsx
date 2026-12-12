import { useEffect, useState } from 'react';
import type { TechnicalPlanOutlineItem as OutlineItem } from '../../../shared/types';
import type { BidFormatMode } from '../types';

export type PreviewNumberingStyle = 'chinese' | 'numeric';
export type PreviewDecorationStyle = 'single-line' | 'double-line' | 'single-box' | 'double-box' | 'shading';
export type PreviewImageColumns = 1 | 2 | 3 | 4;

interface OutlineLayoutPreviewPaneProps {
  bidFormatMode: BidFormatMode;
  outlineItems: OutlineItem[];
  selectedItem?: OutlineItem | null;
  projectTitle?: string;
}

const DECORATION_OPTIONS: Array<{ value: PreviewDecorationStyle; label: string }> = [
  { value: 'single-line', label: '单横线' },
  { value: 'double-line', label: '双横线' },
  { value: 'single-box', label: '单框' },
  { value: 'double-box', label: '双框' },
  { value: 'shading', label: '底纹' },
];

const FIGURE_LABELS = [
  '施工工艺流程图',
  '关键节点大样示意',
  '质量控制检查表图',
  '现场安全防护示意',
];

function formatSampleHeading(
  level: 1 | 2 | 3,
  title: string,
  style: PreviewNumberingStyle,
): string {
  const clean = title.replace(/^第[一二三四五六七八九十百]+[章节条]\s*/, '').replace(/^\d+(?:\.\d+)*\s*/, '').trim() || '施工方案与技术措施';
  if (style === 'chinese') {
    if (level === 1) return `第一章  ${clean}`;
    if (level === 2) return `第一节  ${clean}`;
    return `一、${clean}`;
  }
  if (level === 1) return `1  ${clean}`;
  if (level === 2) return `1.1  ${clean}`;
  return `1.1.1  ${clean}`;
}

export default function OutlineLayoutPreviewPane({
  bidFormatMode,
  outlineItems,
  selectedItem,
  projectTitle,
}: OutlineLayoutPreviewPaneProps) {
  const [numberingStyle, setNumberingStyle] = useState<PreviewNumberingStyle>('chinese');
  const [decoration, setDecoration] = useState<PreviewDecorationStyle>('single-line');
  const [previewBidMode, setPreviewBidMode] = useState<BidFormatMode>(bidFormatMode);
  const [imageColumns, setImageColumns] = useState<PreviewImageColumns>(2);

  useEffect(() => {
    setPreviewBidMode(bidFormatMode);
  }, [bidFormatMode]);

  const sampleChapter = outlineItems[0];
  const sampleSub = selectedItem?.children?.[0] || sampleChapter?.children?.[0];
  const sampleLeaf = sampleSub?.children?.[0] || selectedItem;

  const h1Title = formatSampleHeading(1, sampleChapter?.title || '施工方案与技术措施', numberingStyle);
  const h2Title = formatSampleHeading(2, sampleSub?.title || '关键工序施工工艺及保障措施', numberingStyle);
  const h3Title = formatSampleHeading(3, sampleLeaf?.title || '施工准备与技术交底', numberingStyle);
  const isBlind = previewBidMode === 'blind';

  return (
    <div className="mb-layout-preview-pane">
      <div className="mb-preview-controls">
        <div className="mb-preview-control-group">
          <span className="mb-preview-label">编号风格</span>
          <div className="mb-preview-pills">
            <button
              type="button"
              className={`mb-preview-pill${numberingStyle === 'chinese' ? ' is-active' : ''}`}
              onClick={() => setNumberingStyle('chinese')}
            >
              第一章 / 第一节
            </button>
            <button
              type="button"
              className={`mb-preview-pill${numberingStyle === 'numeric' ? ' is-active' : ''}`}
              onClick={() => setNumberingStyle('numeric')}
            >
              1 / 1.1 / 1.1.1
            </button>
          </div>
        </div>

        <div className="mb-preview-control-group">
          <span className="mb-preview-label">章节装饰线框</span>
          <div className="mb-preview-pills">
            {DECORATION_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                className={`mb-preview-pill${decoration === opt.value ? ' is-active' : ''}`}
                onClick={() => setDecoration(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>

        <div className="mb-preview-control-group">
          <span className="mb-preview-label">配图色彩模式</span>
          <div className="mb-preview-pills">
            <button
              type="button"
              className={`mb-preview-pill${previewBidMode === 'open' ? ' is-active' : ''}`}
              onClick={() => setPreviewBidMode('open')}
            >
              明标彩色
            </button>
            <button
              type="button"
              className={`mb-preview-pill${previewBidMode === 'blind' ? ' is-active' : ''}`}
              onClick={() => setPreviewBidMode('blind')}
            >
              暗标黑白
            </button>
          </div>
        </div>

        <div className="mb-preview-control-group">
          <span className="mb-preview-label">图文排布密度</span>
          <div className="mb-preview-pills">
            {([1, 2, 3, 4] as PreviewImageColumns[]).map((cols) => (
              <button
                key={cols}
                type="button"
                className={`mb-preview-pill${imageColumns === cols ? ' is-active' : ''}`}
                onClick={() => setImageColumns(cols)}
              >
                每行 {cols} 图
              </button>
            ))}
          </div>
        </div>
      </div>

      {/* 实时 A4 模拟版面缩略图 */}
      <div className={`mb-a4-mockup${isBlind ? ' is-blind' : ' is-open'}`} aria-label="标书排版实时效果预览">
        <div className="mb-a4-header">
          <span>{isBlind ? '技术标（暗标合规 · 隐藏投标人信息）' : (projectTitle || '工程技术标施工组织设计')}</span>
          <span>第 01 页</span>
        </div>

        <div className={`mb-a4-h1 is-${decoration}`}>
          {h1Title}
        </div>
        <div className="mb-a4-h2">{h2Title}</div>
        <div className="mb-a4-paragraph">
          <span className="mb-a4-line w-full" />
          <span className="mb-a4-line w-92" />
          <span className="mb-a4-line w-78" />
        </div>

        <div className="mb-a4-h3">{h3Title}</div>
        <div className="mb-a4-paragraph">
          <span className="mb-a4-line w-95" />
          <span className="mb-a4-line w-86" />
        </div>

        <div className={`mb-a4-figures cols-${imageColumns}`}>
          {Array.from({ length: imageColumns }).map((_, idx) => (
            <figure key={idx} className="mb-a4-figure-card">
              <div className="mb-a4-figure-canvas">
                <svg viewBox="0 0 80 44" aria-hidden="true">
                  <rect x="6" y="8" width="20" height="12" rx="2" className="fig-box-a" />
                  <rect x="31" y="8" width="20" height="12" rx="2" className="fig-box-b" />
                  <rect x="56" y="8" width="18" height="12" rx="2" className="fig-box-c" />
                  <line x1="26" y1="14" x2="31" y2="14" className="fig-line" />
                  <line x1="51" y1="14" x2="56" y2="14" className="fig-line" />
                  <rect x="14" y="27" width="52" height="9" rx="2" className="fig-bar" />
                </svg>
              </div>
              <figcaption>图 1-{idx + 1} {FIGURE_LABELS[idx]}</figcaption>
            </figure>
          ))}
        </div>

        <div className="mb-a4-table-mock">
          <div className="mb-a4-table-head">
            <span>控制项</span>
            <span>标准要求</span>
            <span>责任岗位</span>
          </div>
          <div className="mb-a4-table-row">
            <span />
            <span />
            <span />
          </div>
          <div className="mb-a4-table-row">
            <span />
            <span />
            <span />
          </div>
        </div>
      </div>

      <p className="mb-preview-footnote">
        {isBlind
          ? '暗标合规预览：页眉页脚隐藏单位信息，全书图示与表格自动切换为高对比度黑白 / 灰度样式。'
          : '明标精排预览：支持靛蓝主色调标题装饰、彩色流程图及每行 1–4 图自适应栅格。'}
      </p>
    </div>
  );
}

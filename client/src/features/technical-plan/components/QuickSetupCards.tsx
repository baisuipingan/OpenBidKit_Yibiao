import { useEffect, useMemo, useState } from 'react';
import { AppSwitch, useToast } from '../../../shared/ui';
import type { OutlineMode, OutlineWordControlOptions, PublicModelPreset } from '../../../shared/types';
import type { ExportTemplateRecord } from '../../../shared/types/exportFormat';
import type { BidFormatMode, ContentGenerationOptions } from '../types';
import {
  buildWordControlFromTargetPages,
  DEFAULT_SECTION_WORDS,
  estimatePagesFromWords,
  estimateSectionCount,
  estimateTargetWords,
  formatWanWords,
  WORDS_PER_STANDARD_PAGE,
} from '../services/milobidV2Helpers';
import { normalizeContentGenerationOptions } from '../contentGenerationOptions';

interface QuickSetupCardsProps {
  bidFormatMode: BidFormatMode;
  outlineMode: OutlineMode;
  targetPages: number;
  modelPresetId: string;
  modelPresets: PublicModelPreset[];
  outlineWordControlOptions: OutlineWordControlOptions;
  contentGenerationOptions?: ContentGenerationOptions;
  exportTemplateId: string;
  exportTemplates: ExportTemplateRecord[];
  configLocked: boolean;
  onSaveBidFormatMode: (mode: BidFormatMode, linkedPatch?: {
    exportTemplateId?: string;
    contentGenerationOptions?: ContentGenerationOptions;
  }) => Promise<void>;
  onSaveOutlineMode: (outlineMode: OutlineMode) => Promise<void>;
  onSaveTargetPages: (targetPages: number, wordOptions: OutlineWordControlOptions) => Promise<void>;
  onSaveModelPresetId: (presetId: string) => Promise<void>;
  onOpenAdvancedDrawer: () => void;
}

const PAGE_PRESETS = [
  { id: 'compact', label: '精简版', pages: 50, hint: '约 3.3 万字' },
  { id: 'standard', label: '标准版', pages: 120, hint: '约 7.8 万字' },
  { id: 'detailed', label: '详编版', pages: 260, hint: '约 16.9 万字' },
];

export default function QuickSetupCards({
  bidFormatMode,
  outlineMode,
  targetPages,
  modelPresetId,
  modelPresets,
  outlineWordControlOptions,
  contentGenerationOptions,
  exportTemplateId,
  exportTemplates,
  configLocked,
  onSaveBidFormatMode,
  onSaveOutlineMode,
  onSaveTargetPages,
  onSaveModelPresetId,
  onOpenAdvancedDrawer,
}: QuickSetupCardsProps) {
  const { showToast } = useToast();
  const [savingKey, setSavingKey] = useState<string | null>(null);
  const derivedPages = useMemo(() => {
    if (targetPages > 0) return targetPages;
    const est = estimatePagesFromWords(estimateTargetWords(outlineWordControlOptions, 0));
    return est > 0 ? est : 0;
  }, [outlineWordControlOptions, targetPages]);
  const [customPageInput, setCustomPageInput] = useState<string>(derivedPages > 0 ? String(derivedPages) : '');

  useEffect(() => {
    setCustomPageInput(derivedPages > 0 ? String(derivedPages) : '');
  }, [derivedPages]);

  const effectiveTargetWords = useMemo(
    () => estimateTargetWords(outlineWordControlOptions, targetPages),
    [outlineWordControlOptions, targetPages],
  );
  const estimatedSections = useMemo(
    () => estimateSectionCount(effectiveTargetWords, outlineWordControlOptions.sectionWords || DEFAULT_SECTION_WORDS),
    [effectiveTargetWords, outlineWordControlOptions.sectionWords],
  );
  const businessEnabled = outlineMode === 'response-file';

  const handleBidFormatChange = async (nextMode: BidFormatMode) => {
    if (configLocked || savingKey || nextMode === bidFormatMode) return;
    setSavingKey('format');
    try {
      const normalizedOpts = normalizeContentGenerationOptions(
        contentGenerationOptions,
        Boolean(contentGenerationOptions?.useAiImages),
      );
      const linkedPatch: {
        exportTemplateId?: string;
        contentGenerationOptions?: ContentGenerationOptions;
      } = {};

      if (nextMode === 'blind') {
        const blindTemplate = exportTemplates.find((tpl) => /暗标|盲审|黑白/.test(tpl.template_name));
        if (blindTemplate && blindTemplate.template_id !== exportTemplateId) {
          linkedPatch.exportTemplateId = blindTemplate.template_id;
        }
        linkedPatch.contentGenerationOptions = {
          ...normalizedOpts,
          layoutCheck: true,
          htmlImageTypes: normalizedOpts.htmlImageTypes.includes('黑白')
            ? normalizedOpts.htmlImageTypes
            : `${normalizedOpts.htmlImageTypes ? `${normalizedOpts.htmlImageTypes}、` : ''}暗标黑白合规图示`,
        };
      } else {
        const openTemplate = exportTemplates.find((tpl) => tpl.is_system && !/暗标|盲审/.test(tpl.template_name))
          || exportTemplates.find((tpl) => !/暗标|盲审/.test(tpl.template_name));
        if (openTemplate && /暗标|盲审/.test(exportTemplates.find((t) => t.template_id === exportTemplateId)?.template_name || '')) {
          linkedPatch.exportTemplateId = openTemplate.template_id;
        }
        linkedPatch.contentGenerationOptions = {
          ...normalizedOpts,
          htmlImageTypes: normalizedOpts.htmlImageTypes.replace(/、?暗标黑白合规图示/g, '').trim(),
        };
      }

      await onSaveBidFormatMode(nextMode, linkedPatch);
      showToast(
        nextMode === 'blind'
          ? '已切换暗标模式：联动黑白合规图示、版式核查，并在阶段 5 突出暗标合规检查'
          : '已切换明标模式：恢复彩色图文排版与多图布局',
        'success',
      );
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存标书格式失败', 'error');
    } finally {
      setSavingKey(null);
    }
  };

  const handleBusinessToggle = async (enabled: boolean) => {
    if (configLocked || savingKey) return;
    const nextMode: OutlineMode = enabled ? 'response-file' : 'standalone-technical';
    setSavingKey('scope');
    try {
      await onSaveOutlineMode(nextMode);
      showToast(
        enabled
          ? '已同步启用商务材料模块：将挂载整套商务模板与企业资信库附件'
          : '已切换为技术标独立成册：聚焦施工方案与技术评分大项',
        'success',
      );
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存编制范围失败', 'error');
    } finally {
      setSavingKey(null);
    }
  };

  const handleStandaloneBusiness = async () => {
    if (configLocked || savingKey || outlineMode === 'standalone-business') return;
    setSavingKey('scope');
    try {
      await onSaveOutlineMode('standalone-business');
      showToast('已切换为仅商务标独立成册', 'success');
    } catch (error) {
      showToast(error instanceof Error ? error.message : '切换仅商务标失败', 'error');
    } finally {
      setSavingKey(null);
    }
  };

  const applyTargetPages = async (pages: number) => {
    if (configLocked || savingKey) return;
    const safePages = Math.max(0, Math.min(2000, Math.round(pages)));
    setSavingKey('pages');
    try {
      const nextWordOptions = buildWordControlFromTargetPages(
        safePages,
        outlineWordControlOptions.sectionWords || DEFAULT_SECTION_WORDS,
      );
      await onSaveTargetPages(safePages, nextWordOptions);
      setCustomPageInput(safePages > 0 ? String(safePages) : '');
      showToast(
        safePages > 0
          ? `已设定目标篇幅约 ${safePages} 页（自动换算 ${formatWanWords(nextWordOptions.minimumWords)}~${formatWanWords(nextWordOptions.maximumWords)} 万字）`
          : '已切换为自动篇幅（由 AI 按评分点自动分配）',
        'success',
      );
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存目标篇幅失败', 'error');
    } finally {
      setSavingKey(null);
    }
  };

  const handleCustomPagesCommit = () => {
    const trimmed = customPageInput.trim();
    if (!trimmed) {
      if (targetPages !== 0) void applyTargetPages(0);
      return;
    }
    const parsed = Number(trimmed);
    if (!Number.isFinite(parsed) || parsed < 10 || parsed > 2000) {
      showToast('请输入 10 至 2000 之间的目标页数', 'info');
      setCustomPageInput(derivedPages > 0 ? String(derivedPages) : '');
      return;
    }
    if (Math.round(parsed) !== derivedPages) {
      void applyTargetPages(parsed);
    }
  };

  const selectedPreset = useMemo(
    () => modelPresets.find((p) => p.id === modelPresetId) || null,
    [modelPresets, modelPresetId],
  );
  const effectivePresetId = selectedPreset ? selectedPreset.id : '';

  const handleModelPresetChange = async (presetId: string) => {
    if (savingKey || presetId === effectivePresetId) return;
    setSavingKey('model-preset');
    try {
      await onSaveModelPresetId(presetId);
      const target = modelPresets.find((p) => p.id === presetId);
      showToast(
        target
          ? `已切换生成模型为「${target.label}」`
          : '已切换为「工作区默认模型」',
        'success',
      );
    } catch (error) {
      showToast(error instanceof Error ? error.message : '保存模型预设失败', 'error');
    } finally {
      setSavingKey(null);
    }
  };

  return (
    <section className="mb-quick-setup-section" aria-label="高频编制配置">
      <div className="mb-quick-setup-head">
        <div>
          <h3>核心编制参数</h3>
          <p>确定 4 项关键方向即可开始解析，配图、知识库与模板细项可随时在右上角调整。</p>
        </div>
        <button
          type="button"
          className="secondary-action mb-advanced-trigger"
          onClick={onOpenAdvancedDrawer}
        >
          <span>高级编制偏好</span>
          <span className="mb-pill is-neutral">7 项</span>
        </button>
      </div>

      {configLocked && (
        <div className="mb-inline-notice" role="status">
          正文生成已启动，核心编制参数当前处于锁定状态；如需修改请在阶段 4 重置正文。
        </div>
      )}

      <div className="mb-quick-cards-grid">
        {/* 卡片 A · 标书格式 */}
        <article className="mb-quick-card">
          <div className="mb-quick-card-head">
            <strong>1. 标书格式</strong>
            <span className={`mb-pill ${bidFormatMode === 'blind' ? 'is-dark' : 'is-indigo'}`}>
              {bidFormatMode === 'blind' ? '暗标合规' : '明标彩图'}
            </span>
          </div>
          <div className="mb-segment-cards" role="radiogroup" aria-label="标书格式选择">
            <button
              type="button"
              role="radio"
              aria-checked={bidFormatMode === 'open'}
              className={`mb-choice-tile${bidFormatMode === 'open' ? ' is-selected' : ''}`}
              disabled={configLocked || savingKey !== null}
              onClick={() => void handleBidFormatChange('open')}
            >
              <strong>明标 · 彩色图文</strong>
              <span>彩色版式与多图混排</span>
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={bidFormatMode === 'blind'}
              className={`mb-choice-tile${bidFormatMode === 'blind' ? ' is-selected' : ''}`}
              disabled={configLocked || savingKey !== null}
              onClick={() => void handleBidFormatChange('blind')}
            >
              <strong>暗标 · 黑白合规</strong>
              <span>自动匹配暗标版式与合规检查</span>
            </button>
          </div>
        </article>

        {/* 卡片 B · 编制范围 */}
        <article className="mb-quick-card">
          <div className="mb-quick-card-head">
            <strong>2. 编制范围</strong>
            <span className="mb-pill is-indigo">
              {outlineMode === 'response-file'
                ? '技术 + 商务全册'
                : outlineMode === 'standalone-business'
                  ? '仅商务标'
                  : '技术标独立成册'}
            </span>
          </div>
          <div className="mb-scope-toggle-box">
            <div className="mb-scope-toggle-copy">
              <strong>同步生成商务标模块</strong>
              <span>
                {businessEnabled
                  ? '已开启：自动挂载商务模板与企业资信库'
                  : '默认聚焦技术标独立成册，紧扣技术评分项'}
              </span>
            </div>
            <AppSwitch
              checked={businessEnabled}
              disabled={configLocked || savingKey !== null}
              onCheckedChange={(checked) => void handleBusinessToggle(checked)}
              aria-label="同步生成商务标模块"
            />
          </div>
          <div className="mb-quick-card-foot is-split">
            <span>{outlineMode !== 'standalone-technical' && '仅 DOCX、DOC、WPS 招标文件支持自动提取商务模板'}</span>
            <button
              type="button"
              className={`mb-link-chip${outlineMode === 'standalone-business' ? ' is-active' : ''}`}
              disabled={configLocked || savingKey !== null}
              onClick={() => void (outlineMode === 'standalone-business' ? handleBusinessToggle(false) : handleStandaloneBusiness())}
            >
              {outlineMode === 'standalone-business' ? '切回技术标' : '仅编商务标'}
            </button>
          </div>
        </article>

        {/* 卡片 C · 目标篇幅 */}
        <article className="mb-quick-card">
          <div className="mb-quick-card-head">
            <strong>3. 目标篇幅</strong>
            <span className="mb-pill is-indigo">
              {derivedPages > 0 ? `约 ${derivedPages} 页` : '自动篇幅'}
            </span>
          </div>
          <div className="mb-page-preset-row">
            {PAGE_PRESETS.map((preset) => {
              const active = derivedPages === preset.pages;
              return (
                <button
                  key={preset.id}
                  type="button"
                  className={`mb-preset-pill${active ? ' is-active' : ''}`}
                  disabled={configLocked || savingKey !== null}
                  onClick={() => void applyTargetPages(preset.pages)}
                >
                  <strong>{preset.label}</strong>
                  <small>{preset.pages} 页</small>
                </button>
              );
            })}
            <label className="mb-custom-page-input">
              <span>自定义</span>
              <input
                type="number"
                min={10}
                max={2000}
                placeholder="页数"
                value={customPageInput}
                disabled={configLocked || savingKey !== null}
                onChange={(e) => setCustomPageInput(e.target.value)}
                onBlur={handleCustomPagesCommit}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.currentTarget.blur();
                  }
                }}
              />
              <em>页</em>
            </label>
          </div>
          <p className="mb-quick-card-foot" title={`按标准图文页约 ${WORDS_PER_STANDARD_PAGE} 字/页自动换算上下限`}>
            {effectiveTargetWords > 0
              ? `预计约 ${formatWanWords(effectiveTargetWords)} 万字 · 约 ${estimatedSections} 个小节`
              : '自动按评分权重分配章节篇幅'}
          </p>
        </article>

        {/* 卡片 D · 生成模型 */}
        <article className="mb-quick-card">
          <div className="mb-quick-card-head">
            <strong>4. 生成模型</strong>
            <span className={`mb-pill ${selectedPreset ? 'is-indigo' : 'is-neutral'}`}>
              {selectedPreset ? selectedPreset.label : '工作区默认'}
            </span>
          </div>
          <div className="mb-preset-tile-grid" role="radiogroup" aria-label="生成模型选择">
            <button
              type="button"
              role="radio"
              aria-checked={effectivePresetId === ''}
              className={`mb-choice-tile${effectivePresetId === '' ? ' is-selected' : ''}`}
              disabled={savingKey !== null}
              onClick={() => void handleModelPresetChange('')}
            >
              <strong>工作区默认模型</strong>
              <span>跟随系统推荐默认配置</span>
            </button>
            {modelPresets.map((preset) => {
              const selected = effectivePresetId === preset.id;
              const metaText = preset.description?.trim()
                || (preset.effectiveModel ? preset.effectiveModel : preset.profileId);
              return (
                <button
                  key={preset.id}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  className={`mb-choice-tile${selected ? ' is-selected' : ''}`}
                  disabled={savingKey !== null || !preset.available}
                  title={!preset.available ? '该预设尚未配置 API Key，请联系管理员' : metaText}
                  onClick={() => void handleModelPresetChange(preset.id)}
                >
                  <strong>{preset.label}{!preset.available ? '（未就绪）' : ''}</strong>
                  <span>{metaText}</span>
                </button>
              );
            })}
          </div>
        </article>
      </div>
    </section>
  );
}

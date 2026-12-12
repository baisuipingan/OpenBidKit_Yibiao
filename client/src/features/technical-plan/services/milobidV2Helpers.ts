import type { OutlineWordControlOptions, TechnicalPlanOutlineItem as OutlineItem } from '../../../shared/types';
import type { ScoringPointItem, TenderDocRole } from '../types';

export const WORDS_PER_STANDARD_PAGE = 650;
export const DEFAULT_SECTION_WORDS = 3000;

export type TenderDocumentCategory = '招标文件' | '工程量清单' | '施工图纸' | '补充资料';

export const tenderDocRoleOptions: Array<{ value: TenderDocRole; label: TenderDocumentCategory }> = [
  { value: 'tender', label: '招标文件' },
  { value: 'boq', label: '工程量清单' },
  { value: 'drawing', label: '施工图纸' },
  { value: 'addendum', label: '补充资料' },
];

export function resolveTenderDocumentCategory(file: { fileName: string; docRole?: TenderDocRole }): TenderDocumentCategory {
  const matched = tenderDocRoleOptions.find((item) => item.value === file.docRole);
  return matched ? matched.label : detectDocumentCategory(file.fileName);
}

export function resolveTenderDocRole(file: { fileName: string; docRole?: TenderDocRole }): TenderDocRole {
  if (file.docRole && tenderDocRoleOptions.some((item) => item.value === file.docRole)) {
    return file.docRole;
  }
  const cat = detectDocumentCategory(file.fileName);
  return tenderDocRoleOptions.find((item) => item.label === cat)?.value || 'tender';
}

export function detectDocumentCategory(fileName: string): TenderDocumentCategory {
  const lower = fileName.toLowerCase();
  if (/\.(png|jpg|jpeg|webp|bmp|dwg|dxf|cad)$/.test(lower) || /图纸|总平|平面|大样|施工图|结构图|建筑图/.test(fileName)) {
    return '施工图纸';
  }
  if (/\.(xlsx|xls|csv)$/.test(lower) || /清单|工程量|boq|报价表|预算/.test(lower)) {
    return '工程量清单';
  }
  if (/补遗|答疑|澄清|补充|变更|更正|附件/.test(fileName)) {
    return '补充资料';
  }
  return '招标文件';
}

export function estimatePagesFromWords(words: number): number {
  const safe = Math.max(0, Math.round(Number(words) || 0));
  if (safe <= 0) return 0;
  return Math.max(1, Math.round(safe / WORDS_PER_STANDARD_PAGE));
}

export function estimateTargetWords(options?: OutlineWordControlOptions, targetPages?: number): number {
  if (targetPages && targetPages > 0) {
    return targetPages * WORDS_PER_STANDARD_PAGE;
  }
  const min = options?.minimumWords || 0;
  const max = options?.maximumWords || 0;
  if (min > 0 && max > 0) return Math.round((min + max) / 2);
  return min || max || 0;
}

export function buildWordControlFromTargetPages(
  targetPages: number,
  currentSectionWords = DEFAULT_SECTION_WORDS,
): OutlineWordControlOptions {
  const safePages = Math.max(0, Math.round(targetPages));
  if (safePages <= 0) {
    return {
      minimumWords: 0,
      maximumWords: 0,
      sectionWords: currentSectionWords || 0,
    };
  }
  const targetWords = safePages * WORDS_PER_STANDARD_PAGE;
  const sectionWords = currentSectionWords > 0 ? currentSectionWords : DEFAULT_SECTION_WORDS;
  const minimumWords = Math.max(sectionWords, Math.round((targetWords * 0.9) / 1000) * 1000);
  const maximumWords = Math.max(minimumWords + sectionWords, Math.round((targetWords * 1.1) / 1000) * 1000);
  return {
    minimumWords,
    maximumWords,
    sectionWords,
  };
}

export function estimateSectionCount(targetWords: number, sectionWords = DEFAULT_SECTION_WORDS): number {
  if (targetWords <= 0) return 0;
  const perSection = sectionWords > 0 ? sectionWords : DEFAULT_SECTION_WORDS;
  return Math.max(1, Math.round(targetWords / perSection));
}

export function formatWanWords(words: number): string {
  if (words <= 0) return '0';
  const wan = words / 10000;
  return wan >= 10 ? wan.toFixed(1).replace(/\.0$/, '') : wan.toFixed(2).replace(/\.?0+$/, '');
}

function tokenizeChineseAndWords(text: string): string[] {
  const cleaned = text.replace(/[^\u4e00-\u9fa5a-zA-Z0-9]+/g, ' ').trim();
  const tokens: string[] = [];
  for (const seg of cleaned.split(/\s+/)) {
    if (!seg) continue;
    if (/^[a-zA-Z0-9]+$/.test(seg)) {
      if (seg.length >= 2) tokens.push(seg.toLowerCase());
    } else if (seg.length <= 4) {
      tokens.push(seg);
    } else {
      for (let i = 0; i <= seg.length - 2; i += 2) {
        tokens.push(seg.slice(i, i + 2));
      }
    }
  }
  return Array.from(new Set(tokens)).filter((t) => !['施工', '工程', '方案', '措施', '管理', '技术', '计划', '要求'].includes(t) || cleaned.length <= 6);
}

export interface ScoringCoverageMatch {
  point: ScoringPointItem;
  covered: boolean;
  manualLinked: boolean;
  primaryRootId: string | null;
  matchedNodes: Array<{ id: string; number: string; title: string; rootId: string }>;
}

/**
 * 计算每个评分点在当前大纲树中的覆盖情况与关联章节（支持手动绑定优先，并计算唯一主归属章避免分值重复叠加）。
 */
export function computeScoringCoverage(
  points: ScoringPointItem[],
  outline: OutlineItem[] | undefined | null,
): ScoringCoverageMatch[] {
  const flatNodes: Array<{ id: string; number: string; title: string; rootId: string; haystack: string }> = [];
  const walk = (items: OutlineItem[], rootId?: string) => {
    for (const item of items) {
      const currentRootId = rootId || item.id;
      flatNodes.push({
        id: item.id,
        number: item.number || '',
        title: item.title,
        rootId: currentRootId,
        haystack: `${item.title} ${item.description || ''}`.toLowerCase(),
      });
      if (item.children?.length) walk(item.children, currentRootId);
    }
  };
  if (outline?.length) walk(outline);

  const nodeById = new Map(flatNodes.map((n) => [n.id, n]));

  return points.map((point) => {
    const manualNodes = (point.linkedNodeIds || [])
      .map((id) => nodeById.get(id))
      .filter((n): n is NonNullable<typeof n> => Boolean(n));

    const titleLower = point.title.toLowerCase();
    const keywords = tokenizeChineseAndWords(point.title);
    const autoScored = flatNodes
      .map((node) => {
        if (node.haystack.includes(titleLower)) return { node, score: 100 };
        if (keywords.length === 0) return { node, score: 0 };
        const hits = keywords.filter((kw) => node.haystack.includes(kw));
        if (hits.length >= Math.min(2, keywords.length)) {
          return { node, score: hits.length * 10 + (node.title.toLowerCase().includes(keywords[0]) ? 5 : 0) };
        }
        return { node, score: 0 };
      })
      .filter((entry) => entry.score > 0)
      .sort((a, b) => b.score - a.score)
      .map((entry) => entry.node);

    const seen = new Set<string>();
    const combined: Array<{ id: string; number: string; title: string; rootId: string }> = [];
    for (const n of [...manualNodes, ...autoScored]) {
      if (seen.has(n.id)) continue;
      seen.add(n.id);
      combined.push({ id: n.id, number: n.number, title: n.title, rootId: n.rootId });
      if (combined.length >= 3) break;
    }

    return {
      point,
      covered: combined.length > 0,
      manualLinked: manualNodes.length > 0,
      primaryRootId: combined[0]?.rootId || null,
      matchedNodes: combined,
    };
  });
}

/**
 * 计算单章（含所有子叶子）预计字数与页数。
 */
export function countChapterLeafStats(item: OutlineItem, sectionWords = DEFAULT_SECTION_WORDS) {
  let aiLeaves = 0;
  let totalLeaves = 0;
  const walk = (node: OutlineItem) => {
    if (!node.children?.length) {
      totalLeaves += 1;
      if (node.content_mode === 'ai-generate' || !node.content_mode) {
        aiLeaves += 1;
      }
      return;
    }
    node.children.forEach(walk);
  };
  walk(item);
  const effectivePerSection = sectionWords > 0 ? sectionWords : DEFAULT_SECTION_WORDS;
  const estimatedWords = aiLeaves * effectivePerSection;
  const estimatedPages = estimatePagesFromWords(estimatedWords);
  return { aiLeaves, totalLeaves, estimatedWords, estimatedPages };
}

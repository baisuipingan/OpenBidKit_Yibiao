import type { TechnicalPlanOutlineItem } from '../../../shared/types';
import type { ContentGenerationSectionStatus, ContentGenerationSections } from '../types';

export function getLeafContentStatus(
  item: TechnicalPlanOutlineItem,
  sections: ContentGenerationSections,
): ContentGenerationSectionStatus {
  if (item.content_mode === 'directory-generate') return 'success';
  if (item.content_mode !== 'ai-generate') return 'pending';
  const section = sections[item.id];
  if (section?.status === 'success' || section?.status === 'error') return section.status;
  if (section?.content?.trim() || item.content?.trim()) return 'success';
  return section?.status || 'idle';
}

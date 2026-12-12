import type { BidAnalysisTasks, ProjectFoundation } from '../types';
import { formatJsonValue, jsonFieldLabels, tryParseJsonObject } from './bidAnalysisResultFormat';

export const MAX_PROJECT_FACTS_LENGTH = 30000;

const factSections = [
  { id: 'projectInfo', title: '项目信息', fields: ['project_name', 'project_number', 'project_type', 'project_address', 'project_budget'] },
  { id: 'projectOverview', title: '项目概况' },
  {
    id: 'deliveryAndServiceRequirements',
    title: '工期与交付要求',
    fields: ['implementation_period', 'delivery_scope', 'delivery_location', 'acceptance_requirements', 'warranty_period',
      'after_sales_service', 'response_time', 'training_requirements', 'documentation_requirements'],
  },
] as const;
const missingFact = /^(?:没有提及|未提及|未提取到|未提供|未明确|待核实|不详)[。.]?$/;

export function buildProjectFoundationDraft(tasks: BidAnalysisTasks): string {
  const sections: string[] = [];
  for (const section of factSections) {
    const task = tasks[section.id];
    if (task?.status !== 'success') continue;
    let text = task.content.trim();
    if ('fields' in section) {
      const result = tryParseJsonObject(text);
      if (!result) continue;
      text = section.fields.flatMap(key => {
        const value = formatJsonValue(result[key]).trim();
        return value && !missingFact.test(value) ? [`- ${jsonFieldLabels[key]}：${value}`] : [];
      }).join('\n');
    }
    if (text && !missingFact.test(text)) sections.push(`## ${section.title}\n${text}`);
  }
  const draft = sections.join('\n\n');
  if (draft.length <= MAX_PROJECT_FACTS_LENGTH) return draft;
  const notice = '\n\n（其余内容请查看评分步骤中的 AI 解析结果。）';
  const preview = draft.slice(0, MAX_PROJECT_FACTS_LENGTH - notice.length);
  const lineEnd = preview.lastIndexOf('\n');
  return preview.slice(0, lineEnd > 0 ? lineEnd : preview.length).trimEnd() + notice;
}

export function isProjectFoundationReady(foundation?: ProjectFoundation) {
  return Boolean(foundation?.hasMaterials && foundation.scopeReady && foundation.analysisConfirmed
    && foundation.facts && foundation.confirmedRevision === foundation.revision);
}

import type { AppMenuItem, SectionId } from '../shared/types/navigation';
import { webUnavailableNotice } from '../shared/ui/useNoticeToast';

export const PROJECTS_LABEL = '工程项目';

export const appMenuItems: AppMenuItem[] = [
  {
    id: 'dashboard',
    label: PROJECTS_LABEL,
    description: '新建和管理工程，准备项目底料',
  },
  {
    id: 'bid-generation',
    label: '标书编制',
    description: '综合评分技术标全流程编制',
    children: [
      {
        id: 'technical-plan',
        label: '投标文件',
        description: '根据招标文件生成技术方案、商务标等投标内容，或导入已有方案继续优化扩写',
        icon: 'document',
      },
      {
        id: 'feasibility-report',
        label: '可行性研究报告',
        description: '根据项目资料编制可行性研究报告',
        icon: 'document',
        badge: 'Beta',
      },
    ],
  },
  {
    id: 'template-settings',
    label: '排版模板中心',
    description: '标书导出模板与明暗标排版配置',
  },
  {
    id: 'knowledge-base',
    label: '资料与知识库',
    description: '企业资信、文档素材与案例资产',
    children: [
      {
        id: 'document-knowledge-base',
        label: '文档知识库',
        description: '管理文档资料、案例素材和可复用知识条目',
        icon: 'document',
      },
      {
        id: 'credential-library',
        label: '企业资信库',
        description: '管理企业资质、人员、业绩和财务资料',
        icon: 'shield',
      },
      {
        id: 'image-knowledge-base',
        label: '图片知识库',
        description: '管理图片素材、图示和视觉参考资料',
        icon: 'file',
        notice: webUnavailableNotice,
      },
    ],
  },
  {
    id: 'bid-check',
    label: '质检与评标',
    description: '模拟评标、查重、废标项与暗标合规',
    children: [
      {
        id: 'ai-evaluation',
        label: 'AI 模拟评标',
        description: '按招标评分办法模拟打分，支持多方案横向对比择优',
        icon: 'tool',
        badge: '新',
      },
      {
        id: 'duplicate-check',
        label: '标书查重',
        description: '相似度与重复表达检测',
        icon: 'compare',
      },
      {
        id: 'rejection-check',
        label: '废标项检查',
        description: '硬性条款与响应完整性',
        icon: 'shield',
      },
      {
        id: 'blind-check',
        label: '暗标合规检查',
        description: '匿名性与排版格式合规检查',
        icon: 'shield',
      },
    ],
  },
];

const developerMenuItems: AppMenuItem[] = [
  {
    id: 'developer-test',
    label: '测试页',
    description: '开发者验证与问题复现',
    children: [
      {
        id: 'developer-json-test',
        label: 'Json请求测试',
        description: '通过通用 AI 请求验证模型 JSON 响应和修复流程。',
        icon: 'code',
      },
      {
        id: 'developer-multimodal-test',
        label: '多模态测试',
        description: '上传图片并使用自定义提示词验证文本模型的图片理解能力。',
        icon: 'code',
      },
      {
        id: 'developer-prompt-lab',
        label: 'Prompt调试台',
        description: '集中观察 Prompt 版本、变量注入和输出约束，便于后续调参。',
        icon: 'prompt',
      },
      {
        id: 'developer-parser-sandbox',
        label: '文件解析沙盘',
        description: '模拟本地解析、MinerU 解析和图片资产入库的调试入口。',
        icon: 'file',
      },
      {
        id: 'developer-export-preview',
        label: '导出链路预演',
        description: '预览 Word、Markdown、图片转换的导出检查路径。',
        icon: 'export',
      },
      {
        id: 'developer-expansion-replace-test',
        label: '扩写替换测试',
        description: '使用真实扩写 patch 应用逻辑，复现 replace 锚点未命中后的追加问题。',
        icon: 'tool',
      },
      {
        id: 'developer-layout-budget-test',
        label: '版面预算正文测试',
        description: '按导出模板算版面容量，先排骨架再按字数配额生成正文，验证分页不留大段空白。',
        icon: 'tool',
      },
      {
        id: 'developer-agent-test',
        label: 'Agent 验证台',
        description: '运行工具化 Agent 诊断会话，查看实时过程和结果。',
        icon: 'code',
      },
    ],
  },
];

export function getAppMenuItems(developerMode: boolean): AppMenuItem[] {
  return developerMode ? [...appMenuItems, ...developerMenuItems] : appMenuItems;
}

export function getAppMenuItemById(sectionId: SectionId, developerMode: boolean) {
  return getAppMenuItems(developerMode).find((item) => item.id === sectionId);
}

export function getParentMenuItemBySection(sectionId: SectionId, developerMode: boolean) {
  return getAppMenuItems(developerMode).find(
    (item) => item.id === sectionId || item.children?.some((child) => child.id === sectionId),
  );
}

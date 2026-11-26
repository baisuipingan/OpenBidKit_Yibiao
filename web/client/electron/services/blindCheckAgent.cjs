// 暗标 AI 复核：程序初筛之后，由一个持久 Agent 对照招标文件补漏、判定候选问题、逐条对照招标条款；
// 自动修复时续接同一个会话，处理程序修不了的问题。提示词、材料文件和业务工具都在这里，数据协议见 blindCheckReview.cjs。
const fs = require('node:fs');
const path = require('node:path');
const AdmZip = require('adm-zip');
const { reviewPrompt, groupsForAgent, presetForAgent, presetReferenceText } = require('./blindCheckReviewWorkflow.cjs');
const { NATIVE_AGENT_TOOLS } = require('./agent/agentToolEnvironment.cjs');
const {
  DISPOSITION_OUTPUT_FILE,
  DISPOSITION_SCHEMA,
  REVIEW_OUTPUT_FILE,
  REVIEW_SCHEMA,
  buildOpenItems,
  imageIdsOf,
  newProblemGroups,
  parseDumpParagraphs,
  validateDispositionOutput,
  validateReviewOutput,
} = require('./blindCheckReview.cjs');

const BLIND_CHECK_AGENT_TASK_KEY = 'blind-check-review';
const TENDER_FILE = '招标文件.md';
const PRESET_FILE = '格式要求.json';
const CHECK_RESULT_FILE = '程序检查结果.json';
const DUMP_FILE = '标书正文.txt';
const OPEN_ITEMS_FILE = '待处理问题.json';
const FIXED_DUMP_FILE = '修复后标书正文.txt';
const FIXED_CHECK_FILE = '修复后检查结果.json';
const RECHECK_FILE = '复查结果.json';
const IMAGE_DIR = '图片';
const AGENT_TIMEOUT_MS = 30 * 60 * 1000;
// 非候选组只给前若干条定位，够 Agent 了解问题即可；候选组给全部条目逐条判定。
const MAX_EDITS_PER_CALL = 30;
const VIEWABLE_IMAGES = new Set(['.png', '.jpg', '.jpeg']);

const IMAGE_TOOL = 'inspect-image';
const EDIT_TOOL = 'apply-edits';
const RECHECK_TOOL = 'recheck';

/**
 * Agent 活动转成任务日志。公共层的"正在自动修复"指提交结果没通过校验、退回 Agent 改自己的结果文件，
 * 这里写明改的是复核结果或处理结果，避免和第四步的自动修复混淆；不显示的活动返回空。
 */
function agentActivityText(event, output) {
  if (event.visible === false || !event.message) return '';
  if (event.source !== 'pi.retry') return event.message;
  const reason = String(event.message).split('：').slice(1).join('：');
  return `AI 正在按程序校验意见修改${output}${reason ? `：${reason}` : ''}`;
}

function toolResult(value) {
  const text = typeof value === 'string' ? value : JSON.stringify(value, null, 1);
  return { content: [{ type: 'text', text }], details: value };
}

/** Word / WPS 保存时写进文档属性的页数；没有时返回 null。 */
function readDocumentPageCount(docxPath) {
  try {
    const xml = new AdmZip(docxPath).getEntry('docProps/app.xml')?.getData().toString('utf8') || '';
    // 修复副本的 app.xml 由 OpenXML SDK 写回时元素带 ap: 前缀，匹配时允许前缀。
    const pages = Number(xml.match(/<(?:[\w.-]+:)?Pages>(\d+)<\/(?:[\w.-]+:)?Pages>/)?.[1]);
    return Number.isFinite(pages) && pages > 0 ? pages : null;
  } catch {
    return null;
  }
}

/** 程序检查结果交给 Agent 的形式：组编号、是否候选、修改方法和带段落编号的定位。 */
function fixPrompt() {
  return `程序已按用户勾选的修复项完成自动修复，修复副本就是现在要修改的文档。请接着处理剩下的问题：能用文字级修改解决的直接修改，不能修改的写明原因和人工处理方法。

本阶段的材料（当前工作目录）：
- ${OPEN_ITEMS_FILE}：需要你处理的问题，id 与检查阶段一致（g 为程序问题，a 为你补充的问题）。程序问题的 locations 是修复副本里的位置；候选问题附带你在检查阶段的判定（verdicts），判为 not_problem 的不用处理。
- ${FIXED_DUMP_FILE}：修复副本的逐段文本。段落编号与检查阶段可能不同（程序拆段、删空段后会变化），请按原文检索定位；行内〔〕里是标注，不是原文。locations 里 unverified 为 true 的是检查时核对不上的摘录，修改前先检索确认原文。
- ${FIXED_CHECK_FILE}：程序对修复副本的复查结果。

可用工具：
- ${EDIT_TOOL}：提交一批文字级修改（每批最多 ${MAX_EDITS_PER_CALL} 条），由程序在修复副本上执行，每条都写明对应的问题编号 issue。只支持三种修改：
  - replace：替换段落里的一处文字。find 必须逐字取自 ${FIXED_DUMP_FILE} 该段，并在段内只出现一次；replace 是替换后的文字，可为空（表示删去这几个字）。
  - delete_paragraph：删除整段，find 填该段完整原文。带分节符或分页符的段落、标题、目录、单元格里唯一的段落不能删。
  - clear_image_alt：清除图片的替代文字和标题，target 为图片编号。
  同一批修改都按提交时的段落编号定位。修改后程序会校验文档结构，并更新 ${FIXED_DUMP_FILE}；删段后编号会变，后续修改以更新后的文件为准。
- ${RECHECK_TOOL}：用同一份格式预设重新检查修复副本，写出 ${RECHECK_FILE}，并列出修改后新出现的问题。
- ${IMAGE_TOOL}：需要看图片画面时使用。

修改原则：
- 只改有问题的字词：删除或替换可识别身份的名称和以往工程名称，把写错的工程名称改为本次招标的工程名称或"本工程"，删除不应出现的整段文字，清除带身份信息的图片替代文字。
- 不改格式（格式由程序修复），不重写整段内容，不新增段落，不拆分文档。
- 以下情况不修改，留给人工：按评审模块拆分文件或重编页码，整段或整章内容与招标项目不符需要重写，图片画面里的文字或徽标，需要投标人确认的事实（人员、工期、数量等）。
- 修改后调用 ${RECHECK_TOOL}，确认没有新出现的问题；有就修正。

最后把每个待处理问题的处理结论写入 ${DISPOSITION_OUTPUT_FILE}，并调用 json-validation 校验，只传 {"file_path":"${DISPOSITION_OUTPUT_FILE}"}：
{
  "summary": "一两句话总结本次处理",
  "items": [{ "id": "a1", "action": "fixed|manual", "reason": "manual 时写为什么不能自动修改", "suggestion": "manual 时写人工具体怎么改（位置和做法）" }],
  "clauses": [{ "id": "c1", "status": "pass|fail|unknown", "explanation": "修复后的判断" }]
}
- items 必须包含 ${OPEN_ITEMS_FILE} 里的每个编号，每个只写一次。fixed 表示已通过 ${EDIT_TOOL} 改好，reason 和 suggestion 可留空。
- clauses 只写修复后状态有变化的条款，没有变化可以是空数组。
- 程序会用复查结果核对处理情况，没有真正改掉的问题会显示为待人工处理。
- 不调用 ask-user。全部完成后，用不超过 100 字说明本次处理结果。`;
}

/** 看图工具：把图片交给已开启多模态的文本模型描述画面；没开多模态或是矢量图时直接说明，由 Agent 判为需人工查看。 */
function createImageTool({ Type, workspaceDir, aiService, getDocxPath, getImages, signal }) {
  return {
    name: IMAGE_TOOL,
    label: '查看图片',
    description: '查看标书里一张图片的画面：抄录图中文字，说明是否彩色、有无徽标、印章、人名、单位名称、工程名称、网址电话等。参数 image 为图片编号（img3），question 可选，写需要重点确认的内容。',
    executionMode: 'sequential',
    parameters: Type.Object({
      image: Type.String({ minLength: 1, description: '图片编号，如 img3' }),
      question: Type.Optional(Type.String({ description: '需要重点确认的内容' })),
    }, { additionalProperties: false }),
    async execute(_toolCallId, params, toolSignal) {
      const image = getImages().find((item) => item.id === params.image);
      if (!image) throw new Error(`找不到图片 ${params.image}，请按图片清单里的编号查看`);
      if (!image.part) throw new Error(`${image.id} 是文本框或图形，不是图片文件，其中的文字已在标书正文里`);
      if (!aiService.getConfig().multimodal_enabled) {
        throw new Error('当前文本模型没有开启多模态，无法查看图片画面。与图片画面有关的条款判为 unknown，并说明需要人工查看图片');
      }
      const ext = path.extname(image.part).toLowerCase();
      if (!VIEWABLE_IMAGES.has(ext)) throw new Error(`${image.id} 是 ${ext.slice(1).toUpperCase()} 格式，无法查看画面，请判为需要人工查看`);
      const data = new AdmZip(getDocxPath()).getEntry(image.part)?.getData();
      if (!data) throw new Error(`${image.id} 的图片文件读取失败`);
      const filePath = path.join(workspaceDir, IMAGE_DIR, `${image.id}${ext}`);
      fs.mkdirSync(path.dirname(filePath), { recursive: true });
      fs.writeFileSync(filePath, data);
      const question = String(params.question || '').trim();
      const answer = await aiService.chat({
        messages: [
          { role: 'system', content: '你是投标文件暗标审查助手，只如实描述图片里能看到的内容，不推测。' },
          {
            role: 'user',
            content: [
              { type: 'text', text: `请完整抄录图片中的全部文字（标题、图例、表头、单元格等），并说明图片是否有彩色、是否有徽标、印章、人名、单位名称、工程名称、网址、电话等可识别身份的信息。${question ? `另外请重点确认：${question}` : ''}` },
              { type: 'local_image', path: filePath },
            ],
          },
        ],
        logTitle: '暗标图片复核',
        signal: toolSignal || signal,
      });
      return toolResult(`${image.id}（${image.part}）：\n${String(answer || '').trim()}`);
    },
  };
}

/**
 * 暗标 AI 复核（检查阶段）：新建持久会话，写入招标文件、预设、程序检查结果和标书结构，
 * 由 Agent 输出复核结果；提交时核对引用的原文，不通过退回原会话修复。
 */
async function runBlindCheckReviewAgent({ agentService, aiService, openXmlHelperService, input, groups, tender, taskId, signal, onActivity }) {
  const dump = await openXmlHelperService.runBlindCheckDump({
    source: input.source,
    profile: input.profile,
    sensitive_words: input.sensitiveWords,
    image_facts: [],
  }, { signal });
  const paragraphs = parseDumpParagraphs(dump.text);
  const candidateCount = groups.filter((group) => group.candidate).length;
  const files = [
    { path: PRESET_FILE, content: JSON.stringify(presetForAgent(input), null, 1) },
    { path: CHECK_RESULT_FILE, content: JSON.stringify(groupsForAgent(groups), null, 1) },
    { path: DUMP_FILE, content: dump.text },
    ...(tender ? [{ path: TENDER_FILE, content: tender.content }] : []),
  ];
  const result = await agentService.runTask({
    task_id: taskId,
    title: '暗标 AI 复核',
    prompt: reviewPrompt({ tender, pageCount: readDocumentPageCount(input.sourcePath), candidateCount }),
    files,
    output_file: REVIEW_OUTPUT_FILE,
    prepare_output_files: [REVIEW_OUTPUT_FILE],
    signal,
    persistent_task: { task_key: BLIND_CHECK_AGENT_TASK_KEY, mode: 'create' },
    initial_stage: 'blind-check-review',
    json_validation_schemas: { [REVIEW_OUTPUT_FILE]: REVIEW_SCHEMA },
    active_tools: [...NATIVE_AGENT_TOOLS, 'json-validation', 'report-failure', IMAGE_TOOL],
    create_tools: ({ Type, workspaceDir }) => [createImageTool({
      Type, workspaceDir, aiService, signal,
      getDocxPath: () => input.sourcePath,
      getImages: () => dump.images,
    })],
    max_retries: 1,
    timeout_ms: AGENT_TIMEOUT_MS,
    validateOutput: (candidate) => validateReviewOutput(candidate.output_content, {
      groups,
      paragraphs,
      imageIds: imageIdsOf(dump.images),
      hasTender: Boolean(tender),
      referenceText: tender ? tender.content : presetReferenceText(input),
      manualItems: input.presetSource?.manual || [],
    }),
    onActivity,
  });
  agentService.updatePersistentTask(BLIND_CHECK_AGENT_TASK_KEY, {
    status: 'success',
    phase: 'review-completed',
    agent_connection: 'idle',
    error: null,
    input_signature: input.signature,
    review_images: dump.images,
  });
  return { review: result.validation_result, images: dump.images };
}

/** 续接复核会话的前提：会话还在，且是用当前检查条件复核的。 */
function canResumeReviewAgent(agentService, signature) {
  if (!agentService.hasPersistentTaskSession(BLIND_CHECK_AGENT_TASK_KEY)) return false;
  return agentService.loadPersistentTask(BLIND_CHECK_AGENT_TASK_KEY)?.state?.input_signature === signature;
}

/**
 * 暗标 AI 修复（修复阶段）：续接检查阶段的会话，Agent 通过编辑工具在修复副本上做文字级修改，
 * 并对每个待处理问题给出结论。提交时程序重新检查修复副本：出现新问题退回修正，处理状态以复查为准。
 */
async function runBlindCheckFixAgent({ agentService, aiService, openXmlHelperService, input, checkGroups, review, afterGroups, fixedDump, fixedSource, headingFallback = true, imageFacts, mapReport, fixableRules, taskId, signal, onActivity }) {
  const openItems = buildOpenItems({ checkGroups, review, afterGroups, fixRules: input.fixRules, fixableRules });
  if (!openItems.length) return { skipped: true, reason: '程序修复后没有需要 AI 处理的问题' };
  const persistent = agentService.loadPersistentTask(BLIND_CHECK_AGENT_TASK_KEY);
  const reviewImages = persistent?.state?.review_images || [];
  agentService.updatePersistentTask(BLIND_CHECK_AGENT_TASK_KEY, {
    run_id: taskId,
    status: 'running',
    phase: 'blind-check-fix',
    agent_connection: 'running',
    error: null,
  });

  let dump = fixedDump;
  const edits = [];
  const workspaceDir = persistent.paths.workspaceDir;
  // 修复副本的结构文本由编辑工具随修改更新，不作为受保护的输入文件。
  fs.writeFileSync(path.join(workspaceDir, FIXED_DUMP_FILE), dump.text, 'utf8');
  fs.writeFileSync(path.join(workspaceDir, FIXED_CHECK_FILE), JSON.stringify(groupsForAgent(afterGroups), null, 1), 'utf8');
  fs.rmSync(path.join(workspaceDir, RECHECK_FILE), { force: true });

  const inspectFixed = async (toolSignal) => mapReport(await openXmlHelperService.runBlindCheck({
    source: fixedSource,
    profile: input.profile,
    sensitive_words: input.sensitiveWords,
    image_facts: imageFacts,
    heading_fallback: headingFallback,
  }, { signal: toolSignal || signal }));

  const createTools = ({ Type, workspaceDir: dir }) => [
    createImageTool({ Type, workspaceDir: dir, aiService, signal, getDocxPath: () => input.outputPath, getImages: () => dump.images }),
    {
      name: EDIT_TOOL,
      label: '修改修复副本',
      description: `在修复副本上执行一批文字级修改（最多 ${MAX_EDITS_PER_CALL} 条）：replace 替换段内一处文字，delete_paragraph 删除整段，clear_image_alt 清除图片替代文字。返回每条修改的执行结果，并更新 ${FIXED_DUMP_FILE}。`,
      executionMode: 'sequential',
      parameters: Type.Object({
        edits: Type.Array(Type.Object({
          issue: Type.String({ minLength: 1, description: '对应的问题编号（g 或 a 编号）' }),
          op: Type.Union([Type.Literal('replace'), Type.Literal('delete_paragraph'), Type.Literal('clear_image_alt')]),
          target: Type.String({ minLength: 1, description: '段落编号或图片编号' }),
          find: Type.Optional(Type.String({ description: 'replace 时为段内要替换的原文；delete_paragraph 时为该段完整原文' })),
          replace: Type.Optional(Type.String({ description: 'replace 时替换后的文字，可为空' })),
        }, { additionalProperties: false }), { minItems: 1, maxItems: MAX_EDITS_PER_CALL }),
      }, { additionalProperties: false }),
      async execute(_toolCallId, params, toolSignal) {
        const result = await openXmlHelperService.runBlindCheckEdit({
          source: fixedSource,
          original: input.source,
          profile: input.profile,
          sensitive_words: input.sensitiveWords,
          image_facts: [],
          heading_fallback: headingFallback,
          edits: params.edits.map((edit) => ({ op: edit.op, target: edit.target, find: edit.find || '', replace: edit.replace || '' })),
        }, { signal: toolSignal || signal });
        for (const outcome of result.results || []) {
          if (!outcome.ok) continue;
          const edit = params.edits[outcome.index];
          edits.push({ issue: edit.issue, op: edit.op, target: edit.target, before: outcome.before || '', after: outcome.after || '' });
        }
        dump = result.dump;
        fs.writeFileSync(path.join(dir, FIXED_DUMP_FILE), dump.text, 'utf8');
        return toolResult({
          applied: result.applied,
          results: (result.results || []).map((item) => ({ index: item.index, issue: params.edits[item.index]?.issue, ok: item.ok, message: item.message, before: item.before, after: item.after })),
          note: result.applied ? `${FIXED_DUMP_FILE} 已更新，删段后段落编号会变化，后续修改以新文件为准` : '本批没有生效的修改',
        });
      },
    },
    {
      name: RECHECK_TOOL,
      label: '复查修复副本',
      description: `用同一份格式预设重新检查修复副本，结果写入 ${RECHECK_FILE}，返回各风险数量和修改后新出现的问题。`,
      executionMode: 'sequential',
      parameters: Type.Object({}, { additionalProperties: false }),
      async execute(_toolCallId, _params, toolSignal) {
        const report = await inspectFixed(toolSignal);
        fs.writeFileSync(path.join(dir, RECHECK_FILE), JSON.stringify(groupsForAgent(report.groups), null, 1), 'utf8');
        const added = newProblemGroups(afterGroups, report.groups);
        return toolResult({
          summary: report.summary,
          newProblems: added.map((group) => ({ message: group.message, count: group.count, samples: group.samples.map((sample) => `${sample.where}：${sample.text}`) })),
          note: added.length ? '以上是修改后新出现的问题，请修正' : '没有新出现的问题',
        });
      },
    },
  ];

  let finalReport = null;
  let result;
  try {
    result = await agentService.runTask({
      task_id: taskId,
      title: '暗标 AI 修复',
      prompt: fixPrompt(),
      files: [{ path: OPEN_ITEMS_FILE, content: JSON.stringify(openItems, null, 1) }],
      output_file: DISPOSITION_OUTPUT_FILE,
      prepare_output_files: [DISPOSITION_OUTPUT_FILE],
      signal,
      persistent_task: { task_key: BLIND_CHECK_AGENT_TASK_KEY, mode: 'resume' },
      initial_stage: 'blind-check-fix',
      json_validation_schemas: { [DISPOSITION_OUTPUT_FILE]: DISPOSITION_SCHEMA },
      active_tools: [...NATIVE_AGENT_TOOLS, 'json-validation', 'report-failure', IMAGE_TOOL, EDIT_TOOL, RECHECK_TOOL],
      create_tools: createTools,
      max_retries: 1,
      timeout_ms: AGENT_TIMEOUT_MS,
      async validateOutput(candidate) {
        const checked = validateDispositionOutput(candidate.output_content, { openItems, clauses: review.clauses });
        if (!checked.value) return checked;
        finalReport = await inspectFixed();
        const added = newProblemGroups(afterGroups, finalReport.groups);
        const issues = added.map((group) => ({
          severity: 'blocking',
          message: `修改后新出现：${group.message}（${group.count} 处，如 ${group.samples.map((sample) => sample.where).slice(0, 3).join('、')}），请修正对应修改`,
        }));
        return { value: issues.length ? null : checked.value, issues };
      },
      onActivity,
    });
  } catch (error) {
    // 失败前执行的修改已经写进副本：带出修改记录和检查时的图片信息，修复任务按副本实际状态对账。
    error.partial = { edits, reviewImages };
    throw error;
  }
  agentService.updatePersistentTask(BLIND_CHECK_AGENT_TASK_KEY, {
    status: 'success',
    phase: 'fix-completed',
    agent_connection: 'idle',
    error: null,
  });
  return {
    skipped: false,
    disposition: result.validation_result,
    edits,
    finalReport,
    finalDump: dump,
    reviewImages,
  };
}

module.exports = {
  BLIND_CHECK_AGENT_TASK_KEY,
  agentActivityText,
  canResumeReviewAgent,
  runBlindCheckFixAgent,
  runBlindCheckReviewAgent,
};

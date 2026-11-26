const { validateReviewOutput, buildIssueList, parseDumpParagraphs, imageIdsOf, REVIEW_OUTPUT_FILE } = require('./blindCheckReview.cjs');
const TENDER_FILE = '招标文件.md';
const PRESET_FILE = '格式要求.json';
const CHECK_RESULT_FILE = '程序检查结果.json';
const DUMP_FILE = '标书正文.txt';
const MAX_AGENT_ITEMS = 30;

function groupsForAgent(groups) {
  return groups.map((group) => ({
    id: group.id,
    rule: group.ruleTitle,
    category: group.category,
    severity: group.severity,
    message: group.message,
    candidate: group.candidate,
    count: group.count,
    hint: (group.samples || []).map((sample) => sample.hint).find(Boolean) || '',
    items: (group.candidate ? group.items : (group.items || []).slice(0, MAX_AGENT_ITEMS)).map((item, index) => ({
      index,
      target: item.locator || '',
      where: item.where,
      text: item.text,
      detail: item.detail,
    })),
    ...(group.candidate ? {} : group.count > MAX_AGENT_ITEMS ? { more: group.count - MAX_AGENT_ITEMS } : {}),
  }));
}

function presetForAgent(input) {
  const source = input.presetSource;
  return {
    presetName: input.presetName,
    profile: input.profile,
    ...(source ? {
      source: {
        tenderName: source.tenderName,
        fields: Object.fromEntries(Object.entries(source.fields || {}).map(([key, item]) => [key, { value: item.value, evidence: item.evidence }])),
        manual: source.manual || [],
        unspecified: source.unspecified || [],
      },
    } : {}),
  };
}

/** 没有招标文件全文时，条款依据只能取自预设的出处：各字段依据和人工核对条款。 */
function presetReferenceText(input) {
  const source = input.presetSource;
  if (!source) return '';
  return [...Object.values(source.fields || {}).map((item) => item.evidence), ...(source.manual || [])].join('\n');
}

function reviewPrompt({ tender, pageCount, candidateCount, imageTool = "inspect-image", useValidationTool = true }) {
  const tenderLine = tender
    ? `- ${TENDER_FILE}：招标文件全文（${tender.fileName}）。`
    : `- 本次没有招标文件全文（当前预设不是从招标文件生成的，或生成时还没有保存原文），招标要求只能以 ${PRESET_FILE} 里的条款依据和人工核对条款为准。`;
  return `你是暗标（技术标匿名评审）合规复核员。程序已经按格式预设逐条检查过这份投标文件，你的任务是对照招标要求做第二轮复核：补上程序查不出的问题，判定程序拿不准的候选问题，并逐条列出招标文件对技术暗标的要求是否满足。只阅读材料、只写复核结果，不修改标书。

当前工作目录里的材料：
${tenderLine}
- ${PRESET_FILE}：程序检查使用的格式预设；source 里是从招标文件提取的各项要求及原文依据、无法自动检查的条款（manual）。
- ${CHECK_RESULT_FILE}：程序查出的问题，按组列出，id 为 g 编号；candidate 为 true 的是候选问题（本次共 ${candidateCount} 组），程序只能初筛，需要你判定。items 是带段落编号（target）的定位，序号 index 从 0 起。
- ${DUMP_FILE}：待检标书逐段文本，每行以段落编号开头（p 正文段落，t 表格单元格，hdr/ftr 页眉页脚，fn/en 脚注尾注，tb 文本框）。开头列出分节、页码和页眉页脚（含程序对页眉页脚内容的判断），文末是图片清单（img 编号）。行内〔〕里是程序加的标注（标题级别、目录、域、文本框、分页分节等），不是标书原文。文件较长，请分段 read 或按关键词 grep。
- 文档属性记录的页数：${pageCount ? `${pageCount} 页（Word / WPS 最后一次保存时统计，可能与实际排版略有出入）` : '没有记录'}。

工作步骤：
1. 找出招标文件对技术暗标（施工组织设计、技术标）的全部要求：用 grep 搜"暗标""技术标""施工组织设计""页码""页数""页眉""字体""行距""模块""评分""否决"等关键词，读完相关章节，包括投标人须知前附表、正文要求、否决投标条款和评标办法里的评审模块或评分项。同一要求在两处表述不同时以前附表为准，并在说明里写明差异。
2. 读程序检查结果，了解程序已经确定的问题。
3. 通读标书正文，逐条对照要求。重点核查程序做不到的：
   - 身份信息：投标人名称、人员姓名、以往工程名称、业绩、荣誉、企业标准或编号、徽标等可识别投标人的内容；
   - 标书写的工程名称、建设内容是否与本次招标一致（写成别的工程会被视为出现以往工程名称）；
   - 工期、页数等招标文件规定了限值的数值，按限值方向判断：承诺优于限值（工期更短、页数更少）不算违规，只有超出限值才判不符合；招标文件明确要求必须等于某值时才要求相同；
   - 章节是否按招标文件的评审模块编排，是否要求各模块分别成文件、各自编页码。标书是一个文件、页码通篇连续或只在个别位置重新编号，就说明没有按模块分别成文件、各自编页码；
   - 页码、页数上限、目录、标题序号、空白页等结构要求；
   - 图片：先看图片清单里的名称和替代文字；需要看图片画面（例如图表标题、截图里的文字、徽标）时${imageTool ? '调用 ' + imageTool + '。' : '按需在结论中标为人工核对。'}
4. 对每个候选问题下结论（verdict）：problem 确实违反要求；not_problem 不违反（例如是招标人、监理等第三方单位，或是正常的技术表述）；uncertain 无法确定，需要人工确认。可以按整组判定（id 写 g 编号），也可以逐条判定（id 写"g编号#条目序号"，如 g5#2）；每个候选问题都要有结论。
5. 把结果写入 ${REVIEW_OUTPUT_FILE}${useValidationTool ? '，然后调用 json-validation 校验，只传 '+JSON.stringify({ file_path: REVIEW_OUTPUT_FILE }) : ''}。

${REVIEW_OUTPUT_FILE} 的结构：
{
  "summary": "一两句话总结复核结论",
  "clauses": [{ "id": "c1", "requirement": "要求概括", "basis": "招标文件原文摘录", "status": "pass|fail|unknown", "explanation": "判断依据", "issues": ["g3", "a1"] }],
  "candidates": [{ "id": "g5", "verdict": "problem|not_problem|uncertain", "reason": "理由" }],
  "issues": [{ "id": "a1", "title": "一句话结论", "severity": "high|medium|low", "category": "privacy|structure|page|paragraph|font|text|table|consistency|image", "basis": "招标文件原文摘录", "detail": "具体说明", "suggestion": "修改建议", "locations": [{ "target": "p59", "text": "标书原文摘录" }, { "target": "img3", "text": "图片里的文字", "image_part": "alt|content" }] }]
}

要求：
- clauses 覆盖招标文件对技术暗标的每一条要求（格式、匿名、页码页数、评审模块、制作工具或加密等），同一句里的多项要求可以合并为一条。status：pass 符合；fail 不符合；unknown 无法判断，只用于标书文件本身确实看不出来的事项（例如是否加密、在交易平台如何导入、打印后的视觉效果、需要看图片但无法查看），explanation 写明原因。分节、页码编号、章节编排、是否分成多个文件等能从标书结构直接看出的要求，按标书现状判 pass 或 fail，不要以"实际提交时可能另行处理"为由判 unknown。判为 fail 时 issues 列出对应的问题编号：程序已查出的写 g 编号，你补充的写 a 编号。
- basis 逐字摘录原文（10～120 字，不改写、不拼接）。
- issues 只写确实违反要求、且程序没有查出的问题，不重复程序检查结果里已有的问题。无法确定的事项（例如排版后的实际页数、看不到的页码样式）只在对应条款写 unknown 并说明原因，不要写成 issues。severity：可识别投标人身份、可能导致否决投标的为 high；明确违反格式或结构要求的为 medium；建议性质的为 low。
- ${PRESET_FILE} 里 source.manual 的每一条人工核对条款，都要在 clauses 里有对应的结论。
- locations.target 写段落编号或图片编号；text 从 ${DUMP_FILE} 该行逐字摘录 2～80 字原文，不含行首编号和〔〕标注；段落本身不足 2 个字时整段摘录。图片位置必须写 image_part：摘录的是图片名称或替代文字写 alt，图片画面里的文字或标志写 content（照实抄录），两者都有问题时分别列出。涉及多处时逐处列出（最多 30 处），同类问题合并为一条。全文性质的问题（例如没有按评审模块分别成文件）locations 写空数组。程序会核对摘录，核对不上的位置会标为未核实。
- 只依据材料下结论，不猜测；拿不准的写 unknown 或 uncertain，并说明需要人工确认什么。
- 不修改任何材料文件，不调用 ask-user。全部完成后，用不超过 100 字说明复核结论。`;
}

function prepareBlindReview({ input, dump, groups, tender, pageCount, imageTool }) {
  const candidateCount = groups.filter((group) => group.candidate).length;
  return {
    prompt: reviewPrompt({ tender, pageCount, candidateCount, imageTool: imageTool || "", useValidationTool: false }),
    files: {
      [PRESET_FILE]: JSON.stringify(presetForAgent(input), null, 1),
      [CHECK_RESULT_FILE]: JSON.stringify(groupsForAgent(groups), null, 1),
      [DUMP_FILE]: dump.text,
      ...(tender ? { [TENDER_FILE]: tender.content } : {}),
    },
  };
}

function finishBlindReview({ input, dump, groups, tender, output }) {
  const { value, issues } = validateReviewOutput(output, {
    groups,
    paragraphs: parseDumpParagraphs(dump.text),
    imageIds: imageIdsOf(dump.images),
    hasTender: Boolean(tender),
    referenceText: tender?.content || presetReferenceText(input),
    manualItems: input.presetSource?.manual || [],
  });
  if (!value) {
    return { errors: issues.filter((issue) => issue.severity === 'blocking').map((issue) => issue.message) };
  }
  return {
    review: { ...value, hasTender: Boolean(tender), tenderName: tender?.fileName || '' },
    issues: buildIssueList(groups, value),
  };
}

module.exports = { prepareBlindReview, finishBlindReview, reviewPrompt, groupsForAgent, presetForAgent, presetReferenceText };

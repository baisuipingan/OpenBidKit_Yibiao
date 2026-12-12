package content

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"milobid-web/internal/service/agent/outline"
	"milobid-web/internal/service/businesstemplate"
	"milobid-web/internal/service/imageplan"
)

const DocumentAdjustmentTaskType = "bid-document-adjustment"
const DocumentAdjustmentFile = "document.adjustment.json"

const DocumentAdjustmentPrompt = `按 adjustment-request.md 调整当前整本投标文件。先读取 outline.current.json，目录中的文件名由章节固定 ID 决定。当前工作区反映最新已保存版本，每轮读取新文件和本次要求。现有正文分别保存在 sections/ 下；按需查阅 tender.md、事实和招标分析材料。export-failure.json 如存在，记录本次导出失败阶段、位置及原始排版选项。export-failure-helper.json 如存在，记录失败的转换器操作、请求选项与结果。export-failure-assembled.html 如存在，是失败时传给转换器的组装结果，只用于诊断，正式修改仍提交对应的章节文件。
只编辑任务要求涉及的章节，保留未涉及的事实、承诺、正文、商务数据和图片。目录可新增、移动或调整技术章节。现有章节保留原 ID；新章节 id 留空，client_id 为本次唯一临时名，新章节正文通过该临时名关联。原有商务、人工和规则章节保留固定标题、顺序、模式和规则依据。
把每个调整过的完整小节 HTML 写入 adjusted/ 下单独的 .html 文件，只写受限正文（p、ul、ol、table、figure），不要加小节标题、代码围栏或解释。配图原样引用，原方案图片保留原次数和顺序。未修改的小节不要在 sections 中列出。
如果 workspace 中有 business.current.json，可按本次要求调整其中列出的可编辑商务字段。沿用字段 ID 和给定选项。签章、派生项及规则表由程序管理。只提交确实要求改动的字段。文字填 value，下拉或勾选填 selected，资信库附件引用填 image_id，需清空现有值时提交空值。
只在本次要求涉及底稿原文时提交 business_paragraph_edits。按 business.current.json 中的 chapters 和 layout 定位，项为 {"chapter_id":"商务章节 ID","block":0,"op":"insert_after","text":"要插入的一个纯文字段落"}。段落 op 支持 insert_after、replace、delete，每个段落只提交一个操作，索引基于当前 Word 底稿的原始顺序。只有一个文字片段的静态单元格可用 {"chapter_id":"商务章节 ID","block":12,"op":"replace_cell","row":0,"column":0,"expected":"原单元格文字","text":"新单元格文字"}。block 表示表格块索引，row 从 0 起，column 采用 layout.rows[row].cells 中的 column（Word 网格起始列）。同一表格可更新多个不同的静态单元格，合并区域使用起始单元格坐标。原文应与 expected 完全一致。表格布局、合并属性及表单字段保持原样，字段填写继续使用 business_values。
商务表格可增删纯文字数据行。按表格原有网格提交 {"chapter_id":"商务章节 ID","block":12,"op":"insert_row_after","row":2,"expected_cells":["样板行第一格","样板行第二格"],"cells":["新增行第一格","新增行第二格"]}，会沿用样板行的版式和横向跨列合并。删除用 delete_row，提交 expected_cells 核对每个实际单元格的原文，横向跨列格只写一项。旧式横向合并以预览中的合并格为一项。row 从 0 起。行操作独占该外表的正文块。选择静态数据行。纵向合并续格在 expected_cells 和 cells 填空字符串；插入行落在已有合并范围内时，新行沿用纵向合并。删除有下方续格的合并起始行时，程序将合并标题与格式保留到下一行。书签、嵌套内容和自动编号仍受保护。程序会核对并更新后续行中位于普通格和合并起始格的直接表单控件行号。重复条目、再嵌套的控件和合并续格内的控件受保护。
删除静态列可提交 {"chapter_id":"商务章节 ID","block":12,"op":"delete_column","column":2,"expected_cells":["备注","第一行说明","第二行说明"]}。column 是从 0 起的逻辑网格列。expected_cells 为每一行提供目标网格列所在单元格的完整原文，空格和纵向合并续格写空字符串。横向合并格覆盖目标列时收窄合并范围并保留其内容，普通静态格随列删除。至少保留一列，并保留字段和书签引用目标。该操作独占外表的正文块。
在指定网格列后插入一列可提交 {"chapter_id":"商务章节 ID","block":12,"op":"insert_column_after","column":1,"expected_cells":["规格","规格甲","规格乙"],"cells":["单位","件","套"]}。expected_cells 的规则与删列相同。cells 按实际行提供新列文字。插入点落在横向合并格内部时，该行扩大合并范围，cells 对应项填写空字符串。其他行使用目标列静态单元格的格式，并创建独立单元格。该操作独占外表的正文块。
表格布局中没有 column 的前后占位格代表该行的省略列。目标列落在省略位置时，该行的 expected_cells 和插列时的 cells 对应项都填空字符串，程序会调整省略范围。
修改内表时，在 replace_cell、insert_row_after、delete_row、delete_column 或 insert_column_after 中另填 table_path，例如 [{"row":1,"column":2,"table":0}] 表示先进入外表第 1 行、起始网格列 2 单元格内的首张子表（所有序号从 0 起）。每层 table 按该父单元格 blocks 中的 type=table 项计数。多层子表按由外到内的顺序列出每一层。操作自身的 block 仍为外表块号，row 和 column 按各操作代表目标内表的行和网格列。遇到控件或其他包装无法确认内表时报告具体限制。
如果本次要求涉及新增配图且工作区有 figure-kinds.json，可在清单的 figures 中声明待生成的图。正文用 data-yb-asset-ref="adjustment-figures/名称.png" 引用。名称用小写英文字母、数字和连字符。kind 必须来自 figure-kinds.json。mermaid 填 code，htmlImage 填静态 html，HTML 画幅 frame_size 可选 square、wide、tall、panorama，缺省 wide，与 figure 的 data-yb-size 一致。aiImage 填画面 prompt。无需新增配图时省略 figures。
最后把清单写入 document.adjustment.json，结构为 {"summary":"用简体中文说明完成内容","outline":[完整目录，仅需要改目录时才提供],"sections":{"已有章节ID或新章节的client_id":"adjusted/1.html"},"business_values":[{"key":"字段ID","value":"本次确认的值"}]}。没有商务修改时省略 business_values。没有正文修改时 sections 填空对象。完成写入后结束，程序会校验并保存。导出修复时程序会按失败时的配置执行实际 Word 转换，按反馈继续修复直至通过。` + "\n" + imageplan.HTMLFigureGuidance

type DocumentBusinessValue struct {
	Key      string   `json:"key"`
	Value    string   `json:"value,omitempty"`
	Selected []string `json:"selected,omitempty"`
	ImageID  string   `json:"image_id,omitempty"`
}

type DocumentFigure struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Prompt    string `json:"prompt,omitempty"`
	Code      string `json:"code,omitempty"`
	HTML      string `json:"html,omitempty"`
	Alt       string `json:"alt,omitempty"`
	Width     int    `json:"width,omitempty"`
	FrameSize string `json:"frame_size,omitempty"`
}

type DocumentAdjustment struct {
	Summary                string                           `json:"summary"`
	Outline                []*outline.AdjustmentNode        `json:"outline"`
	Sections               map[string]string                `json:"sections"`
	BusinessValues         []DocumentBusinessValue          `json:"business_values,omitempty"`
	Figures                []DocumentFigure                 `json:"figures,omitempty"`
	BusinessParagraphEdits []businesstemplate.ParagraphEdit `json:"business_paragraph_edits,omitempty"`
}

func ReadDocumentAdjustment(root *os.Root) (DocumentAdjustment, error) {
	file, err := root.Open(DocumentAdjustmentFile)
	if err != nil {
		return DocumentAdjustment{}, errors.New("AI 未写入投标文件调整结果")
	}
	defer file.Close()

	const maxBytes = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return DocumentAdjustment{}, errors.New("读取投标文件调整结果失败或结果超过大小限制")
	}
	var result DocumentAdjustment
	if err := json.Unmarshal(raw, &result); err != nil {
		return DocumentAdjustment{}, fmt.Errorf("投标文件调整清单无效：%w", err)
	}
	result.Summary = strings.TrimSpace(result.Summary)
	if result.Summary == "" {
		result.Summary = "投标文件已按要求调整"
	} else if summary := []rune(result.Summary); len(summary) > 300 {
		result.Summary = string(summary[:300])
	}
	return result, nil
}

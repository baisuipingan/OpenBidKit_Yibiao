package content

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"milobid-web/internal/service/imageplan"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/textutil"
)

const SectionAdjustmentTaskType = "section-adjustment"
const SectionAdjustmentInputFile = "section-current.txt"
const SectionAdjustmentOutputFile = "section-adjusted.html"
const SectionAdjustmentFiguresFile = "section-figures.json"
const AdjustmentFigureKindsFile = "figure-kinds.json"

const SectionAdjustmentPrompt = `用户要求调整一个已有的技术正文小节。

1. 读取 section-current.txt、section-context.md 和 adjustment-request.md。当前正文可能为 Markdown 或受限 HTML。按需参考 tender.md 和全局事实材料。
2. 只修改用户要求涉及的内容，保留其他事实、技术承诺和段落顺序。保留适用的既有配图引用，不得编造配图路径。original-images/ 开头的原方案图片必须按出现顺序和次数保留在当前小节。
3. 使用 write 把调整后的完整小节正文写入 section-adjusted.html。只写正文，不写小节标题、Markdown 代码围栏、解释、整个文档或其他小节。
4. 正文可使用 p、ul、ol、table 和 figure。保留原小节引用的配图时，使用已有的 data-yb-asset-ref、data-yb-size 和图注。不要使用外部链接、脚本、内联样式或表单控件。
5. 如果用户要求新增配图，先读取 figure-kinds.json，遵守其中的方式和数量。将所有新增图片写入 section-figures.json，格式为 {"figures":[{"name":"process","kind":"mermaid","code":"flowchart TD; A --> B"}]}。name 使用小写英文字母、数字和连字符，正文用 <img data-yb-asset-ref="adjustment-figures/process.png" alt="流程图"> 引用。mermaid 填 code，htmlImage 填静态 html，aiImage 填画面 prompt。HTML 的 frame_size 可选 square、wide、tall、panorama，缺省 wide，与 figure 的 data-yb-size 一致。figure-kinds.json 不存在或无需新增配图时，可以省略 section-figures.json；如已写入又决定不用新图，将 figures 改为空数组。
6. 写入有效正文和所需配图清单后结束阶段。` + "\n" + imageplan.HTMLFigureGuidance

func ReadSectionAdjustmentFigures(root *os.Root) ([]DocumentFigure, error) {
	file, err := root.Open(SectionAdjustmentFiguresFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	const maxBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("无法读取小节配图清单或清单超出大小限制")
	}
	var manifest struct {
		Figures []DocumentFigure `json:"figures"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("小节配图清单无效：%w", err)
	}
	return manifest.Figures, nil
}

func ReadSectionAdjustment(root *os.Root, current string, allowed map[string]bool) (NormalizedSectionBody, error) {
	file, err := root.Open(SectionAdjustmentOutputFile)
	if err != nil {
		return NormalizedSectionBody{}, errors.New("AI 未写入小节调整结果")
	}
	defer file.Close()
	const maxBytes = 4 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return NormalizedSectionBody{}, errors.New("无法读取小节调整结果或结果超出大小限制")
	}
	return ValidateSectionAdjustment(string(data), current, allowed)
}

func ValidateSectionAdjustment(html, current string, allowed map[string]bool) (NormalizedSectionBody, error) {
	body, err := openxml.ParseRestrictedBody(html)
	if err != nil {
		return NormalizedSectionBody{}, err
	}
	if strings.TrimSpace(body.Text) == "" && len(body.AssetRefs) == 0 {
		return NormalizedSectionBody{}, errors.New("小节调整结果缺少正文")
	}
	existing := sectionAdjustmentImageReferences(current)
	if !slices.Equal(originalImageAssetReferences(existing), originalImageAssetReferences(body.AssetRefs)) {
		return NormalizedSectionBody{}, errors.New("小节调整结果中的原方案图片存在遗漏、重复或顺序错误，请保留当前小节全部原图引用")
	}
	refs := make(map[string]bool, len(existing))
	for _, reference := range existing {
		refs[reference] = true
	}
	for _, reference := range body.AssetRefs {
		if !refs[reference] && !allowed[reference] {
			return NormalizedSectionBody{}, errors.New("小节调整结果引用了原正文中不存在的配图")
		}
	}
	return NormalizedSectionBody{
		Content: openxml.RestrictedBodyPrefix + body.HTML,
		Text:    body.Text, Words: textutil.CountReadableWords(body.Text),
	}, nil
}

func sectionAdjustmentImageReferences(current string) []string {
	if strings.HasPrefix(current, openxml.RestrictedBodyPrefix) {
		return openxml.RestrictedBodyAssetReferences(current)
	}
	figures := openxml.ParseMarkdown(current).Figures
	refs := make([]string, 0, len(figures))
	for _, figure := range figures {
		refs = append(refs, figure.AssetRef)
	}
	return refs
}

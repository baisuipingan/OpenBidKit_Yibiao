package content

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const wordRepairMarkerPrefix = "yibiao:keep-"

type wordRepairMarkup struct {
	editable      string
	protected     []string
	words         int
	editableWords int
}

func splitWordRepairMarkup(stored string) (wordRepairMarkup, error) {
	body, marked, err := openxml.DecodeRestrictedBody(stored)
	if err != nil {
		return wordRepairMarkup{}, err
	}
	if !marked {
		return wordRepairMarkup{}, errors.New("仅支持受限 HTML 正文")
	}
	nodes, err := parseWordRepairFragment(body.HTML)
	if err != nil {
		return wordRepairMarkup{}, err
	}
	markup := wordRepairMarkup{words: textutil.CountReadableWords(body.Text)}
	var editable, textBlocks strings.Builder
	for _, node := range nodes {
		if node.Type != html.ElementNode {
			continue
		}
		var block strings.Builder
		if err := html.Render(&block, node); err != nil {
			return wordRepairMarkup{}, err
		}
		editable.WriteString("<!-- yibiao:block -->\n")
		if protectedWordRepairBlock(node) {
			markup.protected = append(markup.protected, block.String())
			fmt.Fprintf(&editable, "<!-- %s%d -->\n", wordRepairMarkerPrefix, len(markup.protected))
		} else {
			editable.WriteString(block.String())
			editable.WriteByte('\n')
			textBlocks.WriteString(block.String())
			textBlocks.WriteByte('\n')
		}
	}
	if textBlocks.Len() > 0 {
		text, err := openxml.ParseRestrictedBody(textBlocks.String())
		if err != nil {
			return wordRepairMarkup{}, err
		}
		markup.editableWords = textutil.CountReadableWords(text.Text)
	}
	markup.editable = editable.String()
	return markup, nil
}

func parseWordRepairFragment(source string) ([]*html.Node, error) {
	return html.ParseFragment(strings.NewReader(source), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
}

func protectedWordRepairBlock(node *html.Node) bool {
	switch node.DataAtom {
	case atom.Img, atom.Figure, atom.Table:
		return true
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if protectedWordRepairBlock(child) {
			return true
		}
	}
	return false
}

// Require explicitly closed editable elements and top-level placeholders before
// the HTML parser normalizes the fragment.
func restoreWordRepairMarkup(reply string, protected []string) (NormalizedSectionBody, error) {
	source := textutil.StripCodeFence(reply)
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	var tags []atom.Atom
	var markup strings.Builder
	nextProtected := 0
	for {
		if tokenType := tokenizer.Next(); tokenType == html.ErrorToken {
			if !errors.Is(tokenizer.Err(), io.EOF) {
				return NormalizedSectionBody{}, tokenizer.Err()
			}
			break
		}
		token := tokenizer.Token()
		switch token.Type {
		case html.StartTagToken, html.SelfClosingTagToken:
			switch token.DataAtom {
			case atom.P, atom.Ol, atom.Ul, atom.Li, atom.Strong, atom.B, atom.Em, atom.I, atom.U, atom.Sub, atom.Sup:
				if token.Type != html.StartTagToken {
					return NormalizedSectionBody{}, errors.New("正文元素须写明开始和结束标签")
				}
				tags = append(tags, token.DataAtom)
			case atom.Br:
			default:
				return NormalizedSectionBody{}, errors.New("只能改写段落和列表，请用占位注释保留原有图片及表格")
			}
		case html.EndTagToken:
			if len(tags) == 0 || tags[len(tags)-1] != token.DataAtom {
				return NormalizedSectionBody{}, errors.New("正文 HTML 标签未正确配对")
			}
			tags = tags[:len(tags)-1]
		case html.CommentToken:
			if marker := strings.TrimSpace(token.Data); strings.HasPrefix(marker, wordRepairMarkerPrefix) {
				expected := wordRepairMarkerPrefix + strconv.Itoa(nextProtected+1)
				if len(tags) != 0 || nextProtected >= len(protected) || marker != expected {
					return NormalizedSectionBody{}, errors.New("图片和表格占位须原样各保留一次，按原顺序独立写在段落之间")
				}
				markup.WriteString(protected[nextProtected])
				markup.WriteByte('\n')
				nextProtected++
				continue
			}
		case html.TextToken:
			if len(tags) == 0 && strings.TrimSpace(token.Data) != "" {
				return NormalizedSectionBody{}, errors.New("正文须完全写在 HTML 段落或列表中")
			}
		default:
			return NormalizedSectionBody{}, errors.New("正文仅支持 HTML 片段")
		}
		// Token decodes entities in place, so write its escaped form instead of
		// reading Raw after that mutation.
		markup.WriteString(token.String())
	}
	if len(tags) != 0 || nextProtected != len(protected) {
		return NormalizedSectionBody{}, errors.New("请闭合全部 HTML 标签并按原顺序保留每个图片和表格占位")
	}
	return NormalizeSectionBody(BodyFormatHTML, markup.String())
}

const wordRepairSystem = `你负责调整投标正文中一个小节的篇幅。按目标字数输出调整后的完整受限 HTML 小节。每个汉字计一字，连续英文字母或数字计一字，标点、空白、HTML 标签和注释不计。
保留实质信息、参数、数量、时限、责任分工、承诺及原有结论。事实冲突以全局事实为准。缩写优先删掉重复表述、冗余修饰及空泛过渡，不删除必要信息。扩写围绕本节重点补充实施措施、执行条件、责任分工、检查方式或交付成果，不重复凑字，也不虚构具体数值、人员、证书或业绩。
只输出受限 HTML 正文，每个顶层块前单独一行 <!-- yibiao:block -->。顶层文字使用 p、ol、ul。不要输出标题、代码围栏、Markdown 或解释文字。除 br 外显式闭合所有标签。不要使用 LaTeX，公式用普通文字、Unicode 数学符号及 sup、sub 表达。
<!-- yibiao:keep-1 --> 等注释代表已有图片或表格。每个占位均须在顶层原样保留一次并保持先后顺序。可在占位前后增删或改写文字段落。`

func rewriteWordRepairSection(ctx context.Context, opts WordRepairOptions, section wordRepairSection, job wordRepairJob) (wordRepairResult, error) {
	amount := job.Target - job.FromWords
	action := "补充"
	if amount < 0 {
		amount, action = -amount, "删减"
	}
	fixed := section.markup.words - section.markup.editableWords
	target := job.Target - fixed
	tolerance := max(80, int(math.Round(float64(amount)*0.25)))
	title := section.Path
	if title == "" {
		title = section.Title
	}
	request := WordRepairRequest{
		System: wordRepairSystem, SectionID: section.NodeID,
		Messages: []WordRepairMessage{{Role: "user", Content: fmt.Sprintf(
			"项目概述：\n%s\n\n全局事实设定：\n%s\n\n%s\n\n本节：%s\n本节写作重点：%s\n本节可改文字目前 %d 字，目标约 %d 字，请%s约 %d 字。\n\n本节当前 HTML：\n%s",
			opts.ProjectOverview, opts.GlobalFacts, contentFactRule(opts.GlobalFactsMode), title, section.Description,
			section.markup.editableWords, target, action, amount, section.markup.editable,
		)}},
	}
	var best wordRepairResult
	bestDistance := math.MaxInt
	reason := "没有有效的改写结果"
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return wordRepairResult{}, err
		}
		reply, err := opts.Rewrite(ctx, request)
		if err != nil {
			return wordRepairResult{}, err
		}
		body, err := restoreWordRepairMarkup(reply, section.markup.protected)
		if err != nil {
			reason = err.Error()
		} else {
			delta := job.Target - body.Words
			distance := delta
			if distance < 0 {
				distance = -distance
			}
			changed := body.Words - job.FromWords
			if (job.Target > job.FromWords && changed > 0) || (job.Target < job.FromWords && changed < 0) {
				if distance <= tolerance {
					return wordRepairResult{Pending: body.Content}, nil
				}
				if distance < bestDistance {
					best, bestDistance = wordRepairResult{Pending: body.Content}, distance
				}
			}
			reason = fmt.Sprintf("本次可改文字为 %d 字，目标约 %d 字", body.Words-fixed, target)
		}
		request.Messages = append(request.Messages,
			WordRepairMessage{Role: "assistant", Content: reply},
			WordRepairMessage{Role: "user", Content: reason + "。请修正并按原要求重新输出完整 HTML，保留全部图片和表格占位。"},
		)
	}
	if best.Pending != "" {
		return best, nil
	}
	return wordRepairResult{Error: reason + "，已保留原文"}, nil
}

func contentFactRule(mode string) string {
	const precedence = "先核对招标文件、相关参考材料和全局事实。全局事实优先，禁止编造来源。"
	switch mode {
	case "placeholder":
		return precedence + "保留必要事项，仍无法确认的具体信息写成【待填写】，已有占位保持原样。"
	case "omit":
		return precedence + "保留必要事项，采用不依赖未知具体值的概括性表述。未找到依据时不填写具体人员、时间、地点、业绩、证书或型号。"
	case "fabricate":
		return precedence + "普通方案设定可按项目背景补充，并在各节保持一致。企业资质、证书和业绩须有来源。"
	default:
		return precedence + "可按项目背景补充通用技术做法，具体项目事实须有依据。"
	}
}

package feasibility

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/textutil"
)

var protectedWritingToken = regexp.MustCompile(`【(?:待补充|待确认)】|[0-9]+(?:\.[0-9]+)?(?:\s*(?:-|～|~|至)\s*[0-9]+(?:\.[0-9]+)?)?\s*(?:亿元|万元|元|%|％|年|个月|月|日|天|小时|平方米|平方公里|亩|公里|米|千米|吨|千瓦时|千瓦|兆瓦|人|户|家|项|套|台|个|座|栋|层|次)`)

func ReviewChapter(ctx context.Context, svc *agent.Service, spec agent.TextTaskSpec, chapter Chapter, project json.RawMessage, parameters string) (string, bool, error) {
	spec.System = "你是中文公文与工程咨询报告编辑。改善词序、压缩重复和清理模板腔，保留正式可研文风。只返回当前章节 Markdown，保留原有表格、图片引用和结构。现有两行 Markdown 插图指引的文字、格式和位置原样保留，不新增指引。必须保留所有事实、数值、单位、日期、比例和【待补充】【待确认】标记。不得新增事实或改变论证结论。"
	spec.Prompt = fmt.Sprintf("项目基础参数：\n%s\n\n全文关键参数与编制口径：\n%s\n\n当前章节路径：%s\n\n请审校以下已有正文，无需重复章节标题。\n\n%s", project, parameters, chapter.Path, chapter.Content)
	spec.MaxTokens = min(max(len([]rune(chapter.Content))*2, 1000), 12000)

	result, err := svc.RunTextTask(ctx, spec)
	if err != nil {
		return "", false, err
	}
	revised := strings.TrimSpace(textutil.StripCodeFence(result.Text))
	_, before := SplitImageGuidance(chapter.Content)
	_, after := SplitImageGuidance(revised)
	if revised == "" || !maps.Equal(writingTokenCounts(chapter.Content), writingTokenCounts(revised)) || !slices.Equal(before, after) {
		return chapter.Content, false, nil
	}
	return revised, true, nil
}

func writingTokenCounts(content string) map[string]int {
	counts := make(map[string]int)
	for _, token := range protectedWritingToken.FindAllString(content, -1) {
		counts[strings.Join(strings.Fields(token), "")]++
	}
	return counts
}

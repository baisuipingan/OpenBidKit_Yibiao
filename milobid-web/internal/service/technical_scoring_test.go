package service

import (
	"reflect"
	"strings"
	"testing"
)

func TestTechnicalScoringFromPreviousAnalysisFormats(t *testing.T) {
	for _, tc := range []struct {
		name, markdown string
	}{
		{"项目321首次解析", `# 评分标准（第三章 评标办法）
- 技术文件分值：**2.5 分**
## 技术评分（技术文件，2.5 分）
- 主要施工方案与技术措施的合理性、科学性（1 分）：方案和措施合理、科学、有针对性得 1 分。
- 对工程施工重点、技术关键点的理解和认识（1 分）：其余酌情赋分，但最低不低于 0.6 分。
- 施工总平面布置及施工进度安排的合理性（0.5 分）：安排合理、措施得当得 0.5 分。
## 价格评分（57 分）
- 投标总报价（57 分）：详见附件。`},
		{"项目321重新解析", `# 评分标准（第三章 评标办法）
- 技术文件分值：**2.5 分**
## 二、商务评分（0.5 分）
- 投标人信用：**0.5 分**。按信用计分。
## 三、技术评分（2.5 分）
- 主要施工方案与技术措施的合理性、科学性：**1 分**。从施工方案等方面综合评审。
- 对工程施工重点、技术关键点的理解和认识：**1 分**。准确、深刻、有针对性得 1 分。
- 施工总平面布置及施工进度安排的合理性：**0.5 分**。安排合理得 0.5 分。
- 技术文件编制（扣分/归零项）：
  - 不符合暗标编制要求的，技术文件作零分处理。
  - 超过 80 页，按技术文件分值的 10% 扣分。
- 说明：评分下限通常为 60%。
## 四、价格评分（57 分）
- 投标总报价：**57 分**。`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveTechnicalScoring(map[string]any{
				"scoringCriteria":  map[string]any{"status": "success", "content": tc.markdown},
				"techRequirements": map[string]any{"status": "success", "content": "- 投标文件须在解密程序开始后 30 分钟内完成解密。"},
			})
			var weights []float64
			for _, point := range got.Points {
				if point.Weight == nil || !strings.Contains(point.Reference, "第三章") {
					t.Fatalf("unexpected point: %+v", point)
				}
				weights = append(weights, *point.Weight)
			}
			if !reflect.DeepEqual(weights, []float64{1, 1, 0.5}) || got.DeclaredTotal == nil || *got.DeclaredTotal != 2.5 || got.Warning != "" {
				t.Fatalf("unexpected scoring review: %+v; weights %v", got, weights)
			}
			if tc.name == "项目321重新解析" && !strings.Contains(got.Rules, "10% 扣分") {
				t.Fatalf("missing global rule: %s", got.Rules)
			}
		})
	}
}

func TestTechnicalScoringTableAndReviewValidation(t *testing.T) {
	const markdown = `## 技术评分
技术总分：2.5 分
| 序号 | 评分项 | 最高分 | 评分细则 | 原文位置 |
| --- | --- | --- | --- | --- |
| 1 | 施工组织设计 | 2.5 | 内容完整得 2.5 分。 | 第三章 2.3.2（2） |
### 技术扣分与归零规则
- 不符合暗标编制要求的，技术文件作零分处理。`
	review := parseTechnicalScoring(markdown)
	if len(review.Points) != 1 || review.Points[0].Weight == nil || *review.Points[0].Weight != 2.5 || review.Points[0].Reference != "第三章 2.3.2（2）" || review.Warning != "" {
		t.Fatalf("unexpected single-point review: %+v", review)
	}
	state := PlanState{TechnicalScoring: review, ScoringPoints: []any{map[string]any{"title": "投标文件解密时限", "weight": 30.0}}}
	if state.ReviewedTechnicalScoringPoints()[0].Title != "投标文件解密时限" || state.ValidateTechnicalScoring() == nil {
		t.Fatal("saved points must stay visible and their mismatched total must require review")
	}
	state.ScoringPoints = nil
	if err := state.ValidateTechnicalScoring(); err != nil {
		t.Fatal(err)
	}
	review = parseTechnicalScoring(strings.Replace(markdown, "| 2.5 |", "| 2 |", 1))
	if review.Warning == "" {
		t.Fatal("subtotal mismatch must be flagged")
	}
	review = parseTechnicalScoring(strings.Replace(markdown, "| 2.5 |", "| 未单列 |", 1))
	if len(review.Points) != 1 || review.Points[0].Weight != nil || review.Warning != "" {
		t.Fatalf("unweighted point must survive without an assigned weight: %+v", review)
	}
}

func TestTechnicalRequirementsCannotBecomeScoringPoints(t *testing.T) {
	review := DeriveTechnicalScoring(map[string]any{
		"techRequirements": map[string]any{"status": "success", "content": "## 技术标准\n- 解密时间：30 分钟"},
	})
	if review != nil {
		t.Fatalf("unexpected review: %+v", review)
	}
	review = parseTechnicalScoring("## 技术评分\n- 解密时间：30 分钟\n## 价格评分\n- 报价：57 分")
	if len(review.Points) != 0 {
		t.Fatalf("unexpected non-scoring points: %+v", review.Points)
	}
}

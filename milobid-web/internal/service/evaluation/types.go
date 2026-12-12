package evaluation

// MatchedSection 表示评分项命中的真实标书章节。
type MatchedSection struct {
	SectionID    string `json:"sectionId"`
	SectionTitle string `json:"sectionTitle"`
}

// ScoringCriterion 表示单条招标评分标准。
type ScoringCriterion struct {
	Title    string  `json:"title"`
	Detail   string  `json:"detail"`
	MaxScore float64 `json:"maxScore"`
}

// RationalityCheck 表示对照图纸/清单/工期指标的工程合理性核查结论。
type RationalityCheck struct {
	OverallVerdict      string   `json:"overallVerdict"` // pass | warning | risk
	DrawingAlignment    string   `json:"drawingAlignment"`
	BoqAlignment        string   `json:"boqAlignment"`
	ScheduleConsistency string   `json:"scheduleConsistency"`
	RiskFlags           []string `json:"riskFlags"`
	Highlights          []string `json:"highlights"`
}

// EvaluationItemDTO 是返回给前端的逐项模拟评分明细。
type EvaluationItemDTO struct {
	ID               string           `json:"id"`
	EvaluationID     string           `json:"evaluationId"`
	SortOrder        int32            `json:"sortOrder"`
	CriterionTitle   string           `json:"criterionTitle"`
	CriterionDetail  string           `json:"criterionDetail"`
	MaxScore         float64          `json:"maxScore"`
	AwardedScore     float64          `json:"awardedScore"`
	DeductionReasons []string         `json:"deductionReasons"`
	ImprovementTips  []string         `json:"improvementTips"`
	MatchedSections  []MatchedSection `json:"matchedSections"`
}

// EvaluationSummary 是单次模拟评标记录摘要。
type EvaluationSummary struct {
	ID               string           `json:"id"`
	ProjectID        string           `json:"projectId"`
	VariantID        *string          `json:"variantId,omitempty"`
	VariantName      string           `json:"variantName"`
	ModelPresetID    string           `json:"modelPresetId,omitempty"`
	BidFormatMode    string           `json:"bidFormatMode,omitempty"`
	Status           string           `json:"status"`
	ModelName        string           `json:"modelName"`
	TotalWeight      float64          `json:"totalWeight"`
	TotalScore       float64          `json:"totalScore"`
	NormalizedScore  float64          `json:"normalizedScore"`
	OverallComment   string           `json:"overallComment"`
	RationalityCheck RationalityCheck `json:"rationalityCheck"`
	ErrorMessage     string           `json:"errorMessage,omitempty"`
	CreatedAt        string           `json:"createdAt"`
	CompletedAt      *string          `json:"completedAt,omitempty"`
}

// EvaluationDetail 是单次模拟评标的完整响应体。
type EvaluationDetail struct {
	Evaluation       EvaluationSummary   `json:"evaluation"`
	Items            []EvaluationItemDTO `json:"items"`
	RationalityCheck RationalityCheck    `json:"rationalityCheck"`
}

// ComparisonMatrixEntry 聚合同一版本（或当前工作副本）最近一次评标得分，便于多版本横向对比。
type ComparisonMatrixEntry struct {
	TargetKey       string  `json:"targetKey"` // "current" 或 variant UUID
	VariantID       *string `json:"variantId,omitempty"`
	Name            string  `json:"name"`
	ModelPresetID   string  `json:"modelPresetId"`
	BidFormatMode   string  `json:"bidFormatMode"`
	IsActive        bool    `json:"isActive"`
	TotalWords      int32   `json:"totalWords"`
	EstimatedPages  int32   `json:"estimatedPages"`
	EvaluationID    string  `json:"evaluationId,omitempty"`
	Status          string  `json:"status,omitempty"`
	TotalWeight     float64 `json:"totalWeight,omitempty"`
	TotalScore      float64 `json:"totalScore,omitempty"`
	NormalizedScore float64 `json:"normalizedScore,omitempty"`
	OverallComment  string  `json:"overallComment,omitempty"`
	CompletedAt     *string `json:"completedAt,omitempty"`
}

// ListResult 返回项目历史评标记录及多版本聚合对比矩阵。
type ListResult struct {
	Evaluations      []EvaluationSummary     `json:"evaluations"`
	ComparisonMatrix []ComparisonMatrixEntry `json:"comparisonMatrix"`
}

// StartRequest 发起一次模拟评标（支持评估当前工作副本与/或指定候选方案列表）。
type StartRequest struct {
	VariantIDs     []string `json:"variantIds"`
	IncludeCurrent *bool    `json:"includeCurrent"`
}

// StartResult 返回模拟评标主任务 ID 及已创建的评标记录 ID 列表。
type StartResult struct {
	TaskID        string   `json:"taskId"`
	EvaluationIDs []string `json:"evaluationIds"`
}

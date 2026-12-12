package variant

import (
	"encoding/json"

	"milobid-web/internal/service"
)

const (
	// MaxVariantsPerBatch 单次批量排队生成建议上限（项目总方案数不设硬上限）。
	MaxVariantsPerProject = 100
	// WordsPerStandardPage 标准排版每页估算字数（与前端 milobidV2Helpers.ts 对齐）。
	WordsPerStandardPage = 650
)

// EstimatePagesFromWords 按标准页字数估算页数。
func EstimatePagesFromWords(words int) int32 {
	if words <= 0 {
		return 0
	}
	pages := (words + WordsPerStandardPage/2) / WordsPerStandardPage
	if pages < 1 {
		return 1
	}
	return int32(pages)
}

// SnapshotNode 是候选方案中保存的目录与正文节点快照。
type SnapshotNode struct {
	NodeID                 string   `json:"nodeId"`
	ExternalID             string   `json:"externalId,omitempty"`
	ParentNodeID           *string  `json:"parentNodeId"`
	SortOrder              int32    `json:"sortOrder"`
	Level                  int32    `json:"level"`
	Title                  string   `json:"title"`
	Description            string   `json:"description"`
	ContentMode            *string  `json:"contentMode,omitempty"`
	ContentModeNote        *string  `json:"contentModeNote,omitempty"`
	RuleBasis              *string  `json:"ruleBasis,omitempty"`
	SourceRequirementID    string   `json:"sourceRequirementId,omitempty"`
	SourceRequirementTitle string   `json:"sourceRequirementTitle,omitempty"`
	KnowledgeItemIDs       []string `json:"knowledgeItemIds,omitempty"`
	Content                string   `json:"content"`
}

// OutlineSnapshot 是保存在 bid_plan_variants.outline_snapshot 中的完整工作副本快照。
type OutlineSnapshot struct {
	OutlineProjectName     string               `json:"outlineProjectName"`
	OutlineProjectOverview string               `json:"outlineProjectOverview"`
	TargetPages            int32                `json:"targetPages,omitempty"`
	WordControl            map[string]any       `json:"wordControl,omitempty"`
	Nodes                  []SnapshotNode       `json:"nodes"`
	Tree                   *service.OutlineData `json:"tree,omitempty"`
	ContentSections        map[string]any       `json:"contentSections,omitempty"`
	AppliedOutline         json.RawMessage      `json:"appliedOutline,omitempty"`
}

// ConsistencySummary 汇总候选方案的一致性高/中/低风险统计。
type ConsistencySummary struct {
	Total       int    `json:"total"`
	High        int    `json:"high"`
	Medium      int    `json:"medium"`
	Low         int    `json:"low"`
	SummaryText string `json:"summaryText,omitempty"`
}

// VariantSummary 是返回给前端的候选方案列表/详情摘要。
type VariantSummary struct {
	ID                 string             `json:"id"`
	ProjectID          string             `json:"projectId"`
	Name               string             `json:"name"`
	StrategyNote       string             `json:"strategyNote"`
	ModelPresetID      string             `json:"modelPresetId"`
	BidFormatMode      string             `json:"bidFormatMode"`
	IsActive           bool               `json:"isActive"`
	TotalWords         int32              `json:"totalWords"`
	EstimatedPages     int32              `json:"estimatedPages"`
	ConsistencySummary ConsistencySummary `json:"consistencySummary"`
	RiskCount          int                `json:"riskCount"`
	HighRiskCount      int                `json:"highRiskCount"`
	DocxAssetID        string             `json:"docxAssetId,omitempty"`
	LatestScore        *float64           `json:"latestScore"`
	CreatedAt          string             `json:"createdAt"`
	UpdatedAt          string             `json:"updatedAt"`
}

// StrategySpec 定义批量生成单个候选方案的差异化策略。
type StrategySpec struct {
	Name          string `json:"name"`
	ModelPresetID string `json:"modelPresetId,omitempty"`
	BidFormatMode string `json:"bidFormatMode,omitempty"`
	FocusPrompt   string `json:"focusPrompt"`
	TargetPages   int32  `json:"targetPages"`
}

// BatchGenerateRequest 是批量生成多方案的请求体。
type BatchGenerateRequest struct {
	Count               int            `json:"count"`
	Strategies          []StrategySpec `json:"strategies"`
	AutoSnapshotCurrent bool           `json:"autoSnapshotCurrent"`
}

// BatchVariantProgress 表示批量队列中单个候选方案的生成进度。
type BatchVariantProgress struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	Status    string `json:"status"` // pending | running | success | error
	Message   string `json:"message,omitempty"`
	VariantID string `json:"variantId,omitempty"`
	Error     string `json:"error,omitempty"`
}

// BatchTaskStatus 表示一次批量多方案生成任务的整体进度。
type BatchTaskStatus struct {
	BatchTaskID    string                 `json:"batchTaskId"`
	ProjectID      string                 `json:"projectId"`
	Status         string                 `json:"status"` // running | success | error
	Progress       int                    `json:"progress"`
	CompletedCount int                    `json:"completedCount"`
	TotalCount     int                    `json:"totalCount"`
	Message        string                 `json:"message"`
	Error          string                 `json:"error,omitempty"`
	Items          []BatchVariantProgress `json:"items"`
	StartedAt      string                 `json:"startedAt"`
	UpdatedAt      string                 `json:"updatedAt"`
}

// ListResult 返回候选方案列表及进行中/最近批量任务状态。
type ListResult struct {
	Items     []VariantSummary `json:"items"`
	BatchTask *BatchTaskStatus `json:"batchTask,omitempty"`
}

// ActivateResult 返回设为主投标版后的方案与最新技术方案状态。
type ActivateResult struct {
	Variant VariantSummary     `json:"variant"`
	State   *service.PlanState `json:"state"`
}

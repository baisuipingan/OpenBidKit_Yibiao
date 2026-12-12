package document

import (
	"encoding/json"
	"strings"

	"milobid-web/internal/service"
	"milobid-web/internal/store"
)

// 支持的 6 类项目内方案/文本类型。
const (
	DocTypeTechnicalPlan     = "technical_plan"     // 技术标 / 施工组织设计
	DocTypeBusinessResponse  = "business_response"  // 商务与资信响应文件
	DocTypeSpecialScheme     = "special_scheme"     // 专项施工方案
	DocTypeFeasibilityReport = "feasibility_report" // 可行性研究报告
	DocTypeClarification     = "clarification"      // 投标澄清 / 答疑回复
	DocTypeCustomText        = "custom_text"        // 自定义工程文本
)

// 文档状态。
const (
	StatusDraft      = "draft"
	StatusGenerating = "generating"
	StatusCandidate  = "candidate"
	StatusFinal      = "final"
	StatusArchived   = "archived"
)

// WordsPerStandardPage 标准排版每页估算字数（与前端 milobidV2Helpers.ts 对齐）。
const WordsPerStandardPage = 650

// ValidDocTypes 合法文档类型集合。
var ValidDocTypes = map[string]string{
	DocTypeTechnicalPlan:     "技术标 / 施工组织设计",
	DocTypeBusinessResponse:  "商务与资信响应",
	DocTypeSpecialScheme:     "专项施工方案",
	DocTypeFeasibilityReport: "可行性研究报告",
	DocTypeClarification:     "投标澄清 / 答疑",
	DocTypeCustomText:        "自定义工程文本",
}

// NormalizeDocType 校验并标准化文档类型。
func NormalizeDocType(raw string) string {
	key := strings.TrimSpace(strings.ToLower(raw))
	if _, ok := ValidDocTypes[key]; ok {
		return key
	}
	return DocTypeTechnicalPlan
}

// NormalizeStatus 校验并标准化文档状态。
func NormalizeStatus(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case StatusDraft, StatusGenerating, StatusCandidate, StatusFinal, StatusArchived:
		return strings.TrimSpace(strings.ToLower(raw))
	default:
		return StatusDraft
	}
}

// NormalizeFormatMode 标准化明/暗标模式。
func NormalizeFormatMode(raw string) string {
	if strings.TrimSpace(strings.ToLower(raw)) == "blind" {
		return "blind"
	}
	return "open"
}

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

// SnapshotNode 方案目录与正文节点快照（与 variant.SnapshotNode 结构完全兼容）。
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

// OutlineSnapshot 完整工作副本快照结构。
type OutlineSnapshot struct {
	Audit     map[string]any                       `json:"audit,omitempty"`
	Reviewed  map[string]any                       `json:"reviewed,omitempty"`
	Config    *store.TechnicalPlanGenerationConfig `json:"config,omitempty"`
	Options   map[string]any                       `json:"options,omitempty"`
	Knowledge []string                             `json:"knowledge,omitempty"`
	Review    service.SchemeReview                 `json:"review"`

	OutlineProjectName     string                       `json:"outlineProjectName"`
	OutlineProjectOverview string                       `json:"outlineProjectOverview"`
	TargetPages            int32                        `json:"targetPages,omitempty"`
	WordControl            map[string]any               `json:"wordControl,omitempty"`
	Nodes                  []SnapshotNode               `json:"nodes"`
	Tree                   *service.OutlineData         `json:"tree,omitempty"`
	ContentSections        map[string]any               `json:"contentSections,omitempty"`
	AppliedOutline         json.RawMessage              `json:"appliedOutline,omitempty"`
	SchemeFacts            []any                        `json:"schemeFacts,omitempty"`
	SchemeFactsMode        string                       `json:"schemeFactsMode,omitempty"`
	FoundationReference    *service.FoundationReference `json:"foundationReference,omitempty"`
}

// ConsistencySummary 一致性风控统计摘要。
type ConsistencySummary struct {
	Total       int    `json:"total"`
	High        int    `json:"high"`
	Medium      int    `json:"medium"`
	Low         int    `json:"low"`
	SummaryText string `json:"summaryText,omitempty"`
}

// DocumentSummary 返回给前端的项目内方案/文本视图。
type DocumentSummary struct {
	ID                       string             `json:"id"`
	ProjectID                string             `json:"projectId"`
	Name                     string             `json:"name"`
	DocType                  string             `json:"docType"`
	DocTypeLabel             string             `json:"docTypeLabel"`
	Status                   string             `json:"status"`
	IsPrimary                bool               `json:"isPrimary"`
	IsActive                 bool               `json:"isActive"`
	ParentDocID              string             `json:"parentDocId,omitempty"`
	BidSectionID             string             `json:"bidSectionId,omitempty"`
	BidSectionTitle          string             `json:"bidSectionTitle,omitempty"`
	StrategyNote             string             `json:"strategyNote"`
	FocusPrompt              string             `json:"focusPrompt,omitempty"`
	BidFormatMode            string             `json:"bidFormatMode"`
	ServiceTier              string             `json:"serviceTier"`
	TargetPages              int32              `json:"targetPages"`
	Step                     string             `json:"step"`
	OutlineNodeCount         int                `json:"outlineNodeCount"`
	AiSectionCount           int                `json:"aiSectionCount"`
	ContentCount             int                `json:"contentCount"`
	TotalWords               int                `json:"totalWords"`
	EstimatedPages           int                `json:"estimatedPages"`
	HasExportedWord          bool               `json:"hasExportedWord"`
	LatestDocxAssetID        string             `json:"latestDocxAssetId,omitempty"`
	ConsistencySummary       ConsistencySummary `json:"consistencySummary"`
	ConsistencyIssueCount    int                `json:"consistencyIssueCount"`
	ConsistencyHighRiskCount int                `json:"consistencyHighRiskCount"`
	LatestScore              *float64           `json:"latestScore"`
	RunningTasks             int                `json:"runningTasks"`
	CreatedAt                string             `json:"createdAt"`
	UpdatedAt                string             `json:"updatedAt"`
}

// ListResult 返回项目内全部方案与文本。
type ListResult struct {
	Items            []DocumentSummary `json:"items"`
	ActiveDocumentID string            `json:"activeDocumentId"`
	CountsByType     map[string]int    `json:"countsByType"`
}

// CreateRequest 新建或克隆项目内方案/文本请求。
type CreateRequest struct {
	Mode            string `json:"mode"`        // "blank" | "clone"
	SourceDocID     string `json:"sourceDocId"` // clone 模式下的源文档 ID
	CopyContent     *bool  `json:"copyContent"` // clone 模式下是否连正文一起复制（默认 true）
	Name            string `json:"name"`
	DocType         string `json:"docType"`
	BidSectionID    string `json:"bidSectionId"`
	BidSectionTitle string `json:"bidSectionTitle"`
	StrategyNote    string `json:"strategyNote"`
	FocusPrompt     string `json:"focusPrompt"`
	BidFormatMode   string `json:"bidFormatMode"`
	ServiceTier     string `json:"serviceTier"`
	TargetPages     int32  `json:"targetPages"`
	Activate        *bool  `json:"activate"` // 创建后是否立即切入工作区（默认 true）
}

// UpdateRequest 更新方案/文本基础信息请求。
type UpdateRequest struct {
	Name            *string `json:"name"`
	DocType         *string `json:"docType"`
	Status          *string `json:"status"`
	BidSectionID    *string `json:"bidSectionId"`
	BidSectionTitle *string `json:"bidSectionTitle"`
	StrategyNote    *string `json:"strategyNote"`
	FocusPrompt     *string `json:"focusPrompt"`
	BidFormatMode   *string `json:"bidFormatMode"`
	ServiceTier     *string `json:"serviceTier"`
	TargetPages     *int32  `json:"targetPages"`
}

// ActivateResult 切换活跃方案后的响应。
type ActivateResult struct {
	Document      DocumentSummary    `json:"document"`
	TargetSection string             `json:"targetSection"` // "technical-plan" | "feasibility-report"
	State         *service.PlanState `json:"state,omitempty"`
}

package charts

import (
	"encoding/json"
	"time"
)

const (
	ChartTypeScheduleGantt   = "schedule_gantt"
	ChartTypeScheduleNetwork = "schedule_network"
	ChartTypeSiteLayout      = "site_layout"
)

// ValidChartType 校验图件类型是否受支持。
func ValidChartType(t string) bool {
	switch t {
	case ChartTypeScheduleGantt, ChartTypeScheduleNetwork, ChartTypeSiteLayout:
		return true
	default:
		return false
	}
}

// ScheduleTask 表示施工进度计划中的单条工序。
type ScheduleTask struct {
	ID           string   `json:"id"`
	Code         string   `json:"code"`
	Name         string   `json:"name"`
	Duration     int      `json:"duration"`
	Predecessors []string `json:"predecessors"`
	Group        string   `json:"group,omitempty"`
}

// ScheduleSpec 表示甘特图/双代号网络图的结构化数据模型（spec_json）。
type ScheduleSpec struct {
	TotalDurationDays int            `json:"totalDurationDays"`
	StartDate         string         `json:"startDate"`
	ViewMode          string         `json:"viewMode,omitempty"` // gantt | network | both
	Tasks             []ScheduleTask `json:"tasks"`
}

// SiteLayoutBackground 表示现场总平面布置图的底图配置。
type SiteLayoutBackground struct {
	AssetID   string  `json:"assetId,omitempty"`
	FileName  string  `json:"fileName,omitempty"`
	ImageURL  string  `json:"imageUrl,omitempty"`
	Width     int     `json:"width,omitempty"`
	Height    int     `json:"height,omitempty"`
	Opacity   float64 `json:"opacity,omitempty"`
	Scale     float64 `json:"scale,omitempty"`
	OffsetX   float64 `json:"offsetX,omitempty"`
	OffsetY   float64 `json:"offsetY,omitempty"`
	Contrast  float64 `json:"contrast,omitempty"`
	Grayscale bool    `json:"grayscale,omitempty"`
	Fit       string  `json:"fit,omitempty"` // contain | cover
}

// SiteLayoutElement 表示平面布置图上的单个施工图元标注。
type SiteLayoutElement struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
	Category string  `json:"category"` // facility | machinery | line | warning
	Label    string  `json:"label"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
	Rotation float64 `json:"rotation"`
	Scale    float64 `json:"scale,omitempty"`
	Radius   float64 `json:"radius,omitempty"`
	Color    string  `json:"color,omitempty"`
	Note     string  `json:"note,omitempty"`
}

// SiteLayoutSpec 表示现场总平面布置图的结构化数据模型（spec_json）。
type SiteLayoutSpec struct {
	CanvasWidth    int                  `json:"canvasWidth,omitempty"`
	CanvasHeight   int                  `json:"canvasHeight,omitempty"`
	Background     SiteLayoutBackground `json:"background"`
	Elements       []SiteLayoutElement  `json:"elements"`
	ShowLegend     *bool                `json:"showLegend,omitempty"`
	ShowNorthArrow *bool                `json:"showNorthArrow,omitempty"`
	ShowScaleBar   *bool                `json:"showScaleBar,omitempty"`
	ScaleLabel     string               `json:"scaleLabel,omitempty"`
}

// OutlineSectionOption 供图件编辑器下拉选择绑定的标书章节。
type OutlineSectionOption struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Title  string `json:"title"`
	Level  int    `json:"level"`
	IsLeaf bool   `json:"isLeaf"`
}

// EngineeringChartDTO 返回给前端的图件完整描述。
type EngineeringChartDTO struct {
	ID              string          `json:"id"`
	ProjectID       string          `json:"projectId"`
	ChartType       string          `json:"chartType"`
	Title           string          `json:"title"`
	SectionID       string          `json:"sectionId"`
	SectionTitle    string          `json:"sectionTitle,omitempty"`
	Grayscale       bool            `json:"grayscale"`
	Spec            json.RawMessage `json:"spec"`
	RenderedAssetID string          `json:"renderedAssetId,omitempty"`
	ThumbnailURL    string          `json:"thumbnailUrl,omitempty"`
	CreatedAt       time.Time       `json:"createdAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

// ListResult GET /api/charts/list 响应体。
type ListResult struct {
	Items              []EngineeringChartDTO  `json:"items"`
	LockedDurationDays int                    `json:"lockedDurationDays"`
	BidFormatMode      string                 `json:"bidFormatMode"`
	OutlineSections    []OutlineSectionOption `json:"outlineSections"`
}

// SaveRequest POST /api/charts/save 请求体。
type SaveRequest struct {
	ID        string          `json:"id,omitempty"`
	ChartType string          `json:"chartType"`
	Title     string          `json:"title"`
	SectionID string          `json:"sectionId"`
	Grayscale *bool           `json:"grayscale,omitempty"`
	Spec      json.RawMessage `json:"spec"`
}

// AIInitScheduleRequest POST /api/charts/ai-init-schedule 请求体。
type AIInitScheduleRequest struct {
	TotalDurationDays int    `json:"totalDurationDays,omitempty"`
	StartDate         string `json:"startDate,omitempty"`
	CustomPrompt      string `json:"customPrompt,omitempty"`
}

// AIInitScheduleResult POST /api/charts/ai-init-schedule 响应体。
type AIInitScheduleResult struct {
	TotalDurationDays  int            `json:"totalDurationDays"`
	LockedDurationDays int            `json:"lockedDurationDays"`
	StartDate          string         `json:"startDate"`
	Tasks              []ScheduleTask `json:"tasks"`
	CriticalPathIDs    []string       `json:"criticalPathIds"`
	CriticalPathCodes  []string       `json:"criticalPathCodes"`
	ModelName          string         `json:"modelName,omitempty"`
}

// RenderRequest POST /api/charts/:id/render 请求体（可选携带前端导出的高清 PNG）。
type RenderRequest struct {
	PNGBase64    string `json:"pngBase64,omitempty"`
	ImageDataURL string `json:"imageDataUrl,omitempty"`
	Grayscale    *bool  `json:"grayscale,omitempty"`
}

// RenderResult 渲染结果。
type RenderResult struct {
	Chart    EngineeringChartDTO `json:"chart"`
	AssetID  string              `json:"assetId"`
	ImageURL string              `json:"imageUrl"`
	Width    int                 `json:"width"`
	Height   int                 `json:"height"`
}

// BasemapUploadResult 底图上传结果。
type BasemapUploadResult struct {
	AssetID  string `json:"assetId"`
	FileName string `json:"fileName"`
	ImageURL string `json:"imageUrl"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// ExportChartImage 用于 DOCX 导出与 PDF 预览的已就绪图件二进制。
type ExportChartImage struct {
	ChartID   string
	ChartType string
	Title     string
	SectionID string
	AssetRef  string
	PNGBytes  []byte
	Width     int
	Height    int
	Grayscale bool
}

package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"milobid-web/internal/http/httpx"
)

// CompilationRules is scoped to a confirmed lot. Missing rules retain legacy behavior.
type CompilationRules struct {
	BodyFont   string `json:"bodyFont,omitempty"`
	BodySize   string `json:"bodySize,omitempty"`
	LinePoints int    `json:"linePoints,omitempty"`
	NoHeader   bool   `json:"noHeader,omitempty"`
	NoFooter   bool   `json:"noFooter,omitempty"`
	NoNumber   bool   `json:"noNumber,omitempty"`

	Format        string    `json:"format"`
	Monochrome    bool      `json:"monochrome"`
	PageLimit     int32     `json:"pageLimit"`
	Duration      int       `json:"duration"`
	DurationLimit bool      `json:"durationLimit"`
	Layout        string    `json:"layout"`
	Source        string    `json:"source"`
	Risks         []BidRisk `json:"risks"`
}
type BidRisk struct {
	Text      string `json:"text"`
	Effect    string `json:"effect"`
	Scope     string `json:"scope"`
	Reference string `json:"reference"`
}

func (r *CompilationRules) validate() error {
	if r == nil || r.LinePoints < 0 || r.LinePoints > 200 || len(r.BodyFont) > 100 || len(r.BodySize) > 32 || (r.Format != "open" && r.Format != "blind") || r.PageLimit < 0 || r.PageLimit > 2000 || r.Duration < 0 || r.Duration > 36500 || len(r.Risks) > 500 || len(r.Layout) > 60000 || len(r.Source) > 3000 {
		return httpx.BadRequest("请核实明暗标、工期和页数限制")
	}
	for _, v := range r.Risks {
		if strings.TrimSpace(v.Text) == "" || len(v.Text) > 12000 || len(v.Reference) > 3000 || (v.Scope != "技术标" && v.Scope != "商务或线下" && v.Scope != "不适用") || (v.Effect != "否决投标" && v.Effect != "技术分归零" && v.Effect != "扣分" && v.Effect != "需复核") {
			return httpx.BadRequest("请核对风险条款、后果与适用范围")
		}
	}
	return nil
}

func (f ProjectFoundation) ApplyFormat(mode string, pages int32) (string, int32) {
	if r := f.Rules; r != nil {
		mode = r.Format
		if r.PageLimit > 0 && (pages <= 0 || pages > r.PageLimit) {
			pages = r.PageLimit
		}
	}
	return normalizeBidFormatMode(mode), min(max(pages, 0), 2000)
}

func PageBudget(pages, section int32) (int32, int32) {
	if pages <= 0 {
		return 0, 0
	}
	if section <= 0 {
		section = 3000
	}
	target := float64(min(pages, 2000)) * 650
	if target < float64(section)*2 {
		return int32(math.Round(target * .9)), int32(math.Round(target * 1.1))
	}
	lo := max(section, int32(math.Round(target*.9/1000))*1000)
	return lo, max(lo+section, int32(math.Round(target*1.1/1000))*1000)
}

func (s *PlanState) Monochrome() bool {
	if r := s.ProjectFoundation.Rules; r != nil {
		return r.Monochrome
	}
	return s.BidFormatMode == "blind"
}
func (s *PlanState) SameLot() bool {
	if !s.DocumentFoundation.Matches(s.ProjectFoundation) {
		return false
	}
	if s.DocumentType != "technical_plan" || s.DocumentID == "" {
		return true
	}
	return s.DocumentLot == s.ProjectFoundation.SectionID && s.DocumentLotTitle == s.ProjectFoundation.SectionTitle
}

func (s *PlanState) readDocumentScope(extra map[string]any) {
	if ref, ok := extra["documentFoundation"].(map[string]any); ok {
		s.DocumentFoundation.Revision, _ = ref["revision"].(string)
		s.DocumentFoundation.SectionID, _ = ref["sectionId"].(string)
		s.DocumentFoundation.SectionTitle, _ = ref["sectionTitle"].(string)
	}
	active, _ := extra["activeDocument"].(map[string]any)
	s.DocumentID, _ = active["id"].(string)
	s.DocumentType, _ = active["docType"].(string)
	s.DocumentLot, _ = active["sectionId"].(string)
	s.DocumentLotTitle, _ = active["sectionTitle"].(string)
	if s.DocumentLot == "" && s.DocumentFoundation.Revision != "" {
		s.DocumentLot, s.DocumentLotTitle = s.DocumentFoundation.SectionID, s.DocumentFoundation.SectionTitle
	}
}
func (s *PlanState) applyCompilation(extra map[string]any) {
	s.readDocumentScope(extra)
	if raw, ok := extra["schemeReview"]; ok {
		data, _ := json.Marshal(raw)
		_ = json.Unmarshal(data, &s.SchemeReview)
	}
	if !s.SameLot() || s.DocumentType == "business_response" || s.OutlineMode == "standalone-business" {
		return
	}
	s.BidFormatMode, s.TargetPages = s.ProjectFoundation.ApplyFormat(s.BidFormatMode, s.TargetPages)
	if s.TargetPages > 0 {
		section, _ := s.OutlineWordControlOptions["sectionWords"].(int32)
		lo, hi := PageBudget(s.TargetPages, section)
		s.OutlineWordControlOptions["minimumWords"] = lo
		s.OutlineWordControlOptions["maximumWords"] = hi
	}
	if s.BidFormatMode == "blind" || s.Monochrome() {
		s.ContentGenerationOptions["layoutCheck"] = true
	}
}

// CompilationInstructions also reaches per-section generation and repair prompts.
func (s *PlanState) CompilationInstructions() string {
	if s.OutlineMode == "standalone-business" {
		return ""
	}
	var b strings.Builder
	if s.BidFormatMode == "blind" {
		b.WriteString("\n技术册采用暗标。正文、标题、图表和引用资料均不得显示投标单位、个人姓名、联系方式、标志或可识别投标人的业绩。用岗位和职责代替真实身份。")
	}
	if s.Monochrome() {
		b.WriteString("\n所有技术图表、文字和配图限黑白或灰度。")
	}
	if r := s.ProjectFoundation.Rules; r != nil {
		if r.Duration > 0 {
			op := "固定为"
			if r.DurationLimit {
				op = "不得超过"
			}
			fmt.Fprintf(&b, "\n已核实工期%s%d日历天，优先于资料中的旧值。", op, r.Duration)
		}
		if r.PageLimit > 0 {
			fmt.Fprintf(&b, "\n技术标不得超过%d页。", r.PageLimit)
		}
		if r.Layout != "" {
			fmt.Fprintf(&b, "\n编制格式要求：%s", r.Layout)
		}
		for _, risk := range r.Risks {
			if risk.Scope == "技术标" {
				fmt.Fprintf(&b, "\n%s风险：%s", risk.Effect, risk.Text)
			}
		}
	}
	if s.SchemeReview.Duration > 0 {
		fmt.Fprintf(&b, "\n本方案承诺工期%d日历天，正文和进度计划保持一致。", s.SchemeReview.Duration)
	}
	if s.SchemeReview.Focus != "" {
		fmt.Fprintf(&b, "\n本方案编写重点：%s", s.SchemeReview.Focus)
	}
	return b.String()
}

type SchemeReview struct {
	Duration int                 `json:"duration"`
	Focus    string              `json:"focus"`
	Links    map[string][]string `json:"links"`
}

func (st *PlanState) CheckDuration(days int) error {
	if days < 0 || days > 36500 {
		return httpx.BadRequest("工期需在 1 至 36500 天之间")
	}
	if r := st.ProjectFoundation.Rules; r != nil && r.Duration > 0 && days > 0 && (days > r.Duration || (!r.DurationLimit && days != r.Duration)) {
		return httpx.BadRequest("方案工期与本标段已确认的工期要求冲突，请调整承诺工期")
	}
	return nil
}

// CompilationFormat overlays only explicitly confirmed settings and leaves the saved template untouched.
func (s *PlanState) CompilationFormat(base json.RawMessage) json.RawMessage {
	r := s.ProjectFoundation.Rules
	if r == nil || s.OutlineMode == "standalone-business" || s.DocumentType == "business_response" {
		return base
	}
	var format map[string]any
	if len(base) > 0 && json.Unmarshal(base, &format) != nil {
		return base
	}
	if format == nil {
		format = map[string]any{}
	}
	page, _ := format["page"].(map[string]any)
	if page == nil {
		page = map[string]any{}
	}
	if r.NoHeader {
		page["header_enabled"] = false
		page["header_text"] = ""
		page["header_badge_text"] = ""
	}
	if r.NoFooter {
		page["footer_enabled"] = false
		page["footer_text"] = ""
	}
	if r.NoNumber || r.NoFooter {
		page["page_number_enabled"] = false
	}
	body, _ := format["body_text"].(map[string]any)
	if body == nil {
		body = map[string]any{}
	}
	if r.BodyFont != "" {
		body["font"] = r.BodyFont
	}
	if r.BodySize != "" {
		body["size"] = r.BodySize
	}
	if r.LinePoints > 0 {
		body["line_spacing_mode"] = "exact"
		body["line_spacing_value"] = r.LinePoints
	}
	if len(page)+len(body) == 0 {
		return base
	}
	format["body_text"] = body
	format["page"] = page
	data, err := json.Marshal(format)
	if err != nil {
		return base
	}
	return data
}

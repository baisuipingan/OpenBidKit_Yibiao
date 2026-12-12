package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/bidsection"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

type ProjectFoundation struct {
	Rules                     *CompilationRules `json:"rules,omitempty"`
	Facts                     string            `json:"facts"`
	Revision                  string            `json:"revision"`
	ConfirmedRevision         string            `json:"confirmedRevision"`
	ConfirmedAt               string            `json:"confirmedAt"`
	SectionID                 string            `json:"sectionId"`
	SectionTitle              string            `json:"sectionTitle"`
	HasMaterials              bool              `json:"hasMaterials"`
	ScopeReady                bool              `json:"scopeReady"`
	AnalysisReady             bool              `json:"analysisReady"`
	AnalysisRevision          string            `json:"analysisRevision"`
	AnalysisConfirmed         bool              `json:"analysisConfirmed"`
	ReviewRequired            bool              `json:"reviewRequired"`
	MaterialsUpdatedForDrafts bool              `json:"materialsUpdatedForDrafts"`

	analysisConfirmedRevision string
	MissingAnalysis           []string `json:"missingAnalysis"`
}

func (f ProjectFoundation) Ready() bool {
	return f.HasMaterials && f.ScopeReady && f.AnalysisConfirmed && f.Facts != "" &&
		f.ConfirmedRevision == f.Revision
}

func (f ProjectFoundation) sectionKey() string {
	if f.SectionID == "" {
		return ""
	}
	return f.SectionID + ":" + f.SectionTitle
}

type FoundationReference struct {
	Revision     string `json:"revision"`
	SectionID    string `json:"sectionId"`
	SectionTitle string `json:"sectionTitle"`
}

func (ref FoundationReference) Matches(f ProjectFoundation) bool {
	return ref.Revision == "" || (ref.SectionID == f.SectionID && ref.SectionTitle == f.SectionTitle)
}

func (st *PlanState) ConfirmedBidRequirements() string {
	var result strings.Builder
	for _, id := range []string{"techRequirements", "businessScoring", "discardedBids", "responseFileRequirements"} {
		item, _ := st.BidAnalysisTasks[id].(map[string]any)
		label, _ := item["label"].(string)
		body, _ := item["content"].(string)
		if body != "" {
			fmt.Fprintf(&result, "## %s\n\n%s\n\n", label, body)
		}
	}
	points := st.ReviewedTechnicalScoringPoints()
	if len(points) > 0 {
		result.WriteString("## 技术评分点及权重\n\n")
		for _, point := range points {
			weight := "未单列分值"
			if point.Weight != nil {
				weight = fmt.Sprintf("%g 分", *point.Weight)
			}
			fmt.Fprintf(&result, "- %s（%s）%s\n", point.Title, weight, point.Requirement)
		}
	}
	if st.TechnicalScoring != nil && st.TechnicalScoring.Rules != "" {
		fmt.Fprintf(&result, "\n## 技术评分扣分与归零规则\n\n%s\n", st.TechnicalScoring.Rules)
	}
	return result.String() + st.CompilationInstructions()
}

var foundationAnalysis = []string{
	"projectOverview", "projectInfo", "partAInfo", "deliveryAndServiceRequirements",
	"responseFileRequirements", "techRequirements", "businessScoring", "discardedBids",
}

func readProjectFoundation(meta store.TechnicalPlanMetum, cfg store.TechnicalPlanGenerationConfig, extra map[string]any, files []TenderFile) ProjectFoundation {
	scope := cfg.BidSectionMode
	scopeReady := scope != "multiple" && meta.SelectedSectionID == ""
	if scope == "multiple" && meta.SelectedSectionID != "" && meta.BidSectionExtractionStatus == "success" {
		var sections []bidsection.Section
		_ = json.Unmarshal(meta.BidSections, &sections)
		for _, section := range sections {
			if section.ID == meta.SelectedSectionID && section.Title == meta.SelectedSectionTitle {
				scopeReady = true
				break
			}
		}
	}
	if enabled, _ := extra["bidSectionAutoEnabled"].(bool); enabled {
		auto, _ := extra["bidSectionAutoResult"].(map[string]any)
		hash := meta.TenderOriginalMarkdownHash
		if hash == "" {
			hash = meta.TenderMarkdownHash
		}
		scopeReady = scopeReady && auto["originalHash"] == hash && auto["mode"] == scope
	}
	extraction, _ := extra["bidSectionExtractionTask"].(map[string]any)
	if extraction["status"] == "running" || extraction["status"] == "pausing" {
		scopeReady = false
	}
	// Historical imports may only have a combined tender asset.
	hasTender := len(files) == 0 && originalTenderAssetName(meta) != ""
	for _, file := range files {
		if file.DocRole == "tender" {
			hasTender = true
			break
		}
	}
	f := ProjectFoundation{
		HasMaterials: hasTender,
		SectionID:    meta.SelectedSectionID, SectionTitle: meta.SelectedSectionTitle,
		ScopeReady: scopeReady, MissingAnalysis: []string{},
	}
	bySection, _ := extra["projectFoundation"].(map[string]any)
	saved, _ := bySection[f.sectionKey()].(map[string]any)
	if val := saved["rules"]; val != nil {
		raw, _ := json.Marshal(val)
		_ = json.Unmarshal(raw, &f.Rules)
	}
	f.Facts, _ = saved["facts"].(string)
	f.ConfirmedRevision, _ = saved["confirmedRevision"].(string)
	f.ConfirmedAt, _ = saved["confirmedAt"].(string)
	f.analysisConfirmedRevision, _ = saved["analysisConfirmedRevision"].(string)
	f.refreshRevision(meta, extra, files)
	f.MaterialsUpdatedForDrafts, _ = extra["materialsUpdatedForDrafts"].(bool)
	f.ReviewRequired = (f.MaterialsUpdatedForDrafts || f.ConfirmedAt != "") && !f.Ready()
	if f.SectionID == "" && !f.ScopeReady && !f.ReviewRequired {
		// Updated tender sources can invalidate the current lot before the user reselects it.
		for _, raw := range bySection {
			previous, _ := raw.(map[string]any)
			if confirmed, _ := previous["confirmedAt"].(string); confirmed != "" {
				f.ReviewRequired = true
				break
			}
		}
	}
	return f
}

func (f *ProjectFoundation) refreshRevision(meta store.TechnicalPlanMetum, extra map[string]any, files []TenderFile) {
	tasks, _ := extra["bidAnalysisTasks"].(map[string]any)
	f.MissingAnalysis = f.MissingAnalysis[:0]
	results := make(map[string]string, len(tasks))
	for id, value := range tasks {
		task, _ := value.(map[string]any)
		content, _ := task["content"].(string)
		if task["status"] == "success" && strings.TrimSpace(content) != "" {
			results[id] = content
		}
	}
	for _, id := range foundationAnalysis {
		if results[id] == "" {
			f.MissingAnalysis = append(f.MissingAnalysis, id)
		}
	}
	task, _ := extra["bidAnalysisTask"].(map[string]any)
	f.AnalysisReady = len(f.MissingAnalysis) == 0 && task["status"] != "running" && task["status"] != "pausing"
	sources := make([][3]string, 0, len(files))
	for _, file := range files {
		sources = append(sources, [3]string{file.ID, file.ContentHash, file.DocRole})
	}
	basis := []any{
		meta.TenderOriginalMarkdownHash, meta.TenderMarkdownHash, f.SectionID, f.SectionTitle, f.ScopeReady,
		sources, results, extra["scoringPoints"],
	}
	analysis, _ := json.Marshal(basis)
	f.AnalysisRevision = storage.HashBytes(analysis)
	if f.Rules != nil {
		basis = append(basis, f.Rules)
	}
	input, _ := json.Marshal(append(basis, f.Facts))
	f.Revision = storage.HashBytes(input)
	// A previously confirmed foundation already includes a review of the same analysis.
	f.AnalysisConfirmed = f.HasMaterials && f.ScopeReady && f.AnalysisReady &&
		(f.analysisConfirmedRevision == f.AnalysisRevision || f.ConfirmedRevision == f.Revision)
}

func (s *TechnicalPlanService) SaveTechnicalScoringPoints(ctx context.Context, tenantID, projectID, revision string, points []any) error {
	return s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, _ *artifact.Service, scope storage.Scope) error {
		extra := map[string]any{}
		if err := json.Unmarshal(meta.Extra, &extra); err != nil {
			return err
		}
		task, _ := extra["bidAnalysisTask"].(map[string]any)
		if task["status"] == "running" || task["status"] == "pausing" {
			return httpx.Conflict("SCORING_CHANGED", "招标文件正在解析，请在解析完成后核对评分点")
		}
		if revision != "" {
			cfg, err := s.q.WithTx(tx).EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{
				ProjectID: meta.ProjectID, TenantID: meta.TenantID,
			})
			if err != nil {
				return err
			}
			f := readProjectFoundation(meta, cfg, extra, parseTenderFiles(meta.TenderFiles, meta))
			if revision != f.AnalysisRevision {
				return httpx.Conflict("SCORING_CHANGED", "评分依据已更新，请刷新后重新核对评分点")
			}
		}
		raw, err := json.Marshal(points)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{scoringPoints}', $3::jsonb, true), updated_at = now()
WHERE project_id = $1 AND tenant_id = $2`, scope.ProjectID, scope.TenantID, raw)
		return err
	})
}

func (s *TechnicalPlanService) SaveProjectFoundation(ctx context.Context, tenantID, projectID, revision, facts string, confirm bool) error {
	return s.saveProjectFoundation(ctx, tenantID, projectID, revision, facts, confirm, false, nil)
}

func (s *TechnicalPlanService) ConfirmProjectAnalysis(ctx context.Context, tenantID, projectID, revision string) error {
	return s.saveProjectFoundation(ctx, tenantID, projectID, revision, "", false, true, nil)
}

func (s *TechnicalPlanService) ConfirmCompilation(ctx context.Context, tenantID, projectID, revision, facts string, rules *CompilationRules) error {
	if err := rules.validate(); err != nil {
		return err
	}
	return s.saveProjectFoundation(ctx, tenantID, projectID, revision, facts, true, true, rules)
}

func (s *TechnicalPlanService) saveProjectFoundation(ctx context.Context, tenantID, projectID, revision, facts string, confirm, confirmAnalysis bool, rules *CompilationRules) error {
	facts = strings.TrimSpace(facts)
	if utf8.RuneCountInString(facts) > 30000 {
		return httpx.BadRequest("工程事实底账最多支持 30000 字")
	}
	return s.mutateTender(ctx, tenantID, projectID, func(tx pgx.Tx, meta store.TechnicalPlanMetum, _ *artifact.Service, scope storage.Scope) error {
		cfg, err := s.q.WithTx(tx).EnsureGenerationConfig(ctx, store.EnsureGenerationConfigParams{
			ProjectID: meta.ProjectID, TenantID: meta.TenantID,
		})
		if err != nil {
			return err
		}
		extra := map[string]any{}
		if err := json.Unmarshal(meta.Extra, &extra); err != nil {
			return fmt.Errorf("读取项目底料: %w", err)
		}
		files := parseTenderFiles(meta.TenderFiles, meta)
		f := readProjectFoundation(meta, cfg, extra, files)
		expected := f.Revision
		if confirmAnalysis && !confirm {
			expected = f.AnalysisRevision
		}
		if revision != expected {
			return httpx.Conflict("FOUNDATION_CHANGED", "项目底料已更新，请刷新后核对再保存")
		}
		if confirmAnalysis && (!f.HasMaterials || !f.ScopeReady || !f.AnalysisReady) {
			return httpx.BadRequest("请先上传招标文件、确认投标范围，并完成评分办法与废标项解析")
		}
		patch := map[string]any{}
		if confirmAnalysis {
			tasks, _ := extra["bidAnalysisTasks"].(map[string]any)
			saved, _ := extra["scoringPoints"].([]any)
			state := PlanState{TechnicalScoring: DeriveTechnicalScoring(tasks), ScoringPoints: saved}
			if err := state.ValidateTechnicalScoring(); err != nil {
				return httpx.BadRequest(err.Error())
			}
			if saved == nil && state.TechnicalScoring != nil && len(state.TechnicalScoring.Points) > 0 {
				// Keep the reviewed points as a snapshot when later runs produce new candidates.
				points := make([]map[string]any, 0, len(state.TechnicalScoring.Points))
				for _, point := range state.TechnicalScoring.Points {
					points = append(points, map[string]any{
						"id": point.ID, "title": point.Title, "weight": point.Weight,
						"requirement": point.Requirement, "reference": point.Reference, "source": point.Source,
					})
				}
				extra["scoringPoints"], patch["scoringPoints"] = points, points
				f.refreshRevision(meta, extra, files)
			}
		}
		if !confirmAnalysis && !f.AnalysisConfirmed {
			return httpx.BadRequest("请先核对并确认评分办法与废标项，再填写工程事实底账")
		}
		if confirm && facts == "" {
			return httpx.BadRequest("请先填写工程事实底账")
		}
		if confirmAnalysis || f.AnalysisConfirmed {
			f.analysisConfirmedRevision = f.AnalysisRevision
		}
		if rules != nil {
			f.Rules = rules
		}
		if !confirmAnalysis || confirm {
			f.Facts = facts
		}
		if confirm {
			f.refreshRevision(meta, extra, files)
			f.ConfirmedRevision = f.Revision
			f.ConfirmedAt = time.Now().UTC().Format(time.RFC3339)
		}
		bySection, _ := extra["projectFoundation"].(map[string]any)
		if bySection == nil {
			bySection = map[string]any{}
		}
		bySection[f.sectionKey()] = map[string]any{
			"rules": f.Rules,
			"facts": f.Facts, "confirmedRevision": f.ConfirmedRevision, "confirmedAt": f.ConfirmedAt,
			"analysisConfirmedRevision": f.analysisConfirmedRevision,
		}
		patch["projectFoundation"] = bySection
		raw, err := json.Marshal(patch)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = extra || $3::jsonb, updated_at = now()
WHERE project_id = $1 AND tenant_id = $2`, scope.ProjectID, scope.TenantID, raw)
		return err
	})
}

func (s *TechnicalPlanService) ReviewProjectFoundation(ctx context.Context, tenantID, projectID, revision string) error {
	state, err := s.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	if !state.ProjectFoundation.Ready() || revision != state.ProjectFoundation.Revision {
		return httpx.Conflict("FOUNDATION_CHANGED", "当前项目底料有更新，请重新核对")
	}
	if err := state.ValidateDocumentFoundation(); err != nil {
		return err
	}
	if state.OutlineData == nil {
		return httpx.BadRequest("请先生成方案大纲")
	}
	tid, pid, err := s.resolve(tenantID, projectID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(state.ProjectFoundation.Reference())
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(extra, '{documentFoundation}', $3::jsonb, true), updated_at = now()
WHERE project_id = $1 AND tenant_id = $2`, pid, tid, raw)
	return err
}

func (f ProjectFoundation) Reference() FoundationReference {
	return FoundationReference{Revision: f.Revision, SectionID: f.SectionID, SectionTitle: f.SectionTitle}
}

func (st *PlanState) ValidateCurrentDraft() error {
	if err := st.ValidateDocumentFoundation(); err != nil {
		return err
	}
	if st.DocumentType == "technical_plan" && st.DocumentFoundation.Revision != "" && st.DocumentFoundation.Revision != st.ProjectFoundation.Revision {
		return httpx.Conflict("FOUNDATION_CHANGED", "请先复核已有大纲和正文，再按最新要求继续生成")
	}
	return nil
}

func (st *PlanState) ValidateDocumentFoundation() error {
	if err := st.CheckDuration(st.SchemeReview.Duration); err != nil {
		return err
	}
	if !st.SameLot() {
		return httpx.Conflict("DOCUMENT_SCOPE_CHANGED", "当前方案属于另一标段，请先在项目看板切回该标段")
	}
	if st.DocumentFoundation.Revision != "" && !st.ProjectFoundation.Ready() {
		return httpx.Conflict("FOUNDATION_NOT_CONFIRMED", "项目底料有更新，请先在项目看板重新确认")
	}
	return nil
}

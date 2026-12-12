package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/qualityfield"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/store"
)

type DeliveryConfirmation struct {
	Asset    string   `json:"confirmAsset"`
	Verified []string `json:"verified"`
	Reviewer string   `json:"-"`
}

type DeliveryCheck struct {
	Detected      []deliveryIssue      `json:"detectedIssues,omitempty"`
	Fields        []qualityfield.Field `json:"fields,omitempty"`
	WordFields    []qualityfield.Field `json:"wordFields,omitempty"`
	FieldsScanned bool                 `json:"fieldsScanned,omitempty"`
	OpenIssues    int                  `json:"openIssues"`
	ReviewedAt    string               `json:"reviewedAt,omitempty"`
	ReviewedBy    string               `json:"reviewedBy,omitempty"`
	Verified      []string             `json:"verified,omitempty"`
	AssetID       string               `json:"assetId"`
	FileName      string               `json:"fileName"`
	Revision      string               `json:"revision"`
	Warnings      []string             `json:"warnings"`
	Blockers      []string             `json:"blockers"`
	Pages         int                  `json:"pages"`
	Final         bool                 `json:"final"`
	Stale         bool                 `json:"stale"`
	Evidence      map[string][]string  `json:"evidence"`
}

func (st *PlanState) deliveryBasis(charts []store.EngineeringChart, template json.RawMessage) string {
	inputs := []any{st.DocumentID, st.ProjectFoundation.Revision, st.DocumentFoundation,
		st.Outline, st.SchemeReview, st.GlobalFacts, st.BidFormatMode, st.OutlineMode, st.TargetPages,
		st.ExportTemplateScope, st.ExportTemplateID, st.ContentGenerationOptions, st.OutlineWordControlOptions, charts, template}
	if st.BusinessTemplateRevision != "" {
		inputs = append(inputs, st.BusinessTemplateRevision)
	}
	raw, _ := json.Marshal(inputs)
	return storage.HashBytes(raw)
}

func (s *TechnicalPlanService) DeliveryBasis(ctx context.Context, tenant, project string, st *PlanState) (string, []store.EngineeringChart, error) {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return "", nil, err
	}
	charts, err := s.q.ListEngineeringCharts(ctx, tid, pid)
	if err != nil {
		return "", nil, err
	}
	var template json.RawMessage
	if st.ExportTemplateID != "" {
		id, e := uuid.Parse(st.ExportTemplateID)
		if e != nil {
			return "", nil, e
		}
		row, e := s.q.GetExportTemplate(ctx, store.GetExportTemplateParams{ID: id, TenantID: tid})
		if e != nil {
			return "", nil, e
		}
		template = row.Config
	}
	return st.deliveryBasis(charts, template), charts, nil
}

func (check *DeliveryCheck) inspect(st *PlanState, charts []store.EngineeringChart) {
	check.Evidence = map[string][]string{}
	if !st.ProjectFoundation.Ready() || st.ValidateDocumentFoundation() != nil || (st.DocumentFoundation.Revision != "" && st.DocumentFoundation.Revision != st.ProjectFoundation.Revision) {
		check.Blockers = append(check.Blockers, "本方案尚未复核当前标段的最新要求")
	}
	if err := st.CheckDuration(st.SchemeReview.Duration); err != nil {
		check.Blockers = append(check.Blockers, "承诺工期与招标要求冲突")
	}
	days := st.SchemeReview.Duration
	if r := st.ProjectFoundation.Rules; r != nil {
		if days == 0 && !r.DurationLimit {
			days = r.Duration
		}
		if r.PageLimit > 0 && check.Pages > int(r.PageLimit) {
			check.Blockers = append(check.Blockers, "整本页数超过本标段上限，请调整篇幅或核实计页规则")
		}
	}
	for _, c := range charts {
		if c.SectionID == "" || !strings.HasPrefix(c.ChartType, "schedule_") {
			continue
		}
		var schedule struct {
			Days int `json:"totalDurationDays"`
		}
		_ = json.Unmarshal(c.SpecJSON, &schedule)
		if (days > 0 && schedule.Days != days) || st.CheckDuration(schedule.Days) != nil {
			check.Blockers = append(check.Blockers, fmt.Sprintf("进度图《%s》为 %d 天，与确认的工期不一致", c.Title, schedule.Days))
		}
	}
	responses := st.ChapterResponses(0)
	for _, n := range st.Outline {
		response, isLeaf := responses[n.NodeID]
		if !isLeaf {
			continue
		}
		if strings.TrimSpace(n.Content) == "" {
			check.Blockers = append(check.Blockers, "尚未编写："+n.Title)
			continue
		}
		for _, point := range response.Points {
			check.Evidence[point.ID] = append(check.Evidence[point.ID], n.Title)
		}
	}
	for _, w := range check.Warnings {
		if strings.Contains(w, "存在批注或修订") || strings.Contains(w, "处“待填写”") {
			check.Blockers = append(check.Blockers, w)
		}
	}
}

func (s *TechnicalPlanService) RecordDelivery(ctx context.Context, tenant, project string, st *PlanState, check DeliveryCheck, charts []store.EngineeringChart) error {
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return err
	}
	did, err := uuid.Parse(st.DocumentID)
	if err != nil {
		return err
	}
	check.inspect(st, charts)
	raw, err := json.Marshal(check)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE bid_documents SET extra=jsonb_set(extra,'{deliveryCheck}',$4::jsonb,true),
 status=CASE WHEN status='final' THEN 'candidate' ELSE status END
 WHERE tenant_id=$1 AND project_id=$2 AND id=$3 AND latest_docx_asset_id::text=$5 AND deleted_at IS NULL`, tid, pid, did, raw, check.AssetID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return httpx.BadRequest("方案已切换，请重新合成检查稿")
	}
	return nil
}

// Require the same set of declarations as the checklist for this exact asset.
func (check DeliveryCheck) requiredItems(st *PlanState) []string {
	items := []string{"layout"}
	if st.BidFormatMode == "blind" {
		items = append(items, "blind")
	}
	if r := st.ProjectFoundation.Rules; r != nil {
		idx := 0
		for _, risk := range r.Risks {
			if risk.Scope != "不适用" {
				items = append(items, fmt.Sprintf("risk%d", idx))
				idx++
			}
		}
	}
	for i := range check.Warnings {
		items = append(items, fmt.Sprintf("warning%d", i))
	}
	for _, point := range st.ReviewedTechnicalScoringPoints() {
		items = append(items, "score:"+point.ID)
	}
	return items
}

func (check *DeliveryCheck) verify(st *PlanState, confirmation DeliveryConfirmation) error {
	provided := make(map[string]bool)
	for _, id := range confirmation.Verified {
		provided[id] = true
	}
	required := check.requiredItems(st)
	for _, id := range required {
		if !provided[id] {
			return httpx.BadRequest("请逐项核对评分响应、风险和版式后再定稿")
		}
	}
	check.Verified = required
	check.ReviewedBy = confirmation.Reviewer
	check.ReviewedAt = time.Now().UTC().Format(time.RFC3339)
	return nil
}

// ReviewDelivery always re-reads both the current inputs and the exact exported asset.
func (s *TechnicalPlanService) ReviewDelivery(ctx context.Context, tenant, project, document string, confirmation DeliveryConfirmation) (DeliveryCheck, error) {
	confirmAsset := confirmation.Asset
	var check DeliveryCheck
	st, err := s.LoadState(ctx, tenant, project)
	if err != nil {
		return check, err
	}
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return check, err
	}
	active, err := s.q.GetActiveDocumentID(ctx, tid, pid)
	if err != nil {
		return check, err
	}
	if active == nil {
		return check, httpx.BadRequest("请先打开技术标方案")
	}
	if document != "" && document != active.String() {
		return check, httpx.BadRequest("当前方案已切换，请刷新")
	}
	doc, err := s.q.GetBidDocument(ctx, tid, pid, *active)
	if err != nil {
		return check, err
	}
	var extra struct {
		Check DeliveryCheck `json:"deliveryCheck"`
	}
	if err = json.Unmarshal(doc.Extra, &extra); err != nil {
		return check, err
	}
	check = extra.Check
	if check.AssetID != "" {
		revision, _, e := s.DeliveryBasis(ctx, tenant, project, st)
		check.Stale = st.DocumentID != active.String() || e != nil || check.Revision != revision || doc.LatestDocxAssetID == nil || doc.LatestDocxAssetID.String() != check.AssetID || !st.ProjectFoundation.Ready()
	}
	if st.DocumentID != active.String() {
		return check, httpx.BadRequest("当前方案已切换，请刷新")
	}
	check.Fields = pendingSource(st)
	if check.AssetID != "" && !check.Stale {
		if !check.FieldsScanned && s.artifacts != nil {
			r, a, e := s.artifacts.GetByID(ctx, tenant, check.AssetID)
			if e == nil {
				defer r.Close()
				if a.Scope.ProjectID == project && a.Kind == "export" && a.SizeBytes < 100<<20 {
					if data, e := io.ReadAll(io.LimitReader(r, 100<<20)); e == nil {
						if fields, e := qualityfield.Word(data); e == nil {
							check.WordFields = fields
							check.FieldsScanned = true
							patch, _ := json.Marshal(map[string]any{"wordFields": fields, "fieldsScanned": true})
							_, _ = s.pool.Exec(ctx, `UPDATE bid_documents SET extra=jsonb_set(extra,'{deliveryCheck}',(extra->'deliveryCheck')||$5::jsonb) WHERE tenant_id=$1 AND project_id=$2 AND id=$3 AND extra#>>'{deliveryCheck,assetId}'=$4`, tid, pid, *active, check.AssetID, patch)
						}
					}
				}
			}
		}
		check.Fields = qualityfield.Merge(check.Fields, check.WordFields)
	}
	check.WordFields = nil
	check.Detected, check.OpenIssues = currentAudit(st)
	check.Final = len(check.Blockers) == 0 && doc.Status == "final" && len(check.Fields) == 0 && check.OpenIssues == 0 && !check.Stale && check.AssetID != ""
	if confirmAsset == "" {
		return check, nil
	}
	if DocumentAdjustmentBlocker(st) != "" {
		return check, httpx.Conflict("TASK_RUNNING", "正文任务尚未结束，暂不能定稿")
	}
	if len(check.Fields) > 0 || check.OpenIssues > 0 {
		return check, httpx.BadRequest("请先处理一致性风险和待填写字段")
	}
	if document == "" || check.Stale || check.AssetID != confirmAsset || len(check.Blockers) > 0 || !st.ProjectFoundation.Ready() || doc.DocType != "technical_plan" {
		return check, httpx.BadRequest("请先合成本方案最新检查稿并处理阻止定稿的问题")
	}
	if err := check.verify(st, confirmation); err != nil {
		return check, err
	}
	detected := check.Detected
	check.Detected = nil
	raw, err := json.Marshal(check)
	check.Detected = detected
	if err != nil {
		return check, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE bid_documents SET status='final',extra=jsonb_set(extra,'{deliveryCheck}',(extra->'deliveryCheck')||$5::jsonb,true),updated_at=now() WHERE tenant_id=$1 AND project_id=$2 AND id=$3 AND deleted_at IS NULL AND latest_docx_asset_id::text=$4 AND id=(SELECT active_document_id FROM technical_plan_meta WHERE project_id=$2 AND tenant_id=$1)`, tid, pid, *active, confirmAsset, raw)
	if err != nil {
		return check, err
	}
	if tag.RowsAffected() != 1 {
		return check, httpx.BadRequest("检查稿已经改变，请重新核对")
	}
	check.Final = true
	return check, nil
}

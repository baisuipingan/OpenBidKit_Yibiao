package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/bidsection"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

const businessDocumentType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

var (
	ErrBusinessTemplateUnavailable = errors.New("当前项目没有可填写的商务模版")
	ErrBusinessTemplateChanged     = errors.New("投标范围或目录已变化，请重新提取商务模版")
)

type businessTemplateSnapshot struct {
	Revision           string                                `json:"revision"`
	Fingerprint        string                                `json:"fingerprint"`
	BaseID             string                                `json:"baseId"`
	CurrentID          string                                `json:"currentId"`
	Fields             businesstemplate.FieldSet             `json:"fields"`
	AppendixReferences map[string]bool                       `json:"appendixReferences,omitempty"`
	RuleTables         []businesstemplate.RuleTableFill      `json:"ruleTables,omitempty"`
	Attachments        map[string]string                     `json:"attachments,omitempty"`
	Suggestions        map[string]string                     `json:"attachmentSuggestions,omitempty"`
	Selections         map[string][]string                   `json:"selections,omitempty"`
	Links              map[string]businesstemplate.FieldLink `json:"links,omitempty"`
	Unresolved         map[string]string                     `json:"unresolved,omitempty"`
	Confirmed          bool                                  `json:"confirmed,omitempty"`
	ReviewKeepsAllRows bool                                  `json:"reviewKeepsAllRows,omitempty"`
	Values             map[string]string                     `json:"values"`
	Layout             json.RawMessage                       `json:"layout,omitempty"`
	UpdatedAt          time.Time                             `json:"updatedAt"`
}

type businessTemplateInput struct {
	Source            string                     `json:"source"`
	SourceHash        string                     `json:"sourceHash"`
	ExtraSources      []businessWordSource       `json:"extraSources,omitempty"`
	Chapters          []businesstemplate.Chapter `json:"chapters"`
	SelectedSectionID string                     `json:"selectedSectionId,omitempty"`
	WorkingHash       string                     `json:"workingHash,omitempty"`
}

type businessWordSource struct {
	Path string `json:"path"`
	Hash string `json:"hash"`
}

func businessTemplateInputs(state *PlanState) businessTemplateInput {
	if state == nil || state.OutlineData == nil || state.OutlineMode == "standalone-technical" {
		return businessTemplateInput{}
	}
	input := businessTemplateInput{SelectedSectionID: state.SelectedSectionID}
	if state.SelectedSectionID != "" && state.TenderFile != nil {
		input.WorkingHash = state.TenderFile.ContentHash
	}
	for _, source := range state.TenderFiles {
		if source.SourceDocxPath == "" {
			continue
		}
		if input.Source == "" {
			input.Source, input.SourceHash = source.SourceDocxPath, source.ContentHash
		} else {
			input.ExtraSources = append(input.ExtraSources, businessWordSource{Path: source.SourceDocxPath, Hash: source.ContentHash})
		}
	}
	if input.Source == "" {
		return input
	}
	var visit func([]OutlineItem)
	visit = func(nodes []OutlineItem) {
		for _, node := range nodes {
			if len(node.Children) > 0 {
				visit(node.Children)
				continue
			}
			if state.OutlineMarkdownNodes[node.ID] {
				continue
			}
			source := state.OutlineWordSources[node.ID]
			if node.ContentMode == "template-fill" || node.ContentMode == "manual-fill" || node.ContentMode == "rule-page" ||
				(node.ContentMode == "other" && source != nil) {
				input.Chapters = append(input.Chapters, businesstemplate.Chapter{
					ID: node.ID, Title: node.Title, SourceRange: source, RulePage: node.ContentMode == "rule-page",
					AutoFill: source != nil && (node.ContentMode == "template-fill" || node.ContentMode == "rule-page"),
				})
			}
		}
	}
	visit(state.OutlineData.Outline)
	return input
}

func supportsBusinessWordAnchor(mode string) bool {
	switch mode {
	case "template-fill", "manual-fill", "rule-page", "other":
		return true
	default:
		return false
	}
}

func (input businessTemplateInput) fingerprint() string {
	if len(input.Chapters) == 0 {
		return ""
	}
	// Anchored chapters are identified by their node and original Word range.
	// Titles remain part of old templates' fingerprints and unanchored lookups.
	if slices.ContainsFunc(input.Chapters, func(chapter businesstemplate.Chapter) bool { return chapter.SourceRange != nil }) {
		input.Chapters = slices.Clone(input.Chapters)
		for index := range input.Chapters {
			if input.Chapters[index].SourceRange != nil {
				input.Chapters[index].Title = ""
			}
		}
		slices.SortFunc(input.Chapters, func(a, b businesstemplate.Chapter) int { return strings.Compare(a.ID, b.ID) })
	}
	raw, _ := json.Marshal(input)
	return storage.HashBytes(raw)
}

func decodeBusinessTemplate(raw []byte, state *PlanState) *businessTemplateSnapshot {
	var extra struct {
		Template *businessTemplateSnapshot `json:"businessTemplate"`
	}
	if json.Unmarshal(raw, &extra) != nil || extra.Template == nil || extra.Template.CurrentID == "" {
		return nil
	}
	fingerprint := businessTemplateInputs(state).fingerprint()
	if fingerprint == "" || extra.Template.Fingerprint != fingerprint {
		return nil
	}
	return extra.Template
}

func applyBusinessTemplateState(state *PlanState, extra []byte) {
	saved := decodeBusinessTemplate(extra, state)
	if saved == nil {
		return
	}
	state.BidTemplateExists = true
	state.BusinessTemplateBaseID = saved.BaseID
	state.BusinessTemplateRevision = saved.Revision
	for _, chapter := range saved.Fields.Chapters {
		if chapter.Generated == nil {
			state.BidTemplateChapterIDs = append(state.BidTemplateChapterIDs, chapter.ID)
		}
	}
	if len(saved.RuleTables) > 0 {
		rows := 0
		for _, table := range saved.RuleTables {
			rows += len(table.Rows)
		}
		state.ContentGenerationRuntime["rule_page"] = map[string]any{
			"phase": "completed", "status": "success", "table_count": len(saved.RuleTables),
			"row_count": rows, "updated_at": saved.UpdatedAt, "unresolved": rulePageUnresolved(saved.RuleTables),
		}
	}
	units := businessFillUnits(saved)
	counts := businessFillCounts(saved, nil, units)
	confirmed := saved.Confirmed || counts.filled > 0 || (saved.CurrentID != saved.BaseID && len(saved.RuleTables) == 0)
	if confirmed {
		runtime := map[string]any{"phase": "completed", "status": "success", "updated_at": saved.UpdatedAt}
		counts.apply(runtime)
		state.ContentGenerationRuntime["business_fill"] = runtime
	}
	applyBusinessContentReview(state, extra, counts.manual, counts.filled)
	if runtime, ok := state.ContentGenerationRuntime["business_fill"].(map[string]any); ok {
		if draft := decodeBusinessAutoFillDraft(extra, state); draft != nil {
			counts = businessFillCounts(saved, draft, units)
		}
		counts.apply(runtime)
	}
}

// ExtractBusinessTemplate builds the editable Word base and initial current copy.
func (s *TechnicalPlanService) ExtractBusinessTemplate(ctx context.Context, client *openxml.Client, tenantID, projectID, ownerID string, propose businesstemplate.RulePositionModel) error {
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	state, err := s.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	input := businessTemplateInputs(state)
	if input.fingerprint() == "" {
		return ErrBusinessTemplateUnavailable
	}
	if state.BidTemplateExists {
		return nil
	}
	folder, err := os.MkdirTemp("", "business-template-sources-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(folder)
	localSources, err := s.materializeBusinessSources(ctx, state, scope, folder)
	if err != nil {
		return err
	}
	document, ranges, err := businesstemplate.ExtractSources(ctx, client, localSources, input.Chapters)
	if err != nil {
		return err
	}
	base, fields, err := businesstemplate.PrepareWithRulePositions(ctx, client, document, ranges, propose)
	if err != nil {
		return err
	}
	layout, err := businesstemplate.Layout(ctx, client, base, fields)
	if err != nil {
		return err
	}
	snapshot := businessTemplateSnapshot{
		Revision: uuid.NewString(), Fingerprint: input.fingerprint(),
		Fields: fields, Values: map[string]string{}, Layout: layout, UpdatedAt: time.Now().UTC(),
	}
	snapshot.Links = businesstemplate.SuggestFieldLinks(ctx, propose, fields.Fields)
	if propose != nil {
		tender, err := s.ReadTenderMarkdown(ctx, tenantID, projectID)
		if err != nil {
			return err
		}
		outline := businessOutlineNodes(state.OutlineData.Outline)
		plan := businesstemplate.SuggestAppendices(ctx, propose, tender, outline, fields, layout)
		if !plan.Empty() {
			modified, completeFields, links, references, err := businesstemplate.AppendGenerated(ctx, client, base, fields, plan)
			if err != nil {
				return err
			}
			completeLayout, err := businesstemplate.Layout(ctx, client, modified, completeFields)
			if err != nil {
				return err
			}
			base, snapshot.Fields, snapshot.Layout = modified, completeFields, completeLayout
			snapshot.AppendixReferences = references
			if snapshot.Links == nil {
				snapshot.Links = make(map[string]businesstemplate.FieldLink)
			}
			for target, link := range links {
				if upstream, ok := snapshot.Links[link.Source]; ok {
					link = upstream
				}
				snapshot.Links[target] = link
			}
		}
	}
	snapshot.Suggestions = s.suggestBusinessAttachments(ctx, scope, &snapshot, state, propose)
	return s.persistBusinessTemplate(ctx, scope, ownerID, &snapshot, "", base, nil, nil, nil)
}

func (s *TechnicalPlanService) materializeBusinessSources(ctx context.Context, state *PlanState, scope storage.Scope, folder string) ([]businesstemplate.WordSource, error) {
	var parts []string
	var masks [][]bool
	if state.SelectedSectionID != "" {
		var err error
		parts, err = readTenderSources(ctx, s.artifacts, scope, state.TenderFiles)
		if err != nil {
			return nil, err
		}
		if state.TenderFile == nil || hashString(strings.Join(parts, "\n\n")) != state.TenderFile.OriginalContentHash {
			return nil, ErrBusinessTemplateChanged
		}
		var lots []bidsection.Section
		raw, err := json.Marshal(state.BidSections)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &lots); err != nil {
			return nil, err
		}
		masks, err = bidsection.SourceLineMasks(parts, lots, state.SelectedSectionID)
		if err != nil {
			return nil, err
		}
	}

	var sources []businesstemplate.WordSource
	for index, file := range state.TenderFiles {
		if file.SourceDocxPath == "" {
			continue
		}
		path := filepath.Join(folder, fmt.Sprintf("source-%d.docx", index+1))
		contentHash, err := s.copyBusinessSource(ctx, scope, file.SourceDocxPath, path)
		if err != nil {
			return nil, err
		}
		word := businesstemplate.WordSource{SourceID: file.ID, FileName: file.FileName, ContentHash: contentHash, Path: path}
		if masks != nil {
			result, err := docparse.ToMarkdown(ctx, path)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(result.Markdown) != parts[index] || len(result.WordBlocks) == 0 {
				if strings.HasPrefix(file.ParserLabel, "MinerU") {
					return nil, fmt.Errorf("MinerU 解析正文无法对齐 Word 原件 %s 的标段，请改用本地解析重新导入该文件并识别标段", file.FileName)
				}
				return nil, fmt.Errorf("无法将标段范围对齐到 Word 原件 %s", file.FileName)
			}
			word.ExcludedBlocks, word.ExcludedTableRows = excludedWordContent(result.WordBlocks, masks[index])
		}
		sources = append(sources, word)
	}
	return sources, nil
}

// ListTenderWordBlocks lists original DOCX blocks for the captured plan and lot.
func (s *TechnicalPlanService) ListTenderWordBlocks(ctx context.Context, client *openxml.Client, tenantID, projectID string, state *PlanState) ([]businesstemplate.WordSourceBlocks, error) {
	if state == nil {
		return nil, nil
	}
	folder, err := os.MkdirTemp("", "tender-word-sources-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(folder)
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	sources, err := s.materializeBusinessSources(ctx, state, scope, folder)
	if err != nil {
		return nil, err
	}
	return businesstemplate.ListWordBlocks(ctx, client, sources)
}

// Preserve original block coordinates when a lot owns only part of a table.
func excludedWordContent(blocks []docparse.WordBlockLines, keep []bool) ([]int, map[int][]int) {
	outside := func(lines []int) bool {
		for _, line := range lines {
			if line >= len(keep) || !keep[line] {
				return true
			}
		}
		return false
	}
	var excluded []int
	excludedRows := make(map[int][]int)
	for index, block := range blocks {
		if !outside(block.Lines) {
			continue
		}
		if len(block.TableRows) > 0 {
			var rows []int
			for row, lines := range block.TableRows {
				if outside(lines) {
					rows = append(rows, row)
				}
			}
			if len(rows) < len(block.TableRows) {
				if len(rows) > 0 {
					excludedRows[index] = rows
				}
				continue
			}
		}
		excluded = append(excluded, index)
	}
	return excluded, excludedRows
}

func (s *TechnicalPlanService) copyBusinessSource(ctx context.Context, scope storage.Scope, name, local string) (string, error) {
	reader, asset, err := s.artifacts.Get(ctx, scope, name, 0)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	output, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(output, reader)
	return asset.ContentHash, errors.Join(copyErr, output.Close())
}

type BusinessReviewValue struct {
	Key      string   `json:"key"`
	Value    string   `json:"value"`
	Selected []string `json:"selected"`
	ImageID  string   `json:"image_id"`
}

// FillBusinessTemplate applies a complete browser form to the immutable Word base.
func (s *TechnicalPlanService) FillBusinessTemplate(ctx context.Context, client *openxml.Client, tenantID, projectID, ownerID string, values []BusinessReviewValue) error {
	return s.fillBusinessTemplate(ctx, client, tenantID, projectID, ownerID, values, nil)
}

func (s *TechnicalPlanService) ConfirmBusinessTemplateReview(ctx context.Context, client *openxml.Client, tenantID, projectID, ownerID string, review BusinessContentReview, values []BusinessReviewValue) error {
	return s.fillBusinessTemplate(ctx, client, tenantID, projectID, ownerID, values, &review)
}

func (s *TechnicalPlanService) fillBusinessTemplate(ctx context.Context, client *openxml.Client, tenantID, projectID, ownerID string, values []BusinessReviewValue, review *BusinessContentReview) error {
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	unlock, err := s.lockBusinessRender(ctx, scope)
	if err != nil {
		return err
	}
	defer unlock()
	snapshot, err := s.readBusinessTemplate(ctx, scope)
	if err != nil {
		return err
	}
	if review != nil && snapshot.BaseID != review.BaseID {
		return ErrBusinessReviewChanged
	}
	state, err := s.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	if state.OutlineData == nil || state.BusinessTemplateBaseID != snapshot.BaseID {
		return ErrBusinessTemplateChanged
	}
	draft, err := s.businessReviewDraft(ctx, scope, state)
	if err != nil {
		return err
	}
	units := businessFillUnits(snapshot)
	automatic := review != nil && values == nil
	delay := ""
	outline := businessOutlineNodes(state.OutlineData.Outline)
	if automatic {
		if review.AutoAnswerAt == nil || review.OwnerID != ownerID {
			return ErrBusinessReviewChanged
		}
		delay = review.AutoAnswerAt.UTC().Format(time.RFC3339Nano)
		values, err = s.defaultReviewValues(ctx, tenantID, snapshot, draft, units, outline)
		if err != nil {
			return err
		}
	}
	snapshot.Values = make(map[string]string, len(values))
	snapshot.Selections = make(map[string][]string)
	snapshot.Attachments = make(map[string]string)
	values, err = expandBusinessReviewValues(values, units, outline)
	if err != nil {
		return err
	}
	if err := applyBusinessReviewValues(snapshot, values); err != nil {
		return err
	}
	if draft != nil {
		snapshot.Unresolved = draft.Unresolved
	}
	previousRevision := snapshot.Revision
	snapshot.Revision = uuid.NewString()
	snapshot.Suggestions = nil
	snapshot.Confirmed = true
	filled, err := s.renderBusinessTemplate(ctx, client, scope, snapshot, snapshot.RuleTables)
	if err != nil {
		return err
	}
	snapshot.UpdatedAt = time.Now().UTC()
	var commit *businessReviewCommit
	if review != nil {
		commit = &businessReviewCommit{taskID: review.TaskID, deadline: delay}
	}
	return s.persistBusinessTemplate(ctx, scope, ownerID, snapshot, previousRevision, nil, filled, nil, commit)
}

func applyBusinessReviewValues(snapshot *businessTemplateSnapshot, values []BusinessReviewValue) error {
	valuesByID, selections, attachments := snapshot.Values, snapshot.Selections, snapshot.Attachments
	editable := make(map[string]string, len(snapshot.Fields.Fields))
	for _, field := range snapshot.Fields.Fields {
		if !field.Signature && field.FillBy != "rule" {
			editable[field.ID] = field.Kind
		}
	}
	for _, input := range values {
		switch editable[input.Key] {
		case "text":
			if len(input.Selected) != 0 || input.ImageID != "" {
				return errors.New("文字填写项只能提交文字")
			}
			delete(valuesByID, input.Key)
			if strings.TrimSpace(input.Value) != "" {
				valuesByID[input.Key] = input.Value
			}
		case "choice", "select":
			if strings.TrimSpace(input.Value) != "" || input.ImageID != "" {
				return errors.New("勾选项只能提交选中的选项")
			}
			delete(selections, input.Key)
			if len(input.Selected) != 0 {
				selections[input.Key] = input.Selected
			}
		case "attachment":
			if strings.TrimSpace(input.Value) != "" || len(input.Selected) != 0 {
				return errors.New("附件只能选择资信库图片")
			}
			delete(attachments, input.Key)
			if input.ImageID != "" {
				attachments[input.Key] = input.ImageID
			}
		default:
			return errors.New("商务模版包含已失效或不可编辑的填写项")
		}
	}

	businesstemplate.ApplyFieldLinks(valuesByID, snapshot.Links)
	for target, link := range snapshot.Links {
		if link.Kind == "attachment" {
			delete(attachments, target)
			if image := attachments[link.Source]; image != "" {
				attachments[target] = image
			}
		}
	}
	return nil
}

type businessReviewCommit struct {
	taskID   string
	deadline string
}

// lockBusinessRender serializes the two operations that rewrite the same Word
// snapshot. The model call runs independently of the confirmation or C# work.
func (s *TechnicalPlanService) lockBusinessRender(ctx context.Context, scope storage.Scope) (func(), error) {
	key := [2]string{scope.TenantID, scope.ProjectID}
	for ctx.Err() == nil {
		s.renderMu.Lock()
		wait := s.renderLocks[key]
		if wait == nil {
			wait = make(chan struct{})
			s.renderLocks[key] = wait
			s.renderMu.Unlock()
			return func() {
				s.renderMu.Lock()
				delete(s.renderLocks, key)
				close(wait)
				s.renderMu.Unlock()
			}, nil
		}
		s.renderMu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}
	return nil, ctx.Err()
}

func (s *TechnicalPlanService) defaultReviewValues(ctx context.Context, tenantID string, snapshot *businessTemplateSnapshot, draft *businessAutoFillDraft, units []businessFillUnit, outline []businesstemplate.RuleOutlineNode) ([]BusinessReviewValue, error) {
	_, available, err := s.reviewAttachments(ctx, tenantID, snapshot)
	if err != nil {
		return nil, err
	}
	numbers := businessReviewNumbers(outline)
	values := make([]BusinessReviewValue, 0, len(units))
	for _, unit := range units {
		if unit.Field.Signature {
			continue
		}
		value := businessReviewUnitValue(snapshot, draft, unit, available)
		value.Value = businesstemplate.DisplayBusinessValuePageReferences(value.Value, numbers)
		values = append(values, value)
	}
	return values, nil
}

func (s *TechnicalPlanService) reviewAttachments(ctx context.Context, tenantID string, snapshot *businessTemplateSnapshot) ([]businessCredentialImage, map[string]bool, error) {
	for _, field := range snapshot.Fields.Fields {
		if field.Kind == "attachment" && field.FillBy != "rule" {
			images, err := s.credentialAttachmentImages(ctx, tenantID)
			if err != nil {
				return nil, nil, err
			}
			available := make(map[string]bool, len(images))
			for _, image := range images {
				available[image.ID] = true
			}
			return images, available, nil
		}
	}
	return []businessCredentialImage{}, nil, nil
}

func (s *TechnicalPlanService) persistBusinessTemplate(ctx context.Context, scope storage.Scope, ownerID string, snapshot *businessTemplateSnapshot, previous string, base, filled []byte, completedRuleTask *RulePageRun, review *businessReviewCommit) error {
	current, err := s.LoadState(ctx, scope.TenantID, scope.ProjectID)
	if err != nil {
		return err
	}
	if snapshot.Fingerprint != businessTemplateInputs(current).fingerprint() {
		return ErrBusinessTemplateChanged
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if review != nil {
			var pending bool
			tid, pid := uuid.MustParse(scope.TenantID), uuid.MustParse(scope.ProjectID)
			err := tx.QueryRow(ctx, `
SELECT extra #>> '{businessContentReview,status}' = 'reviewing'
FROM technical_plan_meta
WHERE tenant_id = $1 AND project_id = $2
  AND extra #>> '{businessContentReview,task_id}' = $3
  AND extra #>> '{contentGenerationTask,task_id}' = $3
  AND extra #>> '{businessTemplate,revision}' = $4
FOR UPDATE`, tid, pid, review.taskID, previous).Scan(&pending)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !pending) {
				return ErrBusinessReviewChanged
			}
			if err != nil {
				return err
			}
		}
		assets := s.artifacts.WithTx(tx)
		put := func(name string, data []byte) (string, error) {
			file, err := assets.Put(ctx, artifact.PutRequest{
				Scope: scope, OwnerID: ownerID, Name: "business-template/" + name + ".docx",
				Kind: artifact.KindTemplate, MimeType: businessDocumentType,
				Source: "import", Content: bytes.NewReader(data), Size: int64(len(data)),
			})
			if err != nil {
				return "", err
			}
			return file.ID, nil
		}
		if len(base) > 0 {
			id, err := put("base", base)
			if err != nil {
				return err
			}
			snapshot.BaseID, snapshot.CurrentID = id, id
		}
		if len(filled) > 0 {
			id, err := put("filled", filled)
			if err != nil {
				return err
			}
			snapshot.CurrentID = id
			snapshot.ReviewKeepsAllRows = true
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		var taskID string
		var taskBody []byte
		if completedRuleTask != nil {
			taskID = completedRuleTask.TaskID
			taskBody, err = json.Marshal(completedRuleTask)
			if err != nil {
				return err
			}
		}
		reviewTask, deadline := "", ""
		if review != nil {
			reviewTask, deadline = review.taskID, review.deadline
		}
		tag, err := tx.Exec(ctx, `
UPDATE technical_plan_meta
SET extra = jsonb_set(
        (CASE WHEN $5 = '' THEN extra
             ELSE jsonb_set(extra, '{rulePageCompileTask}', $6::jsonb, true) END
        || CASE WHEN $7 = '' THEN '{}'::jsonb ELSE jsonb_build_object('businessContentReview',
             ((extra->'businessContentReview') - 'auto_answer_at'::text) || '{"status":"completed"}'::jsonb) END)
        - CASE WHEN $7 = '' THEN '{}'::text[] ELSE ARRAY['businessAutoFill'] END,
        '{businessTemplate}', $3::jsonb, true),
    updated_at = now()
WHERE tenant_id = $1 AND project_id = $2
    AND ($4 = '' OR extra #>> '{businessTemplate,revision}' = $4)
    AND ($5 = '' OR (extra #>> '{rulePageCompileTask,task_id}' = $5
         AND extra #>> '{rulePageCompileTask,status}' = 'running'))
    AND ($7 = '' OR (extra #>> '{contentGenerationTask,task_id}' = $7
         AND extra #>> '{contentGenerationTask,status}' IN ('running', 'success')
         AND extra #>> '{businessContentReview,task_id}' = $7
         AND extra #>> '{businessContentReview,status}' = 'reviewing'
         AND extra #>> '{businessContentReview,base_id}' = extra #>> '{businessTemplate,baseId}'
         AND ($8 = '' OR ((extra #>> '{businessContentReview,auto_answer_at}')::timestamptz = nullif($8, '')::timestamptz
              AND coalesce(extra #>> '{businessContentReview,auto_suppressed}', '') <> 'true'
              AND EXISTS (SELECT 1 FROM tenant_settings WHERE tenant_id = $1 AND extra->'agent_auto_answer_enabled' = 'true'::jsonb)
              AND EXISTS (SELECT 1 FROM users u WHERE u.id::text = technical_plan_meta.extra #>> '{businessContentReview,owner_id}'
                AND u.tenant_id = $1 AND u.status = 'active')
              AND EXISTS (SELECT 1 FROM projects p WHERE p.id = $2 AND p.tenant_id = $1 AND p.deleted_at IS NULL)))))`,
			uuid.MustParse(scope.TenantID), uuid.MustParse(scope.ProjectID), data, previous, taskID, taskBody, reviewTask, deadline)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			if review != nil {
				return ErrBusinessReviewChanged
			}
			return ErrBusinessTemplateChanged
		}
		return nil
	})
}

func (s *TechnicalPlanService) readBusinessTemplate(ctx context.Context, scope storage.Scope) (*businessTemplateSnapshot, error) {
	tid, pid, err := s.resolve(scope.TenantID, scope.ProjectID)
	if err != nil {
		return nil, err
	}
	meta, err := s.q.GetTechnicalPlanMeta(ctx, store.GetTechnicalPlanMetaParams{TenantID: tid, ProjectID: pid})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBusinessTemplateUnavailable
	}
	if err != nil {
		return nil, err
	}
	nodes, err := s.q.ListOutlineNodes(ctx, store.ListOutlineNodesParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return nil, err
	}
	cfg, err := s.q.GetGenerationConfig(ctx, store.GetGenerationConfigParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return nil, err
	}
	snapshot := decodeBusinessTemplate(meta.Extra, toPlanState(meta, nodes, nil, cfg))
	if snapshot == nil {
		return nil, ErrBusinessTemplateUnavailable
	}
	return snapshot, nil
}

func (s *TechnicalPlanService) readBusinessTemplateDoc(ctx context.Context, scope storage.Scope, id string) ([]byte, error) {
	rc, asset, err := s.artifacts.GetByID(ctx, scope.TenantID, id)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if asset.Scope != scope || asset.Kind != artifact.KindTemplate || !strings.HasPrefix(asset.Name, "business-template/") {
		return nil, ErrBusinessTemplateUnavailable
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, fmt.Errorf("读取商务模版失败：%w", err)
	}
	return data, nil
}

// PreviewBusinessChapter slices the current filled document at the stored Word block range.
func (s *TechnicalPlanService) PreviewBusinessChapter(ctx context.Context, client *openxml.Client, tenantID, projectID, nodeID string) ([]byte, error) {
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	snapshot, err := s.readBusinessTemplate(ctx, scope)
	if errors.Is(err, ErrBusinessTemplateUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, chapter := range snapshot.Fields.Chapters {
		if chapter.ID == nodeID {
			var document []byte
			var err error
			if chapter.RulePage && len(snapshot.RuleTables) != 0 {
				document, err = s.previewRulePageDocument(ctx, client, scope, snapshot)
			} else if !snapshot.ReviewKeepsAllRows && snapshot.CurrentID != snapshot.BaseID && len(snapshot.idleListFieldIDs()) > 0 {
				// Earlier releases removed unused rows when saving filled Word.
				document, err = s.renderBusinessTemplate(ctx, client, scope, snapshot, snapshot.RuleTables)
			} else {
				document, err = s.readBusinessTemplateDoc(ctx, scope, snapshot.CurrentID)
			}
			if err != nil {
				return nil, err
			}
			var supplementary []businesstemplate.Chapter
			for _, extra := range snapshot.Fields.Chapters {
				if extra.Generated != nil && extra.Generated.Mode == "body" && extra.Generated.After == nodeID {
					supplementary = append(supplementary, extra)
				}
			}
			var labels map[string]string
			references := businesstemplate.ReferencedBusinessValueNodes(snapshot.Values)
			if chapter.Generated != nil || len(supplementary) != 0 {
				for id := range snapshot.AppendixReferences {
					references[id] = true
				}
			}
			if len(references) != 0 {
				state, err := s.LoadState(ctx, tenantID, projectID)
				if err != nil {
					return nil, err
				}
				labels = businesstemplate.AppendixReferenceLabels(references, ruleReferenceTitles(state))
			}
			return businesstemplate.PreviewWithAppendices(ctx, client, document, chapter, labels, supplementary...)
		}
	}
	return nil, nil
}

func (s *TechnicalPlanService) BusinessTemplateAssetID(ctx context.Context, tenantID, projectID string) (string, error) {
	snapshot, err := s.readBusinessTemplate(ctx, storage.Scope{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return "", err
	}
	return snapshot.CurrentID, nil
}

func (s *TechnicalPlanService) BusinessFillReview(ctx context.Context, tenantID, projectID string) (map[string]any, error) {
	scope := storage.Scope{TenantID: tenantID, ProjectID: projectID}
	snapshot, err := s.readBusinessTemplate(ctx, scope)
	if err != nil {
		return nil, err
	}
	state, err := s.LoadState(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	if state.OutlineData == nil || state.BusinessTemplateBaseID != snapshot.BaseID {
		return nil, ErrBusinessTemplateChanged
	}
	draft, err := s.businessReviewDraft(ctx, scope, state)
	if err != nil {
		return nil, err
	}
	images, available, err := s.reviewAttachments(ctx, tenantID, snapshot)
	if err != nil {
		return nil, err
	}
	outline := businessOutlineNodes(state.OutlineData.Outline)
	numbers := businessReviewNumbers(outline)
	groups := businessFillUnits(snapshot)
	byField := make(map[string]businesstemplate.Field, len(snapshot.Fields.Fields))
	for _, unit := range groups {
		for _, id := range unit.IDs {
			byField[id] = unit.Field
		}
	}
	ruleFields := []string{}
	for _, field := range snapshot.Fields.Fields {
		if field.FillBy == "rule" {
			ruleFields = append(ruleFields, field.ID)
		}
	}
	units := make([]map[string]any, 0, len(groups))
	for _, group := range groups {
		field := group.Field
		value := businessReviewUnitValue(snapshot, draft, group, available)
		unit := map[string]any{
			"key": field.ID, "name": field.Name, "subject": field.Subject, "instruction": field.Instruction,
			"kind": field.Kind, "fill_by": field.FillBy, "field_ids": group.IDs, "section": field.Section,
			"signature": field.Signature, "value": businesstemplate.DisplayBusinessValuePageReferences(value.Value, numbers),
			"options": field.Options, "selected": value.Selected, "image_id": value.ImageID,
		}
		if field.TableID != "" {
			unit["table_id"], unit["row"], unit["entry"] = field.TableID, field.Row, field.Entry
		}
		if link := snapshot.Links[field.ID]; link.Source != "" {
			if source, ok := byField[link.Source]; ok {
				unit["link"] = map[string]string{"key": source.ID, "form": link.Form, "source_name": source.Name}
			}
		}
		if !businessReviewValueFilled(value) {
			reason := snapshot.Unresolved[field.ID]
			if draft != nil && draft.Unresolved[field.ID] != "" {
				reason = draft.Unresolved[field.ID]
			}
			if reason != "" {
				unit["unresolved_reason"] = reason
			}
		}
		units = append(units, unit)
	}
	var layout struct {
		BaseSize float64           `json:"base_size"`
		Blocks   []json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal(snapshot.Layout, &layout); err != nil {
		return nil, err
	}
	chapters := businessReviewChapters(snapshot.Fields.Chapters, outline, layout.Blocks)
	return map[string]any{"units": units, "images": images, "base_size": layout.BaseSize, "chapters": chapters, "rule_field_ids": ruleFields}, nil
}

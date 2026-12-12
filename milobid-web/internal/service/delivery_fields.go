package service

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/openxml"
	"milobid-web/internal/service/qualityfield"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/store"
)

type FieldRequest struct {
	Document string `json:"documentId"`
	Field    string `json:"fieldId"`
	Value    string `json:"value"`
	Confirm  bool   `json:"confirm"`
	Lot      string `json:"lot"`
}
type FieldChoice struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

func pendingSource(st *PlanState) []qualityfield.Field {
	var fields []qualityfield.Field
	for _, n := range st.Outline {
		editable := n.ContentMode == nil || *n.ContentMode == "" || *n.ContentMode == "technical" || *n.ContentMode == "ai-generate"
		fields = append(fields, qualityfield.Source(n.NodeID, n.Title, n.Content, editable)...)
	}
	return fields
}
func (s *TechnicalPlanService) DeliveryField(ctx context.Context, tenant, project string, req FieldRequest) (qualityfield.Field, []FieldChoice, error) {
	var f qualityfield.Field
	st, err := s.LoadState(ctx, tenant, project)
	if err != nil {
		return f, nil, err
	}
	stale := httpx.BadRequest("方案、标段或正文已变化，请重新检查后再填写")
	if req.Document == "" || req.Document != st.DocumentID || !st.SameLot() || req.Lot != st.SelectedSectionID || st.DocumentType != "technical_plan" {
		return f, nil, stale
	}
	for _, item := range pendingSource(st) {
		if item.ID == req.Field {
			f = item
			break
		}
	}
	if !f.Editable {
		return f, nil, stale
	}
	tid, pid, err := s.resolve(tenant, project)
	if err != nil {
		return f, nil, err
	}
	if req.Confirm && DocumentAdjustmentBlocker(st) != "" {
		return f, nil, httpx.Conflict("TASK_RUNNING", "请等待当前正文任务结束后再填写")
	}
	if !req.Confirm {
		choices := []FieldChoice{}
		seen := map[string]bool{}
		add := func(value, source string) {
			v := strings.TrimSpace(value)
			if len(choices) >= 16 || seen[v] || v == "" || utf8.RuneCountInString(v) > 100 || strings.ContainsAny(v, "|<>\n\r") || strings.Contains(v, "待填") || strings.Contains(v, "待确认") || strings.Contains(v, "待补充") || strings.Contains(v, "未填写") || qualityfield.IsPlaceholder(v) || strings.Contains(v, "请提供") || strings.Contains(v, "由投标人") {
				return
			}
			seen[v] = true
			choices = append(choices, FieldChoice{v, source})
		}
		pattern := regexp.MustCompile(`(?m)(?:^|[\s，；。|])` + regexp.QuoteMeta(f.Name) + `[ \t]*[:：|][ \t]*([^\n\r|；。<>]{1,100})(?:[\n\r|；。<]|$)`)
		find := func(text, source string) {
			for _, m := range pattern.FindAllStringSubmatch(text, 10) {
				add(m[1], source)
			}
		}
		if st.ProjectFoundation.Ready() {
			find(st.ProjectFoundation.Facts, "已确认工程事实底账")
		}
		if st.TenderFile != nil && s.artifacts != nil {
			if md, e := s.ReadTenderMarkdown(ctx, tenant, project); e == nil {
				find(md, "本标段招标文件")
			}
		}
		find(st.ProjectOverview, "项目概况")
		find(st.TechRequirements, "项目技术要求")
		if projectRow, e := s.q.GetProject(ctx, store.GetProjectParams{TenantID: tid, ID: pid}); e == nil {
			if f.Name == "项目名称" || f.Name == "工程名称" {
				add(projectRow.Name, "项目基础信息")
			}
			find(projectRow.Description, "项目资料 · 项目说明")
		}
		key := map[string]string{"企业名称": "companyName", "投标人名称": "companyName", "法定代表人": "legalRepresentative", "统一社会信用代码": "unifiedSocialCreditCode", "联系电话": "phone", "注册地址": "address"}[f.Name]
		if key != "" {
			if profile, e := s.q.GetCredentialProfile(ctx, tid); e == nil {
				var fields map[string]any
				_ = json.Unmarshal(profile.Data, &fields)
				if v, ok := fields[key].(string); ok && key != "" {
					add(v, "企业资信库 · 企业资料")
				}
			}
		}
		if strings.HasSuffix(f.Name, "姓名") || strings.HasSuffix(f.Name, "证书编号") {
			kind := "employee"
			if strings.HasSuffix(f.Name, "证书编号") {
				kind = "certificate"
			}
			rows, e := s.q.ListCredentialItems(ctx, store.ListCredentialItemsParams{TenantID: tid, Kind: kind})
			if e == nil {
				for _, row := range rows {
					var item struct{ Name, Position, Number string }
					_ = json.Unmarshal(row.Data, &item)
					if kind == "employee" && item.Position != "" && item.Position+"姓名" == f.Name {
						add(item.Name, "企业资信库 · "+item.Position)
					} else if kind == "certificate" && item.Name != "" && strings.Contains(f.Name, item.Name) {
						add(item.Number, "企业资信库 · "+item.Name)
					}
				}
			}
		}
		for _, n := range st.Outline {
			if n.Content != "" {
				body, marked, e := openxml.DecodeRestrictedBody(n.Content)
				text := n.Content
				if marked && e == nil {
					text = body.Text
				}
				find(text, "方案正文 · "+n.Title+"（需核实）")
			}
		}
		return f, choices, nil
	}
	var node OutlineNode
	for _, n := range st.Outline {
		if n.NodeID == f.Section {
			node = n
			break
		}
	}
	next, e := f.Replace(node.Content, req.Value)
	if e != nil {
		return f, nil, httpx.BadRequest(e.Error())
	}
	plain := next
	if body, marked, e := openxml.DecodeRestrictedBody(next); e != nil {
		return f, nil, httpx.BadRequest("修改会破坏正文格式，请核实填写内容")
	} else if marked {
		plain = body.Text
	}
	section, _ := json.Marshal(map[string]any{"id": node.NodeID, "title": node.Title, "status": "success", "content": content.SectionPreview(next, plain), "words": textutil.CountReadableWords(plain)})
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var active string
		if e := tx.QueryRow(ctx, `SELECT active_document_id::text FROM technical_plan_meta WHERE tenant_id=$1 AND project_id=$2 AND selected_section_id=$3 FOR UPDATE`, tid, pid, req.Lot).Scan(&active); e != nil || active != req.Document {
			return stale
		}
		tag, e := tx.Exec(ctx, `UPDATE technical_plan_outline_nodes SET content=$5, updated_at=now() WHERE tenant_id=$1 AND project_id=$2 AND node_id=$3 AND content=$4 AND (document_id IS NULL OR document_id=$6)`, tid, pid, node.NodeID, node.Content, next, active)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return stale
		}
		_, e = tx.Exec(ctx, `UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{contentGenerationSections}',COALESCE(extra->'contentGenerationSections','{}'::jsonb)||jsonb_build_object($3::text,$4::jsonb)),updated_at=now() WHERE tenant_id=$1 AND project_id=$2`, tid, pid, node.NodeID, section)
		if e != nil {
			return e
		}
		_, e = tx.Exec(ctx, `UPDATE bid_documents SET status=CASE WHEN status='final' THEN 'candidate' ELSE status END,updated_at=now() WHERE tenant_id=$1 AND project_id=$2 AND id=$3`, tid, pid, active)
		return e
	})
	return f, nil, err
}

// A successful model call is not evidence of resolution. Only exact, identical
// labelled facts at every original evidence location can be closed automatically.
var checkFact = regexp.MustCompile(`^([\p{Han}]{2,18})[：:]\s*([0-9]+(?:\.[0-9]+)?(?:天|日历天|个|台|人|米|%|万元|阶段))$`)

func reviewRevision(issue deliveryIssue, before, after map[string]string) (string, string) {
	if len(issue.Evidence) == 0 {
		return "pending", "缺少可定位的原始证据"
	}
	changed, unchanged, exact := false, true, len(issue.Evidence) >= 2
	var label, value string
	original := map[string]bool{}
	for _, ev := range issue.Evidence {
		old, now := before[ev.Section], after[ev.Section]
		q := strings.TrimSpace(ev.Quote)
		if now == "" || old == "" || q == "" || !strings.Contains(old, q) {
			return "pending", "原始证据无法完整定位，请人工核对"
		}
		changed = changed || old != now
		unchanged = unchanged && strings.Contains(now, q)
		parts := checkFact.FindStringSubmatch(q)
		if len(parts) == 0 {
			exact = false
			continue
		}
		original[parts[2]] = true
		if label != "" && label != parts[1] {
			exact = false
		}
		label = parts[1]
		re := regexp.MustCompile(`(?:^|[>\n。；])\s*` + regexp.QuoteMeta(label) + `[：:]\s*([^<\n。；]+)`)
		matches := re.FindAllStringSubmatch(now, -1)
		if len(matches) != 1 {
			exact = false
			continue
		}
		v := strings.TrimSpace(matches[0][1])
		if value != "" && v != value {
			exact = false
		}
		value = v
	}
	if !changed || unchanged {
		return "failed", "原冲突证据仍在正文中，请重试或人工核对"
	}
	if exact && len(original) > 1 && original[value] {
		re := regexp.MustCompile(`(?:^|[>\n。；])\s*` + regexp.QuoteMeta(label) + `[：:]\s*([^<\n。；]+)`)
		for _, text := range after {
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				if strings.TrimSpace(m[1]) != value {
					return "failed", "其他章节仍存在同名字段冲突，请重试或人工核对"
				}
			}
		}
		return "verified", "原证据位置的同名字段已统一为" + value
	}
	return "pending", "已改动相关正文，尚不能确认冲突消除"
}

type issueEvidence struct {
	Section string `json:"sectionId"`
	Title   string `json:"sectionTitle"`
	Quote   string `json:"quote"`
}
type deliveryIssue struct {
	Key         string          `json:"key,omitempty"`
	Type        string          `json:"type"`
	Subject     string          `json:"subject"`
	Severity    string          `json:"severity"`
	Description string          `json:"description"`
	Suggestion  string          `json:"suggestion,omitempty"`
	Evidence    []issueEvidence `json:"evidence"`
}

// Supplement the saved semantic report using exact labelled commitments only.
// No model calls or automatic edits are allowed on the delivery read path.
var commitment = regexp.MustCompile(`(?:^|[>\n。；])\s*((?:计划总工期|总工期|承诺工期|计划开工日期|计划竣工日期|计划完工日期|项目经理姓名)[：:][ \t]*([^<\n。；，]{2,30}))`)
var factValue = regexp.MustCompile(`^(?:[0-9]{1,5}(?:日历天|天)|[0-9]{4}年[0-9]{1,2}月[0-9]{1,2}日|[0-9]{4}-[0-9]{1,2}-[0-9]{1,2})$`)
var person = regexp.MustCompile(`^[\p{Han}]{2,5}$`)

func detectConflicts(st *PlanState, existing map[string]deliveryIssue) []deliveryIssue {
	groups := map[string][]issueEvidence{}
	values := map[string]map[string]bool{}
	for _, n := range st.Outline {
		for _, m := range commitment.FindAllStringSubmatch(n.Content, -1) {
			name := strings.TrimSpace(strings.FieldsFunc(m[1], func(c rune) bool { return c == '：' || c == ':' })[0])
			v := strings.TrimSpace(m[2])
			if name == "项目经理姓名" {
				if !person.MatchString(v) || strings.HasPrefix(v, "待") || strings.HasPrefix(v, "未") {
					continue
				}
			} else if !factValue.MatchString(v) {
				continue
			}
			if values[name] == nil {
				values[name] = map[string]bool{}
			}
			values[name][strings.ReplaceAll(v, "日历天", "天")] = true
			groups[name] = append(groups[name], issueEvidence{n.NodeID, n.Title, strings.TrimSpace(m[1])})
		}
	}
	var out []deliveryIssue
	for name, ev := range groups {
		if len(values[name]) < 2 {
			continue
		}
		duplicate := false
		for _, it := range existing {
			seen := map[string]bool{}
			for _, e := range it.Evidence {
				seen[e.Section+"|"+e.Quote] = true
			}
			if len(seen) < len(ev) {
				continue
			}
			same := true
			for _, e := range ev {
				if !seen[e.Section+"|"+e.Quote] {
					same = false
					break
				}
			}
			if same {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		data, _ := json.Marshal(ev)
		key := "fact-" + storage.HashBytes(data)
		item := deliveryIssue{Key: key, Type: "consistency", Subject: name + "不一致", Severity: "high", Description: fmt.Sprintf("本版正文中的%s有 %d 种明确表述，请核实投标承诺。", name, len(values[name])), Suggestion: "依据已确认的工程事实及招标要求统一各处表述。", Evidence: ev}
		out = append(out, item)
		existing[key] = item
	}
	for k, v := range st.ResolvedConsistencyIssues {
		if !strings.HasPrefix(k, "fact-") {
			continue
		}
		if _, ok := existing[k]; ok {
			continue
		}
		rec, _ := v.(map[string]any)
		data, _ := json.Marshal(rec["issue"])
		var it deliveryIssue
		if json.Unmarshal(data, &it) == nil && it.Key == k && rec["taskId"] != nil {
			out = append(out, it)
			existing[k] = it
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func auditIssues(st *PlanState) map[string]deliveryIssue {
	var task struct {
		Stats struct {
			Content struct {
				Issues []deliveryIssue `json:"consistency_issue_details"`
				Texts  []string        `json:"consistency_remaining_issues"`
			}
		}
	}
	stats, _ := st.ContentGenerationTask["stats"].(map[string]any)
	b, _ := json.Marshal(map[string]any{"stats": stats})
	_ = json.Unmarshal(b, &task)
	out := map[string]deliveryIssue{}
	for i, it := range task.Stats.Content.Issues {
		out[fmt.Sprintf("%s-%s-%d", it.Severity, it.Subject, i)] = it
	}
	if len(out) == 0 {
		for i, text := range task.Stats.Content.Texts {
			out[fmt.Sprintf("fallback-%d", i)] = deliveryIssue{Subject: fmt.Sprintf("一致性核对项 %d", i+1), Description: text}
		}
	}
	return out
}

// Confirmations cover the issue and its source sections, not every later revision of the scheme.
func issueBasis(item deliveryIssue, nodes []OutlineNode) string {
	sections := map[string]bool{}
	for _, e := range item.Evidence {
		if e.Section != "" {
			sections[e.Section] = true
		}
	}
	data := map[string]string{}
	for _, n := range nodes {
		if len(sections) == 0 || sections[n.NodeID] {
			data[n.NodeID] = storage.HashBytes([]byte(n.Content))
		}
	}
	raw, _ := json.Marshal([]any{item, data})
	return storage.HashBytes(raw)
}
func invalidateChangedIssues(st *PlanState) {
	if len(st.ResolvedConsistencyIssues) == 0 {
		return
	}
	issues := auditIssues(st)
	for k, v := range st.ResolvedConsistencyIssues {
		r, _ := v.(map[string]any)
		basis, _ := r["basis"].(string)
		if basis == "" {
			continue
		}
		item, ok := issues[k]
		if !ok && strings.HasPrefix(k, "fact-") {
			raw, _ := json.Marshal(r["issue"])
			ok = json.Unmarshal(raw, &item) == nil && item.Key == k
		}
		if !ok || basis != issueBasis(item, st.Outline) {
			delete(st.ResolvedConsistencyIssues, k)
		}
	}
}
func ClosedConsistencyRecord(raw any) bool {
	r, ok := raw.(map[string]any)
	return ok && len(r) > 0 && (r["verification"] == "manual" || r["verification"] == "verified" || r["taskId"] == nil && r["verification"] == nil)
}
func reviewFix(st *PlanState, next []OutlineNode, task map[string]any) map[string]any {
	raw, _ := json.Marshal(task["consistencyFix"])
	var fix struct {
		Keys []string `json:"issueKeys"`
	}
	_ = json.Unmarshal(raw, &fix)
	records := st.ResolvedConsistencyIssues
	if records == nil {
		records = map[string]any{}
	}
	before, after := map[string]string{}, map[string]string{}
	for _, n := range st.Outline {
		before[n.NodeID] = n.Content
	}
	for _, n := range next {
		after[n.NodeID] = n.Content
	}
	issues := auditIssues(st)
	detectConflicts(st, issues)
	for _, key := range fix.Keys {
		item, ok := issues[key]
		if !ok {
			continue
		}
		status, reason := reviewRevision(item, before, after)
		ids := []string{}
		for _, ev := range item.Evidence {
			ids = append(ids, ev.Section)
		}
		records[key] = map[string]any{"issueKey": key, "subject": item.Subject, "summary": reason, "sectionIds": ids, "taskId": task["task_id"], "resolvedAt": time.Now().UTC().Format(time.RFC3339), "verification": status, "basis": issueBasis(item, next)}
		if item.Key != "" {
			records[key].(map[string]any)["issue"] = item
		}
	}
	return records
}
func currentAudit(st *PlanState) ([]deliveryIssue, int) {
	issues := auditIssues(st)
	detected := detectConflicts(st, issues)
	n := 0
	for key := range issues {
		if !ClosedConsistencyRecord(st.ResolvedConsistencyIssues[key]) {
			n++
		}
	}
	return detected, n
}

func (s *TechnicalPlanService) ConfirmConsistency(ctx context.Context, tenant, project, document, key string) error {
	st, e := s.LoadState(ctx, tenant, project)
	if e != nil {
		return e
	}
	issues := auditIssues(st)
	detectConflicts(st, issues)
	item, ok := issues[key]
	if !ok || document != st.DocumentID || !st.SameLot() || DocumentAdjustmentBlocker(st) != "" {
		return httpx.BadRequest("风险或方案已变化，请刷新后核对")
	}
	tid, pid, e := s.resolve(tenant, project)
	if e != nil {
		return e
	}
	record := map[string]any{"verification": "manual", "basis": issueBasis(item, st.Outline), "issueKey": key, "subject": item.Subject, "summary": "已由人工核对确认无误", "resolvedAt": time.Now().UTC().Format(time.RFC3339)}
	if old, ok := st.ResolvedConsistencyIssues[key].(map[string]any); ok && old["taskId"] != nil {
		record["summary"] = fmt.Sprint(old["summary"]) + " · 已人工核对"
		record["taskId"] = old["taskId"]
	}
	if item.Key != "" {
		record["issue"] = item
	}
	raw, _ := json.Marshal(record)
	tag, e := s.pool.Exec(ctx, `UPDATE technical_plan_meta SET extra=jsonb_set(extra,'{resolvedConsistencyIssues}',COALESCE(extra->'resolvedConsistencyIssues','{}'::jsonb)||jsonb_build_object($4::text,$5::jsonb)),updated_at=now() WHERE tenant_id=$1 AND project_id=$2 AND active_document_id IS NOT DISTINCT FROM NULLIF($3::text,'')::uuid`, tid, pid, document, key, raw)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != 1 {
		return httpx.BadRequest("当前方案已切换")
	}
	return nil
}

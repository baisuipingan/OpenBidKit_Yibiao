package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/docparse"
	"milobid-web/internal/service/rejection"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/service/upload"
	"milobid-web/internal/store"
)

// Rejection 处理废标项检查接口。
type Rejection struct {
	checkAssets *Asset
	q           *store.Queries
	svc         *rejection.Service
	uploads     *upload.Service
	settings    *settings.Service
	planSvc     *service.TechnicalPlanService
	pool        *pgxpool.Pool
	active      sync.Map
}

// NewRejection 创建 handler。
func NewRejection(pool *pgxpool.Pool, svc *rejection.Service, uploads *upload.Service, settingsSvc *settings.Service, planSvc *service.TechnicalPlanService) *Rejection {
	return &Rejection{q: store.New(pool), pool: pool, svc: svc, uploads: uploads, settings: settingsSvc, planSvc: planSvc}
}

// Register 注册路由。
func (h *Rejection) Register(g *echo.Group) {
	g.POST("/rejection-check/load-state", h.LoadState)
	g.POST("/rejection-check/import-document", h.ImportDocument)
	g.POST("/rejection-check/remove-document", h.RemoveDocument)
	g.POST("/rejection-check/save-ui-state", h.SaveUIState)
	g.POST("/rejection-check/update-state", h.UpdateState)
	g.POST("/rejection-check/export-excel", h.ExportExcel)
	g.POST("/rejection-check/clear", h.Clear)
	// 抽取 + 检查（前端通过 tasks 命名空间调用）
	g.POST("/rejection-check/extract", h.Extract)
	g.POST("/rejection-check/start-check", h.StartCheck)
}

// rejectionDocView 文档视图。
type rejectionDocView struct {
	AssetID  string `json:"assetId,omitempty"`
	ID       string `json:"id"`
	FileName string `json:"fileName"`
	Content  string `json:"content"`
	// Source 来源：upload | technical-plan（前端签名的一部分）
	Source string `json:"source,omitempty"`
}

// rejectionFindingView 风险项视图。
type rejectionFindingView struct {
	ID            string `json:"id"`
	BidDocumentID string `json:"bidDocumentId"`
	Type          string `json:"type"`
	Severity      string `json:"severity"`
	Title         string `json:"title"`
	Summary       string `json:"summary"`
	Requirement   string `json:"requirement"`
	BidEvidence   string `json:"bidEvidence"`
	RiskReason    string `json:"riskReason"`
	Suggestion    string `json:"suggestion"`

	// 错别字检查字段
	WrongText       string `json:"wrongText,omitempty"`
	CorrectText     string `json:"correctText,omitempty"`
	OriginalExcerpt string `json:"originalExcerpt,omitempty"`
	Reason          string `json:"reason,omitempty"`

	// 逻辑谬误检查字段（前端 normalizeLogicFindingState 要求）
	// 注意：缺 fallacyReason 会被前端直接丢弃，整条不显示！
	OriginalText  string `json:"originalText,omitempty"`
	LocationHint  string `json:"locationHint,omitempty"`
	FallacyReason string `json:"fallacyReason,omitempty"`
}

// rejectionResultState 检查结果状态（对齐前端）。
type rejectionResultState struct {
	Status          string                 `json:"status"`
	Findings        []rejectionFindingView `json:"findings"`
	InputSignature  string                 `json:"inputSignature,omitempty"`
	Progress        int32                  `json:"progress,omitempty"`
	ProgressMessage string                 `json:"progressMessage,omitempty"`
	UpdatedAt       string                 `json:"updatedAt,omitempty"`
	Error           string                 `json:"error,omitempty"`
}

// rejectionExtractionState 抽取状态（对齐前端）。
type rejectionExtractionState struct {
	Status          string `json:"status"`
	Content         string `json:"content"`
	Source          string `json:"source"`
	TenderSignature string `json:"tenderSignature,omitempty"`
	Error           string `json:"error,omitempty"`
}

// rejectionCheckOptions 检查开关。
type rejectionCheckOptions struct {
	RejectionCheck bool `json:"rejectionCheck"`
	TypoCheck      bool `json:"typoCheck"`
	LogicCheck     bool `json:"logicCheck"`
}

// rejectionWorkspace 工作区状态（对齐前端 RejectionCheckWorkspaceState）。
type rejectionWorkspace struct {
	TenderDocument              *rejectionDocView         `json:"tenderDocument"`
	TenderDocuments             []rejectionDocView        `json:"tenderDocuments"`
	BidDocuments                []rejectionDocView        `json:"bidDocuments"`
	ActiveDocumentTab           string                    `json:"activeDocumentTab"`
	Step                        string                    `json:"step"`
	ActiveResultTab             string                    `json:"activeResultTab"`
	ActiveCheckResultTab        string                    `json:"activeCheckResultTab"`
	InvalidBidAndRejectionItems *rejectionExtractionState `json:"invalidBidAndRejectionItems,omitempty"`
	CustomCheckItems            string                    `json:"customCheckItems"`
	CheckOptions                rejectionCheckOptions     `json:"checkOptions"`
	RejectionCheckResult        *rejectionResultState     `json:"rejectionCheckResult,omitempty"`
	TypoCheckResult             *rejectionResultState     `json:"typoCheckResult,omitempty"`
	LogicCheckResult            *rejectionResultState     `json:"logicCheckResult,omitempty"`
}

// LoadState 返回工作区状态。
func (h *Rejection) LoadState(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	ctx := c.Request().Context()

	// Sample activity before reading status. A worker can save the final
	// result and release its slot while this request is building the response.
	_, extracting := h.active.Load(projectID)
	workspace, err := h.loadRejectionTenderWorkspace(ctx, tenantID, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.OK(c, emptyRejectionWorkspace())
	}
	if err != nil {
		return httpx.Internal(err)
	}
	check, extra := workspace.check, workspace.details

	state := rejectionWorkspace{
		TenderDocument:       workspace.tender,
		TenderDocuments:      workspace.sources,
		BidDocuments:         []rejectionDocView{},
		ActiveDocumentTab:    extra.ActiveDocumentTab,
		Step:                 check.Step,
		ActiveResultTab:      check.ActiveResultTab,
		ActiveCheckResultTab: extra.ActiveCheckResultTab,
		CustomCheckItems:     check.CustomCheckItems,
		CheckOptions: rejectionCheckOptions{
			RejectionCheck: check.EnableRejection,
			TypoCheck:      check.EnableTypo,
			LogicCheck:     check.EnableLogic,
		},
	}

	// 投标文档
	state.BidDocuments = h.bidDocuments(ctx, check)

	// 抽取状态
	if check.InvalidItems != "" || check.ExtractionStatus != "pending" {
		state.InvalidBidAndRejectionItems = &rejectionExtractionState{
			Status:          check.ExtractionStatus,
			Content:         check.InvalidItems,
			Source:          extra.ExtractionSource,
			TenderSignature: check.ExtractionSignature,
		}
		if check.ExtractionStatus == rejection.StatusRunning && !extracting {
			if _, active := h.active.Load(projectID); !active {
				state.InvalidBidAndRejectionItems.Status = rejection.StatusError
				state.InvalidBidAndRejectionItems.Error = "解析任务已中断，请重新解析"
			}
		}
		if check.ExtractionError.Valid {
			state.InvalidBidAndRejectionItems.Error = check.ExtractionError.String
		}
	}

	// 三类检查结果
	_, checking := h.active.Load(projectID)
	runs, err := h.q.ListRejectionRuns(ctx, check.ID)
	if err == nil {
		revisions, err := h.runRevisions(ctx, check.ID)
		if err != nil {
			return httpx.Internal(err)
		}
		for _, r := range runs {
			findings := h.loadFindingsWithDocs(ctx, check.ID, r.Kind, state.BidDocuments)
			// 签名按检查类型区分：
			//   废标项 → 投标文件 + 废标条款 + 自定义项（改条款要重查）
			//   错别字/逻辑 → 只看投标文件（改条款不影响）
			var sig string
			if r.Kind == rejection.KindRejection {
				sig = h.inputSignature(state.BidDocuments, check.InvalidItems, check.CustomCheckItems)
			} else {
				sig = h.bidSignature(state.BidDocuments)
			}

			if revisions[r.Kind] != runRevision(r.Kind, state.BidDocuments, check.InvalidItems, check.CustomCheckItems) {
				continue
			}
			rs := &rejectionResultState{
				Status:          r.Status,
				Findings:        findings,
				InputSignature:  sig,
				Progress:        r.Progress,
				ProgressMessage: r.Message,
				UpdatedAt:       r.UpdatedAt.Format(time.RFC3339),
			}
			if r.Status == rejection.StatusRunning && !checking {
				if _, active := h.active.Load(projectID); !active {
					rs.Status = rejection.StatusError
					rs.Error = "检查任务已中断，请重新开始"
				}
			}
			if r.Error.Valid {
				rs.Error = r.Error.String
			}

			switch r.Kind {
			case rejection.KindRejection:
				state.RejectionCheckResult = rs
			case rejection.KindTypo:
				state.TypoCheckResult = rs
			case rejection.KindLogic:
				state.LogicCheckResult = rs
			}
		}
	}

	return httpx.OK(c, state)
}

// readDocumentContent 读文档的解析后内容。
//
// 文档内容存在 upload 目录里的 .md 文件。
func (h *Rejection) readDocumentContent(ctx context.Context, tenantID, projectID uuid.UUID, role, fileName string) string {
	// 按上传目录约定查：<uploadRoot>/<role>/<fileName>.md
	marker := h.cachePath(tenantID, projectID, role, fileName)
	raw, err := os.ReadFile(marker)
	if os.IsNotExist(err) {
		raw, err = os.ReadFile(h.legacyRejectionCachePath(tenantID, projectID, role, fileName))
	}
	if err != nil {
		return ""
	}
	return string(raw)
}

func (h *Rejection) legacyRejectionCachePath(tenantID, projectID uuid.UUID, role, fileName string) string {
	return filepath.Join(h.uploads.Root(), "_rejection", tenantID.String()[:8], projectID.String()[:8],
		role, textutil.SafeFileName(fileName)+".md")
}

// cachePath 文档缓存路径。
func (h *Rejection) cachePath(tenantID, projectID uuid.UUID, role, fileName string) string {
	root := h.uploads.Root()
	return filepath.Join(root, "_rejection",
		tenantID.String(), projectID.String(), role, filenameDigest(fileName)+".md")
}

// loadFindings 读某类的风险项。
func (h *Rejection) loadFindingsWithDocs(ctx context.Context, checkID uuid.UUID, kind string, bidDocs []rejectionDocView) []rejectionFindingView {
	rows, err := h.q.ListFindingsByKind(ctx, store.ListFindingsByKindParams{
		CheckID: checkID, Kind: kind,
	})
	if err != nil {
		return []rejectionFindingView{}
	}

	out := make([]rejectionFindingView, 0, len(rows))
	for _, r := range rows {
		v := rejectionFindingView{
			ID:            r.ID.String(),
			BidDocumentID: "",
			Type:          r.FindingType,
			Severity:      r.Severity,
			Title:         r.Title,
			Summary:       r.Summary,
			Requirement:   r.Requirement,
			BidEvidence:   r.BidEvidence,
			RiskReason:    r.RiskReason,
			Suggestion:    r.Suggestion,
		}

		switch kind {
		case rejection.KindTypo:
			// 前端 TypoCheckFinding: wrongText / correctText / originalExcerpt / reason / locationHint
			v.OriginalExcerpt = r.BidEvidence
			v.Reason = r.RiskReason
			v.LocationHint = r.Summary
			if parts := strings.SplitN(r.Title, " → ", 2); len(parts) == 2 {
				v.WrongText = parts[0]
				v.CorrectText = parts[1]
			}

		case rejection.KindLogic:
			// 前端 LogicCheckFinding: title / originalText / locationHint / fallacyReason / suggestion
			//
			// **fallacyReason 必须填** —— 前端 normalizeLogicFindingState
			// 里 `if (!title || !fallacyReason) return null`，
			// 缺这个字段整条发现会被丢弃，页面显示"0 个逻辑问题"。
			v.OriginalText = r.BidEvidence
			v.FallacyReason = r.RiskReason
			v.LocationHint = r.Summary
		}

		out = append(out, v)
	}

	// 按投标文件 ID 关联。
	//
	// **必须用前端认识的 ID**（bid-1 / bid-2），
	// 前端是用 finding.bidDocumentId === document.id 匹配分组的。
	// 用文件名做 ID 会导致所有风险项都分不到任何文件的组里，
	// 页面上就是"全部3个但列表空白"。
	for i := range out {
		out[i].BidDocumentID = h.matchBidDocID(rows[i].BidFileName, bidDocs)
	}

	return out
}

// matchBidDocID 把文件名映射成前端用的 documentId（bid-1 / bid-2 ...）。
func (h *Rejection) matchBidDocID(fileName string, bidDocs []rejectionDocView) string {
	if fileName == "" {
		if len(bidDocs) > 0 {
			return bidDocs[0].ID
		}
		return "bid-1"
	}

	for _, d := range bidDocs {
		if d.FileName == fileName {
			return d.ID
		}
	}

	// 找不到就退回第一个（避免风险项从列表中消失）
	if len(bidDocs) > 0 {
		return bidDocs[0].ID
	}
	return "bid-1"
}

// importDocumentRequest 导入文档请求。
type importDocumentRequest struct {
	AssetIDs    []string `json:"assetIds"`
	ReplaceBids bool     `json:"replaceBids"`
	Role        string   `json:"role"`
	FilePaths   []string `json:"filePaths"`
	Source      string   `json:"source"`
}

// ImportDocument 导入招标/投标文档。
func (h *Rejection) ImportDocument(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	defer h.active.Delete(projectID)

	var req importDocumentRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	if req.Role != "tender" && req.Role != "bid" {
		return httpx.BadRequest("role 必须是 tender 或 bid")
	}
	ctx := c.Request().Context()
	if req.Source == "technical-plan" {
		if req.Role != "tender" {
			return httpx.BadRequest("技术方案只支持导入招标文件")
		}
		return h.importRejectionTenderFromPlan(c, tenantID, projectID)
	}
	if len(req.AssetIDs) > 0 {
		if len(req.AssetIDs) > 20 || req.Role != "bid" || len(req.FilePaths) > 0 {
			return httpx.BadRequest("每次请选择 1 至 20 份项目投标文件")
		}
	} else if req.Source != "" && req.Source != "upload" {
		return httpx.BadRequest("无效的文件来源")
	}
	if len(req.FilePaths) == 0 && len(req.AssetIDs) == 0 {
		return httpx.BadRequest("没有指定文件")
	}

	parsed := make([]rejectionDocumentSelection, 0, len(req.FilePaths))
	for _, id := range req.AssetIDs {
		path, name, cleanup, err := h.checkAssets.checkCopy(c, tenantID, projectID, id)
		if err != nil {
			return err
		}
		result, err := docparse.ToMarkdown(ctx, path)
		cleanup()
		if err != nil || strings.TrimSpace(result.Markdown) == "" {
			return httpx.BadRequest(name + " 未解析出正文，请重新合成")
		}
		parsed = append(parsed, rejectionDocumentSelection{name, result.Markdown})
	}
	for _, reference := range req.FilePaths {
		localPath, err := h.uploads.Resolve(requestUploadOwner(c), reference)
		if err != nil {
			return httpx.Fail(c, "UPLOAD_FAILED", err.Error())
		}
		name := filepath.Base(localPath)
		result, err := docparse.ToMarkdown(ctx, localPath)
		if err != nil {
			return httpx.Fail(c, "PARSE_FAILED", fmt.Sprintf("%s 解析失败：%v", name, err))
		}
		if strings.TrimSpace(result.Markdown) == "" {
			return httpx.Fail(c, "PARSE_FAILED", name+" 未解析出正文")
		}
		parsed = append(parsed, rejectionDocumentSelection{name, result.Markdown})
	}
	if req.Role == "tender" {
		for i := range parsed {
			parsed[i].markdown = strings.TrimSpace(parsed[i].markdown)
		}
		added, skipped, err := h.importRejectionTender(ctx, tenantID, projectID, parsed, "upload", "", "")
		if err != nil {
			return httpx.Internal(err)
		}
		if added == 0 {
			return httpx.OK(c, map[string]any{"success": false, "message": fmt.Sprintf("已跳过 %d 份重复文件", skipped)})
		}
		message := fmt.Sprintf("已解析 %d 份招标文件", added)
		if skipped > 0 {
			message += fmt.Sprintf("，跳过 %d 份重复文件", skipped)
		}
		return httpx.OK(c, map[string]any{"success": true, "message": message})
	}

	err = h.mutateRejectionWorkspace(ctx, tenantID, projectID, true, func(tx pgx.Tx, check store.RejectionCheck, _ *rejectionTenderMutation) error {
		names := append([]string{}, check.BidFileNames...)
		if req.ReplaceBids && len(req.AssetIDs) > 0 {
			names = []string{}
			if _, err := tx.Exec(ctx, "UPDATE rejection_checks SET bid_asset_ids='{}' WHERE id=$1", check.ID); err != nil {
				return err
			}
		}
		for i, file := range parsed {
			if len(req.AssetIDs) > 0 {
				file.name = strings.TrimSuffix(file.name, filepath.Ext(file.name)) + " · " + req.AssetIDs[i][:8] + ".docx"
			}
			name := h.uniqueBidName(ctx, tenantID, projectID, file.name, file.markdown)
			if err := writeRejectionMarkdown(h.cachePath(tenantID, projectID, "bid", name), file.markdown); err != nil {
				return err
			}
			if len(req.AssetIDs) > 0 {
				if _, err := tx.Exec(ctx, "UPDATE rejection_checks SET bid_asset_ids=bid_asset_ids || jsonb_build_object($2::text,$3::text) WHERE id=$1", check.ID, name, req.AssetIDs[i]); err != nil {
					return err
				}
			} else if _, err := tx.Exec(ctx, "UPDATE rejection_checks SET bid_asset_ids=bid_asset_ids - $2::text WHERE id=$1", check.ID, name); err != nil {
				return err
			}
			if !containsStr(names, name) {
				names = append(names, name)
			}
		}
		return h.q.WithTx(tx).UpdateRejectionFiles(ctx, store.UpdateRejectionFilesParams{
			TenantID: tenantID, ProjectID: projectID, TenderFileName: check.TenderFileName, BidFileNames: names,
		})
	})
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, map[string]any{"success": true, "message": fmt.Sprintf("已导入 %d 个文件", len(parsed))})
}

// removeDocumentRequest 删除文档请求。
type removeDocumentRequest struct {
	Role       string `json:"role"`
	DocumentID string `json:"documentId"`
}

// RemoveDocument 删除文档。
func (h *Rejection) RemoveDocument(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	defer h.active.Delete(projectID)

	var req removeDocumentRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := c.Request().Context()
	switch req.Role {
	case "tender":
		err = h.removeRejectionTender(ctx, tenantID, projectID, req.DocumentID)
	case "bid":
		err = h.mutateRejectionWorkspace(ctx, tenantID, projectID, false, func(tx pgx.Tx, check store.RejectionCheck, _ *rejectionTenderMutation) error {
			bidNames := make([]string, 0, len(check.BidFileNames))
			for i, name := range check.BidFileNames {
				legacyID := fmt.Sprintf("bid-%d", i+1)
				if req.DocumentID != bidDocumentID(name) && req.DocumentID != legacyID {
					bidNames = append(bidNames, name)
				}
			}
			return h.q.WithTx(tx).UpdateRejectionFiles(ctx, store.UpdateRejectionFilesParams{
				TenantID: tenantID, ProjectID: projectID, TenderFileName: check.TenderFileName, BidFileNames: bidNames,
			})
		})
	default:
		return httpx.BadRequest("role 必须是 tender 或 bid")
	}
	if err != nil {
		return httpx.Internal(fmt.Errorf("移除文件失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"success": true})
}

// saveUIStateRequest 保存界面状态。
type saveUIStateRequest struct {
	Step                 string                 `json:"step"`
	ActiveDocumentTab    string                 `json:"activeDocumentTab"`
	ActiveResultTab      string                 `json:"activeResultTab"`
	ActiveCheckResultTab string                 `json:"activeCheckResultTab"`
	CustomCheckItems     *string                `json:"customCheckItems"`
	CheckOptions         *rejectionCheckOptions `json:"checkOptions"`
}

// SaveUIState 保存界面状态。
func (h *Rejection) SaveUIState(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	var req saveUIStateRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	ctx := c.Request().Context()
	check, getErr := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if getErr != nil {
		return httpx.OK(c, map[string]any{"success": true})
	}

	step := firstNonEmptyStr(req.Step, check.Step)
	tab := firstNonEmptyStr(req.ActiveResultTab, check.ActiveResultTab)
	custom := check.CustomCheckItems
	if req.CustomCheckItems != nil {
		custom = *req.CustomCheckItems
	}

	_ = h.q.UpdateRejectionUI(ctx, store.UpdateRejectionUIParams{
		TenantID: tenantID, ProjectID: projectID,
		Step: step, ActiveResultTab: tab, CustomCheckItems: custom,
	})

	if _, err := h.pool.Exec(ctx, `
UPDATE rejection_checks SET
 active_document_tab=COALESCE(NULLIF($2,''),active_document_tab),
 active_check_result_tab=COALESCE(NULLIF($3,''),active_check_result_tab)
WHERE id=$1`, check.ID, req.ActiveDocumentTab, req.ActiveCheckResultTab); err != nil {
		return httpx.Internal(err)
	}

	if req.CheckOptions != nil {
		_ = h.q.UpdateRejectionOptions(ctx, store.UpdateRejectionOptionsParams{
			TenantID: tenantID, ProjectID: projectID,
			EnableRejection: req.CheckOptions.RejectionCheck,
			EnableTypo:      req.CheckOptions.TypoCheck,
			EnableLogic:     req.CheckOptions.LogicCheck,
		})
	}

	return httpx.OK(c, map[string]any{"success": true})
}

// UpdateState 更新状态（前端 patch 语义）。
//
// 桌面版这个接口接受任意 patch。Web 版按字段分发到具体接口。
func (h *Rejection) UpdateState(c echo.Context) error {
	return h.updateReviewedFindings(c)
}

// StartCheck 执行检查。
func (h *Rejection) StartCheck(c echo.Context) error {
	tenantStr, userID := identity(c)
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	started := false
	defer func() {
		if !started {
			h.active.Delete(projectID)
		}
	}()
	var req struct {
		CheckOptions     *rejectionCheckOptions `json:"checkOptions"`
		ExpectedAssets   []string               `json:"expectedAssets"`
		RunOptions       *rejectionCheckOptions `json:"runOptions"`
		CustomCheckItems *string                `json:"customCheckItems"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	check, err := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil {
		return httpx.BadRequest("请先导入文件")
	}
	opts := rejectionCheckOptions{RejectionCheck: check.EnableRejection, TypoCheck: check.EnableTypo, LogicCheck: check.EnableLogic}
	if req.CheckOptions != nil {
		opts = *req.CheckOptions
	}
	if req.RunOptions != nil {
		opts = *req.RunOptions
	}

	kinds := make([]string, 0, 3)
	if opts.RejectionCheck {
		kinds = append(kinds, rejection.KindRejection)
	}
	if opts.TypoCheck {
		kinds = append(kinds, rejection.KindTypo)
	}
	if opts.LogicCheck {
		kinds = append(kinds, rejection.KindLogic)
	}
	if len(kinds) == 0 {
		return httpx.BadRequest("请至少启用一种检查")
	}
	docs := h.bidDocuments(ctx, check)
	if len(req.ExpectedAssets) > 0 {
		if len(docs) != len(req.ExpectedAssets) {
			return httpx.BadRequest("投标文件列表已更换，请刷新")
		}
		for i, doc := range docs {
			if doc.AssetID == "" || doc.AssetID != req.ExpectedAssets[i] {
				return httpx.BadRequest("投标文件版本已变化，请刷新")
			}
		}
	}
	missing := opts.RejectionCheck && strings.TrimSpace(check.InvalidItems) == ""
	if missing && len(req.ExpectedAssets) == 0 {
		return httpx.BadRequest("请先解析招标文件的无效与废标项")
	}
	bidContents := make(map[string]string, len(docs))
	for _, doc := range docs {
		if strings.TrimSpace(doc.Content) == "" {
			return httpx.Fail(c, "EMPTY_BID", doc.FileName+" 内容为空，请重新导入")
		}
		bidContents[doc.FileName] = doc.Content
	}
	if req.CustomCheckItems != nil {
		check.CustomCheckItems = *req.CustomCheckItems
	}
	input := h.svc.BuildInput(check, bidContents)
	if len(input.BidDocuments) == 0 {
		return httpx.Fail(c, "EMPTY_BID", "请先导入投标文件")
	}
	provider, model, err := h.settings.Provider(ctx, tenantStr)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	var tender *rejectionDocView
	if missing {
		workspace, e := h.loadRejectionTenderWorkspace(ctx, tenantID, projectID)
		if e != nil || workspace.tender == nil || strings.TrimSpace(workspace.tender.Content) == "" {
			return httpx.BadRequest("请先导入招标文件")
		}
		tender = workspace.tender
		if err := h.saveExtraction(ctx, check.ID, rejection.StatusRunning, "ai", "", createTenderSignature(*tender), "正在解析废标条款"); err != nil {
			return httpx.Internal(err)
		}
	} else if err := h.startRuns(ctx, check, kinds, docs); err != nil {
		return httpx.Internal(err)
	}
	started = true
	go func() {
		defer h.active.Delete(projectID)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if tender != nil {
			extractCtx, stop := context.WithTimeout(ctx, 10*time.Minute)
			items, e := h.runExtraction(extractCtx, tenantStr, projectID.String(), userID, provider, model, tender.Content)
			stop()
			check.InvalidItems = strings.TrimSpace(cleanExtractionText(items))
			if e == nil && check.InvalidItems == "" {
				e = errors.New("未提取到废标条款，请人工核对")
			}
			sig := createTenderSignature(*tender)
			if e == nil {
				e = h.saveExtraction(ctx, check.ID, rejection.StatusSuccess, "ai", check.InvalidItems, sig, "解析完成")
			}
			if e == nil {
				e = h.startRuns(ctx, check, kinds, docs)
			}
			if e != nil {
				_ = h.saveExtraction(ctx, check.ID, rejection.StatusError, "ai", "", sig, e.Error())
				return
			}
			input = h.svc.BuildInput(check, bidContents)
		}
		if err := h.svc.Run(ctx, check.ID, rejection.RunOptions{
			TenantID: tenantStr, ProjectID: projectID.String(), OwnerID: userID, Provider: provider, Model: model,
			EnableRejection: opts.RejectionCheck, EnableTypo: opts.TypoCheck, EnableLogic: opts.LogicCheck,
		}, input); err != nil {
			slog.Warn("废标检查后台任务失败", "project", projectID, "error", err)
		}
	}()
	return httpx.OK(c, map[string]any{"success": true, "message": "已开始检查"})
}

// Clear 清空工作区。
func (h *Rejection) Clear(c echo.Context) error {
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}
	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	defer h.active.Delete(projectID)

	ctx := c.Request().Context()
	err = h.mutateRejectionWorkspace(ctx, tenantID, projectID, false, func(tx pgx.Tx, check store.RejectionCheck, mutation *rejectionTenderMutation) error {
		old, err := h.readTenderManifestForUpdate(ctx, tx, check)
		if err != nil {
			return err
		}
		h.retireTenderFiles(check, old, rejectionTenderManifest{}, mutation)
		return h.q.WithTx(tx).DeleteRejectionCheck(ctx, store.DeleteRejectionCheckParams{
			TenantID: tenantID, ProjectID: projectID,
		})
	})
	if err != nil {
		return httpx.Internal(fmt.Errorf("清空失败: %w", err))
	}

	return httpx.OK(c, map[string]any{"success": true, "message": "已清空"})
}

func kindLabel(kind string) string {
	switch kind {
	case rejection.KindRejection:
		return "废标项"
	case rejection.KindTypo:
		return "错别字"
	case rejection.KindLogic:
		return "逻辑问题"
	}
	return kind
}

func severityLabel(s string) string {
	switch s {
	case "high":
		return "高"
	case "medium":
		return "中"
	case "low":
		return "低"
	}
	return s
}

// Extract 抽取招标文件的无效与废标项。
func (h *Rejection) Extract(c echo.Context) error {
	tenantStr, userID := identity(c)
	tenantID, err := tenantUUID(c)
	if err != nil {
		return err
	}
	projectID, err := projectUUID(c)
	if err != nil {
		return err
	}

	if _, busy := h.active.LoadOrStore(projectID, struct{}{}); busy {
		return httpx.Conflict("TASK_RUNNING", "请等待当前废标检查结束")
	}
	started := false
	defer func() {
		if !started {
			h.active.Delete(projectID)
		}
	}()
	ctx := c.Request().Context()
	workspace, err := h.loadRejectionTenderWorkspace(ctx, tenantID, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.BadRequest("请先导入招标文件")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	tender := workspace.tender
	if tender == nil {
		return httpx.BadRequest("请先导入招标文件")
	}
	if strings.TrimSpace(tender.Content) == "" {
		return httpx.Fail(c, "EMPTY_TENDER", "招标文件内容为空，请重新导入")
	}
	provider, model, err := h.settings.Provider(ctx, tenantStr)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	check := workspace.check

	signature := createTenderSignature(*tender)
	if err := h.saveExtraction(ctx, check.ID, rejection.StatusRunning, "ai", "", signature, "正在解析废标条款"); err != nil {
		return httpx.Internal(err)
	}
	started = true
	go func() {
		defer h.active.Delete(projectID)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		content, err := h.runExtraction(ctx, tenantStr, projectID.String(), userID, provider, model, tender.Content)
		status, message := rejection.StatusSuccess, "解析完成"
		content = cleanExtractionText(content)
		if err != nil {
			status, message = rejection.StatusError, err.Error()
		} else if content == "" {
			status, message = rejection.StatusError, "解析结果为空，请重新解析"
		}
		writeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := h.saveExtraction(writeCtx, check.ID, status, "ai", strings.TrimSpace(content), signature, message); err != nil {
			slog.Warn("保存废标条款解析状态失败", "project", projectID, "error", err)
		}
	}()
	return httpx.OK(c, map[string]any{"success": true, "message": "已开始解析废标条款"})
}

// runExtraction 用 AI 抽取废标条款。
func (h *Rejection) runExtraction(
	ctx context.Context,
	tenantID, projectID, ownerID string,
	provider agent.Provider,
	modelCfg agent.ModelConfig,
	tenderContent string,
) (string, error) {
	return h.svc.ExtractItems(ctx, rejection.ExtractOptions{
		TenantID:      tenantID,
		ProjectID:     projectID,
		OwnerID:       ownerID,
		Provider:      provider,
		Model:         modelCfg,
		TenderContent: tenderContent,
	})
}

func emptyRejectionWorkspace() rejectionWorkspace {
	return rejectionWorkspace{
		TenderDocuments:      []rejectionDocView{},
		BidDocuments:         []rejectionDocView{},
		ActiveDocumentTab:    "bid",
		Step:                 "upload",
		ActiveResultTab:      "overview",
		ActiveCheckResultTab: "rejection",
		CheckOptions: rejectionCheckOptions{
			RejectionCheck: true,
		},
	}
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// createTenderSignature 复刻前端的 createDocumentSignature。
//
// **必须与前端算法完全一致**，否则签名比对永远不匹配，
// 页面会一直显示"等待解析"。
//
// 前端算法（RejectionCheckPage.tsx:305）：
//
//	[signatureId, source, fileName, content.length,
//	 content.slice(0, 800), content.slice(-800)]
//	  .join('\n---yibiao-rejection-signature---\n')
func createTenderSignature(doc rejectionDocView) string {
	content := strings.TrimSpace(doc.Content)
	if content == "" {
		return ""
	}

	// 前端：role === 'bid' && id === 'bid-1' ? 'bid' : id || role
	signatureID := doc.ID
	if signatureID == "" {
		signatureID = "tender"
	}

	// 注意：不能给 source 填默认值。
	// 前端 tenderDocument.source 是 undefined（我没返回这个字段），
	// JS 里 undefined 拼进数组会变成空字符串。
	// 如果我填 "upload"，签名就永远对不上。
	source := doc.Source

	n, head, tail := signatureParts(content)

	// 注意：前端用的是 content.length（JS 字符串长度 = UTF-16 码元数），
	// 中文在 JS 里 length 等于字符数（BMP 范围），
	// Go 里用 rune 数量能对齐。
	return strings.Join([]string{
		signatureID,
		source,
		doc.FileName,
		fmt.Sprintf("%d", n),
		head,
		tail,
	}, "\n---milobid-rejection-signature---\n")
}

// bidSignature 复刻前端的 createBidDocumentsSignature。
//
// **错别字检查和逻辑检查用的是这个签名，不是 inputSignature**。
// 因为这两类只依赖投标文件内容，与废标条款无关 ——
// 改了废标条款不应该导致错别字检查结果失效。
//
// 前端算法（RejectionCheckPage.tsx:363）：
//
//	bidDocuments.map(createDocumentSignature)
//	  .filter(Boolean)
//	  .join('\n---yibiao-rejection-bid-signature---\n')
func (h *Rejection) bidSignature(bidDocs []rejectionDocView) string {
	sigs := make([]string, 0, len(bidDocs))
	for _, d := range bidDocs {
		if s := createTenderSignature(d); s != "" {
			sigs = append(sigs, s)
		}
	}
	return strings.Join(sigs, "\n---milobid-rejection-bid-signature---\n")
}

// inputSignature 复刻前端的 createRejectionCheckInputSignature。
//
// **必须与前端完全一致**：前端用它判断"当前检查结果是否对应当前输入"，
// 不匹配就显示"待检查"（防止改了投标文件还用旧结果）。
//
// 前端算法（RejectionCheckPage.tsx:322）：
//
//	bidSignature = 各投标文件签名用分隔符连接
//	[bidSignature, analysis.length, analysis[0:800], analysis[-800:],
//	 custom.length, custom[0:800], custom[-800:]]
//	  .join('\n---yibiao-rejection-check-input---\n')
func (h *Rejection) inputSignature(bidDocs []rejectionDocView, invalidItems, customItems string) string {
	sigs := make([]string, 0, len(bidDocs))
	for _, d := range bidDocs {
		if s := createTenderSignature(d); s != "" {
			sigs = append(sigs, s)
		}
	}
	bidSignature := strings.Join(sigs, "\n---milobid-rejection-bid-document---\n")

	analysis := strings.TrimSpace(invalidItems)
	if bidSignature == "" || analysis == "" {
		return ""
	}

	custom := strings.TrimSpace(customItems)

	analysisSize, analysisHead, analysisTail := signatureParts(analysis)
	customSize, customHead, customTail := signatureParts(custom)
	return strings.Join([]string{
		bidSignature, fmt.Sprint(analysisSize), analysisHead, analysisTail,
		fmt.Sprint(customSize), customHead, customTail,
	}, "\n---milobid-rejection-check-input---\n")
}

func signatureParts(value string) (int, string, string) {
	units := utf16.Encode([]rune(value))
	if len(units) <= 800 {
		return len(units), value, value
	}
	return len(units), string(utf16.Decode(units[:800])), string(utf16.Decode(units[len(units)-800:]))
}

func cleanExtractionText(content string) string {
	content = strings.TrimSpace(content)
	if len(content) >= 6 && strings.HasPrefix(content, "'''") && strings.HasSuffix(content, "'''") {
		return strings.TrimSpace(content[3 : len(content)-3])
	}
	return content
}

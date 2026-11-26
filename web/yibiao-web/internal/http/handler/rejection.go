package handler

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/docparse"
	"github.com/patrick/yibiao-web/internal/service/rejection"
	"github.com/patrick/yibiao-web/internal/service/settings"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/store"
)

// Rejection 处理废标项检查接口。
type Rejection struct {
	q        *store.Queries
	svc      *rejection.Service
	uploads  *upload.Service
	settings *settings.Service
	planSvc  *service.TechnicalPlanService
	pool     *pgxpool.Pool
	active   sync.Map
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

	check, err := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if err != nil {
		return httpx.OK(c, emptyRejectionWorkspace())
	}

	extra, err := h.workspaceDetails(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}

	state := rejectionWorkspace{
		TenderDocuments:      []rejectionDocView{},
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

	// 招标文档
	if check.TenderFileName != "" {
		content := h.readDocumentContent(ctx, tenantID, projectID, "tender", check.TenderFileName)
		doc := rejectionDocView{
			ID:       "tender-1",
			FileName: check.TenderFileName,
			Content:  content,
			Source:   extra.TenderSource,
		}
		state.TenderDocument = &doc
		state.TenderDocuments = []rejectionDocView{doc}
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
		if check.ExtractionStatus == rejection.StatusRunning {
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
			if r.Status == rejection.StatusRunning {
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
		legacy := filepath.Join(h.uploads.Root(), "_rejection", tenantID.String()[:8], projectID.String()[:8],
			role, textutil.SafeFileName(fileName)+".md")
		raw, err = os.ReadFile(legacy)
	}
	if err != nil {
		return ""
	}
	return string(raw)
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
	Role      string   `json:"role"`
	FilePaths []string `json:"filePaths"`
	Source    string   `json:"source"`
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
	names := make([]string, 0, len(req.FilePaths))
	var tenderMarkdown, extractedItems string
	save := func(name, markdown string) error {
		cachePath := h.cachePath(tenantID, projectID, req.Role, name)
		if err := writeRejectionMarkdown(cachePath, markdown); err != nil {
			return err
		}
		names = append(names, name)
		return nil
	}
	switch req.Source {
	case "technical-plan":
		if req.Role != "tender" {
			return httpx.BadRequest("技术方案只支持导入招标文件")
		}
		state, err := h.planSvc.LoadState(ctx, tenantID.String(), projectID.String())
		if err != nil {
			return httpx.Internal(err)
		}
		markdown, err := h.planSvc.ReadTenderMarkdown(ctx, tenantID.String(), projectID.String())
		if err != nil {
			return httpx.Fail(c, "MISSING_TENDER", "技术方案中还没有导入招标文件")
		}
		tenderMarkdown = markdown
		if discarded, ok := state.BidAnalysisTasks["discardedBids"].(map[string]any); ok && discarded["status"] == "success" {
			extractedItems, _ = discarded["content"].(string)
		}
		if err := save(firstNonEmpty(state.TenderFileName, "招标文件.md"), markdown); err != nil {
			return httpx.Internal(err)
		}
	case "", "upload":
		if len(req.FilePaths) == 0 {
			return httpx.BadRequest("没有指定文件")
		}
		req.Source = "upload"
		type selection struct{ name, markdown string }
		parsed := make([]selection, 0, len(req.FilePaths))
		for _, reference := range req.FilePaths {
			localPath, err := h.uploads.Resolve(requestUploadOwner(c), reference)
			if err != nil {
				return httpx.Fail(c, "UPLOAD_FAILED", err.Error())
			}
			result, err := docparse.ToMarkdown(ctx, localPath)
			if err != nil {
				return httpx.Fail(c, "PARSE_FAILED", fmt.Sprintf("%s 解析失败：%v", filepath.Base(localPath), err))
			}
			if strings.TrimSpace(result.Markdown) == "" {
				return httpx.Fail(c, "PARSE_FAILED", filepath.Base(localPath)+" 未解析出正文")
			}
			parsed = append(parsed, selection{filepath.Base(localPath), result.Markdown})
		}
		if req.Role == "tender" {
			var parts []string
			for _, file := range parsed {
				parts = append(parts, file.markdown)
			}
			tenderMarkdown = strings.Join(parts, "\n\n")
			name := parsed[0].name
			if len(parsed) > 1 {
				name = fmt.Sprintf("%d 份招标文件", len(parsed))
			}
			if err := save(name, tenderMarkdown); err != nil {
				return httpx.Internal(err)
			}
		} else {
			for _, file := range parsed {
				name := h.uniqueBidName(ctx, tenantID, projectID, file.name, file.markdown)
				if err := save(name, file.markdown); err != nil {
					return httpx.Internal(err)
				}
			}
		}

	default:
		return httpx.BadRequest("无效的文件来源")
	}
	if len(names) == 0 {
		return httpx.Fail(c, "PARSE_FAILED", "文件解析失败，请检查文件格式")
	}

	// 更新工作区记录
	check, getErr := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if getErr != nil {
		tenderName := ""
		bidNames := []string{}
		if req.Role == "tender" {
			tenderName = names[0]
		} else {
			for _, name := range names {
				bidNames = append(bidNames, name)
			}
		}
		check, err = h.q.CreateRejectionCheck(ctx, store.CreateRejectionCheckParams{
			TenantID:       tenantID,
			ProjectID:      projectID,
			TenderFileName: tenderName,
			BidFileNames:   bidNames,
			Step:           "upload",
		})
		if err != nil {
			return httpx.Internal(fmt.Errorf("创建工作区失败: %w", err))
		}
	} else {
		tenderName := check.TenderFileName
		bidNames := append([]string{}, check.BidFileNames...)
		if req.Role == "tender" {
			tenderName = names[0]
		} else {
			for _, name := range names {
				if !containsStr(bidNames, name) {
					bidNames = append(bidNames, name)
				}
			}
		}
		if err := h.q.UpdateRejectionFiles(ctx, store.UpdateRejectionFilesParams{
			TenantID: tenantID, ProjectID: projectID,
			TenderFileName: tenderName, BidFileNames: bidNames,
		}); err != nil {
			return httpx.Internal(fmt.Errorf("保存文件清单失败: %w", err))
		}
	}

	if req.Role == "tender" {
		doc := rejectionDocView{ID: "tender-1", FileName: names[0], Content: tenderMarkdown, Source: req.Source}
		if err := h.saveImportedTender(ctx, check.ID, doc, strings.TrimSpace(extractedItems)); err != nil {
			return httpx.Internal(err)
		}
	}

	return httpx.OK(c, map[string]any{
		"success": true,
		"message": fmt.Sprintf("已导入 %d 个文件", len(names)),
	})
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
	check, getErr := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	})
	if getErr != nil {
		return httpx.OK(c, map[string]any{"success": true})
	}

	tenderName := check.TenderFileName
	bidNames := make([]string, 0, len(check.BidFileNames))

	switch req.Role {
	case "tender":
		tenderName = ""
	case "bid":
		for i, name := range check.BidFileNames {
			legacyID := fmt.Sprintf("bid-%d", i+1)
			if req.DocumentID != bidDocumentID(name) && req.DocumentID != legacyID {
				bidNames = append(bidNames, name)
			}
		}
	default:
		return httpx.BadRequest("role 必须是 tender 或 bid")
	}
	if req.Role == "tender" {
		bidNames = check.BidFileNames
	}

	if err := h.q.UpdateRejectionFiles(ctx, store.UpdateRejectionFilesParams{
		TenantID: tenantID, ProjectID: projectID,
		TenderFileName: tenderName, BidFileNames: bidNames,
	}); err != nil {
		return httpx.Internal(fmt.Errorf("移除文件失败: %w", err))
	}

	if req.Role == "tender" {
		if err := h.saveImportedTender(ctx, check.ID, rejectionDocView{}, ""); err != nil {
			return httpx.Internal(err)
		}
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
	if opts.RejectionCheck && strings.TrimSpace(check.InvalidItems) == "" {
		return httpx.BadRequest("请先解析招标文件的无效与废标项")
	}
	docs := h.bidDocuments(ctx, check)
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
	if err := h.startRuns(ctx, check, kinds, docs); err != nil {
		return httpx.Internal(err)
	}
	started = true
	go func() {
		defer h.active.Delete(projectID)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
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

	if err := h.q.DeleteRejectionCheck(c.Request().Context(), store.DeleteRejectionCheckParams{
		TenantID: tenantID, ProjectID: projectID,
	}); err != nil {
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
	check, err := h.q.GetRejectionCheck(ctx, store.GetRejectionCheckParams{TenantID: tenantID, ProjectID: projectID})
	if err != nil || check.TenderFileName == "" {
		return httpx.BadRequest("请先导入招标文件")
	}
	provider, model, err := h.settings.Provider(ctx, tenantStr)
	if err != nil {
		return httpx.Fail(c, "MISSING_PROVIDER", err.Error())
	}
	extra, err := h.workspaceDetails(ctx, check.ID)
	if err != nil {
		return httpx.Internal(err)
	}
	tender := rejectionDocView{ID: "tender-1", Source: extra.TenderSource, FileName: check.TenderFileName,
		Content: h.readDocumentContent(ctx, tenantID, projectID, "tender", check.TenderFileName)}
	if strings.TrimSpace(tender.Content) == "" {
		return httpx.Fail(c, "EMPTY_TENDER", "招标文件内容为空，请重新导入")
	}
	signature := createTenderSignature(tender)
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
	// 招标文档 id 是 'tender-1'，所以 signatureId = 'tender-1'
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
	}, "\n---yibiao-rejection-signature---\n")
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
	return strings.Join(sigs, "\n---yibiao-rejection-bid-signature---\n")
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
	bidSignature := strings.Join(sigs, "\n---yibiao-rejection-bid-document---\n")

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
	}, "\n---yibiao-rejection-check-input---\n")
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

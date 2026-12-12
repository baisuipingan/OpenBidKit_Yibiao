package commercial

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/store"
)

type Service struct {
	pool          *pgxpool.Pool
	q             *store.Queries
	cipher        settings.Cipher
	settingsSvc   *settings.Service
	artifacts     *artifact.Service
	publicBaseURL string
	signingSecret []byte
	sender        EmailSender
	maxAttachSize int64
	previewPages  int
	log           *slog.Logger
}

func NewService(
	pool *pgxpool.Pool,
	cipher settings.Cipher,
	settingsSvc *settings.Service,
	artifacts *artifact.Service,
	publicBaseURL string,
	signingSecret string,
	log *slog.Logger,
) *Service {
	if cipher == nil {
		cipher = secret.PlainCipher{}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		pool:          pool,
		q:             store.New(pool),
		cipher:        cipher,
		settingsSvc:   settingsSvc,
		artifacts:     artifacts,
		publicBaseURL: strings.TrimRight(strings.TrimSpace(publicBaseURL), "/"),
		signingSecret: []byte(signingSecret),
		sender:        smtpSender{},
		maxAttachSize: DefaultMaxAttachmentBytes,
		previewPages:  DefaultPreviewPageLimit,
		log:           log,
	}
}

func (s *Service) SetEmailSender(sender EmailSender) {
	if sender != nil {
		s.sender = sender
	}
}

func (s *Service) SetMaxAttachmentBytes(limit int64) {
	if limit > 0 {
		s.maxAttachSize = limit
	}
}

func (s *Service) PreviewPageLimit() int {
	if s.previewPages <= 0 {
		return DefaultPreviewPageLimit
	}
	return s.previewPages
}

// GetAccount 返回当前租户会员档位、点数余额、付费解锁状态与最近流水。
func (s *Service) GetAccount(ctx context.Context, tenantID, projectID string) (*AccountView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	cfg, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return nil, err
	}
	txs, err := s.q.ListCreditTransactions(ctx, tid, 30)
	if err != nil {
		return nil, err
	}

	unlocked := !cfg.RequireUnlockPay
	cleanProjectID := ""
	if strings.TrimSpace(projectID) != "" {
		if pid, perr := uuid.Parse(strings.TrimSpace(projectID)); perr == nil {
			cleanProjectID = pid.String()
			if cfg.RequireUnlockPay {
				if ok, uerr := s.q.HasProjectExportUnlock(ctx, tid, pid); uerr == nil {
					unlocked = ok
				}
			}
		}
	}

	return s.buildAccountView(ctx, cfg, cleanProjectID, unlocked, txs), nil
}

// UpdateConfig 更新租户商业化配置（管理员）。
func (s *Service) UpdateConfig(ctx context.Context, tenantID, projectID string, req UpdateConfigRequest) (*AccountView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	cur, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return nil, err
	}

	planTier := cur.PlanTier
	if req.PlanTier != nil {
		norm, ok := NormalizePlanTier(*req.PlanTier)
		if !ok {
			return nil, httpx.BadRequest("不支持的套餐类型（可选 trial / standard / enterprise）")
		}
		planTier = norm
	}

	requirePay := cur.RequireUnlockPay
	if req.RequireUnlockPay != nil {
		requirePay = *req.RequireUnlockPay
	}

	if req.ModelPresets != nil && s.settingsSvc != nil {
		if _, err := s.settingsSvc.SaveModelPresets(ctx, tenantID, *req.ModelPresets); err != nil {
			return nil, err
		}
	}

	routingRaw := cur.TierModelRouting
	if req.ModelPresets != nil {
		if refreshed, rerr := s.q.GetTenantCommercialConfig(ctx, tid); rerr == nil {
			routingRaw = refreshed.TierModelRouting
		}
	}
	if _, err := s.q.UpsertTenantCommercialSettings(ctx, tid, planTier, requirePay, routingRaw); err != nil {
		return nil, err
	}
	return s.GetAccount(ctx, tenantID, projectID)
}

// RechargeCredits 为租户增加可用额度点数并写入台账（管理员）。
func (s *Service) RechargeCredits(ctx context.Context, tenantID, userID, projectID string, delta int32) (*AccountView, error) {
	if delta <= 0 || delta > 100000 {
		return nil, httpx.BadRequest("充值额度须为 1 至 100000 的整数")
	}
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	var uidPtr *uuid.UUID
	if uid, uerr := uuid.Parse(strings.TrimSpace(userID)); uerr == nil {
		uidPtr = &uid
	}

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		qtx := s.q.WithTx(tx)
		cfg, err := qtx.GetTenantCommercialConfigForUpdate(ctx, tid)
		if err != nil {
			return err
		}
		newBal := cfg.CreditsBalance + delta
		if err := qtx.UpdateTenantCreditsBalance(ctx, tid, newBal); err != nil {
			return err
		}
		_, err = qtx.CreateCreditTransaction(ctx, tid, uidPtr, nil, delta, "recharge", newBal)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetAccount(ctx, tenantID, projectID)
}

// IsProjectExportUnlocked 判断该项目是否允许下载/邮件交付完整版 Word。
func (s *Service) IsProjectExportUnlocked(ctx context.Context, tenantID, projectID string) (unlocked bool, requirePay bool, err error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return true, false, nil
	}
	cfg, err := s.q.GetTenantCommercialConfig(ctx, tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !cfg.RequireUnlockPay {
		return true, false, nil
	}
	pid, err := uuid.Parse(strings.TrimSpace(projectID))
	if err != nil {
		return false, true, nil
	}
	ok, err := s.q.HasProjectExportUnlock(ctx, tid, pid)
	if err != nil {
		return false, true, err
	}
	return ok, true, nil
}

// UnlockProjectExport 扣减额度解锁指定项目的完整 DOCX 导出与邮件交付（事务防重扣）。
func (s *Service) UnlockProjectExport(ctx context.Context, tenantID, projectID, userID string) (*AccountView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	pid, err := uuid.Parse(strings.TrimSpace(projectID))
	if err != nil {
		return nil, httpx.BadRequest("请先选择要解锁的标书项目")
	}
	if err := s.ensureProjectOwned(ctx, tid, pid); err != nil {
		return nil, err
	}
	var uidPtr *uuid.UUID
	if uid, uerr := uuid.Parse(strings.TrimSpace(userID)); uerr == nil {
		uidPtr = &uid
	}

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		qtx := s.q.WithTx(tx)
		cfg, err := qtx.GetTenantCommercialConfigForUpdate(ctx, tid)
		if err != nil {
			return err
		}
		if !cfg.RequireUnlockPay {
			return nil
		}
		already, err := qtx.HasProjectExportUnlock(ctx, tid, pid)
		if err != nil {
			return err
		}
		if already {
			return nil
		}
		if cfg.CreditsBalance < DefaultUnlockCost {
			return httpx.NewAPIError(http.StatusOK, "INSUFFICIENT_CREDITS",
				fmt.Sprintf("当前剩余额度为 %d 点，解锁完整版需要 %d 点，请联系管理员充值", cfg.CreditsBalance, DefaultUnlockCost))
		}
		newBal := cfg.CreditsBalance - DefaultUnlockCost
		if err := qtx.UpdateTenantCreditsBalance(ctx, tid, newBal); err != nil {
			return err
		}
		_, err = qtx.CreateCreditTransaction(ctx, tid, uidPtr, &pid, -DefaultUnlockCost, "unlock_export", newBal)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.GetAccount(ctx, tenantID, projectID)
}

// CreateAssistOrder 创建工程师协助工单。
func (s *Service) CreateAssistOrder(ctx context.Context, tenantID, userID string, req CreateAssistOrderRequest) (*AssistOrderView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	svcType, ok := NormalizeAssistServiceType(req.ServiceType)
	if !ok {
		return nil, httpx.BadRequest("协助服务类型非法（可选 outline / refine / turnkey）")
	}
	contact := strings.TrimSpace(req.ContactInfo)
	if contact == "" || len([]rune(contact)) > 200 {
		return nil, httpx.BadRequest("请填写有效的联系手机或邮箱（不超过 200 字）")
	}
	note := strings.TrimSpace(req.RequirementNote)
	if len([]rune(note)) > 2000 {
		return nil, httpx.BadRequest("需求备注不能超过 2000 字")
	}
	deliveryEmail := strings.TrimSpace(req.DeliveryEmail)
	if deliveryEmail == "" && strings.Contains(contact, "@") {
		deliveryEmail = contact
	}

	var pidPtr *uuid.UUID
	if trimmed := strings.TrimSpace(req.ProjectID); trimmed != "" {
		pid, perr := uuid.Parse(trimmed)
		if perr != nil {
			return nil, httpx.BadRequest("关联项目标识非法")
		}
		if err := s.ensureProjectOwned(ctx, tid, pid); err != nil {
			return nil, err
		}
		pidPtr = &pid
	}

	var uidPtr *uuid.UUID
	if uid, uerr := uuid.Parse(strings.TrimSpace(userID)); uerr == nil {
		uidPtr = &uid
	}

	row, err := s.q.CreateEngineerAssistOrder(ctx, store.CreateEngineerAssistOrderParams{
		TenantID:        tid,
		ProjectID:       pidPtr,
		UserID:          uidPtr,
		ServiceType:     svcType,
		ContactInfo:     contact,
		RequirementNote: note,
		DeliveryEmail:   deliveryEmail,
	})
	if err != nil {
		return nil, err
	}
	view := toAssistOrderView(row)
	return &view, nil
}

// ListAssistOrders 查询工单列表；非管理员仅返回自己提交的工单。
func (s *Service) ListAssistOrders(ctx context.Context, tenantID, userID string, isAdmin bool, status string) ([]AssistOrderView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	normStatus := ""
	if strings.TrimSpace(status) != "" {
		var ok bool
		normStatus, ok = NormalizeAssistOrderStatus(status)
		if !ok {
			return nil, httpx.BadRequest("工单状态筛选值非法")
		}
	}
	var uidPtr *uuid.UUID
	if !isAdmin {
		uid, uerr := uuid.Parse(strings.TrimSpace(userID))
		if uerr != nil {
			return []AssistOrderView{}, nil
		}
		uidPtr = &uid
	}
	rows, err := s.q.ListEngineerAssistOrders(ctx, tid, uidPtr, normStatus, 100, 0)
	if err != nil {
		return nil, err
	}
	out := make([]AssistOrderView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toAssistOrderView(r))
	}
	return out, nil
}

// UpdateAssistOrder 更新工单处理状态、指派工程师与交付邮箱（管理员）。
func (s *Service) UpdateAssistOrder(ctx context.Context, tenantID, orderID string, req UpdateAssistOrderRequest) (*AssistOrderView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	oid, err := uuid.Parse(strings.TrimSpace(orderID))
	if err != nil {
		return nil, httpx.BadRequest("工单标识非法")
	}
	var statusPtr *string
	if req.Status != nil {
		norm, ok := NormalizeAssistOrderStatus(*req.Status)
		if !ok {
			return nil, httpx.BadRequest("工单状态非法（可选 pending / assigned / in_progress / delivered / closed）")
		}
		statusPtr = &norm
	}
	var engineerPtr *string
	if req.AssignedEngineer != nil {
		trimmed := strings.TrimSpace(*req.AssignedEngineer)
		if len([]rune(trimmed)) > 100 {
			return nil, httpx.BadRequest("工程师姓名不能超过 100 字")
		}
		engineerPtr = &trimmed
	}
	var emailPtr *string
	if req.DeliveryEmail != nil {
		trimmed := strings.TrimSpace(*req.DeliveryEmail)
		if len([]rune(trimmed)) > 200 {
			return nil, httpx.BadRequest("交付邮箱不能超过 200 字")
		}
		emailPtr = &trimmed
	}
	if statusPtr == nil && engineerPtr == nil && emailPtr == nil {
		return nil, httpx.BadRequest("请至少提供一项要更新的工单字段")
	}

	row, err := s.q.UpdateEngineerAssistOrder(ctx, store.UpdateEngineerAssistOrderParams{
		TenantID:         tid,
		OrderID:          oid,
		Status:           statusPtr,
		AssignedEngineer: engineerPtr,
		DeliveryEmail:    emailPtr,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("服务工单不存在")
	}
	if err != nil {
		return nil, err
	}
	view := toAssistOrderView(row)
	return &view, nil
}

func (s *Service) ensureProjectOwned(ctx context.Context, tenantID, projectID uuid.UUID) error {
	var exists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1 AND tenant_id = $2)
	`, projectID, tenantID).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return httpx.NotFound("项目不存在或无权访问")
	}
	return nil
}

func (s *Service) buildAccountView(ctx context.Context, cfg store.TenantCommercialConfig, projectID string, unlocked bool, txs []store.CreditTransaction) *AccountView {
	var publicPresets []settings.PublicModelPreset
	if s.settingsSvc != nil {
		if list, err := s.settingsSvc.ListPublicModelPresets(ctx, cfg.TenantID.String()); err == nil {
			publicPresets = list
		}
	}
	if publicPresets == nil {
		rawPresets := settings.ParseModelPresets(cfg.TierModelRouting)
		publicPresets = make([]settings.PublicModelPreset, 0, len(rawPresets))
		for _, p := range rawPresets {
			publicPresets = append(publicPresets, settings.PublicModelPreset{
				ID:             p.ID,
				Label:          p.Label,
				Description:    p.Description,
				ProfileID:      p.ProfileID,
				ModelName:      p.ModelName,
				EffectiveModel: p.ModelName,
				Available:      true,
			})
		}
	}
	smtpView := s.smtpViewFromEncrypted(cfg.SmtpConfigEnc, cfg.UpdatedAt)

	planTier := cfg.PlanTier
	if norm, ok := NormalizePlanTier(planTier); ok {
		planTier = norm
	} else {
		planTier = "trial"
	}

	txViews := make([]CreditTransactionView, 0, len(txs))
	for _, tx := range txs {
		var uid, pid string
		if tx.UserID != nil {
			uid = tx.UserID.String()
		}
		if tx.ProjectID != nil {
			pid = tx.ProjectID.String()
		}
		txViews = append(txViews, CreditTransactionView{
			ID:           tx.ID.String(),
			UserID:       uid,
			ProjectID:    pid,
			Delta:        tx.Delta,
			Reason:       tx.Reason,
			BalanceAfter: tx.BalanceAfter,
			CreatedAt:    tx.CreatedAt.UTC().Format(time.RFC3339),
		})
	}

	return &AccountView{
		TenantID:         cfg.TenantID.String(),
		PlanTier:         planTier,
		CreditsBalance:   cfg.CreditsBalance,
		RequireUnlockPay: cfg.RequireUnlockPay,
		ModelPresets:     publicPresets,
		SMTP:             smtpView,
		ProjectID:        projectID,
		ProjectUnlocked:  unlocked,
		UnlockCost:       DefaultUnlockCost,
		PreviewPageLimit: s.PreviewPageLimit(),
		Transactions:     txViews,
		UpdatedAt:        cfg.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func toAssistOrderView(row store.EngineerAssistOrder) AssistOrderView {
	var pid, uid string
	if row.ProjectID != nil {
		pid = row.ProjectID.String()
	}
	if row.UserID != nil {
		uid = row.UserID.String()
	}
	return AssistOrderView{
		ID:               row.ID.String(),
		TenantID:         row.TenantID.String(),
		ProjectID:        pid,
		ProjectName:      row.ProjectName,
		UserID:           uid,
		RequesterName:    row.RequesterName,
		RequesterEmail:   row.RequesterEmail,
		ServiceType:      row.ServiceType,
		ContactInfo:      row.ContactInfo,
		RequirementNote:  row.RequirementNote,
		Status:           row.Status,
		AssignedEngineer: row.AssignedEngineer,
		DeliveryEmail:    row.DeliveryEmail,
		CreatedAt:        row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:        row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

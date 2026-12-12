package commercial

import (
	"context"
	"strings"

	"milobid-web/internal/service/settings"
)

const (
	DefaultPreviewPageLimit   = 5
	DefaultUnlockCost         = int32(1)
	DefaultMaxAttachmentBytes = int64(15 << 20) // 15 MiB 超过阈值自动切换为带过期时间的下载链接
	DeliveryLinkTTLHours      = 72
)

// AssistServiceType 工程师协助服务类型。
const (
	ServiceTypeOutline = "outline"
	ServiceTypeRefine  = "refine"
	ServiceTypeTurnkey = "turnkey"
)

// AssistOrderStatus 工程师协助工单状态流转。
const (
	OrderStatusPending    = "pending"
	OrderStatusAssigned   = "assigned"
	OrderStatusInProgress = "in_progress"
	OrderStatusDelivered  = "delivered"
	OrderStatusClosed     = "closed"
)

// NormalizeAssistServiceType 规范化并校验协助服务类型。
func NormalizeAssistServiceType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ServiceTypeOutline:
		return ServiceTypeOutline, true
	case ServiceTypeRefine:
		return ServiceTypeRefine, true
	case ServiceTypeTurnkey:
		return ServiceTypeTurnkey, true
	default:
		return "", false
	}
}

// NormalizeAssistOrderStatus 规范化并校验工单状态。
func NormalizeAssistOrderStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case OrderStatusPending:
		return OrderStatusPending, true
	case OrderStatusAssigned:
		return OrderStatusAssigned, true
	case OrderStatusInProgress:
		return OrderStatusInProgress, true
	case OrderStatusDelivered:
		return OrderStatusDelivered, true
	case OrderStatusClosed:
		return OrderStatusClosed, true
	default:
		return "", false
	}
}

// NormalizePlanTier 规范化并校验租户套餐类型（兼容历史 silver/gold 值平滑映射为 standard）。
func NormalizePlanTier(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "trial", "standard", "enterprise":
		return strings.ToLower(strings.TrimSpace(raw)), true
	case "silver", "gold":
		return "standard", true
	default:
		return "", false
	}
}

type CreditTransactionView struct {
	ID           string `json:"id"`
	UserID       string `json:"userId,omitempty"`
	ProjectID    string `json:"projectId,omitempty"`
	Delta        int32  `json:"delta"`
	Reason       string `json:"reason"`
	BalanceAfter int32  `json:"balanceAfter"`
	CreatedAt    string `json:"createdAt"`
}

type SMTPConfig struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	FromEmail string `json:"fromEmail"`
	FromName  string `json:"fromName"`
	UseTLS    bool   `json:"useTls"`
}

type SMTPConfigView struct {
	Configured     bool   `json:"configured"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	HasPassword    bool   `json:"hasPassword"`
	MaskedPassword string `json:"maskedPassword,omitempty"`
	FromEmail      string `json:"fromEmail"`
	FromName       string `json:"fromName"`
	UseTLS         bool   `json:"useTls"`
	UpdatedAt      string `json:"updatedAt,omitempty"`
}

type SaveSMTPRequest struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	ClearPassword bool   `json:"clearPassword"`
	FromEmail     string `json:"fromEmail"`
	FromName      string `json:"fromName"`
	UseTLS        *bool  `json:"useTls"`
}

type AccountView struct {
	TenantID         string                       `json:"tenantId"`
	PlanTier         string                       `json:"planTier"`
	CreditsBalance   int32                        `json:"creditsBalance"`
	RequireUnlockPay bool                         `json:"requireUnlockPay"`
	ModelPresets     []settings.PublicModelPreset `json:"modelPresets"`
	SMTP             SMTPConfigView               `json:"smtp"`
	ProjectID        string                       `json:"projectId,omitempty"`
	ProjectUnlocked  bool                         `json:"projectUnlocked"`
	UnlockCost       int32                        `json:"unlockCost"`
	PreviewPageLimit int                          `json:"previewPageLimit"`
	Transactions     []CreditTransactionView      `json:"transactions"`
	UpdatedAt        string                       `json:"updatedAt,omitempty"`
}

type UpdateConfigRequest struct {
	PlanTier         *string                 `json:"planTier"`
	RequireUnlockPay *bool                   `json:"requireUnlockPay"`
	ModelPresets     *[]settings.ModelPreset `json:"modelPresets"`
}

type AssistOrderView struct {
	ID               string `json:"id"`
	TenantID         string `json:"tenantId"`
	ProjectID        string `json:"projectId,omitempty"`
	ProjectName      string `json:"projectName,omitempty"`
	UserID           string `json:"userId,omitempty"`
	RequesterName    string `json:"requesterName,omitempty"`
	RequesterEmail   string `json:"requesterEmail,omitempty"`
	ServiceType      string `json:"serviceType"`
	ContactInfo      string `json:"contactInfo"`
	RequirementNote  string `json:"requirementNote"`
	Status           string `json:"status"`
	AssignedEngineer string `json:"assignedEngineer"`
	DeliveryEmail    string `json:"deliveryEmail"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
}

type CreateAssistOrderRequest struct {
	ProjectID       string `json:"projectId"`
	ServiceType     string `json:"serviceType"`
	ContactInfo     string `json:"contactInfo"`
	RequirementNote string `json:"requirementNote"`
	DeliveryEmail   string `json:"deliveryEmail"`
}

type UpdateAssistOrderRequest struct {
	Status           *string `json:"status"`
	AssignedEngineer *string `json:"assignedEngineer"`
	DeliveryEmail    *string `json:"deliveryEmail"`
}

type EmailDeliveryLogView struct {
	ID             string `json:"id"`
	ProjectID      string `json:"projectId"`
	AssetID        string `json:"assetId,omitempty"`
	RecipientEmail string `json:"recipientEmail"`
	Status         string `json:"status"`
	ErrorMessage   string `json:"errorMessage,omitempty"`
	CreatedAt      string `json:"createdAt"`
	SentAt         string `json:"sentAt,omitempty"`
}

type DeliverEmailRequest struct {
	DocumentID     string `json:"documentId,omitempty"`
	ProjectID      string `json:"projectId"`
	AssetID        string `json:"assetId"`
	RecipientEmail string `json:"recipientEmail"`
}

type DeliverEmailResult struct {
	Log                 EmailDeliveryLogView `json:"log"`
	DeliveryMode        string               `json:"deliveryMode"` // attachment | link
	AssetID             string               `json:"assetId"`
	AssetName           string               `json:"assetName"`
	AttachmentSizeBytes int64                `json:"attachmentSizeBytes"`
	DownloadURL         string               `json:"downloadUrl,omitempty"`
	Message             string               `json:"message"`
}

type EmailMessage struct {
	To             string
	Subject        string
	TextBody       string
	HTMLBody       string
	AttachmentName string
	AttachmentMIME string
	AttachmentData []byte
}

// EmailSender 抽象 SMTP 发信器，便于生产发送与单元测试替身替换。
type EmailSender interface {
	Send(ctx context.Context, cfg SMTPConfig, msg EmailMessage) error
}

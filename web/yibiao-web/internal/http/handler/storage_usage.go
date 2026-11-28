package handler

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/taskrun"
	"github.com/patrick/yibiao-web/internal/service/upload"
	"github.com/patrick/yibiao-web/internal/service/workspace"
)

type StorageUsage struct {
	db         *pgxpool.Pool
	uploads    *upload.Service
	layout     *DeveloperLayout
	workspaces *workspace.Manager
	taskRuns   *taskrun.Service
}

func NewStorageUsage(db *pgxpool.Pool, uploads *upload.Service, layout *DeveloperLayout, workspaces *workspace.Manager, taskRuns *taskrun.Service) *StorageUsage {
	return &StorageUsage{db: db, uploads: uploads, layout: layout, workspaces: workspaces, taskRuns: taskRuns}
}

func (h *StorageUsage) Register(g *echo.Group) {
	g.POST("/storage/get-usage", h.Get, middleware.RequireAdministrator)
	g.POST("/storage/clean", h.Clean, middleware.RequireAdministrator)
}

type usageItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Bytes       int64  `json:"bytes"`
}

type usageGroup struct {
	usageItem
	Items []usageItem `json:"items"`
}

type usageSummary struct {
	TotalBytes int64        `json:"totalBytes"`
	ScannedAt  time.Time    `json:"scannedAt"`
	Groups     []usageGroup `json:"groups"`
}

func storageOwner(c echo.Context) (upload.Owner, uuid.UUID, uuid.UUID, error) {
	owner := requestUploadOwner(c)
	tenantID, tenantErr := uuid.Parse(owner.TenantID)
	ownerID, userErr := uuid.Parse(owner.UserID)
	if tenantErr != nil || userErr != nil {
		return owner, uuid.Nil, uuid.Nil, httpx.Unauthorized("账号标识非法")
	}
	return owner, tenantID, ownerID, nil
}

func (h *StorageUsage) workspaceScope(ctx context.Context, tenantID, ownerID uuid.UUID) ([]string, map[string]struct{}, error) {
	ids, err := h.taskRuns.OwnedWorkspaceIDs(ctx, tenantID, ownerID)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	if len(ids) == 0 {
		return ids, nil, nil
	}
	protected, err := h.taskRuns.RetainedWorkspaces(ctx)
	if err != nil {
		return nil, nil, httpx.Internal(err)
	}
	return ids, protected, nil
}

func (h *StorageUsage) usage(ctx context.Context, owner upload.Owner, tenantID, ownerID uuid.UUID) (usageSummary, error) {
	var assetBytes int64
	// Asset versions with identical content may share one storage key.
	err := h.db.QueryRow(ctx, `SELECT COALESCE(SUM(size_bytes), 0)::bigint
		FROM (SELECT MAX(size_bytes) AS size_bytes FROM assets WHERE tenant_id = $1 GROUP BY storage_key) AS stored`, tenantID).Scan(&assetBytes)
	if err != nil {
		return usageSummary{}, httpx.Internal(err)
	}
	activeUploads, expiredUploads := h.uploads.Usage(owner)
	activeFigures, expiredFigures, err := h.layout.figureUsage(ctx, tenantID, ownerID)
	if err != nil {
		return usageSummary{}, httpx.Internal(err)
	}
	ids, protected, err := h.workspaceScope(ctx, tenantID, ownerID)
	if err != nil {
		return usageSummary{}, err
	}
	activeWorkspaces, expiredWorkspaces, err := h.workspaces.Usage(ctx, ids, protected)
	if err != nil {
		return usageSummary{}, httpx.Internal(err)
	}
	retained := assetBytes + activeUploads + activeFigures + activeWorkspaces
	expired := expiredUploads + expiredFigures + expiredWorkspaces
	return usageSummary{
		TotalBytes: retained + expired,
		ScannedAt:  time.Now().UTC(),
		Groups: []usageGroup{
			{
				usageItem: usageItem{"protected", "保留的数据", "资产库文件及仍在保留期或使用中的临时文件", retained},
				Items: []usageItem{
					{"assets", "资产库文件", "含保留的历史版本，按存储文件去重", assetBytes},
					{"active-uploads", "最近的上传文件", "上传或最近一次读取后保留 24 小时", activeUploads},
					{"active-developer-figures", "近期的样张配图", "生成后保留 24 小时", activeFigures},
					{"active-agent-workspaces", "保留的 Agent 任务工作区", "含运行中、待确认和可恢复的任务", activeWorkspaces},
				},
			},
			{
				usageItem: usageItem{"temporary", "可清理的临时文件", "当前账号已过期的上传、样张配图和 Agent 任务工作区", expired},
				Items: []usageItem{
					{"expired-uploads", "已过期的上传", "已导入项目的文件另有保存副本", expiredUploads},
					{"expired-developer-figures", "已过期的样张配图", "生成已超过 24 小时", expiredFigures},
					{"expired-agent-workspaces", "已过期的 Agent 任务工作区", "任务已结束并超过工作区保留期", expiredWorkspaces},
				},
			},
		},
	}, nil
}

func (h *StorageUsage) Get(c echo.Context) error {
	owner, tenantID, ownerID, err := storageOwner(c)
	if err != nil {
		return err
	}
	usage, err := h.usage(c.Request().Context(), owner, tenantID, ownerID)
	if err != nil {
		return err
	}
	return httpx.OK(c, usage)
}

func (h *StorageUsage) Clean(c echo.Context) error {
	var body struct {
		GroupID string `json:"groupId"`
	}
	if err := c.Bind(&body); err != nil || body.GroupID != "temporary" {
		return httpx.BadRequest("请选择可清理的临时文件")
	}
	owner, tenantID, ownerID, err := storageOwner(c)
	if err != nil {
		return err
	}
	ctx := c.Request().Context()
	ids, protected, err := h.workspaceScope(ctx, tenantID, ownerID)
	if err != nil {
		return err
	}
	workspaceFreed, workspaceFailed, err := h.workspaces.CleanExpired(ctx, ids, protected)
	if err != nil {
		return httpx.Internal(err)
	}
	figureFreed, figureFailed, err := h.layout.cleanExpiredFigures(ctx, tenantID, ownerID)
	if err != nil {
		return httpx.Internal(err)
	}
	uploadFreed, uploadFailed, err := h.uploads.CleanExpired(ctx, owner)
	if err != nil {
		return httpx.Internal(err)
	}
	usage, err := h.usage(ctx, owner, tenantID, ownerID)
	if err != nil {
		return err
	}
	return httpx.OK(c, map[string]any{
		"freedBytes":  workspaceFreed + figureFreed + uploadFreed,
		"failedCount": workspaceFailed + figureFailed + uploadFailed,
		"skipped":     []any{},
		"usage":       usage,
	})
}

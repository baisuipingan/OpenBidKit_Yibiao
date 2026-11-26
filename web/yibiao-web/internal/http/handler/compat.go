package handler

import (
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
)

// Compat 提供桌面版专属能力的 Web 兼容实现。
//
// 背景：
//
//	前端是从桌面版移植的，会调用一批桌面版特有的接口：
//	  - 官方账号 / 许可证 / 在线服务状态
//	  - 自动确认（Electron 对话框）
//	  - 公告同步（依赖 Electron 主进程缓存）
//	  - ui.setCurrentView（Electron 多窗口导航）
//
//	Web 版没有这些概念，但**不能返回 404** —— 前端拿不到值会报错、
//	甚至白屏。所以提供「明确的空状态」而不是「接口不存在」。
//
// 设计原则：
//   - 返回结构必须与前端类型完全一致（否则 undefined 报错）
//   - 语义上表达「此功能在 Web 版不适用」，而不是假装成功
//   - 不伪造业务数据
type Compat struct{}

// NewCompat 创建 handler。
func NewCompat() *Compat {
	return &Compat{}
}

// Register 注册路由。
func (h *Compat) Register(g *echo.Group) {
	// 许可证由 Web 平台授权。
	g.POST("/license/get-status", h.LicenseStatus)

	// 在线服务：Web 版所有服务都在服务端，无「必需在线服务」检查
	g.POST("/required-online-services/get-status", h.RequiredOnlineServices)

	// 公告：Web 版未接入公告系统
	g.POST("/notice/sync-current", h.NoticeSync)
	g.POST("/notice/prepare-media", h.PrepareNoticeMedia)
	g.POST("/notice/release-media", h.ReleaseNoticeMedia)

	// 视图导航：桌面版多窗口，Web 版由前端路由自己管
	g.POST("/ui/set-current-view", h.SetCurrentView)
}

// LicenseStatus 返回许可证状态。
//
// Web 版：由平台授权，不需要客户端许可证。
func (h *Compat) LicenseStatus(c echo.Context) error {
	return httpx.OK(c, map[string]any{
		// 视为已授权（平台侧已管控）
		"status":            "active",
		"activated":         true,
		"expiresAt":         "",
		"deviceBound":       false,
		"managedByPlatform": true,
	})
}

// RequiredOnlineServices 返回必需在线服务状态。
//
// Web 版：所有服务都在服务端，客户端无需检查。
func (h *Compat) RequiredOnlineServices(c echo.Context) error {
	return httpx.OK(c, map[string]any{
		// 空列表表示「没有必需检查的在线服务」
		"services": []any{},
		"allReady": true,
		"missing":  []any{},
	})
}

// NoticeSync 同步公告。
//
// Web 版：未接入公告系统，作为空操作成功。
func (h *Compat) NoticeSync(c echo.Context) error {
	return httpx.OK(c, map[string]any{
		"synced":  false,
		"notice":  nil,
		"message": "Web 版未接入公告系统",
	})
}

// SetCurrentView 设置当前视图。
//
// 桌面版：Main 记录当前视图用于多窗口恢复。
// Web 版：前端路由自己管，这里接受但不做任何事。
func (h *Compat) SetCurrentView(c echo.Context) error {
	return httpx.OK(c, map[string]any{"success": true})
}

// NoticeMediaCacheRequest 与前端 NoticeMediaCacheRequest 对齐。
type NoticeMediaCacheRequest struct {
	URL      string `json:"url"`
	NoticeID string `json:"noticeId"`
}

// NoticeCachedMedia 与前端 NoticeCachedMedia 对齐。
type NoticeCachedMedia struct {
	LeaseID  string `json:"leaseId"`
	FilePath string `json:"filePath"`
	URL      string `json:"url"`
	MimeType string `json:"mimeType"`
}

// PrepareNoticeMedia 缓存公告媒体。
//
// Web 版：浏览器可以直接加载 URL，不需要主进程下载到本地再给 file:// 路径。
// 所以直接把原始 URL 返回，前端按 URL 加载即可。
func (h *Compat) PrepareNoticeMedia(c echo.Context) error {
	var req NoticeMediaCacheRequest
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}

	// path 为空 + url 有值 → 前端会当远程资源加载
	return httpx.OK(c, NoticeCachedMedia{
		LeaseID:  "direct-" + req.NoticeID,
		FilePath: "",
		URL:      req.URL,
		MimeType: "",
	})
}

// ReleaseNoticeMedia 释放媒体缓存。
//
// Web 版没有本地缓存，直接成功。
func (h *Compat) ReleaseNoticeMedia(c echo.Context) error {
	return httpx.OK(c, map[string]any{"released": true})
}

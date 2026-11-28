package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/http/middleware"
	"github.com/patrick/yibiao-web/internal/service/export"
	"github.com/patrick/yibiao-web/internal/service/image"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

const layoutFigurePrefix = "developer-layout/"
const layoutFigureLifetime = 24 * time.Hour

var layoutFigureID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type DeveloperLayout struct {
	ai        *AI
	images    *image.Service
	word      *export.Service
	q         *store.Queries
	root      string
	figuresMu sync.RWMutex
}

func NewDeveloperLayout(ai *AI, images *image.Service, word *export.Service, q *store.Queries, root string) *DeveloperLayout {
	return &DeveloperLayout{ai: ai, images: images, word: word, q: q, root: root}
}

func (h *DeveloperLayout) Register(g *echo.Group) {
	admin := middleware.RequireAdministrator
	g.POST("/developer-layout-figure/reset", h.reset, admin)
	g.POST("/developer-layout-figure/render", h.render, admin)
	g.POST("/developer-layout-figure/render-preview", h.preview, admin)
}

func (h *DeveloperLayout) scope(c echo.Context) (storage.Scope, string, error) {
	tenant, user := identity(c)
	ctx := c.Request().Context()
	enabled, err := h.ai.settings.DeveloperMode(ctx, tenant)
	if err != nil {
		return storage.Scope{}, "", httpx.Internal(err)
	}
	if !enabled {
		return storage.Scope{}, "", httpx.Forbidden("请先启用开发者模式")
	}
	project, err := projectID(c)
	if err != nil {
		return storage.Scope{}, "", err
	}
	tenantID, tenantErr := uuid.Parse(tenant)
	ownerID, ownerErr := uuid.Parse(user)
	pid, projectErr := uuid.Parse(project)
	if tenantErr != nil || ownerErr != nil || projectErr != nil {
		return storage.Scope{}, "", httpx.BadRequest("版面测试项目标识无效")
	}
	_, err = h.q.GetProject(ctx, store.GetProjectParams{ID: pid, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return storage.Scope{}, "", httpx.NotFound("版面测试项目不存在")
	}
	if err != nil {
		return storage.Scope{}, "", httpx.Internal(err)
	}
	return storage.Scope{TenantID: tenant, ProjectID: pid.String()}, filepath.Join(h.root, tenantID.String(), ownerID.String(), pid.String()), nil
}

func (h *DeveloperLayout) reset(c echo.Context) error {
	_, dir, err := h.scope(c)
	if err != nil {
		return err
	}
	id := uuid.NewString()
	h.figuresMu.Lock()
	defer h.figuresMu.Unlock()
	if err := os.MkdirAll(filepath.Join(dir, id), 0o700); err != nil {
		return httpx.Internal(err)
	}
	deadline := time.Now().Add(-layoutFigureLifetime)
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if !entry.IsDir() || uuid.Validate(entry.Name()) != nil {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(deadline) {
			_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
		}
	}
	return httpx.OK(c, map[string]string{"assetRoot": id})
}

type layoutFigureRequest struct {
	AssetRoot    string  `json:"assetRoot"`
	ID           string  `json:"id"`
	Generation   string  `json:"generation"`
	Prompt       string  `json:"prompt"`
	Caption      string  `json:"caption"`
	AspectWidth  float64 `json:"aspectWidth"`
	AspectHeight float64 `json:"aspectHeight"`
}

func (h *DeveloperLayout) render(c echo.Context) error {
	scope, dir, err := h.scope(c)
	if err != nil {
		return err
	}
	var req layoutFigureRequest
	if err := c.Bind(&req); err != nil || !layoutFigureID.MatchString(req.ID) || uuid.Validate(req.AssetRoot) != nil {
		return httpx.BadRequest("配图标识无效")
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" || len(req.Prompt) > 16000 || len(req.Caption) > 1200 || req.AspectWidth <= 0 || req.AspectHeight <= 0 {
		return httpx.BadRequest("配图说明或画框尺寸无效")
	}
	ratio := req.AspectWidth / req.AspectHeight
	if ratio < 0.3 || ratio > 8 || math.IsNaN(ratio) {
		return httpx.BadRequest("画框宽高比超出范围")
	}
	runDir := filepath.Join(dir, req.AssetRoot)
	if info, err := os.Lstat(runDir); err != nil || !info.IsDir() || time.Since(info.ModTime()) > layoutFigureLifetime {
		return httpx.NotFound("版面测试已过期，请重新生成正文")
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(c.Request().Context(), 180*time.Second)
	defer cancel()
	imgReq, source, err := h.prepareFigure(ctx, c, scope, req, ratio)
	if err != nil {
		return httpx.Fail(c, "FIGURE_FAILED", err.Error())
	}
	fig, err := h.images.Render(ctx, imgReq)
	if err != nil {
		return httpx.Fail(c, "FIGURE_FAILED", err.Error())
	}
	dimensions, _, err := stdimage.DecodeConfig(bytes.NewReader(fig.Data))
	if err != nil {
		return httpx.Fail(c, "FIGURE_FAILED", "无法读取生成配图的尺寸")
	}
	name := uuid.NewString() + "." + fig.Format.Extension
	path := filepath.Join(runDir, name)
	h.figuresMu.Lock()
	if info, err := os.Lstat(runDir); err != nil || !info.IsDir() {
		h.figuresMu.Unlock()
		return httpx.NotFound("版面测试已过期，请重新生成正文")
	}
	if err := os.WriteFile(path, fig.Data, 0o600); err != nil {
		_ = os.Remove(path)
		h.figuresMu.Unlock()
		return httpx.Internal(err)
	}
	h.figuresMu.Unlock()
	return httpx.OK(c, map[string]any{
		"id": req.ID, "generation": req.Generation, "assetRef": layoutFigurePrefix + req.AssetRoot + "/" + name,
		"width": dimensions.Width, "height": dimensions.Height, "source": source, "elapsedMs": time.Since(started).Milliseconds(),
	})
}

func (h *DeveloperLayout) prepareFigure(ctx context.Context, c echo.Context, scope storage.Scope, req layoutFigureRequest, ratio float64) (image.Request, string, error) {
	figure := image.Request{Scope: scope, FigureID: req.ID, Generation: req.Generation, Prompt: req.Prompt}
	if req.Generation == image.GenerationAI {
		sizeWidth, sizeHeight := 1024, 1024
		if ratio >= 1 {
			sizeHeight = int(math.Round(16/ratio)) * 64
		} else {
			sizeWidth = int(math.Round(16*ratio)) * 64
		}
		figure.ImageSize = fmt.Sprintf("%dx%d", sizeWidth, sizeHeight)
		return figure, "", nil
	}
	var system string
	switch req.Generation {
	case image.GenerationMermaid:
		direction := "TD"
		if ratio >= 1.3 {
			direction = "LR"
		}
		system = "请用 Mermaid 画一张投标技术流程图。只返回源码，首行是 flowchart " + direction + "。中文节点用双引号，最多 12 个节点，精简节点文字。"
	case image.GenerationHTML:
		figure.StaticHTML = true
		figure.Width = 1240
		figure.Height = int(math.Round(float64(figure.Width) / ratio))
		if figure.Height > 3600 {
			figure.Width = int(math.Round(3600 * ratio))
			figure.Height = 3600
		}
		system = fmt.Sprintf("用 HTML 绘制投标技术信息图。只返回完整的 HTML 文档，画布为 %d×%d 像素。内容填满画布，布局清晰，文字至少 24 像素。只使用静态 HTML 和 CSS，不依赖外部资源。", figure.Width, figure.Height)
	default:
		return figure, "", errors.New("未知的配图方式")
	}
	provider, model, err := h.ai.resolveProvider(c, scope.TenantID, nil)
	if err != nil {
		return figure, "", err
	}
	source, err := h.ai.callChat(ctx, scope.TenantID, provider, model, chatRequest{Messages: []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: "图题：" + req.Caption + "\n配图要求：" + req.Prompt},
	}})
	if err != nil {
		return figure, "", err
	}
	source = stripJSONFence(source)
	if req.Generation == image.GenerationMermaid {
		if !strings.HasPrefix(source, "flowchart ") {
			return figure, "", errors.New("模型未返回 Mermaid 流程图")
		}
		figure.Code = source
	} else {
		if !strings.HasPrefix(source, "<") {
			return figure, "", errors.New("模型未返回 HTML 文档")
		}
		figure.HTML = source
	}
	return figure, source, nil
}

func (h *DeveloperLayout) preview(c echo.Context) error {
	_, dir, err := h.scope(c)
	if err != nil {
		return err
	}
	if h.word == nil {
		return httpx.Fail(c, "EXPORT_FAILED", "Word 排版助手未配置")
	}
	var req struct {
		HTML   string          `json:"html"`
		Config json.RawMessage `json:"config"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	if err := validateTemplatePreview(req.HTML, req.Config); err != nil {
		return err
	}
	h.figuresMu.RLock()
	defer h.figuresMu.RUnlock()
	figures := make(map[string]string)
	for _, ref := range openxml.RestrictedBodyAssetReferences(openxml.RestrictedBodyPrefix + req.HTML) {
		path, ok := strings.CutPrefix(ref, layoutFigurePrefix)
		if !ok {
			continue
		}
		run, name, ok := strings.Cut(path, "/")
		ext := filepath.Ext(name)
		if !ok || uuid.Validate(run) != nil || uuid.Validate(strings.TrimSuffix(name, ext)) != nil {
			return httpx.BadRequest("样张配图标识无效")
		}
		if !validLayoutImageExtension(ext) {
			return httpx.BadRequest("样张配图格式无效")
		}
		source := filepath.Join(dir, run, name)
		if info, err := os.Lstat(source); err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) > layoutFigureLifetime {
			return httpx.NotFound("样张配图已过期，请重新生成正文")
		}
		figures[ref] = source
	}
	result, err := h.word.PreviewWithFigures(c.Request().Context(), req.HTML, req.Config, figures)
	if err != nil {
		return httpx.Fail(c, "EXPORT_FAILED", err.Error())
	}
	return httpx.OK(c, result)
}

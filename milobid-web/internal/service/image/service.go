// Package image 编排配图生成。
//
// 三种生成方式（对齐桌面版 contentImageKinds.cjs）：
//   - mermaid：Agent 给源码，浏览器渲染（流程图、架构图）
//   - htmlImage：Agent 给 HTML，浏览器渲染（组织架构、数据看板）
//   - aiImage：调生图模型 API（现场照片、效果图这类）
//
// 图片存进项目资产库，返回 asset-ref 供受限 HTML 引用。
package image

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"milobid-web/internal/service/agenttool"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/render"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/textutil"
)

// 生成方式。
const (
	GenerationMermaid = "mermaid"
	GenerationHTML    = "htmlImage"
	GenerationAI      = "aiImage"
)

// AIOptions 是 AI 生图参数。
type AIOptions struct {
	// Size 图片尺寸，如 "1024x1024"
	Size string
	// Style 风格描述
	Style string
}

// Service 编排图片生成。
type Service struct {
	renderer  *render.Client
	model     func(context.Context, string) (settings.ImageModel, error)
	artifacts *artifact.Service
	log       *slog.Logger

	renderLimits func(context.Context, string) (settings.RenderLimits, error)
	renderQueues renderQueues
}

// NewService 创建服务。
func NewService(renderer *render.Client, model func(context.Context, string) (settings.ImageModel, error), artifacts *artifact.Service,
	log *slog.Logger, limits func(context.Context, string) (settings.RenderLimits, error)) *Service {
	return &Service{
		renderer:     renderer,
		model:        model,
		artifacts:    artifacts,
		log:          log,
		renderLimits: limits,
	}
}

// Request 是生成一张图的请求。
type Request struct {
	Scope   storage.Scope
	OwnerID string
	// TaskID 关联的 Agent 任务
	TaskID string
	// FigureID 配图 ID（用于文件名与溯源）
	FigureID string
	// Generation 生成方式
	Generation string
	// Prompt 提示词（AI 生图用）或说明
	Prompt string
	// Code Mermaid 源码（mermaid 用）
	Code string
	// HTML 片段（htmlImage 用）
	HTML string
	// Width/Height 画布尺寸（htmlImage 用）
	Width  int
	Height int
	// StaticHTML renders user-supplied markup without scripts or network access.
	StaticHTML      bool
	HTMLFrameSize   string
	CheckHTMLLayout bool
	// ImageSize overrides the configured size for a fixed layout frame.
	ImageSize string
	// Alt 替代文本
	Alt string
}

// Result 是生成结果。
type Result struct {
	// AssetRef 供受限 HTML 的 data-yb-asset-ref 引用
	AssetRef string `json:"assetRef"`
	// AssetID 资产 ID
	AssetID string `json:"assetId"`
	// Width / Height 实际尺寸
	Width  int `json:"width"`
	Height int `json:"height"`
	// Generation 使用的生成方式
	Generation string `json:"generation"`
	// AspectRatio 宽高比（宽/高）
	AspectRatio float64 `json:"aspectRatio,omitempty"`
	// TooWide 宽高比超限（图会太扁，Word 里文字看不清）
	TooWide bool `json:"tooWide,omitempty"`
}

// Generate 生成一张配图。
func (s *Service) Generate(ctx context.Context, req Request) (*Result, error) {
	rendered, err := s.Render(ctx, req)
	if err != nil {
		return nil, err
	}
	name := fmt.Sprintf("figures/%s/%s.%s", req.TaskID, req.FigureID, rendered.Format.Extension)
	asset, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope:    req.Scope,
		OwnerID:  req.OwnerID,
		Name:     name,
		Kind:     artifact.KindImage,
		MimeType: rendered.Format.MimeType,
		Content:  bytes.NewReader(rendered.Data),
		Size:     int64(len(rendered.Data)),
		Source:   "agent",
		TaskID:   req.TaskID,
		Metadata: map[string]any{
			"figureId":           req.FigureID,
			"generation":         req.Generation,
			"htmlFrameProcessed": req.Generation == GenerationHTML && req.HTMLFrameSize != "",
			"width":              rendered.Width,
			"height":             rendered.Height,
			"alt":                req.Alt,
			"prompt":             textutil.Truncate(req.Prompt, 500),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("保存配图失败: %w", err)
	}
	s.log.Info("配图已生成",
		slog.String("figure_id", req.FigureID),
		slog.String("generation", req.Generation),
		slog.Int("width", rendered.Width),
		slog.Int("height", rendered.Height),
		slog.Int("bytes", len(rendered.Data)),
	)
	rendered.Result.AssetRef = name
	rendered.Result.AssetID = asset.ID
	return &rendered.Result, nil
}

type RenderedFigure struct {
	Result
	Data   []byte
	Format ImageFormat
}

// Render returns image bytes without creating a project asset.
func (s *Service) Render(ctx context.Context, req Request) (*RenderedFigure, error) {
	if req.FigureID == "" {
		return nil, fmt.Errorf("缺少配图 ID")
	}

	var (
		data        []byte
		width       int
		height      int
		aspectRatio float64
		tooWide     bool
		err         error
	)

	format := ImageFormat{MimeType: "image/png", Extension: "png"}
	switch req.Generation {
	case GenerationMermaid:
		if strings.TrimSpace(req.Code) == "" {
			return nil, fmt.Errorf("配图 %s 缺少 Mermaid 源码", req.FigureID)
		}
		if s.renderer == nil {
			return nil, fmt.Errorf("渲染服务未就绪，无法生成 Mermaid 图片")
		}
		release, acquireErr := s.acquireRender(ctx, req)
		if acquireErr != nil {
			return nil, acquireErr
		}
		defer release()
		var img *render.Image
		img, err = s.renderer.Mermaid(ctx, req.Code, render.MermaidOptions{
			Theme: "default",
			Scale: 2, // 2x 适合打印
			// 限制宽高比：文档配图超过 2:1 会导致文字太小
			MaxAspectRatio: 2.0,
		})
		if err == nil {
			data, width, height = img.Data, img.Width, img.Height
			aspectRatio = img.AspectRatio
			tooWide = img.TooWide
		}

	case GenerationHTML:
		if strings.TrimSpace(req.HTML) == "" {
			return nil, fmt.Errorf("配图 %s 缺少 HTML 内容", req.FigureID)
		}
		if s.renderer == nil {
			return nil, fmt.Errorf("渲染服务未就绪，无法生成 HTML 图片")
		}
		w := req.Width
		if w <= 0 {
			w = 900
		}
		release, acquireErr := s.acquireRender(ctx, req)
		if acquireErr != nil {
			return nil, acquireErr
		}
		defer release()
		var img *render.Image
		img, err = s.renderer.HTML(ctx, req.HTML, render.HTMLOptions{
			Width:           w,
			Height:          req.Height,
			Scale:           2,
			BackgroundColor: "#ffffff",
			Static:          req.StaticHTML,
			FrameSize:       req.HTMLFrameSize,
			CheckLayout:     req.CheckHTMLLayout,
		})
		if err == nil {
			data, width, height = img.Data, img.Width, img.Height
			if req.HTMLFrameSize != "" && height > 0 {
				aspectRatio = float64(width) / float64(height)
			}
		}

	case GenerationAI:
		if s.model == nil {
			return nil, fmt.Errorf("未配置生图模型，无法生成 AI 图片")
		}
		if strings.TrimSpace(req.Prompt) == "" {
			return nil, fmt.Errorf("配图 %s 缺少提示词", req.FigureID)
		}
		model, readErr := s.model(ctx, req.Scope.TenantID)
		if readErr != nil {
			return nil, readErr
		}
		if err := model.Validate(); err != nil {
			return nil, err
		}
		if model.Test.Status != "available" {
			return nil, fmt.Errorf("请联系工作区管理员测试当前生图模型")
		}
		size := model.Size
		if req.ImageSize != "" {
			size = req.ImageSize
		}
		data, err = GenerateConfiguredImage(ctx, req.Scope.TenantID, model, req.Prompt, size)
		if err != nil && size != model.Size && isRejectedImageSize(err) {
			data, err = GenerateConfiguredImage(ctx, req.Scope.TenantID, model, req.Prompt, model.Size)
		}
		if err == nil {
			format, err = InspectGeneratedImage(data)
			width, height = format.Width, format.Height
			if height > 0 {
				aspectRatio = float64(width) / float64(height)
				tooWide = aspectRatio > 2.0
			}
		}

	default:
		return nil, fmt.Errorf("未知的生成方式: %s", req.Generation)
	}

	if err != nil {
		return nil, fmt.Errorf("生成配图 %s 失败: %w", req.FigureID, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("生成配图 %s 得到空图片", req.FigureID)
	}

	return &RenderedFigure{
		Data:   data,
		Format: format,
		Result: Result{
			Width:       width,
			Height:      height,
			Generation:  req.Generation,
			AspectRatio: aspectRatio,
			TooWide:     tooWide,
		},
	}, nil
}

// GenerateForTool 是 agenttool 的适配器。
//
// 把工具调用转成生成请求，返回 asset-ref。
func (s *Service) GenerateForTool(
	ctx context.Context,
	inv agenttool.Invocation,
	args agenttool.GenerateImageArgs,
) (string, string, error) {
	figureID := args.FigureID
	if figureID == "" {
		figureID = fmt.Sprintf("fig-%d", time.Now().UnixNano())
	}

	warning := ""
	frame := ""
	if args.Kind == GenerationHTML && inv.DocumentHTMLFigures {
		frame = args.DocumentFrame()
	}
	res, err := s.Generate(ctx, Request{
		Scope: storage.Scope{
			TenantID:  inv.TenantID,
			ProjectID: inv.ProjectID,
		},
		OwnerID:         inv.UserID,
		TaskID:          inv.TaskID,
		FigureID:        figureID,
		Generation:      args.Kind,
		Prompt:          args.Prompt,
		Code:            args.Code,
		HTML:            args.HTML,
		Width:           args.Width,
		Alt:             args.Alt,
		StaticHTML:      frame != "",
		HTMLFrameSize:   frame,
		CheckHTMLLayout: frame != "" && inv.CheckHTMLFigureLayout,
	})
	if err != nil {
		var layout *render.LayoutIssues
		if errors.As(err, &layout) {
			return "", "", &agenttool.ImageLayoutError{FigureID: figureID, Issues: layout.Issues}
		}
		return "", "", err
	}

	// 宽高比检查：过宽的图在 Word 里文字会太小，提示 Agent 重画
	if res.TooWide {
		warning = fmt.Sprintf(
			"这张图宽高比 %.1f:1 偏扁，放进 Word 后文字可能看不清。"+
				"建议把节点精简到 12 个以内，或拆成两张图后重新生成。",
			res.AspectRatio,
		)
	}

	return res.AssetRef, warning, nil
}

// 编译期断言
var _ agenttool.ImageGenerator = (*Service)(nil)

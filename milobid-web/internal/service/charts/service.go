package charts

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/render"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/storage"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/store"
)

// Service 管理施工进度计划图与现场总平面布置图的持久化、AI 初始化、高清渲染及导出绑定。
type Service struct {
	pool         *pgxpool.Pool
	q            *store.Queries
	tpSvc        *service.TechnicalPlanService
	settings     *settings.Service
	agentSvc     *agent.Service
	artifacts    *artifact.Service
	renderClient *render.Client
	log          *slog.Logger
}

// NewService 创建施工图件服务。
func NewService(
	pool *pgxpool.Pool,
	tpSvc *service.TechnicalPlanService,
	settingsSvc *settings.Service,
	agentSvc *agent.Service,
	artifacts *artifact.Service,
	renderClient *render.Client,
	log *slog.Logger,
) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		pool:         pool,
		q:            store.New(pool),
		tpSvc:        tpSvc,
		settings:     settingsSvc,
		agentSvc:     agentSvc,
		artifacts:    artifacts,
		renderClient: renderClient,
		log:          log,
	}
}

// List 列出当前项目全部施工图件，同时返回锁定工期、明暗标模式与可选绑定章节列表。
func (s *Service) List(ctx context.Context, tenantID, projectID string) (*ListResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListEngineeringCharts(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("查询施工图件失败: %w", err)
	}

	var (
		lockedDuration int
		bidFormatMode  = "open"
		sections       []OutlineSectionOption
		titleByID      = make(map[string]string)
	)
	if s.tpSvc != nil {
		if state, stErr := s.tpSvc.LoadState(ctx, tenantID, projectID); stErr == nil && state != nil {
			lockedDuration = ExtractLockedDurationDays(state)
			if state.BidFormatMode == "blind" {
				bidFormatMode = "blind"
			}
			sections = buildOutlineSectionOptions(state.Outline)
			for _, sec := range sections {
				if sec.Number != "" {
					titleByID[sec.ID] = sec.Number + " " + sec.Title
				} else {
					titleByID[sec.ID] = sec.Title
				}
			}
		}
	}

	items := make([]EngineeringChartDTO, 0, len(rows))
	for _, row := range rows {
		items = append(items, toChartDTO(row, titleByID[row.SectionID]))
	}

	return &ListResult{
		Items:              items,
		LockedDurationDays: lockedDuration,
		BidFormatMode:      bidFormatMode,
		OutlineSections:    sections,
	}, nil
}

// Save 创建或更新施工图件记录。
func (s *Service) Save(ctx context.Context, tenantID, projectID string, req SaveRequest) (*EngineeringChartDTO, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	chartType := strings.TrimSpace(req.ChartType)
	if !ValidChartType(chartType) {
		return nil, httpx.BadRequest("不支持的图件类型，仅支持 schedule_gantt / schedule_network / site_layout")
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = defaultTitleForType(chartType)
	}
	sectionID := strings.TrimSpace(req.SectionID)

	grayscale := false
	if req.Grayscale != nil {
		grayscale = *req.Grayscale
	} else if s.tpSvc != nil {
		if state, stErr := s.tpSvc.LoadState(ctx, tenantID, projectID); stErr == nil && state != nil {
			grayscale = state.Monochrome()
		}
	}

	specRaw := normalizeSpecJSON(chartType, req.Spec)

	var saved store.EngineeringChart
	if strings.TrimSpace(req.ID) != "" {
		cid, pErr := uuid.Parse(strings.TrimSpace(req.ID))
		if pErr != nil {
			return nil, httpx.BadRequest("无效的图件标识")
		}
		saved, err = s.q.UpdateEngineeringChart(ctx, store.UpdateEngineeringChartParams{
			ID:        cid,
			ProjectID: pid,
			TenantID:  tid,
			ChartType: chartType,
			Title:     title,
			SectionID: sectionID,
			Grayscale: grayscale,
			SpecJSON:  specRaw,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("施工图件不存在或已被删除")
		}
		if err != nil {
			return nil, fmt.Errorf("更新施工图件失败: %w", err)
		}
	} else {
		saved, err = s.q.CreateEngineeringChart(ctx, store.CreateEngineeringChartParams{
			ProjectID: pid,
			TenantID:  tid,
			ChartType: chartType,
			Title:     title,
			SectionID: sectionID,
			Grayscale: grayscale,
			SpecJSON:  specRaw,
		})
		if err != nil {
			return nil, fmt.Errorf("创建施工图件失败: %w", err)
		}
	}

	dto := toChartDTO(saved, "")
	return &dto, nil
}

// Render 将指定图件渲染为 2x 高清 PNG 并写入资产库（支持客户端画布上传或服务端 Chromium 无头渲染）。
func (s *Service) Render(ctx context.Context, tenantID, projectID, ownerID, chartID string, req RenderRequest) (*RenderResult, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	cid, err := uuid.Parse(strings.TrimSpace(chartID))
	if err != nil {
		return nil, httpx.BadRequest("无效的图件标识")
	}
	chart, err := s.q.GetEngineeringChart(ctx, tid, pid, cid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.NotFound("施工图件不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取施工图件失败: %w", err)
	}

	effectiveGrayscale := chart.Grayscale
	var grayscaleOverride *bool
	if req.Grayscale != nil {
		effectiveGrayscale = *req.Grayscale
		grayscaleOverride = req.Grayscale
	}

	var pngBytes []byte
	var width, height int

	rawUpload := strings.TrimSpace(req.PNGBase64)
	if rawUpload == "" {
		rawUpload = strings.TrimSpace(req.ImageDataURL)
	}
	if rawUpload != "" {
		decoded, decErr := decodeUploadedImagePNG(rawUpload)
		if decErr != nil {
			return nil, httpx.BadRequest(decErr.Error())
		}
		pngBytes = decoded
		width, height = ReadImageDimensions(pngBytes)
	} else {
		rendered, rw, rh, renErr := s.renderChartToPNGBytes(ctx, tenantID, projectID, chart, effectiveGrayscale)
		if renErr != nil {
			return nil, renErr
		}
		pngBytes, width, height = rendered, rw, rh
	}

	if effectiveGrayscale {
		grayData, gw, gh, gErr := EnsureGrayscaleHighContrastPNG(pngBytes)
		if gErr != nil {
			return nil, fmt.Errorf("生成暗标黑白高对比图失败: %w", gErr)
		}
		pngBytes = grayData
		if gw > 0 && gh > 0 {
			width, height = gw, gh
		}
	}

	if s.artifacts == nil {
		return nil, fmt.Errorf("资产存储服务未就绪")
	}
	assetName := fmt.Sprintf("charts/%s-%s.png", chart.ChartType, chart.ID.String())
	putRes, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{
			TenantID:  tenantID,
			ProjectID: projectID,
		},
		OwnerID:  ownerID,
		Name:     assetName,
		Kind:     artifact.KindImage,
		MimeType: "image/png",
		Content:  bytes.NewReader(pngBytes),
		Size:     int64(len(pngBytes)),
		Source:   "chart",
		Metadata: map[string]any{
			"chartId":   chart.ID.String(),
			"chartType": chart.ChartType,
			"title":     chart.Title,
			"grayscale": effectiveGrayscale,
			"width":     width,
			"height":    height,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("写入图件资产失败: %w", err)
	}

	assetUUID, err := uuid.Parse(putRes.ID)
	if err != nil {
		return nil, fmt.Errorf("解析资产标识失败: %w", err)
	}
	updated, err := s.q.UpdateEngineeringChartRenderedAsset(ctx, tid, pid, cid, assetUUID, grayscaleOverride)
	if err != nil {
		return nil, fmt.Errorf("更新图件渲染资产失败: %w", err)
	}

	dto := toChartDTO(updated, "")
	return &RenderResult{
		Chart:    dto,
		AssetID:  putRes.ID,
		ImageURL: "/api/assets/" + putRes.ID + "/download?inline=1",
		Width:    width,
		Height:   height,
	}, nil
}

// Delete 删除指定施工图件。
func (s *Service) Delete(ctx context.Context, tenantID, projectID, chartID string) error {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return err
	}
	cid, err := uuid.Parse(strings.TrimSpace(chartID))
	if err != nil {
		return httpx.BadRequest("无效的图件标识")
	}
	deleted, err := s.q.DeleteEngineeringChart(ctx, tid, pid, cid)
	if err != nil {
		return fmt.Errorf("删除施工图件失败: %w", err)
	}
	if !deleted {
		return httpx.NotFound("施工图件不存在")
	}
	return nil
}

// AIInitSchedule 根据本项目锁定工期、工程量清单及大纲主要分部，调用 LLM 自动生成 8–20 条施工工序表并严格对齐总工期。
func (s *Service) AIInitSchedule(ctx context.Context, tenantID, projectID string, req AIInitScheduleRequest) (*AIInitScheduleResult, error) {
	if _, _, err := s.resolveProject(ctx, tenantID, projectID); err != nil {
		return nil, err
	}
	if s.settings == nil || s.agentSvc == nil {
		return nil, httpx.Fail(nil, "NOT_CONFIGURED", "AI 模型服务未就绪")
	}
	provider, modelCfg, err := s.settings.ProviderForProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, httpx.NewAPIError(http.StatusOK, "MISSING_PROVIDER", err.Error())
	}

	var (
		lockedDuration int
		projectTitle   string
		outlineSummary string
		boqHighlights  string
		factsSummary   string
	)
	if s.tpSvc != nil {
		if state, stErr := s.tpSvc.LoadState(ctx, tenantID, projectID); stErr == nil && state != nil {
			if err := state.ValidateCurrentDraft(); err != nil {
				return nil, err
			}
			if err := state.CheckDuration(req.TotalDurationDays); err != nil {
				return nil, err
			}
			lockedDuration = ExtractLockedDurationDays(state)
			projectTitle = firstNonEmpty(state.OutlineProjectName, state.TenderFileName, "工程施工项目")
			outlineSummary = summarizeOutlineForSchedule(state.Outline)
			factsRaw, _ := json.Marshal(state.GlobalFacts)
			factsSummary = textutil.Truncate(state.ProjectFoundation.Facts+"\n"+string(factsRaw), 3500) + state.CompilationInstructions()
			boqHighlights = s.collectBOQAndDrawingHighlights(ctx, tenantID, projectID, state)
		}
	}

	if lockedDuration > 0 && req.TotalDurationDays > 0 && req.TotalDurationDays != lockedDuration {
		return nil, httpx.BadRequest("目标工期与已确认工期不一致，请刷新后重试")
	}
	targetDuration := req.TotalDurationDays
	if targetDuration <= 0 {
		targetDuration = lockedDuration
	}
	if targetDuration <= 0 {
		return nil, httpx.BadRequest("请先在招标要求中核实工期，或在编制方案中填写承诺工期")
	}
	startDate := strings.TrimSpace(req.StartDate)
	if startDate == "" {
		startDate = time.Now().Format("2006-01-02")
	}

	systemPrompt := `你是资深工程总承包与一级建造师进度编制专家。请根据招标文件大纲、工程量清单和全局事实，为本项目编制一份逻辑严密、具备平行/搭接流水作业关系的施工进度计划工序表。
严格输出合法 JSON 对象，格式如下：
{
  "tasks": [
    {
      "id": "T1",
      "code": "A",
      "name": "施工准备与现场交接",
      "duration": 15,
      "predecessors": [],
      "group": "施工准备"
    }
  ]
}
硬性约束：
1. 生成 10~18 条核心施工工序（覆盖准备、基础/土方、主体/结构、关键专业分部、收尾与竣工验收）；
2. id 依次为 T1, T2, ..., code 依次为 A, B, C, ...；
3. predecessors 只能引用排在前面的工序 id（严禁自引用或循环依赖），且必须至少包含 2 组平行穿插作业分支（不能全部串联）；
4. duration 为正整数（天数），根据各关键线路之和，使整个网络计划的计算总工期等于目标合同总工期 ` + strconv.Itoa(targetDuration) + ` 天；
5. 仅输出 JSON 对象，不要输出 Markdown 说明。`

	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "项目名称：%s\n", projectTitle)
	fmt.Fprintf(&userPrompt, "目标合同总工期（关键线路计算工期必须严格等于此值）：%d 天\n", targetDuration)
	fmt.Fprintf(&userPrompt, "拟定开工日期：%s\n", startDate)
	if outlineSummary != "" {
		fmt.Fprintf(&userPrompt, "\n【技术标目录大纲参考】\n%s\n", outlineSummary)
	}
	if factsSummary != "" {
		fmt.Fprintf(&userPrompt, "\n【全局事实与现场工况】\n%s\n", factsSummary)
	}
	if boqHighlights != "" {
		fmt.Fprintf(&userPrompt, "\n【工程量清单与图纸要点】\n%s\n", boqHighlights)
	}
	if strings.TrimSpace(req.CustomPrompt) != "" {
		fmt.Fprintf(&userPrompt, "\n【编制补充要求】\n%s\n", strings.TrimSpace(req.CustomPrompt))
	}

	res, err := s.agentSvc.RunTextTask(ctx, agent.TextTaskSpec{
		TenantID:              tenantID,
		ProjectID:             projectID,
		Provider:              provider,
		Model:                 modelCfg,
		System:                systemPrompt,
		Prompt:                userPrompt.String(),
		Timeout:               2 * time.Minute,
		MaxTokens:             3200,
		ResponseFormat:        map[string]string{"type": "json_object"},
		RetryWithoutStreaming: true,
	})
	if err != nil {
		return nil, fmt.Errorf("AI 生成施工工序表失败: %w", err)
	}

	var parsed struct {
		Tasks []ScheduleTask `json:"tasks"`
	}
	cleaned := textutil.StripCodeFence(res.Text)
	if json.Unmarshal([]byte(cleaned), &parsed) != nil || len(parsed.Tasks) == 0 {
		repaired, repErr := s.agentSvc.RunTextTask(ctx, agent.TextTaskSpec{
			TenantID:              tenantID,
			ProjectID:             projectID,
			Provider:              provider,
			Model:                 modelCfg,
			System:                `请将以下内容修复为合法 JSON 对象 {"tasks":[{"id":"T1","code":"A","name":"...","duration":10,"predecessors":[],"group":"..."}]}，不要输出多余文字。`,
			Prompt:                textutil.Truncate(res.Text, 24000),
			Timeout:               90 * time.Second,
			MaxTokens:             3200,
			ResponseFormat:        map[string]string{"type": "json_object"},
			RetryWithoutStreaming: true,
		})
		if repErr != nil {
			return nil, fmt.Errorf("AI 返回工序格式异常且修复失败: %w", repErr)
		}
		if uErr := json.Unmarshal([]byte(textutil.StripCodeFence(repaired.Text)), &parsed); uErr != nil || len(parsed.Tasks) == 0 {
			return nil, fmt.Errorf("未能解析 AI 返回的有效工序表")
		}
	}

	sanitized := sanitizeScheduleTasks(parsed.Tasks)
	normalized := NormalizeDurationToTarget(sanitized, targetDuration)
	cpm := ComputeCPM(normalized)

	return &AIInitScheduleResult{
		TotalDurationDays:  cpm.TotalDurationDays,
		LockedDurationDays: lockedDuration,
		StartDate:          startDate,
		Tasks:              normalized,
		CriticalPathIDs:    cpm.CriticalPathIDs,
		CriticalPathCodes:  cpm.CriticalPathCodes,
		ModelName:          provider.Model,
	}, nil
}

// UploadBasemap 接收本地上传的平面底图（PNG/JPG/WEBP/BMP 或 PDF 首屏渲染），转换为浏览器与导出通用的图片并写入资产库。
func (s *Service) UploadBasemap(ctx context.Context, tenantID, projectID, ownerID, fileName string, raw []byte) (*BasemapUploadResult, error) {
	if _, _, err := s.resolveProject(ctx, tenantID, projectID); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, httpx.BadRequest("底图文件为空")
	}
	if s.artifacts == nil {
		return nil, fmt.Errorf("资产存储服务未就绪")
	}

	lower := strings.ToLower(strings.TrimSpace(fileName))
	var outBytes []byte
	var mimeType = "image/png"
	var ext = ".png"

	if strings.HasSuffix(lower, ".pdf") || (len(raw) >= 4 && string(raw[:4]) == "%PDF") {
		pngBytes, err := renderPDFFirstPageToPNG(ctx, raw)
		if err != nil {
			return nil, httpx.BadRequest(err.Error())
		}
		outBytes = pngBytes
	} else {
		img, format, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			// 允许 SVG 或 WebP 等若不能标准库解码则做基础检查，尽量转为 PNG 统一处理
			if strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".webp") {
				outBytes = raw
				switch {
				case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
					mimeType = "image/jpeg"
					ext = ".jpg"
				case strings.HasSuffix(lower, ".webp"):
					mimeType = "image/webp"
					ext = ".webp"
				}
			} else {
				return nil, httpx.BadRequest("不支持的底图格式，请上传 PNG / JPG / WEBP / PDF 文件")
			}
		} else {
			if format == "jpeg" {
				outBytes = raw
				mimeType = "image/jpeg"
				ext = ".jpg"
			} else if format == "png" {
				outBytes = raw
			} else {
				var buf bytes.Buffer
				if encErr := png.Encode(&buf, img); encErr != nil {
					return nil, fmt.Errorf("转换底图格式失败: %w", encErr)
				}
				outBytes = buf.Bytes()
			}
		}
	}

	width, height := ReadImageDimensions(outBytes)
	base := strings.TrimSuffix(filepath.Base(strings.TrimSpace(fileName)), filepath.Ext(fileName))
	if base == "" {
		base = "basemap"
	}
	assetName := fmt.Sprintf("charts/basemap-%s%s", uuid.NewString()[:8], ext)
	putRes, err := s.artifacts.Put(ctx, artifact.PutRequest{
		Scope: storage.Scope{
			TenantID:  tenantID,
			ProjectID: projectID,
		},
		OwnerID:  ownerID,
		Name:     assetName,
		Kind:     artifact.KindImage,
		MimeType: mimeType,
		Content:  bytes.NewReader(outBytes),
		Size:     int64(len(outBytes)),
		Source:   "upload",
		Metadata: map[string]any{
			"originalFileName": fileName,
			"width":            width,
			"height":           height,
			"role":             "site-layout-basemap",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("保存底图资产失败: %w", err)
	}

	return &BasemapUploadResult{
		AssetID:  putRes.ID,
		FileName: fileName,
		ImageURL: "/api/assets/" + putRes.ID + "/download?inline=1",
		Width:    width,
		Height:   height,
	}, nil
}

// ResolveBoundExportCharts 汇总当前项目已绑定到章节的施工图件，按明/暗标模式自动准备黑白/彩色高清 PNG。
func (s *Service) ResolveBoundExportCharts(ctx context.Context, tenantID, projectID string, blindMode bool) ([]ExportChartImage, error) {
	tid, pid, err := s.resolveProject(ctx, tenantID, projectID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListEngineeringCharts(ctx, tid, pid)
	if err != nil {
		return nil, fmt.Errorf("读取导出施工图件失败: %w", err)
	}

	out := make([]ExportChartImage, 0, len(rows))
	for _, chart := range rows {
		if strings.TrimSpace(chart.SectionID) == "" {
			continue
		}
		effectiveGrayscale := chart.Grayscale || blindMode

		var pngBytes []byte
		var w, h int

		// 若项目为暗标且原进度图是彩色渲染，优先重新用 Chromium 渲染纯黑高对比矢量图
		shouldReRenderVector := effectiveGrayscale && !chart.Grayscale &&
			(chart.ChartType == ChartTypeScheduleGantt || chart.ChartType == ChartTypeScheduleNetwork) &&
			s.renderClient != nil

		if chart.RenderedAsset != nil && !shouldReRenderVector && s.artifacts != nil {
			rc, _, getErr := s.artifacts.GetByID(ctx, tenantID, chart.RenderedAsset.String())
			if getErr == nil {
				data, readErr := io.ReadAll(io.LimitReader(rc, 32<<20))
				_ = rc.Close()
				if readErr == nil && len(data) > 0 {
					pngBytes = data
					w, h = ReadImageDimensions(pngBytes)
				}
			}
		}

		if len(pngBytes) == 0 {
			if s.renderClient == nil {
				s.log.Warn("图件尚未渲染且渲染 sidecar 未就绪，跳过嵌入",
					slog.String("chart_id", chart.ID.String()),
					slog.String("title", chart.Title),
				)
				continue
			}
			rendered, rw, rh, renErr := s.renderChartToPNGBytes(ctx, tenantID, projectID, chart, effectiveGrayscale)
			if renErr != nil {
				s.log.Warn("导出时实时渲染施工图件失败，跳过嵌入",
					slog.String("chart_id", chart.ID.String()),
					slog.String("error", renErr.Error()),
				)
				continue
			}
			pngBytes, w, h = rendered, rw, rh
		}

		if effectiveGrayscale {
			grayData, gw, gh, gErr := EnsureGrayscaleHighContrastPNG(pngBytes)
			if gErr == nil && len(grayData) > 0 {
				pngBytes = grayData
				if gw > 0 && gh > 0 {
					w, h = gw, gh
				}
			}
		}

		if len(pngBytes) == 0 {
			continue
		}
		out = append(out, ExportChartImage{
			ChartID:   chart.ID.String(),
			ChartType: chart.ChartType,
			Title:     chart.Title,
			SectionID: strings.TrimSpace(chart.SectionID),
			AssetRef:  ChartAssetRef(chart),
			PNGBytes:  pngBytes,
			Width:     w,
			Height:    h,
			Grayscale: effectiveGrayscale,
		})
	}
	return out, nil
}

func ChartAssetRef(chart store.EngineeringChart) string {
	return fmt.Sprintf("charts/%s-%s.png", chart.ChartType, chart.ID.String())
}

func (s *Service) renderChartToPNGBytes(
	ctx context.Context,
	tenantID, projectID string,
	chart store.EngineeringChart,
	grayscale bool,
) ([]byte, int, int, error) {
	if s.renderClient == nil {
		return nil, 0, 0, httpx.Fail(nil, "RENDER_UNAVAILABLE", "高清渲染服务（sidecars/render）未就绪，请稍后再试")
	}

	var htmlSnippet string
	var width = 1240

	switch chart.ChartType {
	case ChartTypeScheduleGantt:
		var spec ScheduleSpec
		_ = json.Unmarshal(chart.SpecJSON, &spec)
		htmlSnippet = RenderScheduleGanttHTML(chart.Title, spec, grayscale)
	case ChartTypeScheduleNetwork:
		var spec ScheduleSpec
		_ = json.Unmarshal(chart.SpecJSON, &spec)
		cpm := ComputeCPM(spec.Tasks)
		graph := BuildAOAGraph(cpm)
		if int(graph.Width)+48 > width {
			width = int(graph.Width) + 48
		}
		htmlSnippet = RenderScheduleNetworkHTML(chart.Title, spec, grayscale)
	case ChartTypeSiteLayout:
		var spec SiteLayoutSpec
		_ = json.Unmarshal(chart.SpecJSON, &spec)
		bgDataURL := ""
		if spec.Background.AssetID != "" && s.artifacts != nil {
			if rc, asset, err := s.artifacts.GetByID(ctx, tenantID, spec.Background.AssetID); err == nil {
				raw, readErr := io.ReadAll(io.LimitReader(rc, 24<<20))
				_ = rc.Close()
				if readErr == nil && len(raw) > 0 {
					mt := asset.MimeType
					if mt == "" {
						mt = "image/png"
					}
					bgDataURL = "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(raw)
				}
			}
		}
		if spec.CanvasWidth > 0 {
			width = spec.CanvasWidth + 40
		}
		htmlSnippet = RenderSiteLayoutHTML(chart.Title, spec, bgDataURL, grayscale)
	default:
		return nil, 0, 0, fmt.Errorf("未知图件类型: %s", chart.ChartType)
	}

	img, err := s.renderClient.HTML(ctx, htmlSnippet, render.HTMLOptions{
		Width:           width,
		Scale:           2,
		BackgroundColor: "#ffffff",
	})
	if err != nil {
		return nil, 0, 0, fmt.Errorf("Chromium 高清渲染失败: %w", err)
	}
	w, h := ReadPNGDimensions(img.Data)
	if w == 0 {
		w, h = img.Width, img.Height
	}
	return img.Data, w, h, nil
}

func (s *Service) resolveProject(ctx context.Context, tenantID, projectID string) (uuid.UUID, uuid.UUID, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.Unauthorized("登录态异常，请重新登录")
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return uuid.Nil, uuid.Nil, httpx.BadRequest("项目标识格式非法")
	}
	if _, err := s.q.GetProject(ctx, store.GetProjectParams{ID: pid, TenantID: tid}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, uuid.Nil, httpx.NotFound("项目不存在或无权访问")
		}
		return uuid.Nil, uuid.Nil, fmt.Errorf("校验项目归属失败: %w", err)
	}
	return tid, pid, nil
}

func (s *Service) collectBOQAndDrawingHighlights(ctx context.Context, tenantID, projectID string, state *service.PlanState) string {
	var parts []string
	for _, tf := range state.TenderFiles {
		role := tf.DocRole
		if role == "" {
			role = service.DetectDocRole(tf.FileName, tf.ParserLabel)
		}
		if role != "boq" && role != "drawing" {
			continue
		}
		md, err := s.tpSvc.ReadTenderSourceMarkdown(ctx, tenantID, projectID, tf.ID)
		if err != nil || strings.TrimSpace(md) == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("[%s] %s", tf.FileName, textutil.Truncate(strings.TrimSpace(md), 2200)))
	}
	return textutil.Truncate(strings.Join(parts, "\n\n"), 4800)
}

// ExtractLockedDurationDays 从全局事实与项目概览中识别锁定的合同工期（天）。
func ExtractLockedDurationDays(state *service.PlanState) int {
	if state == nil {
		return 0
	}
	if state.SchemeReview.Duration > 0 && state.CheckDuration(state.SchemeReview.Duration) == nil {
		return state.SchemeReview.Duration
	}
	if r := state.ProjectFoundation.Rules; r != nil {
		if r.DurationLimit {
			return 0
		}
		return r.Duration
	}
	if days := describedDuration(state.ProjectFoundation.Facts); days > 0 {
		return days
	}
	for _, raw := range state.GlobalFacts {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		// 兼容分组结构 { groupName, items: [{ key, label, value }] } 或扁平结构
		if items, ok := m["items"].([]any); ok {
			for _, itemRaw := range items {
				if itemMap, ok := itemRaw.(map[string]any); ok {
					if days := matchDurationFromMap(itemMap); days > 0 {
						return days
					}
				}
			}
		}
		if days := matchDurationFromMap(m); days > 0 {
			return days
		}
	}
	return describedDuration(state.ProjectOverview + "\n" + state.TechRequirements)
}

var describedDays = regexp.MustCompile(`(?:工期|施工周期)\s*(?:要求|为|共计|共|约|[:：])*\s*(\d{1,4})\s*(?:个)?(?:日历天|天)`)

func describedDuration(text string) int {
	days := 0
	for _, match := range describedDays.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.Atoi(match[1])
		if n <= 0 || n > 3650 || (days != 0 && n != days) {
			return 0
		}
		days = n
	}
	return days
}

var durationPattern = regexp.MustCompile(`(\d{1,4})\s*(?:个)?(?:日历天|天|日)`)
var monthPattern = regexp.MustCompile(`(\d{1,3})\s*(?:个)?月`)

func matchDurationFromMap(m map[string]any) int {
	label := strings.TrimSpace(firstStringField(m, "label", "name", "key", "title", "field"))
	val := strings.TrimSpace(firstStringField(m, "value", "val", "content", "defaultValue"))
	if label == "" && val == "" {
		return 0
	}
	if !strings.Contains(label, "工期") && !strings.Contains(label, "施工周期") && !strings.Contains(label, "日历天") {
		return 0
	}
	if days := parseDurationDaysFromText(val); days > 0 {
		return days
	}
	if n, err := strconv.Atoi(val); err == nil && n > 0 && n <= 3650 {
		return n
	}
	return 0
}

func parseDurationDaysFromText(text string) int {
	if text == "" {
		return 0
	}
	if m := durationPattern.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 3650 {
			return n
		}
	}
	if m := monthPattern.FindStringSubmatch(text); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 120 {
			return n * 30
		}
	}
	return 0
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return tv
				}
			case float64:
				return strconv.Itoa(int(tv))
			case int:
				return strconv.Itoa(tv)
			}
		}
	}
	return ""
}

func summarizeOutlineForSchedule(nodes []service.OutlineNode) string {
	if len(nodes) == 0 {
		return ""
	}
	var lines []string
	for _, n := range nodes {
		if n.Level <= 2 {
			lines = append(lines, strings.Repeat("  ", maxInt(int(n.Level)-1, 0))+"- "+strings.TrimSpace(n.Title))
		}
		if len(lines) >= 35 {
			break
		}
	}
	return strings.Join(lines, "\n")
}

func buildOutlineSectionOptions(nodes []service.OutlineNode) []OutlineSectionOption {
	if len(nodes) == 0 {
		return nil
	}
	children := make(map[string][]service.OutlineNode)
	var roots []service.OutlineNode
	for _, n := range nodes {
		if n.ParentNodeID == nil || *n.ParentNodeID == "" {
			roots = append(roots, n)
		} else {
			children[*n.ParentNodeID] = append(children[*n.ParentNodeID], n)
		}
	}
	sortNodes := func(list []service.OutlineNode) {
		for i := 1; i < len(list); i++ {
			for j := i; j > 0 && list[j].SortOrder < list[j-1].SortOrder; j-- {
				list[j], list[j-1] = list[j-1], list[j]
			}
		}
	}
	sortNodes(roots)

	out := make([]OutlineSectionOption, 0, len(nodes))
	var walk func(list []service.OutlineNode, prefix string)
	walk = func(list []service.OutlineNode, prefix string) {
		for i, n := range list {
			num := prefix + strconv.Itoa(i+1)
			kids := children[n.NodeID]
			out = append(out, OutlineSectionOption{
				ID:     n.NodeID,
				Number: num,
				Title:  n.Title,
				Level:  int(n.Level),
				IsLeaf: len(kids) == 0,
			})
			if len(kids) > 0 {
				sortNodes(kids)
				walk(kids, num+".")
			}
		}
	}
	walk(roots, "")
	return out
}

func toChartDTO(row store.EngineeringChart, sectionTitle string) EngineeringChartDTO {
	dto := EngineeringChartDTO{
		ID:           row.ID.String(),
		ProjectID:    row.ProjectID.String(),
		ChartType:    row.ChartType,
		Title:        row.Title,
		SectionID:    row.SectionID,
		SectionTitle: sectionTitle,
		Grayscale:    row.Grayscale,
		Spec:         row.SpecJSON,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
	if row.RenderedAsset != nil {
		dto.RenderedAssetID = row.RenderedAsset.String()
		dto.ThumbnailURL = "/api/assets/" + row.RenderedAsset.String() + "/download?inline=1"
	}
	return dto
}

func defaultTitleForType(chartType string) string {
	switch chartType {
	case ChartTypeScheduleGantt:
		return "施工总进度计划横道图"
	case ChartTypeScheduleNetwork:
		return "施工进度双代号网络计划图"
	case ChartTypeSiteLayout:
		return "施工现场总平面布置图"
	default:
		return "工程施工图件"
	}
}

func normalizeSpecJSON(chartType string, raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "" {
		raw = json.RawMessage("{}")
	}
	switch chartType {
	case ChartTypeScheduleGantt, ChartTypeScheduleNetwork:
		var spec ScheduleSpec
		if json.Unmarshal(raw, &spec) == nil {
			spec.Tasks = sanitizeScheduleTasks(spec.Tasks)
			cpm := ComputeCPM(spec.Tasks)
			if cpm.TotalDurationDays > 0 {
				spec.TotalDurationDays = cpm.TotalDurationDays
			}
			if b, err := json.Marshal(spec); err == nil {
				return b
			}
		}
	case ChartTypeSiteLayout:
		var spec SiteLayoutSpec
		if json.Unmarshal(raw, &spec) == nil {
			if spec.CanvasWidth <= 0 {
				spec.CanvasWidth = 1200
			}
			if spec.CanvasHeight <= 0 {
				spec.CanvasHeight = 760
			}
			if b, err := json.Marshal(spec); err == nil {
				return b
			}
		}
	}
	return raw
}

func sanitizeScheduleTasks(tasks []ScheduleTask) []ScheduleTask {
	out := make([]ScheduleTask, 0, len(tasks))
	seen := make(map[string]bool, len(tasks))
	for i, t := range tasks {
		id := strings.TrimSpace(t.ID)
		if id == "" || seen[id] {
			id = fmt.Sprintf("T%d", i+1)
		}
		seen[id] = true
		code := strings.TrimSpace(t.Code)
		if code == "" {
			code = defaultTaskCode(i)
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = fmt.Sprintf("施工工序 %d", i+1)
		}
		dur := t.Duration
		if dur < 1 {
			dur = 1
		}
		preds := make([]string, 0, len(t.Predecessors))
		for _, p := range t.Predecessors {
			p = strings.TrimSpace(p)
			if p != "" && p != id {
				preds = append(preds, p)
			}
		}
		out = append(out, ScheduleTask{
			ID:           id,
			Code:         code,
			Name:         name,
			Duration:     dur,
			Predecessors: preds,
			Group:        strings.TrimSpace(t.Group),
		})
	}
	return out
}

func decodeUploadedImagePNG(raw string) ([]byte, error) {
	if idx := strings.Index(raw, ","); idx >= 0 && strings.HasPrefix(strings.ToLower(raw[:idx]), "data:") {
		raw = raw[idx+1:]
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("图片 Base64 解码失败: %w", err)
	}
	if len(decoded) == 0 {
		return nil, fmt.Errorf("上传的图片内容为空")
	}
	if len(decoded) >= 8 && decoded[0] == 0x89 && decoded[1] == 'P' && decoded[2] == 'N' && decoded[3] == 'G' {
		return decoded, nil
	}
	img, _, decErr := image.Decode(bytes.NewReader(decoded))
	if decErr != nil {
		return nil, fmt.Errorf("上传内容不是有效的 PNG/JPEG 图片")
	}
	var buf bytes.Buffer
	if encErr := png.Encode(&buf, img); encErr != nil {
		return nil, fmt.Errorf("转换 PNG 失败: %w", encErr)
	}
	return buf.Bytes(), nil
}

func renderPDFFirstPageToPNG(ctx context.Context, pdfBytes []byte) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "chart-pdf-basemap-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	pdfPath := filepath.Join(tmpDir, "source.pdf")
	if err := os.WriteFile(pdfPath, pdfBytes, 0o600); err != nil {
		return nil, fmt.Errorf("写入临时 PDF 失败: %w", err)
	}
	outPrefix := filepath.Join(tmpDir, "page")
	cmd := exec.CommandContext(ctx, "pdftoppm", "-png", "-r", "180", "-f", "1", "-l", "1", "-singlefile", pdfPath, outPrefix)
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("PDF 转底图失败（请确认已安装 pdftoppm 或改传 PNG/JPG）：%s", strings.TrimSpace(string(output)))
	}
	pngPath := outPrefix + ".png"
	data, err := os.ReadFile(pngPath)
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("PDF 转底图未生成有效 PNG")
	}
	return data, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

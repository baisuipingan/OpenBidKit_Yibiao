package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service"
	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/service/textutil"
	"milobid-web/internal/service/upload"
	"milobid-web/internal/store"
)

type blindExtractionTask struct {
	ID        string                  `json:"task_id"`
	Type      string                  `json:"type"`
	Status    string                  `json:"status"`
	Progress  int                     `json:"progress"`
	Logs      []string                `json:"logs"`
	StartedAt time.Time               `json:"started_at"`
	UpdatedAt time.Time               `json:"updated_at"`
	Error     string                  `json:"error,omitempty"`
	Stats     *agent.BlindPresetStats `json:"stats,omitempty"`
}

func (h *Blind) SetTenderExtraction(agentSvc *agent.Service, settingsSvc *settings.Service, planSvc *service.TechnicalPlanService) {
	h.agent = agentSvc
	h.settings = settingsSvc
	h.plan = planSvc
}

func (h *Blind) GetTenderSources(c echo.Context) error {
	tenantID, _ := identity(c)
	pid, err := projectUUID(c)
	if err != nil {
		return err
	}
	state, err := h.plan.LoadState(c.Request().Context(), tenantID, pid.String())
	if err != nil {
		return httpx.Internal(err)
	}
	fileName := ""
	if state.TenderFile != nil {
		fileName = state.TenderFile.FileName
	}
	return httpx.OK(c, map[string]any{"technicalPlan": map[string]any{"available": fileName != "", "fileName": fileName}})
}

func (h *Blind) StartTenderExtraction(c echo.Context) error {
	tid, err := tenantUUID(c)
	if err != nil {
		return err
	}
	pid, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		Source     string `json:"source"`
		FilePath   string `json:"filePath"`
		CheckAsset string `json:"checkAsset"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	var readTender func(context.Context) (string, error)
	var fileName string
	switch req.Source {
	case "technical-plan":
		state, err := h.plan.LoadState(ctx, tid.String(), pid.String())
		if err != nil {
			return httpx.Internal(err)
		}
		if state.TenderFile == nil {
			return httpx.BadRequest("技术方案中还没有上传招标文件")
		}
		fileName = state.TenderFile.FileName
		readTender = func(ctx context.Context) (string, error) {
			return h.plan.ReadTenderMarkdown(ctx, tid.String(), pid.String())
		}
	case "file":
		owner := requestUploadOwner(c)
		path, err := h.uploads.Resolve(owner, req.FilePath)
		if err != nil {
			return httpx.BadRequest("招标文件不存在或已过期")
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".pdf", ".docx", ".doc", ".wps":
		default:
			return httpx.BadRequest("请选择 PDF 或 Word 招标文件")
		}
		fileName = filepath.Base(path)
		if uploadID, ok := strings.CutPrefix(req.FilePath, upload.Scheme); ok {
			if entry, ok := h.uploads.Get(owner, uploadID); ok {
				fileName = entry.FileName
			}
		}
		readTender = func(ctx context.Context) (string, error) {
			doc, err := h.settings.ParseDocument(ctx, tid.String(), path)
			if err != nil {
				return "", err
			}
			return doc.Markdown, nil
		}
	default:
		return httpx.BadRequest("请选择招标文件来源")
	}
	provider, model, err := h.settings.Provider(ctx, tid.String())
	if err != nil {
		return httpx.BadRequest(err.Error())
	}
	release, err := h.reserve(pid)
	if err != nil {
		return err
	}
	check, err := h.q.GetBlindCheck(ctx, store.GetBlindCheckParams{TenantID: tid, ProjectID: pid})
	if err != nil || check.FileName == "" {
		release()
		return httpx.BadRequest("请先导入待检文件")
	}

	_, userID := identity(c)
	if req.CheckAsset != "" {
		key, err := h.q.BlindInputFileKey(ctx, check.ID)
		if err != nil || blindSourceAsset(key) != req.CheckAsset {
			release()
			return httpx.BadRequest("待检文件已更换，请重新选择")
		}
	}
	now := time.Now()
	task := blindExtractionTask{
		ID: uuid.NewString(), Type: "blind-check-preset-extraction",
		Status: "running", Progress: 5, Logs: []string{"正在读取招标文件"},
		StartedAt: now, UpdatedAt: now,
	}
	initial, err := json.Marshal(task)
	if err != nil {
		release()
		return httpx.Internal(err)
	}
	if err := h.q.StoreBlindExtractionTask(ctx, check.ID, initial); err != nil {
		release()
		return httpx.Internal(err)
	}
	go func(task blindExtractionTask) {
		handedOff := false
		defer func() {
			if !handedOff {
				release()
			}
		}()
		runCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		err := h.extractTender(runCtx, check, task, fileName, readTender, provider, model)
		if err == nil && req.CheckAsset != "" {
			var latest store.BlindCheck
			latest, err = h.q.GetBlindCheck(runCtx, store.GetBlindCheckParams{TenantID: tid, ProjectID: pid})
			if err == nil {
				err = h.launchInspection(runCtx, latest, tid.String(), userID, false, req.CheckAsset, release)
				handedOff = err == nil
			}
		}
		if err != nil {
			task.Status, task.Progress, task.Error, task.UpdatedAt = "error", 100, err.Error(), time.Now()
			raw, _ := json.Marshal(task)
			finalCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = h.q.StoreBlindExtractionTask(finalCtx, check.ID, raw)
		}
	}(task)
	return httpx.OK(c, task)
}

func (h *Blind) extractTender(ctx context.Context, check store.BlindCheck, task blindExtractionTask, fileName string, readTender func(context.Context) (string, error), provider agent.Provider, model agent.ModelConfig) error {
	progress := func(value int, message string) error {
		task.Progress, task.UpdatedAt = value, time.Now()
		task.Logs = append(task.Logs, message)
		raw, _ := json.Marshal(task)
		return h.q.StoreBlindExtractionTask(ctx, check.ID, raw)
	}
	markdown, err := readTender(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(markdown) == "" {
		return errors.New("招标文件中没有可读取的文字")
	}
	if err := progress(30, "正在定位格式条款"); err != nil {
		return err
	}
	prompt, err := h.agent.PrepareBlindPreset(ctx, markdown)
	if err != nil {
		return err
	}
	if prompt.Prompt == "" {
		return errors.New("未在招标文件中找到技术标排版要求")
	}
	if err := progress(40, "AI 正在提取格式要求"); err != nil {
		return err
	}
	response, err := h.agent.RunTextTask(ctx, agent.TextTaskSpec{
		Provider: provider, Model: model, System: prompt.System, Prompt: prompt.Prompt, MaxTokens: 4096,
	})
	if err != nil {
		return err
	}
	parsed := json.RawMessage(textutil.StripCodeFence(response.Text))
	if !json.Valid(parsed) {
		return errors.New("模型没有返回有效的格式要求 JSON")
	}
	if err := progress(85, "正在核对原文并生成预设"); err != nil {
		return err
	}
	extraction, err := h.agent.FinishBlindPreset(ctx, markdown, parsed)
	if err != nil {
		return err
	}
	if extraction.Stats.FieldCount == 0 {
		return errors.New("AI 未提取到可检查的格式要求，请核对招标文件是否包含技术标排版要求")
	}

	name := textutil.Truncate(strings.TrimSuffix(fileName, filepath.Ext(fileName)), 20) + " · 暗标"
	preset := store.BlindCustomPreset{ID: uuid.New(), Name: name, Profile: extraction.Profile}
	now := time.Now()
	extraction.Source["version"] = 1
	extraction.Source["tenderName"] = fileName
	extraction.Source["extractedAt"] = now
	preset.Source, err = json.Marshal(extraction.Source)
	if err != nil {
		return err
	}
	extraction.Stats.PresetID = preset.ID.String()
	extraction.Stats.PresetName = preset.Name
	task.Status, task.Progress, task.UpdatedAt = "success", 100, now
	task.Stats = &extraction.Stats
	task.Logs = append(task.Logs, fmt.Sprintf("已生成预设「%s」，提取 %d 项格式要求", preset.Name, extraction.Stats.FieldCount))
	raw, _ := json.Marshal(task)
	return h.q.CompleteBlindExtraction(ctx, check.ID, check.TenantID, preset, markdown, raw)
}

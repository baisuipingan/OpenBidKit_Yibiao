package handler

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service"
	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func (h *TechnicalPlan) SetBusinessWord(client *openxml.Client) {
	h.businessWord = client
}

// StartBidTemplateExtraction prepares the business document from the imported Word source.
func (h *TechnicalPlan) StartBidTemplateExtraction(c echo.Context) error {
	if h.businessWord == nil || h.tasks == nil {
		return httpx.Fail(c, "NOT_AVAILABLE", "商务模版提取助手尚未部署")
	}
	tenantID, userID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	release, err := h.reserveTenderMutation(tenantID, pid)
	if err != nil {
		return err
	}

	id := uuid.NewString()
	const taskType = "bid-template-extraction"
	h.tasks.Track(id, taskType)
	h.tasks.publishTask(tenantID, userID, pid, map[string]any{
		"task":               map[string]any{"task_id": id, "type": taskType, "status": "running", "progress": 0},
		"technicalPlanPatch": map[string]any{},
	})
	go func() {
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		task := map[string]any{"task_id": id, "type": taskType, "status": "success", "progress": 100}
		propose := func(ctx context.Context, prompt string) (string, error) {
			if h.tasks.textAgent == nil {
				return "", errors.New("规则表定位助手尚未就绪")
			}
			provider, model, err := h.tasks.settings.Provider(ctx, tenantID)
			if err != nil {
				return "", err
			}
			result, err := h.tasks.textAgent.RunTextTask(ctx, agent.TextTaskSpec{
				TenantID: tenantID, ProjectID: pid, Provider: provider, Model: model,
				Prompt: prompt, Timeout: 4 * time.Minute, MaxTokens: 4000,
			})
			if err != nil {
				return "", err
			}
			return result.Text, nil
		}
		if err := h.svc.ExtractBusinessTemplate(ctx, h.businessWord, tenantID, pid, userID, propose); err != nil {
			task["status"], task["error"] = "error", err.Error()
		}
		finalCtx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		state, _ := h.svc.LoadState(finalCtx, tenantID, pid)
		patch := map[string]any{"bidTemplateExtractionTask": task}
		if state != nil {
			patch["bidTemplateExists"] = state.BidTemplateExists
			patch["bidTemplateChapterIds"] = state.BidTemplateChapterIDs
		}
		h.tasks.MarkDone(id, task["status"].(string))
		h.tasks.publishTask(tenantID, userID, pid, map[string]any{"task": task, "technicalPlanPatch": patch})
	}()
	return httpx.OK(c, map[string]any{"success": true, "taskId": id})
}

func (h *TechnicalPlan) GetBusinessFillReview(c echo.Context) error {
	tid, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	review, err := h.svc.BusinessFillReview(c.Request().Context(), tid, pid)
	if errors.Is(err, service.ErrBusinessTemplateUnavailable) {
		return httpx.OKNull(c)
	}
	if err != nil {
		return httpx.Internal(err)
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return httpx.OK(c, review)
}

func (h *TechnicalPlan) SaveBusinessFillReview(c echo.Context) error {
	if h.businessWord == nil {
		return httpx.Fail(c, "NOT_AVAILABLE", "商务模版回填助手尚未部署")
	}
	tid, ownerID := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	var req struct {
		Values []service.BusinessReviewValue `json:"values"`
	}
	if err := c.Bind(&req); err != nil || req.Values == nil {
		return httpx.BadRequest("缺少商务模版填写结果")
	}
	release, err := h.reserveTenderMutation(tid, pid)
	if err != nil {
		return err
	}
	defer release()

	if err := h.svc.FillBusinessTemplate(c.Request().Context(), h.businessWord, tid, pid, ownerID, req.Values); err != nil {
		return httpx.Fail(c, "BUSINESS_FILL_FAILED", err.Error())
	}
	return h.LoadState(c)
}

func (h *TechnicalPlan) OpenBidTemplate(c echo.Context) error {
	tid, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id, err := h.svc.BusinessTemplateAssetID(c.Request().Context(), tid, pid)
	if errors.Is(err, service.ErrBusinessTemplateUnavailable) {
		return httpx.OK(c, map[string]any{"success": false, "message": err.Error()})
	}
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, map[string]any{"success": true, "assetId": id})
}

func (h *TechnicalPlan) PreviewBusinessChapterWord(c echo.Context) error {
	tid, _ := identity(c)
	pid, err := projectID(c)
	if err != nil {
		return err
	}
	id, err := previewNodeID(c)
	if err != nil {
		return err
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	if h.businessWord == nil {
		return httpx.OKNull(c)
	}
	data, err := h.svc.PreviewBusinessChapter(c.Request().Context(), h.businessWord, tid, pid, id)
	if err != nil {
		return httpx.Internal(err)
	}
	if len(data) == 0 {
		return httpx.OKNull(c)
	}
	return httpx.OK(c, data)
}

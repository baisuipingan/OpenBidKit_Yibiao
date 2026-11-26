package handler

import (
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/agent"
)

const AgentStageValidationPath = "/api/agent-stage-validation"

func RegisterAgentStageValidation(e *echo.Echo, agents *agent.Service, internalToken string) {
	e.POST(AgentStageValidationPath, func(c echo.Context) error {
		if internalToken != "" && c.Request().Header.Get("Authorization") != "Bearer "+internalToken {
			return httpx.Unauthorized("内部令牌无效")
		}
		var req struct {
			SessionID string             `json:"sessionId"`
			TaskID    string             `json:"taskId"`
			StageID   string             `json:"stageId"`
			Prepare   bool               `json:"prepare"`
			Answer    *agent.StageAnswer `json:"answer"`
		}
		if err := c.Bind(&req); err != nil || req.SessionID == "" || req.TaskID == "" || req.StageID == "" {
			return httpx.BadRequest("缺少阶段校验信息")
		}
		if req.Prepare {
			result, err, ok := agents.PrepareStage(c.Request().Context(), req.SessionID, req.TaskID, req.StageID, req.Answer)
			if !ok {
				return httpx.Forbidden("阶段准备不可用")
			}
			if err != nil {
				return httpx.Fail(c, "STAGE_PREPARATION_FAILED", err.Error())
			}
			return httpx.OK(c, result)
		}
		err, ok := agents.ValidateStage(c.Request().Context(), req.SessionID, req.TaskID, req.StageID)
		if !ok {
			return httpx.Forbidden("阶段校验不可用")
		}
		issues := make([]map[string]string, 0, 1)
		if err != nil {
			issues = append(issues, map[string]string{"severity": "blocking", "message": err.Error()})
		}
		return httpx.OK(c, map[string]any{"issues": issues})
	})
}

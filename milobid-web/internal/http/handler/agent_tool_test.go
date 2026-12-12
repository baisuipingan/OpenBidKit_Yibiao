package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/http/middleware"
	"milobid-web/internal/service/agent"
)

type stubQuestionLister struct {
	questions []map[string]any
}

func (s stubQuestionLister) ListQuestions(_ context.Context, _ string) ([]map[string]any, error) {
	return s.questions, nil
}

type stubQuestionAnswerer struct {
	err error
}

func (s stubQuestionAnswerer) AnswerQuestion(_ context.Context, _, _, _ string) error {
	return s.err
}

func TestGetPendingQuestionIncludesProjectID(t *testing.T) {
	h := NewAgentTool(
		nil,
		"",
		nil,
		stubQuestionAnswerer{},
		stubQuestionLister{questions: []map[string]any{{
			"questionId":    "q-1",
			"question":      "当前目录有 12 个 AI 生成小节，目标约为 11 个",
			"options":       []any{"接受当前结果", "允许 Agent 自行调整"},
			"defaultAnswer": "接受当前结果",
			"customOption":  "自定义需求",
			"askedAt":       "2026-12-09T12:00:00Z",
		}}},
		nil,
		func(tenantID, userID, project string) []agent.SessionContext {
			return []agent.SessionContext{{
				SessionID: "sess-1",
				TaskID:    "task-1",
				TenantID:  tenantID,
				UserID:    userID,
				ProjectID: project,
				Type:      "outline",
			}}
		},
	)

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/agent/get-pending-question", strings.NewReader(`{}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(middleware.CtxTenantID, "tenant-1")
	c.Set(middleware.CtxUserID, "user-1")
	c.Set(middleware.CtxProject, "proj-1")

	if err := h.GetPendingQuestion(c); err != nil {
		t.Fatalf("GetPendingQuestion returned error: %v", err)
	}

	var envelope struct {
		OK   bool           `json:"ok"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !envelope.OK {
		t.Fatalf("expected ok=true, got %s", rec.Body.String())
	}
	if envelope.Data["project_id"] != "proj-1" {
		t.Fatalf("expected project_id=proj-1, got %#v", envelope.Data["project_id"])
	}
	if envelope.Data["session_id"] != "sess-1" {
		t.Fatalf("expected session_id=sess-1, got %#v", envelope.Data["session_id"])
	}
}

func TestAnswerQuestionNormalizesExpiredSidecarErrorToNotFound(t *testing.T) {
	h := NewAgentTool(
		nil,
		"",
		nil,
		stubQuestionAnswerer{err: &agent.SidecarError{Code: "QUESTION_NOT_FOUND", Message: "问题不存在或已超时"}},
		stubQuestionLister{questions: []map[string]any{{
			"questionId": "q-1",
			"options":    []any{"接受当前结果"},
		}}},
		nil,
		func(tenantID, userID, project string) []agent.SessionContext {
			return []agent.SessionContext{{
				SessionID: "sess-1",
				TaskID:    "task-1",
				TenantID:  tenantID,
				UserID:    userID,
				ProjectID: project,
			}}
		},
	)

	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/agent/answer-question", strings.NewReader(`{"question_id":"q-1","option_id":"opt-1"}`))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	c.Set(middleware.CtxTenantID, "tenant-1")
	c.Set(middleware.CtxUserID, "user-1")
	c.Set(middleware.CtxProject, "proj-1")

	err := h.AnswerQuestion(c)
	var apiErr *httpx.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *httpx.APIError, got %T (%v)", err, err)
	}
	if apiErr.Code != "NOT_FOUND" {
		t.Fatalf("expected NOT_FOUND, got %q (%s)", apiErr.Code, apiErr.Message)
	}
}

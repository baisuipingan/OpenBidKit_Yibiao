package handler

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/patrick/yibiao-web/internal/service/agent"
	"github.com/patrick/yibiao-web/internal/service/agenttool"
	"github.com/patrick/yibiao-web/internal/service/blind"
)

const blindVisionTool = "blind_inspect_image"
const blindReviewTaskType = "blind-check-review"

type blindVisionImage struct {
	ID   string `json:"id"`
	Part string `json:"part"`
}

type blindVisionTask struct {
	source   string
	images   []blindVisionImage
	provider agent.Provider
	model    agent.ModelConfig
}

func (h *Blind) RegisterVisionTool(reg *agenttool.Registry) error {
	if err := reg.Register(&agenttool.Tool{
		Name:        blindVisionTool,
		Description: "查看暗标文件中的图片画面并抄录文字，核对是否存在可识别投标人的信息。",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"image":{"type":"string","description":"标书里的图片编号，如 img3"},"question":{"type":"string","description":"需要重点核对的内容"}},"required":["image"]}`),
		Handler:     h.inspectReviewImage,
	}); err != nil {
		return err
	}
	for _, declaration := range reg.Declarations() {
		if declaration.Name == blindVisionTool {
			h.visionTool = &declaration
			return nil
		}
	}
	return errors.New("未找到暗标图片复核工具")
}

func (h *Blind) prepareReviewVision(projectID string, source string, dump blind.DocumentDump, provider agent.Provider, model agent.ModelConfig) (*agenttool.Declaration, func()) {
	if !model.MultimodalEnabled || h.visionTool == nil || len(dump.Images) == 0 {
		return nil, func() {}
	}
	var images []blindVisionImage
	if json.Unmarshal(dump.Images, &images) != nil || len(images) == 0 {
		return nil, func() {}
	}
	for _, entry := range images {
		part := strings.ToLower(entry.Part)
		if strings.HasSuffix(part, ".png") || strings.HasSuffix(part, ".jpg") || strings.HasSuffix(part, ".jpeg") {
			h.visionTasks.Store(projectID, blindVisionTask{source: source, images: images, provider: provider, model: model})
			return h.visionTool, func() { h.visionTasks.Delete(projectID) }
		}
	}
	return nil, func() {}
}

func (h *Blind) inspectReviewImage(ctx context.Context, inv agenttool.Invocation) (*agenttool.Result, error) {
	session, ok := h.agent.LookupSession(inv.SessionID)
	if !ok || session.Type != blindReviewTaskType {
		return nil, errors.New("图片复核工具只能在暗标 AI 复核会话中使用")
	}
	active, ok := h.visionTasks.Load(session.ProjectID)
	if !ok {
		return nil, errors.New("当前暗标复核没有启用图片查看")
	}
	input := active.(blindVisionTask)
	var args struct {
		Image    string `json:"image"`
		Question string `json:"question"`
	}
	if err := json.Unmarshal(inv.Args, &args); err != nil {
		return nil, errors.New("请提供图片编号")
	}
	var part string
	for _, item := range input.images {
		if item.ID == args.Image {
			part = item.Part
			break
		}
	}
	if part == "" {
		return nil, errors.New("该编号没有可查看的图片文件")
	}
	dataURL, err := blindImageDataURL(input.source, part)
	if err != nil {
		return nil, err
	}
	prompt := "请完整抄录图片里的文字，并说明画面是否含有可识别投标人的信息，例如企业名称、徽标、印章、人员、工程名称或联系方式。只描述能够确认的内容。"
	if question := strings.TrimSpace(args.Question); question != "" {
		prompt += "\n请重点核对：" + question
	}
	response, err := h.agent.RunTextTask(ctx, agent.TextTaskSpec{
		TenantID: session.TenantID, ProjectID: session.ProjectID, Provider: input.provider, Model: input.model,
		System: "你是暗标审查助手，负责抄录图片中的可见文字并描述画面。", Prompt: prompt, ImageDataURL: dataURL,
		Timeout: 90 * time.Second, MaxTokens: 4000,
	})
	if err != nil {
		return nil, err
	}
	return &agenttool.Result{Text: args.Image + "：" + strings.TrimSpace(response.Text)}, nil
}

func blindImageDataURL(source, part string) (string, error) {
	doc, err := zip.OpenReader(source)
	if err != nil {
		return "", err
	}
	defer doc.Close()
	stream, err := doc.Open(part)
	if err != nil {
		return "", fmt.Errorf("读取嵌入图片失败：%w", err)
	}
	defer stream.Close()
	const maxImageBytes = 20 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(stream, maxImageBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxImageBytes {
		return "", errors.New("图片文件超过 20 MB，请人工核对画面")
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" {
		return "", errors.New("该图片不是 PNG 或 JPEG，请人工核对画面")
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

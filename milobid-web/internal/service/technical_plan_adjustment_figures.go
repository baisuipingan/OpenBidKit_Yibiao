package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"milobid-web/internal/service/agent/content"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/image"
	"milobid-web/internal/service/storage"
)

func renderAdjustmentFigures(ctx context.Context, renderer *image.Service, scope storage.Scope, taskID string, inputs map[string]content.DocumentFigure, kinds map[string]bool, limit int, checkHTMLLayout bool) (map[string]string, map[string]*image.RenderedFigure, error) {
	if len(inputs) == 0 {
		return nil, nil, nil
	}
	if renderer == nil || len(inputs) > limit {
		return nil, nil, errors.New("当前配图不可用或新增数量超过配图设置")
	}
	for _, figure := range inputs {
		if !kinds[figure.Kind] {
			return nil, nil, fmt.Errorf("配图 %s 使用了未启用的生成方式", figure.Name)
		}
	}
	names := make(map[string]string, len(inputs))
	figures := make(map[string]*image.RenderedFigure, len(inputs))
	for reference, figure := range inputs {
		frame := figure.FrameSize
		if frame == "" && figure.Kind == image.GenerationHTML {
			frame = "wide"
		}
		rendered, err := renderer.Render(ctx, image.Request{
			Scope: scope, TaskID: taskID, FigureID: figure.Name, Generation: figure.Kind,
			Prompt: figure.Prompt, Code: figure.Code, HTML: figure.HTML, Width: figure.Width,
			StaticHTML: true, Alt: figure.Alt,
			HTMLFrameSize: frame, CheckHTMLLayout: checkHTMLLayout && figure.Kind == image.GenerationHTML,
		})
		if err != nil {
			return nil, nil, err
		}
		name := "figures/" + taskID + "/" + figure.Name + "." + rendered.Format.Extension
		names[reference], figures[name] = name, rendered
	}
	return names, figures, nil
}

func saveAdjustmentFigures(ctx context.Context, assets *artifact.Service, scope storage.Scope, owner, taskID string, figures map[string]*image.RenderedFigure) error {
	for name, figure := range figures {
		if _, err := assets.Put(ctx, artifact.PutRequest{
			Scope: scope, OwnerID: owner, Name: name, Kind: artifact.KindImage, MimeType: figure.Format.MimeType,
			TaskID: taskID, Source: "agent", Content: bytes.NewReader(figure.Data), Size: int64(len(figure.Data)),
			Metadata: map[string]any{
				"generation": figure.Generation, "width": figure.Width, "height": figure.Height,
				"htmlFrameProcessed": figure.Generation == image.GenerationHTML,
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

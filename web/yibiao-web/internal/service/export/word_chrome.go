package export

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

func (s *Service) stageWordChrome(ctx context.Context, format json.RawMessage, folder string, opts *openxml.ExecuteOptions) (map[string]any, error) {
	var settings struct {
		Page json.RawMessage `json:"page"`
	}
	if err := json.Unmarshal(format, &settings); err != nil || len(settings.Page) == 0 {
		return nil, nil
	}
	var page struct {
		Style             string `json:"header_footer_style"`
		HeaderEnabled     bool   `json:"header_enabled"`
		FooterEnabled     bool   `json:"footer_enabled"`
		PageNumberEnabled bool   `json:"page_number_enabled"`
	}
	if err := json.Unmarshal(settings.Page, &page); err != nil {
		return nil, nil
	}
	if !page.HeaderEnabled && !page.FooterEnabled && !page.PageNumberEnabled {
		return nil, nil
	}
	decorative := page.Style != "" && page.Style != "plain"
	if s.chromeRenderer == nil {
		if decorative {
			return nil, fmt.Errorf("页眉页脚装饰需要渲染服务，请检查服务配置")
		}
		return nil, nil
	}
	chrome, err := s.chromeRenderer.WordChrome(ctx, settings.Page)
	if err != nil {
		if !decorative && ctx.Err() == nil {
			s.log.Warn("普通页眉页脚使用 Word 默认排版", "error", err)
			return nil, nil
		}
		return nil, fmt.Errorf("准备 Word 页眉页脚失败：%w", err)
	}
	if len(chrome.HeaderPNG) == 0 && len(chrome.FooterPNG) == 0 {
		return chrome.Assets, nil
	}

	if opts.WorkspaceSubdir == "" {
		opts.WorkspaceSubdir = "word-chrome-" + uuid.NewString()
	}
	if opts.Files == nil {
		opts.Files = make(map[string]string, 2)
	}
	root := path.Join(opts.WorkspaceSubdir, "chrome")
	chrome.Assets["root"] = root
	for name, data := range map[string][]byte{"header": chrome.HeaderPNG, "footer": chrome.FooterPNG} {
		if len(data) == 0 {
			continue
		}
		filename := name + ".png"
		local := filepath.Join(folder, filename)
		if err := os.WriteFile(local, data, 0o600); err != nil {
			return nil, err
		}
		opts.Files[path.Join(root, filename)] = local
		chrome.Assets[name] = filename
	}
	return chrome.Assets, nil
}

package settings

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/service/agent"
	"milobid-web/internal/service/docparse"
)

// ParseDocument applies the tenant's document parser without exposing its token.
func (s *Service) ParseDocument(ctx context.Context, tenantID, path string) (*docparse.Result, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, fmt.Errorf("租户标识非法")
	}
	row, err := s.q.EnsureTenantSettings(ctx, tid)
	if err != nil {
		return nil, fmt.Errorf("读取文件解析配置失败：%w", err)
	}
	ext := strings.ToLower(filepath.Ext(path))
	vision := s.drawingVisionAnalyzer(tenantID)
	if isDrawingImageExt(ext) && vision != nil {
		return docparse.ToMarkdownWithOptions(ctx, path, docparse.Options{Vision: vision})
	}
	provider, err := docparse.ParserForFile(row.TenderParser, path)
	if err != nil {
		return nil, err
	}
	if provider == docparse.LocalParser {
		return docparse.ToMarkdownWithOptions(ctx, path, docparse.Options{Vision: vision})
	}
	var key string
	if provider == docparse.MinerUAccurateParser {
		secrets, err := s.q.GetTenantSecrets(ctx, tid)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("无法读取 MinerU Token")
		}
		if len(secrets.MineruApiKey) > 0 {
			key, err = s.cipher.Decrypt(secrets.MineruApiKey)
			if err != nil {
				return nil, errors.New("无法解密 MinerU Token，请重新保存 Token")
			}
		}
	}

	// Reuse the public-only outbound transport. Following redirects is safe for
	// signed unauthenticated resources. The MinerU token stays on the control API.
	client := &http.Client{
		Transport: jevHTTPClient.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || via[0].Header.Get("Authorization") != "" ||
				req.URL.User != nil || !strings.EqualFold(req.URL.Scheme, "https") ||
				(via[0].Method != http.MethodGet && req.Method != via[0].Method) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return docparse.ParseMinerU(ctx, client, provider, path, key)
}

func isDrawingImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp":
		return true
	default:
		return false
	}
}

func (s *Service) drawingVisionAnalyzer(tenantID string) docparse.VisionAnalyzer {
	probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	provider, modelCfg, err := s.Provider(probeCtx, tenantID)
	if err != nil || !modelCfg.MultimodalEnabled {
		return nil
	}
	return func(ctx context.Context, prompt, imageDataURL string) (string, error) {
		messages := []map[string]any{
			{
				"role":    "system",
				"content": "你是资深建设工程技术与识图专家，负责精准提取施工图纸与工程扫描件中的结构尺寸、标高、材料规格与现场环境条件。",
			},
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": prompt},
					{"type": "image_url", "image_url": map[string]string{"url": imageDataURL}},
				},
			},
		}
		reqCtx, reqCancel := context.WithTimeout(ctx, 120*time.Second)
		defer reqCancel()
		client := &http.Client{Timeout: 120 * time.Second}
		maxTokens := modelCfg.OutputTokenLimit
		if maxTokens <= 0 || maxTokens > 8192 {
			maxTokens = 4096
		}
		reply, err := agent.RequestTextCompletion(reqCtx, client, tenantID, provider, modelCfg, messages, agent.TextCompletionOptions{
			MaxTokens: maxTokens,
		})
		if err != nil {
			return "", err
		}
		return reply.Content, nil
	}
}

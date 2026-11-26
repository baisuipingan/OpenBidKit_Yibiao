package settings

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/docparse"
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
	provider, err := docparse.ParserForFile(row.TenderParser, path)
	if err != nil {
		return nil, err
	}
	if provider == docparse.LocalParser {
		return docparse.ToMarkdown(ctx, path)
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

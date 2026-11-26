package settings

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/secret"
)

const (
	defaultJevURL   = "https://api.typesafe.ai/v1/systemone"
	defaultJevModel = "jev-latest"
)

type JevView struct {
	BaseURL   string `json:"jev_base_url"`
	ModelName string `json:"jev_model_name"`
	HasAPIKey bool   `json:"has_jev_api_key"`
	MaskedKey string `json:"masked_jev_api_key,omitempty"`
}

// JevProvider 包含服务端调用 Jev 所需的配置。
type JevProvider struct {
	BaseURL   string
	ModelName string
	APIKey    string `json:"-"`
}

// SaveJevRequest 区分未提交的字段和用户明确清空的字段。
type SaveJevRequest struct {
	BaseURL   *string
	ModelName *string
	APIKey    *string
}

var ErrJevKeyOriginChange = errors.New("更换 Jev 服务域名时请重新输入或清除 API Key")

const getJevSettings = `
SELECT c.jev_base_url, c.jev_model_name, s.jev_api_key
FROM tenant_settings AS c
LEFT JOIN tenant_secrets AS s USING (tenant_id)
WHERE c.tenant_id = $1
`

func (s *Service) JevProvider(ctx context.Context, tenantID string) (JevProvider, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return JevProvider{}, fmt.Errorf("租户标识非法")
	}

	var provider JevProvider
	var encrypted []byte
	err = s.pool.QueryRow(ctx, getJevSettings, tid).Scan(&provider.BaseURL, &provider.ModelName, &encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return JevProvider{BaseURL: defaultJevURL, ModelName: defaultJevModel}, nil
	}
	if err != nil {
		return JevProvider{}, fmt.Errorf("读取 Jev 配置失败: %w", err)
	}
	provider.APIKey, err = s.cipher.Decrypt(encrypted)
	return provider, err
}

func (p JevProvider) View() JevView {
	return JevView{
		BaseURL: p.BaseURL, ModelName: p.ModelName,
		HasAPIKey: p.APIKey != "", MaskedKey: secret.MaskKey(p.APIKey),
	}
}

// SaveJev 在同一事务中保存连接信息和加密密钥。
func (s *Service) SaveJev(ctx context.Context, tenantID string, req SaveJevRequest) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return fmt.Errorf("租户标识非法")
	}
	if req.BaseURL != nil {
		baseURL := strings.TrimSpace(*req.BaseURL)
		if baseURL != "" {
			if _, err := parseJevEndpoint(baseURL); err != nil {
				return err
			}
		}
		req.BaseURL = &baseURL
	}
	if req.ModelName != nil {
		modelName := strings.TrimSpace(*req.ModelName)
		req.ModelName = &modelName
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.WithTx(tx).EnsureTenantSettings(ctx, tid); err != nil {
			return fmt.Errorf("初始化配置失败: %w", err)
		}
		if req.BaseURL != nil && req.APIKey == nil {
			var currentURL string
			var configured bool
			err := tx.QueryRow(ctx, `
SELECT c.jev_base_url, s.jev_api_key IS NOT NULL
FROM tenant_settings AS c
LEFT JOIN tenant_secrets AS s USING (tenant_id)
WHERE c.tenant_id = $1
`, tid).Scan(&currentURL, &configured)
			if err != nil {
				return err
			}
			if configured && !sameJevOrigin(currentURL, *req.BaseURL) {
				return ErrJevKeyOriginChange
			}
		}
		_, err := tx.Exec(ctx, `
UPDATE tenant_settings
SET jev_base_url = COALESCE($2, jev_base_url), jev_model_name = COALESCE($3, jev_model_name), updated_at = now()
WHERE tenant_id = $1
`, tid, req.BaseURL, req.ModelName)
		if err != nil || req.APIKey == nil {
			return err
		}
		encrypted, err := s.cipher.Encrypt(strings.TrimSpace(*req.APIKey))
		if err != nil {
			return fmt.Errorf("加密 Jev 密钥失败: %w", err)
		}
		_, err = tx.Exec(ctx, `
INSERT INTO tenant_secrets (tenant_id, payload, jev_api_key) VALUES ($1, '{}'::bytea, $2)
ON CONFLICT (tenant_id) DO UPDATE SET jev_api_key = EXCLUDED.jev_api_key, updated_at = now()
`, tid, encrypted)
		return err
	})
}

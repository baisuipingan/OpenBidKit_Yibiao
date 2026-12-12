package settings

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ForwardOfficialModel resolves the short-lived local credential without
// passing the official API key to the browser, sidecar, or task metadata.
func (s *Service) ForwardOfficialModel(ctx context.Context, key string, payload []byte, isImage bool) (*http.Response, string, string, error) {
	if !strings.HasPrefix(key, "yb-official-") || len(key) != len("yb-official-")+72 {
		return nil, "", "", ErrOfficialLoginRequired
	}
	var session officialSession
	var tenantID string
	var encrypted []byte
	err := s.pool.QueryRow(ctx, `SELECT owner_id,revision,encrypted_session,tenant_id::text FROM official_account_sessions WHERE proxy_key_hash=$1`, officialProxyKeyHash(key)).
		Scan(&session.owner, &session.revision, &encrypted, &tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", ErrOfficialLoginRequired
	}
	if err != nil {
		return nil, "", "", err
	}
	current, err := s.decodeOfficialSession(session, encrypted)
	if err != nil {
		return nil, "", "", err
	}
	current, err = s.ensureOfficialSession(ctx, tenantID, current)
	if err != nil {
		return nil, "", "", err
	}
	if current == nil || current.ProxyKey != key || !s.validOfficialSession(current) || current.ModelKey == "" {
		return nil, "", "", ErrOfficialLoginRequired
	}
	endpoint := "/chat/completions"
	if isImage {
		endpoint = "/images/generations"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.officialModelURL()+endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, "", "", errors.New("无法构造官方文本模型请求")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+current.ModelKey)
	request.Header.Set("X-milobid-client-Type", "open-source")
	request.Header.Set("Accept", "text/event-stream, application/json")
	response, err := s.official.modelHTTP.Do(request)
	if err != nil {
		return nil, "", "", errors.New("无法连接官方文本模型服务")
	}
	return response, tenantID, session.owner.String(), nil
}

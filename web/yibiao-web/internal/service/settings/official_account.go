package settings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type OfficialAccountState struct {
	Status         string           `json:"status"`
	ClientID       string           `json:"clientId"`
	IdentityType   *string          `json:"identityType"`
	Error          string           `json:"error"`
	Email          *string          `json:"email"`
	AccountID      *string          `json:"accountId"`
	AvailablePoint *string          `json:"availablePoint"`
	Sources        []OfficialSource `json:"sources"`
}

type OfficialSource struct {
	ID     string `json:"sourceAccountId"`
	Merged bool   `json:"merged"`
}

type officialSession struct {
	Token        string               `json:"token"`
	HeaderPrefix string               `json:"headerPrefix"`
	ModelKey     string               `json:"modelKey"`
	ProxyKey     string               `json:"proxyKey"`
	Origin       string               `json:"origin"`
	ExpiresAt    time.Time            `json:"expiresAt"`
	RefreshedAt  time.Time            `json:"refreshedAt"`
	State        OfficialAccountState `json:"state"`
	owner        uuid.UUID
	revision     uuid.UUID
}

var ErrOfficialAccountOwner = errors.New("该租户的官方账号由另一位管理员管理")
var ErrOfficialLoginRequired = errors.New("请先登录官方账号")
var ErrOfficialSessionChanged = errors.New("官方账号状态已变更，请重试")

const officialModelPath = "/qhp-ai/anonymous/openai/v1"

func SignedOutOfficialAccount() OfficialAccountState {
	return OfficialAccountState{Status: "signed-out", Sources: []OfficialSource{}}
}

func (s *Service) SetOfficialOrigin(origin string) error {
	client, err := newOfficialClient(origin)
	if err != nil {
		return err
	}
	s.official = client
	return nil
}

func (s *Service) officialModelURL() string {
	return s.official.origin + officialModelPath
}

func (s *Service) officialTextProfile(profile TextProfile) TextProfile {
	profile.BaseURL, profile.RequestMode = s.officialModelURL(), "stream"
	if profile.Model != "REASONING" {
		profile.Model = "TEXT_GENERATION"
	}
	return profile
}

func (s *Service) SetOfficialProxy(baseURL string) {
	s.officialProxyBaseURL = strings.TrimRight(baseURL, "/")
}

func officialProxyKeyHash(key string) string {
	hash := sha256.Sum256([]byte(key))
	return hex.EncodeToString(hash[:])
}

func (s *Service) OfficialAccount(ctx context.Context, tenantID, userID string) (OfficialAccountState, error) {
	session, err := s.readOfficialSession(ctx, tenantID)
	if err != nil || session == nil {
		return SignedOutOfficialAccount(), err
	}
	if session.owner.String() != userID {
		state := SignedOutOfficialAccount()
		state.Error = ErrOfficialAccountOwner.Error()
		return state, nil
	}
	if !s.validOfficialSession(session) {
		state := SignedOutOfficialAccount()
		state.Error = "官方账号登录已过期，请重新登录"
		return state, nil
	}
	return session.State, nil
}

func (s *Service) SendOfficialEmailCode(ctx context.Context, tenantID, userID, email string) error {
	session, err := s.readOfficialSession(ctx, tenantID)
	if err != nil {
		return err
	}
	if session != nil && session.owner.String() != userID {
		return ErrOfficialAccountOwner
	}
	return s.official.sendEmailCode(ctx, email)
}

func (s *Service) LoginOfficialAccount(ctx context.Context, tenantID, userID, email, code string) (OfficialAccountState, error) {
	before, err := s.readOfficialSession(ctx, tenantID)
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	if before != nil && before.owner.String() != userID {
		return SignedOutOfficialAccount(), ErrOfficialAccountOwner
	}
	session, err := s.official.login(ctx, email, code)
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	session.ProxyKey = "yb-official-" + uuid.NewString() + uuid.NewString()
	session.Origin = s.official.origin
	session.owner, err = uuid.Parse(userID)
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	var previous uuid.UUID
	if before != nil {
		previous = before.revision
	}
	if err := s.writeOfficialSession(ctx, tenantID, previous, session); err != nil {
		return SignedOutOfficialAccount(), err
	}
	return session.State, nil
}

func (s *Service) RefreshOfficialBalance(ctx context.Context, tenantID, userID string) (OfficialAccountState, error) {
	session, err := s.readOfficialSession(ctx, tenantID)
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	if session == nil {
		return SignedOutOfficialAccount(), ErrOfficialLoginRequired
	}
	if session.owner.String() != userID {
		return SignedOutOfficialAccount(), ErrOfficialAccountOwner
	}
	if !s.validOfficialSession(session) {
		return SignedOutOfficialAccount(), ErrOfficialLoginRequired
	}
	previous := session.revision
	if err := s.official.refresh(ctx, session); err != nil {
		if errors.Is(err, ErrOfficialLoginRequired) {
			_, _ = s.pool.Exec(ctx, `DELETE FROM official_account_sessions WHERE tenant_id=$1 AND revision=$2`, uuid.MustParse(tenantID), previous)
		}
		return SignedOutOfficialAccount(), err
	}
	if err := s.writeOfficialSession(ctx, tenantID, previous, session); err != nil {
		return SignedOutOfficialAccount(), err
	}
	return session.State, nil
}

func (s *Service) LogoutOfficialAccount(ctx context.Context, tenantID, userID string) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return err
	}
	owner, err := uuid.Parse(userID)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM official_account_sessions WHERE tenant_id=$1 AND owner_id=$2`, tid, owner)
	return err
}

func (s *Service) readOfficialSession(ctx context.Context, tenantID string) (*officialSession, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, err
	}
	var session officialSession
	var encrypted []byte
	err = s.pool.QueryRow(ctx, `SELECT owner_id, revision, encrypted_session FROM official_account_sessions WHERE tenant_id=$1`, tid).
		Scan(&session.owner, &session.revision, &encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.decodeOfficialSession(session, encrypted)
}

func (s *Service) decodeOfficialSession(session officialSession, encrypted []byte) (*officialSession, error) {
	payload, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(payload), &session); err != nil {
		return nil, errors.New("官方账号会话无法读取，请重新登录")
	}
	return &session, nil
}

func (s *Service) writeOfficialSession(ctx context.Context, tenantID string, before uuid.UUID, session *officialSession) error {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	encrypted, err := s.cipher.Encrypt(string(data))
	if err != nil {
		return err
	}
	revision := uuid.New()
	if before == uuid.Nil {
		tag, err := s.pool.Exec(ctx, `
INSERT INTO official_account_sessions (tenant_id,owner_id,revision,encrypted_session,proxy_key_hash)
VALUES ($1,$2,$3,$4,$5) ON CONFLICT (tenant_id) DO NOTHING`, tid, session.owner, revision, encrypted, officialProxyKeyHash(session.ProxyKey))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrOfficialSessionChanged
		}
		return nil
	}
	tag, err := s.pool.Exec(ctx, `
UPDATE official_account_sessions SET revision=$3,encrypted_session=$4,proxy_key_hash=$5,updated_at=now()
WHERE tenant_id=$1 AND owner_id=$2 AND revision=$6`, tid, session.owner, revision, encrypted, officialProxyKeyHash(session.ProxyKey), before)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrOfficialSessionChanged
	}
	return nil
}

func (s *Service) officialTextKey(ctx context.Context, tenantID string) (string, error) {
	session, err := s.readOfficialSession(ctx, tenantID)
	if err != nil {
		return "", err
	}
	if session == nil || !s.validOfficialSession(session) || strings.TrimSpace(session.ModelKey) == "" {
		return "", ErrOfficialLoginRequired
	}
	return session.ProxyKey, nil
}

func (s *Service) validOfficialSession(session *officialSession) bool {
	return session.Origin == s.official.origin && session.ExpiresAt.After(s.official.now())
}

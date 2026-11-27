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
	"github.com/patrick/yibiao-web/internal/store"
)

type OfficialAccountState struct {
	Status             string           `json:"status"`
	ClientID           string           `json:"clientId"`
	CanEnableAnonymous bool             `json:"canEnableAnonymous,omitempty"`
	IdentityType       *string          `json:"identityType"`
	Error              string           `json:"error"`
	Email              *string          `json:"email"`
	AccountID          *string          `json:"accountId"`
	AvailablePoint     *string          `json:"availablePoint"`
	Sources            []OfficialSource `json:"sources"`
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
var ErrOfficialBindRequired = errors.New("请绑定当前匿名账户的邮箱，或退出后登录其他账号")

func (s *officialSession) isAnonymous() bool {
	return s.State.IdentityType != nil && *s.State.IdentityType == "anonymous"
}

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
	if s.official == nil {
		return ""
	}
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
	session, err := s.readOfficialSession(ctx, s.pool, tenantID)
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	if session == nil {
		state := SignedOutOfficialAccount()
		state.CanEnableAnonymous = true
		return state, nil
	}
	if session.owner.String() != userID {
		state := SignedOutOfficialAccount()
		state.Error = ErrOfficialAccountOwner.Error()
		return state, nil
	}
	if session.isAnonymous() && session.Origin == s.official.origin &&
		session.ExpiresAt.Sub(s.official.now()) <= officialAnonymousRefreshLead {
		state, err := s.RefreshOfficialBalance(ctx, tenantID, userID)
		if err != nil {
			state = session.State
			state.Error = "官方匿名账号暂时无法连接，请刷新余额后重试"
		}
		return state, nil
	}
	if !s.validOfficialSession(session) {
		state := SignedOutOfficialAccount()
		state.Error = "官方账号登录已过期，请重新登录"
		state.CanEnableAnonymous = true
		return state, nil
	}
	return session.State, nil
}

func (s *Service) SendOfficialEmailCode(ctx context.Context, tenantID, userID, email, purpose string) error {
	session, err := s.readOfficialSession(ctx, s.pool, tenantID)
	if err != nil {
		return err
	}
	if session != nil && session.owner.String() != userID {
		return ErrOfficialAccountOwner
	}
	if purpose == "BIND" {
		if session == nil || !session.isAnonymous() || session.Origin != s.official.origin {
			return ErrOfficialLoginRequired
		}
	} else if session != nil && session.isAnonymous() && session.Origin == s.official.origin {
		return ErrOfficialBindRequired
	}
	return s.official.sendEmailCode(ctx, email, purpose)
}

func (s *Service) LoginOfficialAccount(ctx context.Context, tenantID, userID, email, code string, bind bool) (OfficialAccountState, error) {
	// Once a binding is sent, finish saving the returned email session even if the browser disconnects.
	if bind {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 80*time.Second)
		defer cancel()
	}
	session, err := s.updateOfficialAccount(ctx, tenantID, userID, func(tx pgx.Tx, before *officialSession) (*officialSession, error) {
		var anonymous *officialSession
		if before != nil && before.isAnonymous() && before.Origin == s.official.origin {
			if !bind {
				return nil, ErrOfficialBindRequired
			}
			anonymous = before
			if err := s.refreshAnonymousToken(ctx, tx, tenantID, anonymous); err != nil {
				return nil, err
			}
		} else if bind {
			return nil, ErrOfficialLoginRequired
		}
		session, err := s.official.emailSession(ctx, anonymous, email, code)
		if bind && errors.Is(err, ErrOfficialLoginRequired) {
			if err := s.reloginAnonymous(ctx, tx, tenantID, anonymous); err != nil {
				return nil, err
			}
			session, err = s.official.emailSession(ctx, anonymous, email, code)
		}
		if err != nil {
			return nil, err
		}
		if bind {
			if _, err := tx.Exec(ctx, `DELETE FROM official_anonymous_accounts WHERE tenant_id=$1 AND owner_id=$2 AND origin=$3`,
				uuid.MustParse(tenantID), before.owner, s.official.origin); err != nil {
				return nil, err
			}
			session.State.Error = "邮箱已绑定，正在同步官方余额和模型配置"
			return session, nil
		}
		// A regular email login can be retried if the service fails before saving it.
		if err := s.official.refresh(ctx, session); err != nil {
			return nil, err
		}
		return session, nil
	})
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	if bind {
		// The upstream transfer already succeeded. A later balance request can retry this read.
		if state, err := s.RefreshOfficialBalance(ctx, tenantID, userID); err == nil {
			return state, nil
		}
	}
	return session.State, nil
}

func (s *Service) RefreshOfficialBalance(ctx context.Context, tenantID, userID string) (OfficialAccountState, error) {
	var upstreamErr error
	session, err := s.updateOfficialAccount(ctx, tenantID, userID, func(tx pgx.Tx, session *officialSession) (*officialSession, error) {
		if session == nil || session.Origin != s.official.origin {
			return nil, ErrOfficialLoginRequired
		}
		if session.isAnonymous() {
			if err := s.refreshAnonymousAccount(ctx, tx, tenantID, session); err != nil {
				return nil, err
			}
			return session, nil
		}
		if !s.validOfficialSession(session) {
			return nil, ErrOfficialLoginRequired
		}
		if err := s.official.refresh(ctx, session); err != nil {
			if !errors.Is(err, ErrOfficialLoginRequired) {
				return nil, err
			}
			upstreamErr = err
			_, err = tx.Exec(ctx, `DELETE FROM official_account_sessions WHERE tenant_id=$1 AND revision=$2`, uuid.MustParse(tenantID), session.revision)
			return nil, err
		}
		return session, nil
	})
	if err != nil || upstreamErr != nil {
		return SignedOutOfficialAccount(), errors.Join(err, upstreamErr)
	}
	return session.State, nil
}

func (s *Service) LogoutOfficialAccount(ctx context.Context, tenantID, userID string) error {
	_, err := s.updateOfficialAccount(ctx, tenantID, userID, func(tx pgx.Tx, before *officialSession) (*officialSession, error) {
		if before == nil {
			return nil, nil
		}
		_, err := tx.Exec(ctx, `DELETE FROM official_account_sessions WHERE tenant_id=$1 AND owner_id=$2`, uuid.MustParse(tenantID), uuid.MustParse(userID))
		return nil, err
	})
	if errors.Is(err, ErrOfficialAccountOwner) {
		return nil
	}
	return err
}

// Serializing session changes per tenant prevents refresh or logout from racing with an upstream bind.
func (s *Service) updateOfficialAccount(ctx context.Context, tenantID, userID string,
	change func(pgx.Tx, *officialSession) (*officialSession, error)) (*officialSession, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, err
	}
	owner, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "official-account:"+tid.String()); err != nil {
		return nil, err
	}
	before, err := s.readOfficialSession(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	if before != nil && before.owner != owner {
		return nil, ErrOfficialAccountOwner
	}
	next, err := change(tx, before)
	if err != nil {
		return nil, err
	}
	if next != nil && next.revision == uuid.Nil {
		next.owner = owner
		next.Origin = s.official.origin
		next.ProxyKey = "yb-official-" + uuid.NewString() + uuid.NewString()
	}
	if next != nil {
		var revision uuid.UUID
		if before != nil {
			revision = before.revision
		}
		if err := s.writeOfficialSession(ctx, tx, tid, revision, next); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return next, nil
}

func (s *Service) readOfficialSession(ctx context.Context, queries store.DBTX, tenantID string) (*officialSession, error) {
	tid, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, err
	}
	var session officialSession
	var encrypted []byte
	err = queries.QueryRow(ctx, `SELECT owner_id, revision, encrypted_session FROM official_account_sessions WHERE tenant_id=$1`, tid).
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

func (s *Service) writeOfficialSession(ctx context.Context, tx pgx.Tx, tid, before uuid.UUID, session *officialSession) error {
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
		tag, err := tx.Exec(ctx, `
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
	tag, err := tx.Exec(ctx, `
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

func (s *Service) officialTextKey(ctx context.Context, tenantID string, renewAnonymous bool) (string, error) {
	session, err := s.readOfficialSession(ctx, s.pool, tenantID)
	if err != nil {
		return "", err
	}
	if renewAnonymous {
		session, err = s.ensureOfficialSession(ctx, tenantID, session)
		if err != nil {
			return "", err
		}
	}
	if session == nil || !s.validOfficialSession(session) || strings.TrimSpace(session.ModelKey) == "" {
		return "", ErrOfficialLoginRequired
	}
	return session.ProxyKey, nil
}

func (s *Service) validOfficialSession(session *officialSession) bool {
	return session.Origin == s.official.origin && session.ExpiresAt.After(s.official.now())
}

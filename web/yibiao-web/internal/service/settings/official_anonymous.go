package settings

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrOfficialAccountActive = errors.New("请先退出当前官方账号")

func (s *Service) EnableOfficialAnonymous(ctx context.Context, tenantID, userID string) (OfficialAccountState, error) {
	// Keep the generated ID even if the relay creates the account and its response is lost.
	_, err := s.updateOfficialAccount(ctx, tenantID, userID, func(tx pgx.Tx, before *officialSession) (*officialSession, error) {
		if before != nil && s.validOfficialSession(before) && !before.isAnonymous() {
			return nil, ErrOfficialAccountActive
		}
		var randomID [32]byte
		if _, err := rand.Read(randomID[:]); err != nil {
			return nil, err
		}
		clientID, err := s.cipher.Encrypt("machine-v1-" + hex.EncodeToString(randomID[:]))
		if err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO official_anonymous_accounts (tenant_id, owner_id, origin, encrypted_client_id)
VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, uuid.MustParse(tenantID), uuid.MustParse(userID), s.official.origin, clientID)
		return nil, err
	})
	if err != nil {
		return SignedOutOfficialAccount(), err
	}

	session, err := s.updateOfficialAccount(ctx, tenantID, userID, func(tx pgx.Tx, before *officialSession) (*officialSession, error) {
		if before != nil && s.validOfficialSession(before) && !before.isAnonymous() {
			return nil, ErrOfficialAccountActive
		}
		if before != nil && before.Origin == s.official.origin && before.isAnonymous() {
			if err := s.refreshAnonymousAccount(ctx, tx, tenantID, before); err != nil {
				return nil, err
			}
			return before, nil
		}
		next := &officialSession{owner: uuid.MustParse(userID), State: OfficialAccountState{
			Status: "signed-in", IdentityType: new("anonymous"), Sources: []OfficialSource{},
		}}
		if err := s.refreshAnonymousAccount(ctx, tx, tenantID, next); err != nil {
			return nil, err
		}
		return next, nil
	})
	if err != nil {
		return SignedOutOfficialAccount(), err
	}
	return session.State, nil
}

func (s *Service) reloginAnonymous(ctx context.Context, tx pgx.Tx, tenantID string, session *officialSession) error {
	var encrypted []byte
	err := tx.QueryRow(ctx, `SELECT encrypted_client_id FROM official_anonymous_accounts WHERE tenant_id=$1 AND owner_id=$2 AND origin=$3`,
		uuid.MustParse(tenantID), session.owner, s.official.origin).Scan(&encrypted)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOfficialLoginRequired
	}
	if err != nil {
		return err
	}
	clientID, err := s.cipher.Decrypt(encrypted)
	if err != nil {
		return err
	}
	return s.official.loginAnonymous(ctx, clientID, session)
}

func (s *Service) refreshAnonymousToken(ctx context.Context, tx pgx.Tx, tenantID string, session *officialSession) error {
	if !session.ExpiresAt.After(s.official.now()) {
		return s.reloginAnonymous(ctx, tx, tenantID, session)
	}
	return nil
}

func (s *Service) refreshAnonymousAccount(ctx context.Context, tx pgx.Tx, tenantID string, session *officialSession) error {
	if err := s.refreshAnonymousToken(ctx, tx, tenantID, session); err != nil {
		return err
	}
	if err := s.official.refresh(ctx, session); !errors.Is(err, ErrOfficialLoginRequired) {
		return err
	}
	if err := s.reloginAnonymous(ctx, tx, tenantID, session); err != nil {
		return err
	}
	return s.official.refresh(ctx, session)
}

func (s *Service) ensureOfficialSession(ctx context.Context, tenantID string, session *officialSession) (*officialSession, error) {
	if session == nil || !session.isAnonymous() || session.Origin != s.official.origin ||
		session.ExpiresAt.Sub(s.official.now()) > officialAnonymousRefreshLead {
		return session, nil
	}
	if _, err := s.RefreshOfficialBalance(ctx, tenantID, session.owner.String()); err != nil {
		return nil, err
	}
	return s.readOfficialSession(ctx, s.pool, tenantID)
}

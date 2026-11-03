// Copyright 2026 Sneat.app

// Package dal4oauth persists shared OAuth state with DALgo.
package dal4oauth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/const4auth"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
)

type Store struct {
	productConsentRequired           bool
	db                               dal.DB
	now                              func() time.Time
	authority                        contract4authority.ProductAuthority
	authorityRealm, authorityProject string
}

func NewStore(db dal.DB) (*Store, error) {
	if nilAuthorityPort(db) {
		return nil, errors.New("OAuth store requires a DALgo database")
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) CreateDeviceAuthorization(ctx context.Context, authorizationID, userCodeID string, authorization dbo4oauth.DeviceAuthorization, ref dbo4oauth.UserCodeRef) error {
	if s.authority != nil && (!validSourceID(authorizationID) || !validSourceID(userCodeID)) {
		return facade4oauth.ErrInvalidGrant
	}
	if err := s.guardDevice(authorization, false); err != nil {
		return err
	}
	if s.authority != nil && (authorization.Status != dbo4oauth.StatusPending || authorization.UserID != "") {
		return facade4oauth.ErrInvalidGrant
	}
	if err := authorization.Validate(); err != nil {
		return err
	}
	if err := ref.Validate(); err != nil {
		return err
	}
	if ref.AuthorizationID != authorizationID || !ref.ExpiresAt.Equal(authorization.ExpiresAt) {
		return errors.New("OAuth user-code reference does not match authorization")
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if exists, err := tx.Exists(ctx, deviceKey(authorizationID)); err != nil {
			return err
		} else if exists {
			return facade4oauth.ErrConflict
		}
		if exists, err := tx.Exists(ctx, userCodeKey(userCodeID)); err != nil {
			return err
		} else if exists {
			return facade4oauth.ErrConflict
		}
		if err := tx.Insert(ctx, newRecord(deviceKey(authorizationID), &authorization)); err != nil {
			return err
		}
		return tx.Insert(ctx, newRecord(userCodeKey(userCodeID), &ref))
	})
}

func (s *Store) GetDeviceAuthorizationByUserCode(ctx context.Context, userCodeID string) (string, dbo4oauth.DeviceAuthorization, error) {
	if s.authority != nil && !validSourceID(userCodeID) {
		return "", dbo4oauth.DeviceAuthorization{}, facade4oauth.ErrInvalidGrant
	}
	ref, err := get[dbo4oauth.UserCodeRef](ctx, s.db, userCodeKey(userCodeID))
	if err != nil {
		return "", dbo4oauth.DeviceAuthorization{}, err
	}
	authorization, err := get[dbo4oauth.DeviceAuthorization](ctx, s.db, deviceKey(ref.AuthorizationID))
	if err == nil {
		err = authorization.Validate()
	}
	if err == nil {
		err = s.guardDevice(authorization, authorization.Status != dbo4oauth.StatusPending)
	}
	return ref.AuthorizationID, authorization, err
}

func (s *Store) PrepareDeviceExchange(ctx context.Context, authorizationID, clientID string, now time.Time) (result dbo4oauth.DeviceAuthorization, outcome facade4oauth.DeviceExchangeOutcome, err error) {
	outcome = facade4oauth.DeviceExchangeInvalid
	if s.authority != nil {
		return result, outcome, facade4oauth.ErrInvalidGrant
	}
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		authorization, getErr := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(authorizationID))
		if getErr != nil {
			return getErr
		}
		if err := s.guardDevice(authorization, authorization.Status != dbo4oauth.StatusPending); err != nil {
			return err
		}
		result = authorization
		if authorization.ClientID != clientID {
			return nil
		}
		if !now.Before(authorization.ExpiresAt) {
			outcome = facade4oauth.DeviceExchangeExpired
			return nil
		}
		switch authorization.Status {
		case dbo4oauth.StatusPending:
			if authorization.LastPollAt != nil && now.Before(authorization.LastPollAt.Add(time.Duration(authorization.PollIntervalSeconds)*time.Second)) {
				authorization.PollIntervalSeconds = min(60, authorization.PollIntervalSeconds+5)
				outcome = facade4oauth.DeviceExchangeSlowDown
			} else {
				outcome = facade4oauth.DeviceExchangePending
			}
			authorization.LastPollAt = timePointer(now)
			result = authorization
			return tx.Set(ctx, newRecord(deviceKey(authorizationID), &authorization))
		case dbo4oauth.StatusApproved:
			outcome = facade4oauth.DeviceExchangeReady
		case dbo4oauth.StatusDenied:
			outcome = facade4oauth.DeviceExchangeDenied
		}
		return nil
	})
	return result, outcome, err
}

func (s *Store) ConsumeDeviceAuthorization(ctx context.Context, authorizationID, clientID string, now time.Time) error {
	if s.authority != nil {
		return facade4oauth.ErrInvalidGrant
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		authorization, err := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(authorizationID))
		if err != nil {
			return err
		}
		if err := s.guardDevice(authorization, true); err != nil {
			return err
		}
		if authorization.ClientID != clientID || authorization.Status != dbo4oauth.StatusApproved || !now.Before(authorization.ExpiresAt) {
			return facade4oauth.ErrInvalidGrant
		}
		authorization.Status = dbo4oauth.StatusConsumed
		authorization.ConsumedAt = timePointer(now)
		return tx.Set(ctx, newRecord(deviceKey(authorizationID), &authorization))
	})
}

func (s *Store) DecideDeviceAuthorization(ctx context.Context, authorizationID, userID string, approve bool, now time.Time) error {
	return s.productConsentTransaction(ctx, userID, "", "", func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		authorization, err := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(authorizationID))
		if err != nil {
			return err
		}
		if !now.Before(authorization.ExpiresAt) {
			return facade4oauth.ErrExpired
		}
		if authorization.Status != dbo4oauth.StatusPending {
			return facade4oauth.ErrConflict
		}
		if err := s.guardDevice(authorization, false); err != nil {
			return err
		}
		admitted, err := s.consentBinding(ctx, tx, userID)
		if err != nil {
			return err
		}
		authorization.AuthorityBindingID = admitted.BindingID
		authorization.AuthorityBindingRevision = admitted.Revision
		authorization.UserID = userID
		authorization.DecidedAt = timePointer(now)
		if approve {
			authorization.Status = dbo4oauth.StatusApproved
		} else {
			authorization.Status = dbo4oauth.StatusDenied
		}
		if err := s.checkProductConsentSource(ctx, userID, authorization.CredentialIssuer, authorization.FirebaseProject); err != nil {
			return err
		}
		return tx.Set(ctx, newRecord(deviceKey(authorizationID), &authorization))
	})
}

func (s *Store) RevokeGrant(ctx context.Context, grantID, userID string, now time.Time) error {
	if s.authority != nil {
		return facade4oauth.ErrInvalidGrant
	}
	if codeID, ok := strings.CutPrefix(grantID, "web:"); ok {
		return s.updateAuthorizationCode(ctx, codeID, func(code *dbo4oauth.AuthorizationCode) error {
			if code.UserID != userID || code.ConsumedAt == nil {
				return facade4oauth.ErrInvalidGrant
			}
			code.RevokedAt = timePointer(now)
			return nil
		})
	}
	return s.updateDevice(ctx, grantID, func(authorization *dbo4oauth.DeviceAuthorization) error {
		if authorization.UserID != userID || authorization.Status != dbo4oauth.StatusConsumed {
			return facade4oauth.ErrInvalidGrant
		}
		authorization.Status = dbo4oauth.StatusRevoked
		authorization.RevokedAt = timePointer(now)
		return nil
	})
}

func (s *Store) IsGrantActive(ctx context.Context, grantID, userID string, _ time.Time) error {
	if s.authority != nil {
		return facade4oauth.ErrInvalidGrant
	}
	if codeID, ok := strings.CutPrefix(grantID, "web:"); ok {
		code, err := get[dbo4oauth.AuthorizationCode](ctx, s.db, authorizationCodeKey(codeID))
		if err == nil {
			err = s.guardSource(codeAuthority(code), true)
		}
		if err != nil || code.UserID != userID || code.ConsumedAt == nil || code.RevokedAt != nil {
			return facade4oauth.ErrRevoked
		}
		return nil
	}
	authorization, err := get[dbo4oauth.DeviceAuthorization](ctx, s.db, deviceKey(grantID))
	if err == nil {
		err = s.guardDevice(authorization, true)
	}
	if err != nil || authorization.UserID != userID || authorization.Status != dbo4oauth.StatusConsumed || authorization.RevokedAt != nil {
		return facade4oauth.ErrRevoked
	}
	return nil
}

func (s *Store) PutAuthorizationCode(ctx context.Context, codeID string, code dbo4oauth.AuthorizationCode) error {
	if s.authority != nil && !validSourceID(codeID) {
		return facade4oauth.ErrInvalidGrant
	}
	if err := s.guardSource(codeAuthority(code), false); err != nil {
		return err
	}
	if err := code.Validate(); err != nil {
		return err
	}
	return s.productConsentTransaction(ctx, code.UserID, code.CredentialIssuer, code.FirebaseProject, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		admitted, err := s.consentBinding(ctx, tx, code.UserID)
		if err != nil {
			return err
		}
		code.AuthorityBindingID, code.AuthorityBindingRevision = admitted.BindingID, admitted.Revision
		if exists, err := tx.Exists(ctx, authorizationCodeKey(codeID)); err != nil {
			return err
		} else if exists {
			return facade4oauth.ErrConflict
		}
		if err := s.checkProductConsentSource(ctx, code.UserID, code.CredentialIssuer, code.FirebaseProject); err != nil {
			return err
		}
		return tx.Insert(ctx, newRecord(authorizationCodeKey(codeID), &code))
	})
}

func (s *Store) GetAuthorizationCode(ctx context.Context, codeID string) (dbo4oauth.AuthorizationCode, error) {
	if s.authority != nil {
		return dbo4oauth.AuthorizationCode{}, facade4oauth.ErrInvalidGrant
	}
	code, err := get[dbo4oauth.AuthorizationCode](ctx, s.db, authorizationCodeKey(codeID))
	if err == nil {
		err = s.guardSource(codeAuthority(code), true)
	}
	return code, err
}

func (s *Store) ConsumeAuthorizationCode(ctx context.Context, codeID string, now time.Time) error {
	if s.authority != nil {
		return facade4oauth.ErrInvalidGrant
	}
	return s.updateAuthorizationCode(ctx, codeID, func(code *dbo4oauth.AuthorizationCode) error {
		if code.ConsumedAt != nil || code.RevokedAt != nil || !now.Before(code.ExpiresAt) {
			return facade4oauth.ErrInvalidGrant
		}
		code.ConsumedAt = timePointer(now)
		return nil
	})
}

func (s *Store) updateDevice(ctx context.Context, id string, update func(*dbo4oauth.DeviceAuthorization) error) error {
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		value, err := get[dbo4oauth.DeviceAuthorization](ctx, tx, deviceKey(id))
		if err != nil {
			return err
		}
		if err := s.guardDevice(value, value.Status != dbo4oauth.StatusPending); err != nil {
			return err
		}
		if err = update(&value); err != nil {
			return err
		}
		return tx.Set(ctx, newRecord(deviceKey(id), &value))
	})
}

func (s *Store) updateAuthorizationCode(ctx context.Context, id string, update func(*dbo4oauth.AuthorizationCode) error) error {
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		value, err := get[dbo4oauth.AuthorizationCode](ctx, tx, authorizationCodeKey(id))
		if err != nil {
			return err
		}
		if err := s.guardSource(codeAuthority(value), true); err != nil {
			return err
		}
		if err = update(&value); err != nil {
			return err
		}
		return tx.Set(ctx, newRecord(authorizationCodeKey(id), &value))
	})
}

func get[T any](ctx context.Context, getter dal.Getter, key *record.Key) (T, error) {
	var value T
	rec := newRecord(key, &value)
	if err := getter.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return value, facade4oauth.ErrNotFound
		}
		return value, err
	}
	return value, nil
}

func newRecord(key *record.Key, data any) record.Record {
	rec := record.NewRecordWithData(key, data)
	rec.SetError(nil)
	return rec
}

// authRootKey owns global authentication coordination, never a tenant grant.
func authRootKey() *record.Key { return record.NewKeyWithID("ext", const4auth.ExtensionID) }

func deviceKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(authRootKey(), const4oauth.DeviceAuthorizationsCollection, id)
}

func userCodeKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(authRootKey(), const4oauth.DeviceUserCodesCollection, id)
}

func authorizationCodeKey(id string) *record.Key {
	// Authorization codes are global auth coordination, never tenant records.
	return record.NewKeyWithParentAndID(authRootKey(), const4oauth.AuthorizationCodesCollection, id)
}

func timePointer(value time.Time) *time.Time { return &value }

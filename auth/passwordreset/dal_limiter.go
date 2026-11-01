// Copyright 2026 Sneat.app

package passwordreset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/const4auth"
)

// DALLimiterCollectionName is a private child collection of ext/auth used
// for pre-login operational state. Password-reset requests are anonymous and
// have no authenticated Space owner; these short-lived counters protect the
// auth endpoint globally and contain only hashes and counts.
const DALLimiterCollectionName = "auth_internal_password_reset_limits"

// DALLimiterConfig sets a per-key cooldown and one service-wide hourly cap.
// The same db and config must be used by all service instances.
type DALLimiterConfig struct {
	MaxRequestsPerKey    int
	MaxRequestsPerWindow int
	Window               time.Duration
}

// DALLimiter coordinates counters through DALgo read-write transactions so
// multiple Cloud Run instances share the same atomic limits.
type DALLimiter struct {
	db          dal.DB
	perKeyLimit int
	globalLimit int
	window      time.Duration
	now         func() time.Time
}

type limiterCounter struct {
	WindowStartedAt time.Time `json:"windowStartedAt" firestore:"windowStartedAt"`
	Count           int       `json:"count" firestore:"count"`
	ExpiresAt       time.Time `json:"expiresAt" firestore:"expiresAt"`
}

// NewDALLimiter constructs a distributed limiter over the application's
// existing DAL database. Firestore TTL can remove inactive documents by the
// expiresAt field; a reused key overwrites its existing document each window.
func NewDALLimiter(db dal.DB, config DALLimiterConfig) (*DALLimiter, error) {
	if db == nil {
		return nil, errors.New("passwordreset: DAL database is required for distributed limiter")
	}
	if config.MaxRequestsPerKey < 1 {
		config.MaxRequestsPerKey = 5
	}
	if config.MaxRequestsPerWindow < 1 {
		config.MaxRequestsPerWindow = 1000
	}
	if config.Window <= 0 {
		config.Window = time.Hour
	}
	return &DALLimiter{db: db, perKeyLimit: config.MaxRequestsPerKey, globalLimit: config.MaxRequestsPerWindow, window: config.Window, now: time.Now}, nil
}

// Allow atomically checks a per-email/per-trusted-IP counter and, for email
// requests, a service-wide cap. The Service passes opaque email hashes.
func (l *DALLimiter) Allow(ctx context.Context, key string) (bool, error) {
	if l == nil || l.db == nil {
		return false, errors.New("passwordreset: distributed limiter is not configured")
	}
	if !strings.HasPrefix(key, "email:") && !strings.HasPrefix(key, "ip:") {
		return false, errors.New("passwordreset: unsupported limiter key")
	}
	keyID := hashLimiterKey(key)
	keyRecord := newLimiterRecord(keyID)
	emailRequest := strings.HasPrefix(key, "email:")
	globalRecord := newLimiterRecord("global")
	var allowed bool
	err := l.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		now := l.now()
		var global limiterCounter
		if emailRequest {
			// Acquire the common counter before any per-key counter so email
			// transactions never hold key locks while waiting for the global cap.
			var err error
			global, err = readCounter(ctx, tx, globalRecord)
			if err != nil {
				return err
			}
			global = currentWindow(global, now, l.window)
			if global.Count >= l.globalLimit {
				allowed = false
				return nil
			}
		}
		perKey, err := readCounter(ctx, tx, keyRecord)
		if err != nil {
			return err
		}
		perKey = currentWindow(perKey, now, l.window)
		if perKey.Count >= l.perKeyLimit {
			allowed = false
			return nil
		}
		perKey.Count++
		perKey.ExpiresAt = now.Add(2 * l.window)
		setCounterData(keyRecord, perKey)
		if err = tx.Set(ctx, keyRecord); err != nil {
			return err
		}
		if emailRequest {
			global.Count++
			global.ExpiresAt = now.Add(2 * l.window)
			setCounterData(globalRecord, global)
			if err = tx.Set(ctx, globalRecord); err != nil {
				return err
			}
		}
		allowed = true
		return nil
	})
	if err != nil {
		return false, errors.New("passwordreset: distributed limiter transaction failed")
	}
	return allowed, nil
}

func newLimiterRecord(id string) record.Record {
	key := record.NewKeyWithParentAndID(record.NewKeyWithID("ext", const4auth.ExtensionID), DALLimiterCollectionName, id)
	return record.NewRecordWithData(key, new(limiterCounter))
}

func readCounter(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) (limiterCounter, error) {
	data := new(limiterCounter)
	rec = record.NewRecordWithData(rec.Key(), data)
	if err := tx.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return limiterCounter{}, nil
		}
		return limiterCounter{}, err
	}
	return *data, nil
}

func setCounterData(rec record.Record, counter limiterCounter) {
	data := rec.Data().(*limiterCounter)
	*data = counter
	rec.MarkAsChanged()
}

func currentWindow(counter limiterCounter, now time.Time, window time.Duration) limiterCounter {
	if counter.WindowStartedAt.IsZero() || !now.Before(counter.WindowStartedAt.Add(window)) {
		return limiterCounter{WindowStartedAt: now}
	}
	return counter
}

func hashLimiterKey(key string) string {
	digest := sha256.Sum256([]byte(key))
	return hex.EncodeToString(digest[:])
}

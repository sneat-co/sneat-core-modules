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
	emailGate   chan struct{}
}

type limiterCounter struct {
	WindowStartedAt time.Time `json:"windowStartedAt" firestore:"windowStartedAt"`
	Count           int       `json:"count" firestore:"count"`
	ExpiresAt       time.Time `json:"expiresAt" firestore:"expiresAt"`
}

// NewDALLimiter constructs a distributed limiter over the application's
// existing DAL database. Its read-write transactions must support GetMulti
// within the same snapshot and report missing records and per-record errors.
// Providers that omit those errors are unsupported: an undecoded counter could
// otherwise look like an empty window. Firestore TTL can remove inactive
// documents by expiresAt; a reused key overwrites its document each window.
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
	return &DALLimiter{db: db, perKeyLimit: config.MaxRequestsPerKey, globalLimit: config.MaxRequestsPerWindow, window: config.Window, now: time.Now, emailGate: make(chan struct{}, 1)}, nil
}

// Allow atomically checks a per-email/per-trusted-IP counter and, for email
// requests, a service-wide cap. The Service passes opaque email hashes.
func (l *DALLimiter) Allow(ctx context.Context, key string) (bool, error) {
	if l == nil || l.db == nil {
		return false, errors.New("passwordreset: distributed limiter is not configured")
	}
	emailRequest := strings.HasPrefix(key, "email:") || strings.HasPrefix(key, "signin-email:")
	ipRequest := strings.HasPrefix(key, "ip:") || strings.HasPrefix(key, "signin-ip:")
	if !emailRequest && !ipRequest {
		return false, errors.New("passwordreset: unsupported limiter key")
	}
	if emailRequest {
		gate := l.emailGate
		if gate == nil {
			return false, errors.New("passwordreset: distributed limiter is not configured")
		}
		if ctx.Err() != nil {
			return false, errors.New("passwordreset: distributed limiter transaction failed")
		}
		select {
		case gate <- struct{}{}:
		case <-ctx.Done():
			return false, errors.New("passwordreset: distributed limiter transaction failed")
		}
		// Cover the entire DB call, including retries, commit and panic unwinding.
		defer func() { <-gate }()
		if ctx.Err() != nil {
			return false, errors.New("passwordreset: distributed limiter transaction failed")
		}
	}
	keyID := hashLimiterKey(key)
	var allowed bool
	err := l.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// Every transaction attempt owns fresh decode targets; a missing
		// snapshot must not retain counters from an aborted attempt.
		keyRecord := newLimiterRecord(keyID)
		globalRecord := newLimiterRecord("global")
		now := l.now()
		var global, perKey limiterCounter
		if emailRequest {
			// Read the complete admission set in one native batch. Splitting
			// global and key reads can retain contended locks across RPCs.
			records := []record.Record{globalRecord, keyRecord}
			if err := tx.GetMulti(ctx, records); err != nil {
				return err
			}
			for _, rec := range records {
				if err := rec.Error(); err != nil {
					return err
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			global = currentWindow(*globalRecord.Data().(*limiterCounter), now, l.window)
			perKey = *keyRecord.Data().(*limiterCounter)
			if global.Count >= l.globalLimit {
				allowed = false
				return nil
			}
		} else {
			var err error
			perKey, err = readCounter(ctx, tx, keyRecord)
			if err != nil {
				return err
			}
		}
		perKey = currentWindow(perKey, now, l.window)
		if perKey.Count >= l.perKeyLimit {
			allowed = false
			return nil
		}
		perKey.Count++
		perKey.ExpiresAt = now.Add(2 * l.window)
		setCounterData(keyRecord, perKey)
		if err := tx.Set(ctx, keyRecord); err != nil {
			return err
		}
		if emailRequest {
			global.Count++
			global.ExpiresAt = now.Add(2 * l.window)
			setCounterData(globalRecord, global)
			if err := tx.Set(ctx, globalRecord); err != nil {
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
	return &limiterCounterRecord{Record: record.NewRecordWithData(key, new(limiterCounter))}
}

// An incomplete native batch may leave a terminal error on an individual
// counter while returning no aggregate error. Policy layers must not inspect
// such a counter as an existing row; Allow still checks its original Error
// and refuses the complete admission before any write.
type limiterCounterRecord struct{ record.Record }

func (r *limiterCounterRecord) Exists() bool {
	return r.Error() == nil && r.Record.Exists()
}
func (r *limiterCounterRecord) SetError(err error) record.Record {
	r.Record.SetError(err)
	return r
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

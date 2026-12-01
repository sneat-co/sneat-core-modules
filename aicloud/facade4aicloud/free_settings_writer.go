// Copyright 2026 Sneat.app

package facade4aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
)

var (
	ErrFreeSettingsInvalid  = errors.New("invalid Free settings change")
	ErrFreeSettingsDenied   = errors.New("free settings change denied")
	ErrFreeSettingsConflict = errors.New("free settings revision conflict")
	ErrFreeSettingsCorrupt  = errors.New("free settings audit is corrupt")
	freeSettingsSegment     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
	freeSettingsID          = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

type FreeSettingsKeyResolver interface {
	FreeSettingsKey(mode, product string) (*record.Key, error)
}

// FreeSettingsAuthorizer must derive actor identity from verified context.
// The command deliberately has no actor or credential field.
type FreeSettingsAuthorizer interface {
	AuthorizeFreeSettingsChange(context.Context, string, string) (actorID string, err error)
}

type FreeSettingsClock interface{ Now() time.Time }

type FreeSettingsChange struct {
	Intent           string // create or update
	Mode             string // server-selected test or live
	Product          string // server-selected product
	OperationID      string // canonical lowercase UUID
	ExpectedRevision int64
	Amounts          dbo4aicloud.FreeSettingsAmounts
}

type FreeSettingsChangeResult struct {
	Revision int64
	At       time.Time
	Replayed bool
}

// FreeSettingsWriter is a domain writer. An unbound authorizer or key resolver
// denies every operation. It does not expose an HTTP path or select production keys.
type FreeSettingsWriter struct {
	DB         dal.DB
	Keys       FreeSettingsKeyResolver
	Authorizer FreeSettingsAuthorizer
	Clock      FreeSettingsClock
}

type freeSettingsDigestInput struct {
	ActorID, Intent, Mode, Product, Target, OperationID string
	ExpectedRevision                                    int64
	Amounts                                             dbo4aicloud.FreeSettingsAmounts
}

func (w FreeSettingsWriter) Change(ctx context.Context, command FreeSettingsChange) (FreeSettingsChangeResult, error) {
	var zero FreeSettingsChangeResult
	if w.DB == nil || w.Keys == nil || w.Authorizer == nil || w.Clock == nil {
		return zero, ErrFreeSettingsDenied
	}
	// Copy every value before any external port is called. No retry reads caller state.
	cmd := command
	if (cmd.Intent != "create" && cmd.Intent != "update") ||
		(cmd.Mode != "test" && cmd.Mode != "live") || cmd.Product == "" || strings.TrimSpace(cmd.Product) != cmd.Product ||
		cmd.ExpectedRevision < 0 || !cmd.Amounts.Valid() || !canonicalOperationID(cmd.OperationID) {
		return zero, ErrFreeSettingsInvalid
	}
	key, err := w.Keys.FreeSettingsKey(cmd.Mode, cmd.Product)
	if err != nil || !canonicalSettingsKey(key) {
		return zero, ErrFreeSettingsInvalid
	}
	// A copied key retains the trusted target even if a resolver reuses its pointer.
	target := snapshotSettingsKey(key)
	actor, err := w.Authorizer.AuthorizeFreeSettingsChange(ctx, cmd.Mode, cmd.Product)
	if err != nil || actor == "" || strings.TrimSpace(actor) != actor {
		return zero, ErrFreeSettingsDenied
	}
	at := w.Clock.Now().UTC().Truncate(time.Microsecond)
	if at.IsZero() || at.Year() < 1 || at.Year() > 9999 {
		return zero, ErrFreeSettingsInvalid
	}
	input := freeSettingsDigestInput{actor, cmd.Intent, cmd.Mode, cmd.Product, target.String(), cmd.OperationID, cmd.ExpectedRevision, cmd.Amounts}
	digest := settingsDigest(input)
	auditKey := record.NewKeyWithParentAndID(target, dbo4aicloud.FreeSettingsAuditCollection, auditID(cmd.OperationID))
	var outcome FreeSettingsChangeResult
	err = w.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		outcome = zero
		audit := &dbo4aicloud.FreeSettingsAuditDbo{}
		auditRec := record.NewRecordWithData(auditKey, audit)
		auditFound, readErr := readFreeSettingsRecord(ctx, tx, auditRec)
		if readErr != nil {
			return readErr
		}
		settings := &dbo4aicloud.FreeMoneySettingsDbo{}
		settingsRec := record.NewRecordWithData(target, settings)
		settingsFound, readErr := readFreeSettingsRecord(ctx, tx, settingsRec)
		if readErr != nil {
			return readErr
		}
		if auditFound {
			if !validAuditReplay(audit, input, digest, settings, settingsFound) {
				return ErrFreeSettingsCorrupt
			}
			outcome = FreeSettingsChangeResult{Revision: audit.CommittedRevision, At: audit.At, Replayed: true}
			return nil
		}
		if settingsFound && (settings.Validate() != nil || settings.Product != cmd.Product) {
			return ErrFreeSettingsCorrupt
		}
		if cmd.Intent == "create" {
			if cmd.ExpectedRevision != 0 || settingsFound {
				return ErrFreeSettingsConflict
			}
		} else if !settingsFound || cmd.ExpectedRevision == 0 || settings.Revision != cmd.ExpectedRevision {
			return ErrFreeSettingsConflict
		}
		if cmd.ExpectedRevision == math.MaxInt64 {
			return ErrFreeSettingsInvalid
		}
		previous := dbo4aicloud.FreeSettingsAmounts{}
		if settingsFound {
			previous = settingsAmounts(settings)
		}
		*settings = dbo4aicloud.FreeMoneySettingsDbo{
			V: dbo4aicloud.FreeMoneyVersion, Product: cmd.Product, Revision: cmd.ExpectedRevision + 1,
			FirstMicroEUR: cmd.Amounts.FirstMicroEUR, LaterMicroEUR: cmd.Amounts.LaterMicroEUR, GlobalMicroEUR: cmd.Amounts.GlobalMicroEUR,
		}
		*audit = dbo4aicloud.FreeSettingsAuditDbo{
			V: dbo4aicloud.FreeSettingsAuditVersion, OperationID: cmd.OperationID, Intent: cmd.Intent,
			Mode: cmd.Mode, Product: cmd.Product, ActorID: actor, At: at,
			ExpectedRevision: cmd.ExpectedRevision, CommittedRevision: settings.Revision,
			Previous: previous, Next: cmd.Amounts, Digest: digest,
		}
		audit.RecordDigest = audit.IntegrityDigest()
		if settingsFound {
			if err := tx.Set(ctx, settingsRec); err != nil {
				return err
			}
		} else if err := tx.Insert(ctx, settingsRec); err != nil {
			return err
		}
		if err := tx.Insert(ctx, auditRec); err != nil {
			return err
		}
		outcome = FreeSettingsChangeResult{Revision: settings.Revision, At: at}
		return nil
	}, dal.TxWithAttempts(5))
	if err != nil {
		return zero, err
	}
	return outcome, nil
}

func canonicalSettingsKey(key *record.Key) bool {
	if key == nil || !freeSettingsSegment.MatchString(key.Collection()) {
		return false
	}
	if parent := key.Parent(); parent != nil {
		owner, ok := parent.ID.(string)
		if parent.Parent() != nil || parent.Collection() != "ext" || !ok || len(owner) > 128 || !freeSettingsID.MatchString(owner) {
			return false
		}
	}
	id, ok := key.ID.(string)
	return ok && len(id) <= 128 && freeSettingsID.MatchString(id) && record.ValidateStringID(id) == nil && key.Validate() == nil
}

// Snapshot every parent before calling an external authorizer; a key resolver
// may reuse and mutate its own key objects while the transaction is in flight.
func snapshotSettingsKey(key *record.Key) *record.Key {
	var parent *record.Key
	if key.Parent() != nil {
		parent = snapshotSettingsKey(key.Parent())
	}
	return record.NewKeyWithParentAndID(parent, key.Collection(), key.ID.(string))
}

func canonicalOperationID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && len(id) == 36 && parsed.String() == id
}

func auditID(operationID string) string {
	sum := sha256.Sum256([]byte("free-settings-audit/v1\x00" + operationID))
	return "v1-" + hex.EncodeToString(sum[:])
}

func settingsDigest(input freeSettingsDigestInput) string {
	// Fixed primitive fields are always JSON-marshalable, with stable struct order.
	encoded, _ := json.Marshal(input, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func settingsAmounts(v *dbo4aicloud.FreeMoneySettingsDbo) dbo4aicloud.FreeSettingsAmounts {
	return dbo4aicloud.FreeSettingsAmounts{FirstMicroEUR: v.FirstMicroEUR, LaterMicroEUR: v.LaterMicroEUR, GlobalMicroEUR: v.GlobalMicroEUR}
}

func readFreeSettingsRecord(ctx context.Context, tx dal.ReadwriteTransaction, rec record.Record) (bool, error) {
	err := tx.Get(ctx, rec)
	if record.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func validAuditReplay(audit *dbo4aicloud.FreeSettingsAuditDbo, input freeSettingsDigestInput, digest string, settings *dbo4aicloud.FreeMoneySettingsDbo, found bool) bool {
	if audit.Validate() != nil {
		return false
	}
	storedDigest := audit.IntegrityDigest()
	if audit.RecordDigest != storedDigest || !canonicalOperationID(audit.OperationID) ||
		audit.OperationID != input.OperationID || audit.Intent != input.Intent ||
		audit.Mode != input.Mode || audit.Product != input.Product || audit.ActorID != input.ActorID ||
		audit.ExpectedRevision != input.ExpectedRevision || audit.Next != input.Amounts || audit.Digest != digest ||
		!found || settings.Validate() != nil || settings.Product != input.Product || settings.Revision < audit.CommittedRevision {
		return false
	}
	if settings.Revision == audit.CommittedRevision && settingsAmounts(settings) != audit.Next {
		return false
	}
	return true
}

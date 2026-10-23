// Package facade4windowus is the windowus module's server-side behaviour: the
// authority port every reader must go through, the home-Space mirror, the
// Window's own Space-link authorizer, and the mint.
package facade4windowus

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// ErrWindowAccessDenied is THE refusal of the authority port, and there is
// deliberately only one.
//
// "No such student" and "not your student" must be byte-identical: the
// difference between them is an enumeration oracle over the school roll, and
// closing that oracle is the whole point of the
// `parent-cannot-reach-another-family` acceptance criterion.
//
// It wraps facade.ErrForbidden (403), never facade.ErrUnauthorized (401): a 401
// signs an SPA out on what is really a policy refusal.
var ErrWindowAccessDenied = fmt.Errorf("%w: window access denied", facade.ErrForbidden)

// ErrScopeHasNoStore refuses a scope that is in the closed vocabulary but has
// nothing behind it yet -- `billing` and `documents`. Nothing stores a fee or a
// document anywhere in the slice a host product composes, so answering would be
// answering from a fixture.
//
// It is a DIFFERENT sentinel from ErrWindowAccessDenied on purpose, and it is
// safe for it to be: it is returned before any subject is resolved and without
// consulting any window, so the same answer comes back for a holder and for a
// complete stranger. It therefore discloses nothing about the roll. A test pins
// both halves.
var ErrScopeHasNoStore = fmt.Errorf("%w: this window scope has no store behind it yet", facade.ErrForbidden)

var executeQueryAndReadAllToRecords = dal.ExecuteQueryAndReadAllToRecords

// scopesWithNoStore is the deny-list ErrScopeHasNoStore is returned for. It
// shrinks as stores arrive; it is stated as data so the reason stays visible.
var scopesWithNoStore = map[dbo4windowus.WindowScope]bool{
	dbo4windowus.WindowScopeBilling:   true,
	dbo4windowus.WindowScopeDocuments: true,
}

// SubjectAccessRequest asks the authority port whether a caller may see named
// subjects under a named scope.
type SubjectAccessRequest struct {
	// HostSpaceID is the organisation Space being read.
	HostSpaceID coretypes.SpaceID

	// CallerUserID is the authenticated caller. It is NEVER taken from a
	// request body.
	CallerUserID string

	// Scope is what the caller wants to see. It is validated against the
	// closed vocabulary and fails closed.
	Scope dbo4windowus.WindowScope

	// SubjectContactIDs is an optional CLIENT-SUPPLIED FILTER, never an
	// authority. It is intersected with what the caller's windows permit; an
	// id outside that set is REFUSED, not silently dropped. Empty means "every
	// subject this caller may see".
	SubjectContactIDs []string
}

// WindowAuthority is the single port through which every reader of window-gated
// data asks what a caller may see: the projector, the scoped endpoints, the
// host product's own UI, and external-tutor scoping.
type WindowAuthority interface {
	// WindowsFor returns the caller's windows that are IN FORCE right now in
	// one host Space. Status and expiry are both applied here so no caller has
	// to remember to.
	WindowsFor(ctx context.Context, hostSpaceID coretypes.SpaceID, callerUserID string) ([]dal4windowus.WindowEntry, error)

	// AuthorizeSubjects resolves a request into the windows that permit it, or
	// refuses. It is the only method a read endpoint should need.
	AuthorizeSubjects(ctx context.Context, request SubjectAccessRequest) ([]dal4windowus.WindowEntry, error)
}

type windowAuthority struct {
	now func() time.Time
}

// WindowAuthorityOption configures a WindowAuthority.
type WindowAuthorityOption func(*windowAuthority)

// WithNow replaces the clock. Tests need determinism; production does not need
// a clock injected, which is why the zero-option constructor works.
func WithNow(now func() time.Time) WindowAuthorityOption {
	return func(a *windowAuthority) {
		if now != nil {
			a.now = now
		}
	}
}

// NewWindowAuthority builds the port.
func NewWindowAuthority(options ...WindowAuthorityOption) WindowAuthority {
	authority := &windowAuthority{now: time.Now}
	for _, option := range options {
		option(authority)
	}
	return authority
}

// WindowsFor implements WindowAuthority.
func (a *windowAuthority) WindowsFor(
	ctx context.Context,
	hostSpaceID coretypes.SpaceID,
	callerUserID string,
) ([]dal4windowus.WindowEntry, error) {
	// Validate BEFORE building any key: dbo4spaceus.NewSpaceModuleItemKey
	// reaches coretypes.NewSpaceKey, which panics on a malformed space id.
	if err := coretypes.ValidateSpaceID(hostSpaceID); err != nil {
		return nil, validation.NewErrBadRequestFieldValue("hostSpaceID", err.Error())
	}
	if callerUserID == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("callerUserID")
	}
	if strings.TrimSpace(callerUserID) != callerUserID {
		return nil, validation.NewErrBadRequestFieldValue("callerUserID", "should not have leading or trailing spaces")
	}

	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}

	parent := dbo4spaceus.NewSpaceModuleKey(hostSpaceID, const4windowus.ExtensionID)
	collection := dal.NewCollectionRef(const4windowus.WindowsCollection, "", parent)
	query := dal.From(collection).NewQuery().
		// This conjunction is what index 1 (holderUserID, status) serves.
		WhereField("holderUserID", dal.Equal, callerUserID).
		WhereField("status", dal.Equal, string(dbo4windowus.WindowStatusActive)).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(
				dalrecord.NewIncompleteKey(const4windowus.WindowsCollection, reflect.String, parent),
				new(dbo4windowus.WindowDbo),
			).SetError(nil)
		})

	records, err := executeQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return nil, fmt.Errorf("failed to read windows: %w", err)
	}

	now := a.now()
	entries := make([]dal4windowus.WindowEntry, 0, len(records))
	for _, rec := range records {
		dbo, ok := rec.Data().(*dbo4windowus.WindowDbo)
		if !ok || dbo == nil {
			return nil, fmt.Errorf("window record %v carries unexpected data %T", rec.Key(), rec.Data())
		}
		// A record whose holderUserID or hostSpaceID does not match is a
		// corrupted or mis-parented row. Deny rather than trust the query.
		if dbo.HolderUserID != callerUserID || dbo.HostSpaceID != hostSpaceID {
			continue
		}
		if !dbo.IsInForceAt(now) {
			continue
		}
		id, ok := rec.Key().ID.(string)
		if !ok {
			return nil, fmt.Errorf("window record %v has a non-string id", rec.Key())
		}
		entries = append(entries, dalrecord.NewDataWithID(id, rec.Key(), dbo))
	}
	return entries, nil
}

// AuthorizeSubjects implements WindowAuthority.
//
// Order is load-bearing:
//
//  1. the scope vocabulary and the no-store deny-list are checked FIRST, so
//     those refusals never depend on whether a subject or a window exists.
//     One consequence is deliberate: a request carrying BOTH a malformed
//     hostSpaceID and a no-store scope answers 403 ErrScopeHasNoStore rather
//     than a 400 about the space id. That is the safe direction -- it discloses
//     strictly less -- and it keeps the no-store answer identical for every
//     caller, which is the property the ordering exists for;
//  2. the caller's windows are read from the AUTHORITATIVE records;
//  3. the client-supplied filter is intersected with them, and anything outside
//     is refused with the single uniform sentinel.
func (a *windowAuthority) AuthorizeSubjects(
	ctx context.Context,
	request SubjectAccessRequest,
) ([]dal4windowus.WindowEntry, error) {
	if !dbo4windowus.IsKnownWindowScope(request.Scope) {
		return nil, validation.NewErrBadRequestFieldValue("scope", "unknown window scope: "+string(request.Scope))
	}
	if scopesWithNoStore[request.Scope] {
		return nil, ErrScopeHasNoStore
	}

	requested := make(map[string]bool, len(request.SubjectContactIDs))
	for _, subjectContactID := range request.SubjectContactIDs {
		if err := dbo4windowus.ValidateContactID("subjectContactIDs", subjectContactID); err != nil {
			return nil, err
		}
		if requested[subjectContactID] {
			return nil, validation.NewErrBadRequestFieldValue("subjectContactIDs",
				"duplicate subject contact id: "+subjectContactID)
		}
		requested[subjectContactID] = true
	}

	windows, err := a.WindowsFor(ctx, request.HostSpaceID, request.CallerUserID)
	if err != nil {
		return nil, err
	}

	permitted := make([]dal4windowus.WindowEntry, 0, len(windows))
	granted := make(map[string]bool, len(windows))
	for _, window := range windows {
		if !dbo4windowus.HasScope(window.Data.Scope, request.Scope) {
			continue
		}
		granted[window.Data.SubjectContactID] = true
		if len(requested) == 0 || requested[window.Data.SubjectContactID] {
			permitted = append(permitted, window)
		}
	}

	// Every requested id must be inside the permitted set. A missing one is a
	// refusal, never an empty result: an empty result would tell a caller that
	// the id is real but not theirs, or not real -- and those two answers must
	// be the same answer.
	for subjectContactID := range requested {
		if !granted[subjectContactID] {
			return nil, ErrWindowAccessDenied
		}
	}
	if len(permitted) == 0 {
		return nil, ErrWindowAccessDenied
	}
	return permitted, nil
}

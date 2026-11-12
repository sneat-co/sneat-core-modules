// Copyright 2026 Sneat.app
package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

const childGateParent coretypes.SpaceID = "child_gate_company"
const childGateCreator = "child_gate_native_system"
const childGateStaff = "commitius.staff"
const childGateJoin = "commitius.group_join"
const childGateMarker = "child_gate_native_marker"
const childGateRole = "child_gate_system_role"

type childGateNativePrincipal struct{}

func (childGateNativePrincipal) AuthorityID() string { return childGateCreator }
func (childGateNativePrincipal) Gate() string        { return childGateStaff }
func (childGateNativePrincipal) Marker() string      { return childGateMarker }
func (childGateNativePrincipal) VerifyCurrent(ctx context.Context, tx dal.ReadSession) error {
	return VerifySystemPrincipalInTransaction(ctx, tx, c.VerifySystemPrincipalParams{SpaceID: childGateParent, ContactID: "system", ExpectedUserID: childGateCreator, Gate: childGateStaff, RequiredRole: childGateRole, ExpectedMembershipGeneration: strings.Repeat("a", 32), ExpectedBindingGeneration: strings.Repeat("b", 32)})
}
func childGateFixture(t *testing.T) (facade.ContextWithUser, dal.DB) {
	t.Helper()
	ctx, db := setupGateOwnerTestContext(t, childGateCreator)
	require.NoError(t, c.RegisterSpaceRolePolicy(c.SpaceRolePolicy{Gate: childGateStaff, ReservedSpaceIDs: []coretypes.SpaceID{childGateParent}, RequiredSpaceType: coretypes.SpaceTypeCompany, RequiredMarker: childGateMarker, ReservedRoles: []string{childGateRole}}))
	seedSpace(t, db, string(childGateParent), "Native company", coretypes.SpaceTypeCompany, "", []string{childGateCreator})
	parent := dbo4spaceus.NewSpaceEntry(childGateParent)
	user := dbo4userus.NewUserEntry(childGateCreator)
	require.NoError(t, db.GetMulti(ctx, []record.Record{parent.Record, user.Record}))
	parent.Data.InviteGate = childGateStaff
	parent.Data.BootstrapMarker = childGateMarker
	parent.Data.LifecycleEpoch = strings.Repeat("c", 32)
	parent.Data.LineageID = strings.Repeat("d", 32)
	parent.Data.Modules = []string{"contactus", "commitius"}
	user.Data.BootstrapMarker = childGateMarker
	user.Data.AccountContinuityID = strings.Repeat("e", 32)
	user.Data.SetSpaceBrief(childGateParent, &dbo4userus.UserSpaceBrief{SpaceBrief: parent.Data.SpaceBrief, UserContactID: "system", Roles: []string{childGateRole}})
	contact := &briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Type: "person", Title: "Native system", Gender: dbmodels.GenderUnknown, AgeGroup: dbmodels.AgeGroupUnknown, UserID: childGateCreator, Roles: []string{childGateRole}}, Status: dbmodels.StatusActive, MembershipGeneration: strings.Repeat("a", 32), BindingGeneration: strings.Repeat("b", 32)}
	claim := contract4authority.ReservedPrincipalClaim{Version: 1, UID: childGateCreator, SpaceID: string(childGateParent), Gate: childGateStaff, Marker: childGateMarker, ContactID: "system", Role: childGateRole, Roles: []string{childGateRole}, MembershipGeneration: contact.MembershipGeneration, BindingGeneration: contact.BindingGeneration}
	registration := struct {
		Version int    `json:"version" firestore:"version"`
		Gate    string `json:"gate" firestore:"gate"`
		Marker  string `json:"marker" firestore:"marker"`
	}{1, childGateStaff, childGateMarker}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if e := tx.Set(ctx, parent.Record); e != nil {
			return e
		}
		if e := tx.Set(ctx, user.Record); e != nil {
			return e
		}
		return tx.InsertMulti(ctx, []record.Record{record.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKey(childGateParent, "contactus", "contacts", "system"), contact), record.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(childGateCreator), &claim), record.NewRecordWithData(contract4authority.PrincipalClaimKey(childGateCreator), &registration)})
	}))
	return childGateContext(ctx, childGateJoin, "commitius", string(childGateParent), true), db
}
func childGateContext(ctx context.Context, gate, module, parent string, allow bool) facade.ContextWithUser {
	principal := childGateNativePrincipal{}
	owner := c.TrustedGateOwner{GateValue: gate, ModuleValue: module, CreatorUserIDValue: childGateCreator, OperationIDValue: "child-gate-operation", ParentSpaceIDValue: parent, SystemCreator: true, Validator: principal.VerifyCurrent}
	ctx = c.WithGateOwner(contract4authority.WithTrustedPrincipal(ctx, principal), owner)
	ctx = c.WithOptedInGate(ctx, childGateStaff, c.GatedWriteAuthorizerFunc(func(policyCtx context.Context, _ dal.ReadSession, p c.GatedWriteParams) error {
		childOwner, ok := c.GateOwnerFromContext(policyCtx)
		if !allow || !ok || (childOwner.Gate() != childGateJoin && childOwner.Gate() != childGateStaff) || p.Gate != childGateStaff || p.SpaceID != childGateParent || p.Action != c.WriteActionCreateChildSpace || p.ActorUserID != childGateCreator {
			return c.ErrGatedWriteDenied
		}
		return nil
	}))
	return facade.NewContextWithUserID(ctx, childGateCreator)
}
func childGateApply(ctx facade.ContextWithUser, db dal.DB, request dto4spaceus.CreateSpaceRequest, abort error) (CreateSpaceParams, error) {
	var p CreateSpaceParams
	e := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(childGateCreator)
		if e := tx.Get(ctx, user.Record); e != nil {
			return e
		}
		p = CreateSpaceParams{User: user, Changes: new(record.Changes)}
		if e := CreateSpaceTxWorker(ctx, tx, time.Now().UTC().Truncate(time.Microsecond), request, &p); e != nil {
			return e
		}
		if e := dal.ApplyChanges(ctx, tx, p.Changes); e != nil {
			return e
		}
		return abort
	})
	return p, e
}
func TestNativeStaffCreatesTeamWithChildJoinGate(t *testing.T) {
	ctx, db := childGateFixture(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Native peer group", RequestID: "native-staff-team"}
	created, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.True(t, created.Created)
	require.Equal(t, childGateJoin, created.Space.Data.InviteGate)
	require.Equal(t, string(childGateParent), created.Space.Data.ParentSpaceID)
	require.Equal(t, []string{"contactus", "commitius"}, created.Space.Data.Modules)
	require.Empty(t, created.UserUpdates)
	replay, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.False(t, replay.Created)
	require.Equal(t, created.Space.ID, replay.Space.ID)
	require.Equal(t, created.Space.Data.LineageID, replay.Space.Data.LineageID)
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, record.NewRecordWithData(SystemChildReceiptKey(created.Space.ID), &receipt)))
	require.Equal(t, childGateJoin, receipt.Gate)
	require.Equal(t, string(childGateParent), receipt.ParentSpaceID)
	// Ordinary/register authority lookup remains strict even with this context.
	require.NoError(t, db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		_, e := creationAuthorityGate(ctx, tx, childGateCreator)
		require.ErrorIs(t, e, c.ErrMismatchedGate)
		return nil
	}))
}
func TestNativeStaffChildGateRefusals(t *testing.T) {
	for _, kind := range []string{"wrong-module", "foreign-child-module", "wrong-child-gate", "wrong-parent", "parent-gate", "parent-archived", "revoked-native", "denied-policy"} {
		t.Run(kind, func(t *testing.T) {
			ctx, db := childGateFixture(t)
			switch kind {
			case "wrong-module":
				ctx = childGateContext(ctx, childGateJoin, "foreign", string(childGateParent), true)
			case "wrong-child-gate":
				ctx = childGateContext(ctx, "commitius.foreign", "commitius", string(childGateParent), true)
			case "foreign-child-module":
				ctx = childGateContext(ctx, "foreign.group_join", "foreign", string(childGateParent), true)
			case "wrong-parent":
				ctx = childGateContext(ctx, childGateJoin, "commitius", "foreign_parent", true)
			case "denied-policy":
				ctx = childGateContext(ctx, childGateJoin, "commitius", string(childGateParent), false)
			default:
				require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					key := dbo4spaceus.NewSpaceEntry(childGateParent).Record.Key()
					field, value := "status", any("archived")
					if kind == "parent-gate" {
						field, value = "inviteGate", "commitius.foreign"
					}
					if kind == "revoked-native" {
						key = contract4authority.ReservedPrincipalClaimKey(childGateCreator)
						field, value = "version", 0
					}
					return tx.Update(ctx, key, []update.Update{update.ByFieldName(field, value)})
				}))
			}
			request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Refused child", RequestID: "refused-" + kind}
			_, e := childGateApply(ctx, db, request, nil)
			require.Error(t, e)
			child := dbo4spaceus.NewSpaceEntry(idempotentSpaceID(childGateCreator, request.RequestID))
			require.True(t, record.IsNotFound(db.Get(ctx, child.Record)))
		})
	}
}

func TestNativeStaffChildGateRollbackAndGenericReplay(t *testing.T) {
	ctx, db := childGateFixture(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Rollback native team", RequestID: "child-gate-rollback"}
	abort := errors.New("controlled owning participant abort after Apply")
	pending, e := childGateApply(ctx, db, request, abort)
	require.ErrorIs(t, e, abort)
	require.True(t, record.IsNotFound(db.Get(ctx, dbo4spaceus.NewSpaceEntry(pending.Space.ID).Record)))
	created, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.True(t, created.Created)
	generic, e := CreateChildSpace(ctx, dto4spaceus.CreateChildSpaceRequest{SpaceID: childGateParent, Title: request.Title, RequestID: request.RequestID})
	require.NoError(t, e)
	require.Equal(t, created.Space.ID, generic.Space.ID)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, contract4authority.ReservedPrincipalClaimKey(childGateCreator), []update.Update{update.ByFieldName("version", 0)})
	}))
	_, e = childGateApply(ctx, db, request, nil)
	require.Error(t, e)
	_, e = CreateChildSpace(ctx, dto4spaceus.CreateChildSpaceRequest{SpaceID: childGateParent, Title: request.Title, RequestID: request.RequestID})
	require.Error(t, e)
}
func TestNativeStaffSameGateReplayCompatibility(t *testing.T) {
	ctx, db := childGateFixture(t)
	ctx = childGateContext(ctx, childGateStaff, "commitius", string(childGateParent), true)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Existing same-gate group", RequestID: "same-gate-native"}
	created, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.Equal(t, childGateStaff, created.Space.Data.InviteGate)
	replay, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.False(t, replay.Created)
	require.Equal(t, created.Space.ID, replay.Space.ID)
}

func childGateStored(t *testing.T, ctx context.Context, db dal.DB, id coretypes.SpaceID) string {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(id)
	var receipt SystemChildReceipt
	require.NoError(t, db.GetMulti(ctx, []record.Record{space.Record, record.NewRecordWithData(SystemChildReceiptKey(id), &receipt)}))
	raw, e := json.Marshal([]any{space.Data, receipt})
	require.NoError(t, e)
	return string(raw)
}
func TestNativeStaffChildGateImmutableReplayRefusals(t *testing.T) {
	for _, kind := range []string{"child-parent", "receipt-parent", "current-parent-gate", "current-parent-membership", "denied-policy"} {
		t.Run(kind, func(t *testing.T) {
			ctx, db := childGateFixture(t)
			request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Immutable private team", RequestID: "immutable-" + kind}
			created, e := childGateApply(ctx, db, request, nil)
			require.NoError(t, e)
			if kind == "denied-policy" {
				ctx = childGateContext(ctx, childGateJoin, "commitius", string(childGateParent), false)
			} else {
				require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					key := created.Space.Record.Key()
					field, value := "parentSpaceID", any("foreign_parent")
					switch kind {
					case "receipt-parent":
						key = SystemChildReceiptKey(created.Space.ID)
						field = "parentSpaceId"
					case "current-parent-gate":
						key = dbo4spaceus.NewSpaceEntry(childGateParent).Record.Key()
						field, value = "inviteGate", "commitius.foreign"
					case "current-parent-membership":
						key = dbo4spaceus.NewSpaceEntry(childGateParent).Record.Key()
						field, value = "userIDs", []string{}
					}
					return tx.Update(ctx, key, []update.Update{update.ByFieldName(field, value)})
				}))
			}
			before := childGateStored(t, ctx, db, created.Space.ID)
			_, e = childGateApply(ctx, db, request, nil)
			require.Error(t, e)
			require.Equal(t, before, childGateStored(t, ctx, db, created.Space.ID))
		})
	}
}

// The current native verifier and GateOwner each read the canonical parent;
// failure of its subsequent child-creation read must abort before any staging.
type childGateReadFaultTx struct {
	dal.ReadwriteTransaction
	parentReads int
}

func (f *childGateReadFaultTx) Get(ctx context.Context, r record.Record) error {
	if r.Key().Equal(dbo4spaceus.NewSpaceEntry(childGateParent).Record.Key()) {
		f.parentReads++
		if f.parentReads == 3 {
			return errors.New("current parent read unavailable")
		}
	}
	return f.ReadwriteTransaction.Get(ctx, r)
}
func TestNativeStaffChildGateCurrentReadFailure(t *testing.T) {
	ctx, db := childGateFixture(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Unavailable parent", RequestID: "parent-read-failed"}
	e := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(childGateCreator)
		if e := tx.Get(ctx, user.Record); e != nil {
			return e
		}
		p := CreateSpaceParams{User: user, Changes: new(record.Changes)}
		return CreateSpaceTxWorker(ctx, &childGateReadFaultTx{ReadwriteTransaction: tx}, time.Now(), request, &p)
	})
	require.ErrorIs(t, e, facade.ErrUnauthorized)
	require.True(t, record.IsNotFound(db.Get(ctx, dbo4spaceus.NewSpaceEntry(idempotentSpaceID(childGateCreator, request.RequestID)).Record)))
}

func childGatePolicyContext(db dal.DB, kind string) facade.ContextWithUser {
	principal := childGateNativePrincipal{}
	owner := c.TrustedGateOwner{GateValue: childGateJoin, ModuleValue: "commitius", CreatorUserIDValue: childGateCreator, OperationIDValue: "child-gate-operation", ParentSpaceIDValue: string(childGateParent), SystemCreator: true, Validator: principal.VerifyCurrent}
	ctx := c.WithGateOwner(contract4authority.WithTrustedPrincipal(facade.WithSneatDB(context.Background(), db), principal), owner)
	switch kind {
	case "nil":
		ctx = c.WithOptedInGate(ctx, childGateStaff, nil)
	case "typed-nil":
		ctx = c.WithOptedInGate(ctx, childGateStaff, c.GatedWriteAuthorizerFunc(nil))
	}
	// A generic context allow cannot supply the missing gate-specific policy.
	ctx = c.WithGatedWriteAuthorizer(ctx, c.GatedWriteAuthorizerFunc(func(context.Context, dal.ReadSession, c.GatedWriteParams) error { return nil }))
	return facade.NewContextWithUserID(ctx, childGateCreator)
}
func TestNativeStaffChildGateRequiresExplicitPolicy(t *testing.T) {
	for _, kind := range []string{"absent", "nil", "typed-nil"} {
		t.Run(kind, func(t *testing.T) {
			allowed, db := childGateFixture(t)
			blocked := childGatePolicyContext(db, kind)
			request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Explicit policy required", RequestID: "explicit-" + kind}
			staged, e := childGateApply(blocked, db, request, nil)
			require.ErrorIs(t, e, c.ErrGatedWriteDenied)
			require.Empty(t, staged.RecordsToInsert())
			require.True(t, record.IsNotFound(db.Get(blocked, dbo4spaceus.NewSpaceEntry(idempotentSpaceID(childGateCreator, request.RequestID)).Record)))
			created, e := childGateApply(allowed, db, request, nil)
			require.NoError(t, e)
			before := childGateStored(t, allowed, db, created.Space.ID)
			_, e = childGateApply(blocked, db, request, nil)
			require.ErrorIs(t, e, c.ErrGatedWriteDenied)
			require.Equal(t, before, childGateStored(t, allowed, db, created.Space.ID))
			_, e = CreateChildSpace(blocked, dto4spaceus.CreateChildSpaceRequest{SpaceID: childGateParent, Title: request.Title, RequestID: request.RequestID})
			require.ErrorIs(t, e, c.ErrGatedWriteDenied)
			require.Equal(t, before, childGateStored(t, allowed, db, created.Space.ID))
		})
	}
}

// Model a transaction-boundary context losing its explicit policy while retaining
// the current native principal. Phase two must not use legacy default allow.
type childGatePhase2PolicyDB struct {
	dal.DB
	kind   string
	writes int
}

func (d *childGatePhase2PolicyDB) RunReadwriteTransaction(ctx context.Context, w dal.RWTxWorker, o ...dal.TransactionOption) error {
	d.writes++
	if d.writes == 2 {
		ctx = childGatePolicyContext(d, d.kind)
	}
	return d.DB.RunReadwriteTransaction(ctx, w, o...)
}
func TestNativeStaffChildGatePhase2RequiresExplicitPolicy(t *testing.T) {
	for _, kind := range []string{"absent", "nil"} {
		t.Run(kind, func(t *testing.T) {
			ctx, db := childGateFixture(t)
			fault := &childGatePhase2PolicyDB{DB: db, kind: kind}
			ctx = facade.NewContextWithUserID(facade.WithSneatDB(ctx, fault), childGateCreator)
			request := dto4spaceus.CreateChildSpaceRequest{SpaceID: childGateParent, Title: "Phase two explicit policy", RequestID: "phase2-explicit-" + kind}
			_, e := CreateChildSpace(ctx, request)
			require.ErrorIs(t, e, c.ErrGatedWriteDenied)
			require.Equal(t, 2, fault.writes)
			// The authorized phase-one child remains honest and replayable; phase two
			// cannot mutate it under the lost policy. Restore trusted context for retry.
			childID := idempotentSpaceID(childGateCreator, request.RequestID)
			before := childGateStored(t, ctx, db, childID)
			retry, e := CreateChildSpace(childGateContext(facade.WithSneatDB(context.Background(), db), childGateJoin, "commitius", string(childGateParent), true), request)
			require.NoError(t, e)
			require.Equal(t, childID, retry.Space.ID)
			require.Equal(t, before, childGateStored(t, ctx, db, childID))
		})
	}
}

func TestNativeStaffSameGateWithoutPolicyCompatibility(t *testing.T) {
	_, db := childGateFixture(t)
	ctx := childGatePolicyContext(db, "absent")
	principal := childGateNativePrincipal{}
	owner := c.TrustedGateOwner{GateValue: childGateStaff, ModuleValue: "commitius", CreatorUserIDValue: childGateCreator, OperationIDValue: "child-gate-operation", ParentSpaceIDValue: string(childGateParent), SystemCreator: true, Validator: principal.VerifyCurrent}
	ctx = facade.NewContextWithUserID(c.WithGateOwner(ctx, owner), childGateCreator)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "Legacy same-gate policy absence", RequestID: "same-gate-no-policy"}
	created, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.Equal(t, childGateStaff, created.Space.Data.InviteGate)
	replay, e := childGateApply(ctx, db, request, nil)
	require.NoError(t, e)
	require.False(t, replay.Created)
	require.Equal(t, created.Space.ID, replay.Space.ID)
}

// Promotes the independent public-route owner-loss probe. A legitimate parent
// module change makes any unauthorized phase-two effect directly observable.
type childGatePhase2OwnerDB struct {
	dal.DB
	writes    int
	kind      string
	requestID string
	before    string
	t         *testing.T
}

func (d *childGatePhase2OwnerDB) RunReadwriteTransaction(ctx context.Context, w dal.RWTxWorker, o ...dal.TransactionOption) error {
	d.writes++
	if d.writes == 2 {
		childID := idempotentSpaceID(childGateCreator, d.requestID)
		d.before = childGateStored(d.t, ctx, d.DB, childID)
		if e := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4spaceus.NewSpaceEntry(childGateParent).Record.Key(), []update.Update{update.ByFieldName("modules", []string{"contactus", "commitius", "after_phase_one"})})
		}); e != nil {
			return e
		}
		principal := childGateNativePrincipal{}
		current := contract4authority.WithTrustedPrincipal(facade.WithSneatDB(context.Background(), d), principal)
		if d.kind != "missing-owner" {
			gate, operation, system := childGateJoin, "child-gate-operation", true
			switch d.kind {
			case "swapped-staff":
				gate = childGateStaff
			case "swapped-operation":
				operation = "foreign-operation"
			case "swapped-system-flag":
				gate = childGateStaff
				system = false
			}
			current = c.WithGateOwner(current, c.TrustedGateOwner{GateValue: gate, ModuleValue: "commitius", CreatorUserIDValue: childGateCreator, OperationIDValue: operation, ParentSpaceIDValue: string(childGateParent), SystemCreator: system, Validator: principal.VerifyCurrent})
		}
		ctx = facade.NewContextWithUserID(current, childGateCreator)
	}
	return d.DB.RunReadwriteTransaction(ctx, w, o...)
}
func TestNativeStaffChildGatePhase2BindsPersistedOwner(t *testing.T) {
	for _, kind := range []string{"missing-owner", "swapped-staff", "swapped-operation", "swapped-system-flag", "samegate-missing-owner"} {
		t.Run(kind, func(t *testing.T) {
			ctx, db := childGateFixture(t)
			if kind == "swapped-system-flag" || kind == "samegate-missing-owner" {
				ctx = childGateContext(ctx, childGateStaff, "commitius", string(childGateParent), true)
			}
			faultKind := kind
			if kind == "samegate-missing-owner" {
				faultKind = "missing-owner"
			}
			request := dto4spaceus.CreateChildSpaceRequest{SpaceID: childGateParent, Title: "Persisted owner team", RequestID: "persisted-owner-" + kind}
			fault := &childGatePhase2OwnerDB{DB: db, kind: faultKind, requestID: request.RequestID, t: t}
			active := facade.NewContextWithUserID(facade.WithSneatDB(ctx, fault), childGateCreator)
			_, e := CreateChildSpace(active, request)
			require.Error(t, e)
			require.Equal(t, 2, fault.writes)
			childID := idempotentSpaceID(childGateCreator, request.RequestID)
			require.Equal(t, fault.before, childGateStored(t, ctx, db, childID), "lost/swapped authority must not inherit the newly added parent module")
			before := dbo4spaceus.NewSpaceEntry(childID)
			require.NoError(t, db.Get(ctx, before.Record))
			require.NotContains(t, before.Data.Modules, "after_phase_one")
			retry, e := CreateChildSpace(ctx, request)
			require.NoError(t, e)
			require.Equal(t, childID, retry.Space.ID)
			after := dbo4spaceus.NewSpaceEntry(childID)
			require.NoError(t, db.Get(ctx, after.Record))
			require.Contains(t, after.Data.Modules, "after_phase_one")
			require.Equal(t, before.Data.LineageID, after.Data.LineageID)
		})
	}
}

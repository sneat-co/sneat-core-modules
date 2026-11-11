package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

type historyR6SourceReadOverride struct {
	c.HistorySourceParticipant
	change func(*c.HistorySourceSnapshot)
	err    error
}

func (s historyR6SourceReadOverride) ReadSourceVersionInSession(ctx context.Context, tx dal.ReadTransaction, space coretypes.SpaceID, lineage, resource, ref string) (c.HistorySourceSnapshot, error) {
	if s.err != nil {
		return c.HistorySourceSnapshot{}, s.err
	}
	snap, err := s.HistorySourceParticipant.ReadSourceVersionInSession(ctx, tx, space, lineage, resource, ref)
	if err == nil && s.change != nil {
		s.change(&snap)
	}
	return snap, err
}

func TestHistoryR6RegistrationCrossChecksActualSourceProvenance(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6source")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "real original source", nil)
	request := c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, Kind: res.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: res.SourceRef, SourceVersion: res.SourceVersion, CreatedAt: now}
	for _, tc := range []struct {
		name   string
		change func(*c.HistorySourceSnapshot)
		want   error
	}{
		{"staging", func(v *c.HistorySourceSnapshot) { v.StagingOrUnproven = true }, c.ErrHistoryStaleAuthority},
		{"wrong_version", func(v *c.HistorySourceSnapshot) { v.SourceVersion = "rotated" }, c.ErrHistoryStaleAuthority},
		{"created_at", func(v *c.HistorySourceSnapshot) { v.CreatedAt = v.CreatedAt.Add(time.Second) }, c.ErrHistoryConflict},
		{"visibility", func(v *c.HistorySourceSnapshot) { v.Visibility = c.HistoryVisibilityPrivate }, c.ErrHistoryConflict},
		{"ambiguous", func(v *c.HistorySourceSnapshot) { v.AmbiguousContinuity = true }, c.ErrHistoryStaleAuthority},
		{"other_owner", func(v *c.HistorySourceSnapshot) { v.OriginalContributorUID = "other" }, c.ErrHistoryForbidden},
		{"other_incarnation", func(v *c.HistorySourceSnapshot) { v.OriginalAccountContinuityID = "0123456789abcdef0123456789abcdef" }, c.ErrHistoryForbidden},
		{"other_contact", func(v *c.HistorySourceSnapshot) { v.OriginalContributorContactID = "other_contact" }, c.ErrHistoryForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := *h.svc
			svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: tc.change}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				plan, err := svc.PrepareRegisterHistoryResourceInTransaction(ctx, tx, request)
				require.ErrorIs(t, err, tc.want)
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	svc := *h.svc
	svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, err: errors.New("source backend unavailable")}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := svc.RegisterHistoryResource(ctx, tx, request)
		require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := h.svc.PrepareRegisterHistoryResourceInTransaction(ctx, tx, request)
		if err != nil {
			return err
		}
		require.Equal(t, res, plan.Resource())
		require.False(t, plan.Quarantined())
		require.ErrorContains(t, plan.Apply(ctx, nil), "preparing transaction")
		require.NoError(t, plan.Apply(ctx, tx))
		require.ErrorContains(t, plan.Apply(ctx, tx), "already applied")
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	comment := h.registerContribution("comment", c.HistoryResourceKindComment, "alice", now, c.HistoryVisibilityShared, "comment source", nil)
	room, end := now.Add(-time.Hour), now
	commentRequest := c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: comment.ResourceID, Kind: comment.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: comment.SourceRef, SourceVersion: comment.SourceVersion, CreatedAt: now, RoomOpenedAt: &room, SessionScheduledEnd: &end}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		bad := commentRequest
		closed := room.Add(-time.Second)
		bad.SessionScheduledEnd = &closed
		plan, err := h.svc.PrepareRegisterHistoryResourceInTransaction(ctx, tx, bad)
		require.ErrorIs(t, err, c.ErrHistoryInvalidState)
		require.ErrorContains(t, err, "cannot precede")
		require.Nil(t, plan)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))

	svc = *h.svc
	svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.RoomOpenedAt = nil }}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := svc.RegisterHistoryResource(ctx, tx, commentRequest)
		require.ErrorIs(t, err, c.ErrHistoryConflict)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
}

func TestHistoryR6MigrationSourceLinkAndResourceWritesRollbackTogether(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6migration")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	user := dbo4userus.NewUserEntry("alice")
	require.NoError(t, db.Get(context.Background(), user.Record))
	source := &dalTestHistorySourceDbo{LineageID: h.lineageID, ResourceID: "migration", Kind: c.HistoryResourceKindCheckIn, ContributorUID: "alice", AccountContinuityID: user.Data.AccountContinuityID, SourceRef: "legacy/migration", SourceVersion: "v1", SourceIdentity: "legacy-r6", StorageGeneration: "gen_1", CreatedAt: now, Visibility: c.HistoryVisibilityShared, Text: "retained legacy bytes", VersionCounter: 1}
	key := h.sourceStore.sourceKey(h.spaceID, h.lineageID, source.ResourceID)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, source))
	}))
	request := c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: source.ResourceID, Kind: source.Kind, ActorUID: h.reservedSystemUID, ContributorUID: "alice", SourceRef: source.SourceRef, SourceVersion: source.SourceVersion, CreatedAt: now,
		Migration: &c.HistoryMigrationProvenance{SourceIdentity: source.SourceIdentity, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}}

	// This valid migration reads lifecycle, anchor, resource, source, system
	// principal, source link and original account through the same native handle.
	// Account-read failure may produce only a quarantined plan, never attribution.
	readFailure := errors.New("r6 migration native read failed")
	reads := 0
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		probe := &historyR4ReadFaultTx{ReadwriteTransaction: tx}
		plan, err := h.svc.PrepareRegisterHistoryResourceInTransaction(ctx, probe, request)
		require.NoError(t, err)
		require.False(t, plan.Quarantined())
		reads = probe.calls
		return nil
	}))
	for at := 1; at <= reads; at++ {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: readFailure}
			plan, err := h.svc.PrepareRegisterHistoryResourceInTransaction(ctx, fault, request)
			require.True(t, fault.hit)
			if err == nil {
				require.True(t, plan.Quarantined())
				require.Empty(t, plan.Resource().ContributorUID)
			} else {
				require.Nil(t, plan)
			}
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	// Each mutation is rejected before writes, while actual ambiguous source
	// ownership is quarantined rather than attributed to the asserted UID.
	for _, name := range []string{"ungated_group", "no_created", "before_room", "no_source_identity", "wrong_source_identity", "no_principal", "wrong_principal", "stale_principal", "ambiguous", "missing_owner", "owner_incarnation", "link_conflict"} {
		t.Run(name, func(t *testing.T) {
			req := request
			migration := *request.Migration
			principal := *request.Migration.SystemPrincipal
			migration.SystemPrincipal = &principal
			req.Migration = &migration
			svc := *h.svc
			want := error(nil)
			quarantine := false
			switch name {
			case "ungated_group":
				child := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), child.Record))
				child.Data.InviteGate = ""
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
				want = c.ErrHistoryUnauthorized
			case "no_created":
				req.CreatedAt = time.Time{}
				want = facade.ErrBadRequest
			case "before_room":
				opened := now.Add(time.Hour)
				req.RoomOpenedAt = &opened
				want = c.ErrHistoryInvalidState
			case "no_source_identity":
				req.Migration.SourceIdentity = ""
				want = facade.ErrBadRequest
			case "wrong_source_identity":
				req.Migration.SourceIdentity = "foreign"
				want = c.ErrHistoryConflict
			case "no_principal":
				req.Migration.SystemPrincipal = nil
				want = c.ErrHistoryUnauthorized
			case "wrong_principal":
				req.Migration.SystemPrincipal.Gate = "foreign"
				want = c.ErrHistoryForbidden
			case "stale_principal":
				req.Migration.SystemPrincipal.ExpectedBindingGeneration = "rotated"
				want = c.ErrGenerationProofLost
			case "ambiguous":
				req.Migration.AmbiguousContinuity = true
				quarantine = true
			case "missing_owner":
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.OriginalContributorUID = "missing" }}
				req.ContributorUID = ""
				quarantine = true
			case "owner_incarnation":
				svc.sourceParticipant = historyR6SourceReadOverride{HistorySourceParticipant: h.sourceStore, change: func(v *c.HistorySourceSnapshot) { v.OriginalAccountContinuityID = "0123456789abcdef0123456789abcdef" }}
				quarantine = true
			case "link_conflict":
				link := &dbo4spaceus.HistorySourceLinkDbo{LineageID: h.lineageID, SourceIdentity: source.SourceIdentity, ResourceID: "foreign", CreatedAt: now}
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistorySourceLinksCollection, dbo4spaceus.HistorySourceLinkID(source.SourceIdentity)), link))
				}))
				want = c.ErrHistoryConflict
			}
			aborted := errors.New("r6 quarantine projection deliberately rolled back")
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := svc.RegisterHistoryResource(ctx, tx, req)
				if quarantine {
					require.ErrorIs(t, err, c.ErrHistoryContinuityQuarantined)
					require.Equal(t, c.HistoryResourceStatusQuarantined, out.Status)
					require.Empty(t, out.ContributorUID)
					require.NotEmpty(t, out.QuarantineReason)
					return aborted
				}
				require.ErrorIs(t, err, want)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			})
			if quarantine {
				require.ErrorIs(t, err, aborted)
			} else {
				require.NoError(t, err)
			}
			if name == "ungated_group" {
				child := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), child.Record))
				child.Data.InviteGate = h.gate
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
			}
			if name == "link_conflict" {
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Delete(ctx, dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistorySourceLinksCollection, dbo4spaceus.HistorySourceLinkID(source.SourceIdentity)))
				}))
			}
		})
	}
	failure := errors.New("r6 migration commit failed")
	for at := 1; at <= 2; at++ {
		err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure, keys: make(map[string]*dalrecord.Key)}
			_, err := h.svc.RegisterHistoryResource(ctx, fault, request)
			require.True(t, fault.hit)
			return err
		})
		require.ErrorIs(t, err, failure)
		for _, recordKey := range []*dalrecord.Key{dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, source.ResourceID), dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistorySourceLinksCollection, dbo4spaceus.HistorySourceLinkID(source.SourceIdentity))} {
			exists, err := db.Exists(context.Background(), recordKey)
			require.NoError(t, err)
			require.False(t, exists)
		}
		var retained dalTestHistorySourceDbo
		require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &retained)))
		require.Equal(t, *source, retained)
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, err := h.svc.RegisterHistoryResource(ctx, tx, request)
		require.Equal(t, "alice", out.ContributorUID)
		require.Equal(t, c.HistoryResourceStatusActive, out.Status)
		return err
	}))
}

package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6PersonalOwnerRequiresOriginalNativeBindings(t *testing.T) {
	db := newProtectedMemoryDB(t)
	seedPrivateUser(t, db, "personal_owner")
	owner := dbo4userus.NewUserEntry("personal_owner")
	require.NoError(t, db.Get(context.Background(), owner.Record))
	space := dbo4spaceus.NewSpaceEntryWithDbo("r6_personal", newValidSpaceDbo([]string{owner.ID}))
	space.Data.Type, space.Data.CreatedBy, space.Data.CreatedByAccountContinuityID = "personal", owner.ID, owner.Data.AccountContinuityID
	space.Data.LifecycleEpoch, space.Data.LineageID = "0123456789abcdef0123456789abcdef", "abcdef0123456789abcdef0123456789"
	space.Data.CreatedAt = time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	owner.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: "personal_contact", Roles: []string{"owner"}})
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, owner.Record); err != nil {
			return err
		}
		return tx.Set(ctx, space.Record)
	}))
	svc, err := NewNativeHistoryService(NativeHistoryServiceConfig{})
	require.NoError(t, err)
	verify := func(t *testing.T, want error) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			snap, continuity, err := svc.verifyPersonalOwnerWithContinuityInSession(ctx, tx, owner.ID, space.ID, space.Data.LineageID, false)
			if want == nil {
				require.NoError(t, err)
				require.Equal(t, space.ID, snap.SpaceID)
				require.Equal(t, owner.Data.AccountContinuityID, continuity)
			} else {
				require.ErrorIs(t, err, want)
				require.Empty(t, snap)
				require.Empty(t, continuity)
			}
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	verify(t, nil)
	for _, tc := range []struct {
		name   string
		change func(*dbo4userus.UserDbo)
		want   error
	}{
		{"no_target", func(v *dbo4userus.UserDbo) { v.SpaceIDs = nil; v.Spaces = nil }, c.ErrHistoryForbidden},
		{"invalid_brief", func(v *dbo4userus.UserDbo) { v.Spaces[string(space.ID)].Type = "invalid" }, c.ErrHistoryUnauthorized},
		{"nil_brief", func(v *dbo4userus.UserDbo) { v.Spaces["other"] = nil; v.SpaceIDs = append(v.SpaceIDs, "other") }, c.ErrHistoryUnauthorized},
		{"not_personal", func(v *dbo4userus.UserDbo) { v.Spaces[string(space.ID)].Type = "team" }, c.ErrHistoryForbidden},
		{"not_owner", func(v *dbo4userus.UserDbo) { v.Spaces[string(space.ID)].Roles = []string{"member"} }, c.ErrHistoryForbidden},
		{"no_contact", func(v *dbo4userus.UserDbo) { v.Spaces[string(space.ID)].UserContactID = "" }, c.ErrHistoryUnauthorized},
		{"two_personal", func(v *dbo4userus.UserDbo) {
			v.SetSpaceBrief("second_personal", &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: "second", Roles: []string{"owner"}})
		}, c.ErrHistoryForbidden},
		{"merged", func(v *dbo4userus.UserDbo) { v.MergedIntoUserID = "survivor" }, c.ErrPrivateMembershipMerged},
		{"legacy_no_incarnation", func(v *dbo4userus.UserDbo) { v.AccountContinuityID = "" }, c.ErrHistoryUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := dbo4userus.NewUserEntry(owner.ID)
			require.NoError(t, db.Get(context.Background(), changed.Record))
			tc.change(changed.Data)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if tc.name == "invalid_brief" || tc.name == "nil_brief" || tc.name == "no_contact" {
					require.Error(t, changed.Data.Validate())
					wire, err := json.Marshal(changed.Data)
					require.NoError(t, err)
					var raw map[string]any
					require.NoError(t, json.Unmarshal(wire, &raw))
					return tx.Set(ctx, dalrecord.NewRecordWithData(changed.Key, &raw))
				}
				return tx.Set(ctx, changed.Record)
			}))
			verify(t, tc.want)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, owner.Record) }))
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*dbo4spaceus.SpaceDbo)
		want   error
	}{
		{"wrong_type", func(v *dbo4spaceus.SpaceDbo) { v.Type = "group" }, c.ErrHistoryForbidden},
		{"wrong_creator", func(v *dbo4spaceus.SpaceDbo) { v.CreatedBy = "other" }, c.ErrHistoryForbidden},
		{"wrong_incarnation", func(v *dbo4spaceus.SpaceDbo) { v.CreatedByAccountContinuityID = "0123456789abcdef0123456789abcdef" }, c.ErrHistoryForbidden},
		{"archived", func(v *dbo4spaceus.SpaceDbo) { v.Status = dbmodels.StatusArchived }, c.ErrHistoryForbidden},
		{"not_native_member", func(v *dbo4spaceus.SpaceDbo) { v.UserIDs = []string{"other"} }, c.ErrHistoryForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := dbo4spaceus.NewSpaceEntry(space.ID)
			require.NoError(t, db.Get(context.Background(), changed.Record))
			tc.change(changed.Data)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, changed.Record) }))
			verify(t, tc.want)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
		})
	}
	failure := errors.New("r6 personal authority unavailable")
	for at := 1; at <= 5; at++ {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
			_, _, err := svc.verifyPersonalOwnerWithContinuityInSession(ctx, fault, owner.ID, space.ID, space.Data.LineageID, false)
			require.True(t, fault.hit)
			require.Error(t, err)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, _, err := svc.verifyPersonalOwnerWithContinuityInSession(ctx, tx, owner.ID, space.ID, "0123456789abcdef0123456789abcdef", false)
		require.ErrorIs(t, err, c.ErrSpaceLineageMismatch)
		return nil
	}))
	anchor := &dbo4spaceus.HistoryLineageDbo{Version: 1, SpaceID: space.ID, SpaceType: space.Data.Type, LineageID: space.Data.LineageID, OriginOwnerUID: "other", OriginOwnerAccountContinuityID: owner.Data.AccountContinuityID, EnrollmentMode: "created", CreatedAt: space.Data.CreatedAt}
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, dalrecord.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(space.ID, space.Data.LineageID), anchor))
	}))
	verify(t, c.ErrHistoryForbidden)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, dbo4spaceus.NewHistoryLineageKey(space.ID, space.Data.LineageID))
	}))
	verify(t, nil)
	require.ErrorIs(t, svc.checkAccountGuard(""), c.ErrPrivateMembershipMerged)
}

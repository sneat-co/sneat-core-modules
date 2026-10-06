package facade4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const personalOwnerBuyer = "buyer-1"
const personalOwnerSpace = coretypes.SpaceID("personal1")

type personalOwnerReadSpy struct {
	dal.ReadTransaction
	reads       []string
	failAt      int
	failErr     error
	mutateUser  func(*dbo4userus.UserDbo)
	mutateSpace func(*dbo4spaceus.SpaceDbo)
}

func (s *personalOwnerReadSpy) Get(ctx context.Context, r record.Record) error {
	s.reads = append(s.reads, r.Key().Collection())
	if len(s.reads) == s.failAt {
		return s.failErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.ReadTransaction.Get(ctx, r); err != nil {
		return err
	}
	switch data := r.Data().(type) {
	case *dbo4userus.UserDbo:
		if s.mutateUser != nil {
			s.mutateUser(data)
		}
	case *dbo4spaceus.SpaceDbo:
		if s.mutateSpace != nil {
			s.mutateSpace(data)
		}
	}
	return nil
}

func personalOwnerFixture(t *testing.T) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := dbo4spaceus.NewSpaceEntryWithDbo(personalOwnerSpace, newValidSpaceDbo([]string{personalOwnerBuyer}))
	space.Data.Type = coretypes.SpaceTypePersonal
	user := newUserForRename(personalOwnerBuyer, space, const4contactus.SpaceMemberRoleOwner)
	insertRenameFixtures(t, db, user.Record, space.Record)
	return db
}

func verifyPersonalWithSpy(t *testing.T, db dal.DB, ctx context.Context, buyer string, space coretypes.SpaceID, configure func(*personalOwnerReadSpy)) ([]string, error) {
	t.Helper()
	var reads []string
	err := db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		spy := &personalOwnerReadSpy{ReadTransaction: tx}
		if configure != nil {
			configure(spy)
		}
		err := VerifyPersonalSpaceOwner(ctx, spy, buyer, space)
		reads = spy.reads
		return err
	})
	return reads, err
}

func TestVerifyPersonalSpaceOwnerUsesOnlySuppliedTransaction(t *testing.T) {
	db := personalOwnerFixture(t)
	reads, err := verifyPersonalWithSpy(t, db, context.Background(), personalOwnerBuyer, personalOwnerSpace, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"users", "spaces"}, reads)

	reads, err = verifyPersonalWithSpy(t, db, context.Background(), personalOwnerBuyer, personalOwnerSpace, func(spy *personalOwnerReadSpy) {
		spy.mutateUser = func(user *dbo4userus.UserDbo) {
			user.Spaces[string(personalOwnerSpace)].Type = coretypes.SpaceType("private")
		}
		spy.mutateSpace = func(space *dbo4spaceus.SpaceDbo) {
			space.Type = coretypes.SpaceType("private")
		}
	})
	require.NoError(t, err)
	require.Equal(t, []string{"users", "spaces"}, reads)
}

func TestVerifyPersonalSpaceOwnerRejectsStaleOrCorruptAuthority(t *testing.T) {
	cases := []struct {
		name        string
		buyer       string
		space       coretypes.SpaceID
		failAt      int
		failErr     error
		mutateUser  func(*dbo4userus.UserDbo)
		mutateSpace func(*dbo4spaceus.SpaceDbo)
	}{
		{name: "missing_user", failAt: 1, failErr: record.ErrRecordNotFound},
		{name: "merged_user_tombstone", mutateUser: func(u *dbo4userus.UserDbo) { u.MergedIntoUserID = "survivor" }},
		{name: "nil_brief", mutateUser: func(u *dbo4userus.UserDbo) { u.Spaces[string(personalOwnerSpace)] = nil }},
		{name: "empty_brief_id", mutateUser: func(u *dbo4userus.UserDbo) { u.Spaces[""] = u.Spaces[string(personalOwnerSpace)] }},
		{name: "unknown_brief_type", mutateUser: func(u *dbo4userus.UserDbo) { u.Spaces[string(personalOwnerSpace)].Type = "unknown" }},
		{name: "duplicate_personal_brief", mutateUser: func(u *dbo4userus.UserDbo) {
			u.Spaces["personal2"] = &dbo4userus.UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypePersonal}}
		}},
		{name: "foreign_account", space: "personal2"},
		{name: "missing_contact", mutateUser: func(u *dbo4userus.UserDbo) { u.Spaces[string(personalOwnerSpace)].UserContactID = "" }},
		{name: "revoked_owner", mutateUser: func(u *dbo4userus.UserDbo) {
			u.Spaces[string(personalOwnerSpace)].Roles = []string{const4contactus.SpaceMemberRoleMember}
		}},
		{name: "missing_space", failAt: 2, failErr: record.ErrRecordNotFound},
		{name: "wrong_space_type", mutateSpace: func(s *dbo4spaceus.SpaceDbo) { s.Type = coretypes.SpaceTypeFamily }},
		{name: "inactive_space", mutateSpace: func(s *dbo4spaceus.SpaceDbo) { s.Status = dbmodels.StatusArchived }},
		{name: "creator_mismatch", mutateSpace: func(s *dbo4spaceus.SpaceDbo) { s.CreatedBy = "other" }},
		{name: "missing_membership", mutateSpace: func(s *dbo4spaceus.SpaceDbo) { s.UserIDs = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buyer, space := tc.buyer, tc.space
			if buyer == "" {
				buyer = personalOwnerBuyer
			}
			if space == "" {
				space = personalOwnerSpace
			}
			reads, err := verifyPersonalWithSpy(t, personalOwnerFixture(t), context.Background(), buyer, space, func(spy *personalOwnerReadSpy) {
				spy.failAt, spy.failErr = tc.failAt, tc.failErr
				spy.mutateUser, spy.mutateSpace = tc.mutateUser, tc.mutateSpace
			})
			require.ErrorIs(t, err, facade.ErrUnauthorized)
			require.NotEmpty(t, reads)
			require.NotContains(t, err.Error(), personalOwnerBuyer)
			require.NotContains(t, err.Error(), string(personalOwnerSpace))
		})
	}
}

func TestVerifyPersonalSpaceOwnerInputsAndReadFailures(t *testing.T) {
	ctx := context.Background()
	db := personalOwnerFixture(t)
	require.ErrorIs(t, VerifyPersonalSpaceOwner(ctx, nil, personalOwnerBuyer, personalOwnerSpace), facade.ErrUnauthorized)
	reads, err := verifyPersonalWithSpy(t, db, ctx, "", personalOwnerSpace, nil)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Empty(t, reads)
	reads, err = verifyPersonalWithSpy(t, db, ctx, personalOwnerBuyer, "", nil)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Empty(t, reads)
	reads, err = verifyPersonalWithSpy(t, db, ctx, personalOwnerBuyer, "bad-space-id", nil)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Empty(t, reads)

	readErr := errors.New("transient read failure")
	for _, at := range []int{1, 2} {
		reads, err := verifyPersonalWithSpy(t, db, ctx, personalOwnerBuyer, personalOwnerSpace, func(spy *personalOwnerReadSpy) {
			spy.failAt, spy.failErr = at, readErr
		})
		require.ErrorIs(t, err, readErr)
		require.Len(t, reads, at)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	reads, err = verifyPersonalWithSpy(t, db, cancelled, personalOwnerBuyer, personalOwnerSpace, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"users"}, reads)
}

func TestVerifyPersonalSpaceOwnerAcceptsCallerReadwriteTransaction(t *testing.T) {
	db := personalOwnerFixture(t)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return VerifyPersonalSpaceOwner(ctx, tx, personalOwnerBuyer, personalOwnerSpace)
	}))
}

func TestVerifyPersonalSpaceOwnerRereadsRevokedRoleAndMembership(t *testing.T) {
	db := personalOwnerFixture(t)
	reads, err := verifyPersonalWithSpy(t, db, context.Background(), personalOwnerBuyer, personalOwnerSpace, nil)
	require.NoError(t, err)
	require.Equal(t, []string{"users", "spaces"}, reads)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(personalOwnerBuyer)
		if err := tx.Get(ctx, user.Record); err != nil {
			return err
		}
		user.Data.Spaces[string(personalOwnerSpace)].Roles = []string{const4contactus.SpaceMemberRoleMember}
		return tx.Set(ctx, user.Record)
	}))
	reads, err = verifyPersonalWithSpy(t, db, context.Background(), personalOwnerBuyer, personalOwnerSpace, nil)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Equal(t, []string{"users"}, reads)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(personalOwnerBuyer)
		space := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
		if err := tx.Get(ctx, user.Record); err != nil {
			return err
		}
		if err := tx.Get(ctx, space.Record); err != nil {
			return err
		}
		user.Data.Spaces[string(personalOwnerSpace)].Roles = []string{const4contactus.SpaceMemberRoleOwner}
		space.Data.UserIDs = []string{"other"}
		if err := tx.Set(ctx, user.Record); err != nil {
			return err
		}
		return tx.Set(ctx, space.Record)
	}))
	reads, err = verifyPersonalWithSpy(t, db, context.Background(), personalOwnerBuyer, personalOwnerSpace, nil)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Equal(t, []string{"users", "spaces"}, reads)
}

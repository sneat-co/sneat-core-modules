package facade4spaceus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type observedAccessReader struct {
	dal.ReadSession
	keys []string
	fail error
}

func (r *observedAccessReader) Get(ctx context.Context, v record.Record) error {
	r.keys = append(r.keys, v.Key().String())
	if r.fail != nil {
		return r.fail
	}
	return r.ReadSession.Get(ctx, v)
}

func (r *observedAccessReader) GetMulti(ctx context.Context, records []record.Record) error {
	for _, v := range records {
		r.keys = append(r.keys, v.Key().String())
	}
	if r.fail != nil {
		return r.fail
	}
	return r.ReadSession.GetMulti(ctx, records)
}

func currentAccessFixture(t *testing.T) (dal.DB, dbo4spaceus.SpaceEntry, dbo4userus.UserEntry) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(coretypes.SpaceID("session_access"), "Shared", "target")
	space.Data.Modules = []string{"datatug"}
	user := newUserForRename("target", space, const4contactus.SpaceMemberRoleSpectator)
	insertRenameFixtures(t, db, space.Record, user.Record)
	return db, space, user
}

func TestReadSessionSpaceAccessAuthority_CurrentRecordRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(context.Context, dal.ReadwriteTransaction, dbo4spaceus.SpaceEntry, dbo4userus.UserEntry) error
	}{
		{"missing_space", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Delete(ctx, space.Key)
		}},
		{"missing_user", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Delete(ctx, user.Key)
		}},
		{"inactive_space", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("status", dbmodels.StatusArchived)})
		}},
		{"deleted_space", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("status", dbmodels.StatusDeleted)})
		}},
		{"personal_space", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("type", coretypes.SpaceTypePersonal)})
		}},
		{"disabled_module", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("modules", []string{"other"})})
		}},
		{"deleted_user", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("status", dbmodels.StatusDeleted)})
		}},
		{"inactive_user", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("status", dbmodels.StatusArchived)})
		}},
		{"merged_user", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("mergedIntoUserID", "replacement")})
		}},
		{"revoked_forward_membership", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) error {
			return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("userIDs", []string{"other"})})
		}},
		{"detached_reverse_membership", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaceIDs", []string{}), update.ByFieldName("spaces", map[string]*dbo4userus.UserSpaceBrief{})})
		}},
		{"missing_reverse_index", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaceIDs", []string{})})
		}},
		{"missing_reverse_brief", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaces", map[string]*dbo4userus.UserSpaceBrief{})})
		}},
		{"foreign_reverse_space", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaceIDs", []string{"other_space"}), update.ByFieldName("spaces", map[string]*dbo4userus.UserSpaceBrief{"other_space": user.Data.Spaces[string(space.ID)]})})
		}},
		{"malformed_user", func(ctx context.Context, tx dal.ReadwriteTransaction, _ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("type", "not-a-contact-type")})
		}},
		{"nil_reverse_brief", func(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaces", map[string]*dbo4userus.UserSpaceBrief{string(space.ID): nil})})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, space, user := currentAccessFixture(t)
			a := NewCurrentSpaceAccessAuthority()
			ctx := context.Background() // no context DB: the supplied session is sufficient
			require.NoError(t, a.VerifyCurrentMemberInSession(ctx, db, space.ID, "datatug", user.ID))
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tc.change(ctx, tx, space, user) }))
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				require.ErrorIs(t, a.VerifyCurrentMemberInSession(ctx, tx, space.ID, "datatug", user.ID), facade.ErrUnauthorized)
				require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(ctx, tx, space.ID, "datatug", user.ID, []string{const4contactus.SpaceMemberRoleSpectator}), facade.ErrUnauthorized)
				return nil
			}))
		})
	}
}

func TestReadSessionSpaceAccessAuthority_InvalidArgumentsDoNotRead(t *testing.T) {
	db, space, user := currentAccessFixture(t)
	a := NewCurrentSpaceAccessAuthority()
	for _, id := range []string{"", " target", "target ", "a/b", "a\\b", "a\n", ".", "..", strings.Repeat("a", 129), string([]byte{0xff})} {
		t.Run("user_"+id, func(t *testing.T) {
			r := &observedAccessReader{ReadSession: db}
			require.ErrorIs(t, a.VerifyCurrentMemberInSession(context.Background(), r, space.ID, "datatug", id), facade.ErrUnauthorized)
			require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(context.Background(), r, space.ID, "datatug", id, []string{const4contactus.SpaceMemberRoleSpectator}), facade.ErrUnauthorized)
			require.Empty(t, r.keys)
		})
	}
	for _, tc := range []struct {
		space  coretypes.SpaceID
		module string
	}{
		{"", "datatug"}, {"space/escape", "datatug"}, {space.ID, ""}, {space.ID, "Datatug"}, {space.ID, "datatug "}, {space.ID, "a/b"},
	} {
		r := &observedAccessReader{ReadSession: db}
		require.ErrorIs(t, a.VerifyActiveOrdinarySpaceInSession(context.Background(), r, tc.space, tc.module), facade.ErrUnauthorized)
		require.ErrorIs(t, a.VerifyCurrentMemberInSession(context.Background(), r, tc.space, tc.module, user.ID), facade.ErrUnauthorized)
		require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(context.Background(), r, tc.space, tc.module, user.ID, []string{const4contactus.SpaceMemberRoleSpectator}), facade.ErrUnauthorized)
		require.Empty(t, r.keys)
	}
	for _, roles := range [][]string{nil, {}, {"made-up-admin"}, {" admin"}, {const4contactus.SpaceMemberRoleAdmin, "made-up"}, make([]string, 11)} {
		r := &observedAccessReader{ReadSession: db}
		require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(context.Background(), r, space.ID, "datatug", user.ID, roles), facade.ErrUnauthorized)
		require.Empty(t, r.keys)
	}
	var typedNil *observedAccessReader
	for _, r := range []dal.ReadSession{nil, typedNil} {
		require.ErrorIs(t, a.VerifyActiveOrdinarySpaceInSession(context.Background(), r, space.ID, "datatug"), facade.ErrUnauthorized)
		require.ErrorIs(t, a.VerifyCurrentMemberInSession(context.Background(), r, space.ID, "datatug", user.ID), facade.ErrUnauthorized)
		require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(context.Background(), r, space.ID, "datatug", user.ID, []string{const4contactus.SpaceMemberRoleAdmin}), facade.ErrUnauthorized)
	}
	r := &observedAccessReader{ReadSession: db}
	var nilContext context.Context // Deliberately test rejection before any session read.
	require.ErrorIs(t, a.VerifyCurrentMemberInSession(nilContext, r, space.ID, "datatug", user.ID), facade.ErrUnauthorized)
	require.Empty(t, r.keys)
}

func TestReadSessionSpaceAccessAuthority_ReadFailureNeverUsesContextDB(t *testing.T) {
	db, space, user := currentAccessFixture(t)
	a := NewCurrentSpaceAccessAuthority()
	r := &observedAccessReader{ReadSession: db, fail: errors.New("storage failed with private detail")}
	ctx := facade.WithSneatDB(context.Background(), db)
	for _, err := range []error{
		a.VerifyActiveOrdinarySpaceInSession(ctx, r, space.ID, "datatug"),
		a.VerifyCurrentMemberInSession(ctx, r, space.ID, "datatug", user.ID),
		a.AuthorizeCurrentRolesInSession(ctx, r, space.ID, "datatug", user.ID, []string{const4contactus.SpaceMemberRoleSpectator}),
	} {
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		require.NotContains(t, err.Error(), "private detail")
	}
}

func TestReadSessionSpaceAccessAuthority_RetryRereadsCurrentMembershipAndRoles(t *testing.T) {
	for _, field := range []string{"userIDs", "roles", "modules"} {
		t.Run(field, func(t *testing.T) {
			db, space, user := currentAccessFixture(t)
			a := NewCurrentSpaceAccessAuthority()
			ctx := context.Background()
			attempt := 0
			reads := 0
			retry := errors.New("simulated transaction conflict")
			worker := func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				attempt++
				r := &observedAccessReader{ReadSession: tx}
				err := a.AuthorizeCurrentRolesInSession(ctx, r, space.ID, "datatug", user.ID, []string{const4contactus.SpaceMemberRoleSpectator})
				reads += len(r.keys)
				if attempt == 1 {
					require.NoError(t, err)
					return retry // roll back first attempt, then replay the same worker
				}
				return err
			}
			require.ErrorIs(t, db.RunReadwriteTransaction(ctx, worker), retry)
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				switch field {
				case "userIDs":
					return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("userIDs", []string{"other"})})
				case "modules":
					return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("modules", []string{"other"})})
				default:
					return tx.Update(ctx, user.Key, []update.Update{update.ByFieldPath([]string{"spaces", string(space.ID), "roles"}, []string{const4contactus.SpaceMemberRoleMember})})
				}
			}))
			require.ErrorIs(t, db.RunReadwriteTransaction(ctx, worker), facade.ErrUnauthorized)
			require.Equal(t, 2, attempt)
			require.Equal(t, 4, reads, "both attempts must reread the Space and user")
		})
	}
}

func TestReadSessionSpaceAccessAuthority_UsesSuppliedTransactionAndSeparatesTargetRole(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(coretypes.SpaceID("session_access"), "Shared", "manager", "target")
	space.Data.Modules = []string{"datatug"}
	manager := newUserForRename("manager", space, const4contactus.SpaceMemberRoleAdmin)
	// An owner need not also carry the generic member role. Target membership
	// must not silently turn into a manager-role requirement.
	target := newUserForRename("target", space, const4contactus.SpaceMemberRoleOwner)
	insertRenameFixtures(t, db, space.Record, manager.Record, target.Record)
	foreignDB := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), foreignDB)
	a := NewCurrentSpaceAccessAuthority()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		r := &observedAccessReader{ReadSession: tx}
		require.NoError(t, a.VerifyActiveOrdinarySpaceInSession(ctx, r, space.ID, "datatug"))
		require.NoError(t, a.VerifyCurrentMemberInSession(ctx, r, space.ID, "datatug", target.ID))
		require.NoError(t, a.AuthorizeCurrentRolesInSession(ctx, r, space.ID, "datatug", manager.ID, []string{const4contactus.SpaceMemberRoleAdmin}))
		require.ErrorIs(t, a.AuthorizeCurrentRolesInSession(ctx, r, space.ID, "datatug", target.ID, []string{const4contactus.SpaceMemberRoleAdmin}), facade.ErrUnauthorized)
		require.Contains(t, r.keys, space.Key.String())
		require.Contains(t, r.keys, manager.Key.String())
		require.Contains(t, r.keys, target.Key.String())
		return nil
	}))
	// No session argument is added to the original consumer interface, and its
	// reads still come from the context database.
	require.ErrorIs(t, a.VerifyActiveOrdinarySpace(ctx, space.ID, "datatug"), facade.ErrUnauthorized)
	require.NoError(t, a.VerifyActiveOrdinarySpace(facade.WithSneatDB(context.Background(), db), space.ID, "datatug"))
}

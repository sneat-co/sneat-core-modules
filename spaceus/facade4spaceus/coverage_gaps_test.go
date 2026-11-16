package facade4spaceus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const gapGate = "da1." + "abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnop" // 56 characters

type gapAdmission struct {
	id, gate string
	current  error
}

func (a gapAdmission) AuthorityID() string                                  { return a.id }
func (a gapAdmission) InviteGate() string                                   { return a.gate }
func (a gapAdmission) VerifyCurrent(context.Context, dal.ReadSession) error { return a.current }

type gapClaim struct {
	Version int `firestore:"version" json:"version"`
}

func seedAuthorityClaim(t *testing.T, db dal.DB, userID string, version int) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(contract4authority.PrincipalClaimKey(userID), &gapClaim{Version: version}))
	}))
}

func TestCreationAuthorityGate(t *testing.T) {
	require.Len(t, gapGate, 56)
	const user = "authority-user"
	cases := []struct {
		name      string
		seed      int // claim version; 0 means no claim record
		admission *gapAdmission
		wantGate  string
		wantErr   error
	}{
		{"ordinary principal keeps ungated creation", 0, nil, "", nil},
		{"enrolled principal without admission", 1, nil, "", facade.ErrUnauthorized},
		{"admission without enrolment", 0, &gapAdmission{id: user, gate: gapGate}, "", facade.ErrUnauthorized},
		{"claim of another version", 2, &gapAdmission{id: user, gate: gapGate}, "", facade.ErrUnauthorized},
		{"admission of another authority", 1, &gapAdmission{id: "someone-else", gate: gapGate}, "", facade.ErrUnauthorized},
		{"gate of the wrong length", 1, &gapAdmission{id: user, gate: "da1.short"}, "", facade.ErrUnauthorized},
		{"gate without the da1 prefix", 1, &gapAdmission{id: user, gate: "db1." + gapGate[4:]}, "", facade.ErrUnauthorized},
		{"gate that is not a valid gate name", 1, &gapAdmission{id: user, gate: "da1." + strings.Repeat("A", 52)}, "", facade.ErrUnauthorized},
		{"admission no longer current", 1, &gapAdmission{id: user, gate: gapGate, current: errors.New("revoked")}, "", facade.ErrUnauthorized},
		{"current admission", 1, &gapAdmission{id: user, gate: gapGate}, gapGate, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			if tc.seed > 0 {
				seedAuthorityClaim(t, db, user, tc.seed)
			}
			ctx := context.Background()
			if tc.admission != nil {
				ctx = contract4authority.WithAdmission(ctx, *tc.admission)
			}
			var gate string
			err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var err error
				gate, err = creationAuthorityGate(ctx, tx, user)
				return err
			})
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.wantGate, gate)
		})
	}
}

func setSpaceInviteGate(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, gate string) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Get(ctx, space.Record); err != nil {
			return err
		}
		space.Data.InviteGate = gate
		return tx.Set(ctx, space.Record)
	}))
}

func TestRegisterSpaceReplayRefusesSpaceGatedForAnotherAuthority(t *testing.T) {
	ctx := setupRegisterSpace(t)
	first, err := RegisterSpace(ctx, venueRegistration())
	require.NoError(t, err)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	setSpaceInviteGate(t, db, first.SpaceID, "datatug.project_join")

	_, err = RegisterSpace(ctx, venueRegistration())
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	space := dbo4spaceus.NewSpaceEntry(first.SpaceID)
	require.NoError(t, db.Get(ctx, space.Record))
	require.Equal(t, "datatug.project_join", space.Data.InviteGate, "refused replay left the gate untouched")
}

// gateAfterCreateDB gates the registered Space as soon as its creation commits,
// so only the configuration step observes the mismatch.
type gateAfterCreateDB struct {
	dal.DB
	t       *testing.T
	spaceID coretypes.SpaceID
	calls   int
}

func (d *gateAfterCreateDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	err := d.DB.RunReadwriteTransaction(ctx, worker, opts...)
	d.calls++
	if d.calls == 1 && err == nil {
		setSpaceInviteGate(d.t, d.DB, d.spaceID, "datatug.project_join")
	}
	return err
}

func TestRegisterSpaceConfigurationRefusesSpaceGatedAfterCreation(t *testing.T) {
	ctx := setupRegisterSpace(t)
	inner, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	request := venueRegistration()
	wrapped := &gateAfterCreateDB{DB: inner, t: t, spaceID: idempotentSpaceID(registerTestUserID, request.RequestID)}
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), wrapped), registerTestUserID)

	_, err = RegisterSpace(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	space := dbo4spaceus.NewSpaceEntry(wrapped.spaceID)
	require.NoError(t, inner.Get(ctx, space.Record))
	require.Empty(t, space.Data.Modules, "configuration must not mark a gated Space")
	require.Nil(t, space.Data.PublicSlug)
}

func TestCreateSpaceReturnsExistingDefaultSpaceOnlyWhenGateMatches(t *testing.T) {
	ctx := setupRegisterSpace(t)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily}
	first, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.True(t, first.Created)

	again, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.Equal(t, first.Space.ID, again.Space.ID)

	setSpaceInviteGate(t, db, first.Space.ID, "datatug.project_join")
	_, err = CreateSpace(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestSpaceIDWithRandomSuffixFallsBackToRandomIDWhenNothingValidRemains(t *testing.T) {
	// No prefix of "ab" joined to "!" is a valid Space ID, nor is "!" alone.
	got, err := spaceIDWithRandomSuffix("ab", "!")
	require.NoError(t, err)
	require.NoError(t, coretypes.ValidateSpaceID(got))
	require.Len(t, got, 5)

	kept, err := spaceIDWithRandomSuffix("ab", "_x")
	require.NoError(t, err)
	require.Equal(t, coretypes.SpaceID("ab_x"), kept)

	trimmed, err := spaceIDWithRandomSuffix(strings.Repeat("a", 1500), "_x")
	require.NoError(t, err)
	require.NoError(t, coretypes.ValidateSpaceID(trimmed))
	require.True(t, strings.HasSuffix(string(trimmed), "_x"))
}

func claimedSpaceForTamper(t *testing.T) (db dal.DB, spaceID coretypes.SpaceID, ctx facade.ContextWithUser) {
	t.Helper()
	db = sneatcoretesting.NewMemoryDB()
	spaceID = "space1"
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)
	ctx = facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "village-hall",
	})
	require.NoError(t, err)
	return db, spaceID, ctx
}

func tamperSpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, mutate func(*dbo4spaceus.SpaceDbo)) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Get(ctx, space.Record); err != nil {
			return err
		}
		mutate(space.Data)
		return tx.Set(ctx, space.Record)
	}))
}

func TestRenamePublicSlugRefusesStoredScopeOfAnotherNamespace(t *testing.T) {
	db, spaceID, ctx := claimedSpaceForTamper(t)
	// A second extension that the Space also belongs to owns another namespace.
	extension.NewExtension("othercentrum", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany, SlugKind: "hall"}))
	foreign := slugs.Namespace{ExtensionID: "othercentrum", Kind: "hall"}
	tamperSpace(t, db, spaceID, func(s *dbo4spaceus.SpaceDbo) {
		s.Modules = append(s.Modules, "othercentrum")
		s.PublicSlug.Scope = foreign
	})

	_, err := RenamePublicSlug(ctx, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "new-hall",
	})
	require.ErrorIs(t, err, facade.ErrBadRequest)
	require.ErrorContains(t, err, "claimed in namespace")

	resolved, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "village-hall")
	require.ErrorIs(t, err, facade.ErrBadRequest)
	require.ErrorContains(t, err, "scope mismatch")
	require.False(t, resolved.Tombstoned)
}

func TestResolvePublicSlugRefusesSpaceWithoutExplicitScope(t *testing.T) {
	db, spaceID, _ := claimedSpaceForTamper(t)
	tamperSpace(t, db, spaceID, func(s *dbo4spaceus.SpaceDbo) { s.PublicSlug = nil })

	_, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "village-hall")
	require.ErrorIs(t, err, facade.ErrBadRequest)
	require.ErrorContains(t, err, "no explicit scope")
}

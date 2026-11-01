// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestAuthoritySpaceRealmIsSeparateFromMembershipAndLegacyAssignment(t *testing.T) {
	s, db, n := fixture(t)
	contributor(t)
	extension.ResetSpaceProfilesForTest()
	t.Cleanup(extension.ResetSpaceProfilesForTest)
	extension.NewExtension("datatug", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany}))
	owner, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	response, err := s.RegisterSpace(context.Background(), owner, dto4spaceus.RegisterSpaceRequest{ExtensionID: "datatug", Title: "Realm fixture", RequestID: "realm-registration"})
	require.NoError(t, err)
	require.NoError(t, s.VerifySpaceRealmInSession(context.Background(), db, owner, response.SpaceID))
	current := new(facade4spaceus.CurrentSpaceAccessAuthority)
	require.NoError(t, current.VerifyCurrentMemberInSession(context.Background(), db, response.SpaceID, "datatug", owner.AuthorityID()))
	n.Subject = "owned-nonmember-subject"
	s.config.Verifier = verifierFunc(func(context.Context, string) (NativeIdentity, error) { return n, nil })
	nonmember, err := s.Enroll(context.Background(), "owned.nonmember.token")
	require.NoError(t, err)
	// Correct namespace does not grant membership or decision capabilities.
	require.NoError(t, s.VerifySpaceRealmInSession(context.Background(), db, nonmember, response.SpaceID))
	require.ErrorIs(t, current.VerifyCurrentMemberInSession(context.Background(), db, response.SpaceID, "datatug", nonmember.AuthorityID()), facade.ErrUnauthorized)

	space := response.SpaceID
	created, err := s.CreateSpace(context.Background(), owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Legacy assignment fixture", RequestID: "legacy-assignment"})
	require.NoError(t, err)
	created.Space.Data.InviteGate = ""
	created.Space.Data.Modules = []string{"datatug"}
	created.Space.Data.CreatedBy = n.FirebaseUID
	created.Space.Data.AddUserID(nonmember.AuthorityID())
	put(t, db, created.Space.Key, created.Space.Data)
	u := dbo4userus.NewUserEntry(nonmember.AuthorityID())
	require.NoError(t, db.Get(context.Background(), u.Record))
	u.Data.SetSpaceBrief(created.Space.ID, &dbo4userus.UserSpaceBrief{SpaceBrief: created.Space.Data.SpaceBrief, UserContactID: "legacyassigned", Roles: []string{"member"}})
	put(t, db, u.Key, u.Data)
	require.NoError(t, current.VerifyCurrentMemberInSession(context.Background(), db, created.Space.ID, "datatug", nonmember.AuthorityID()))
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, nonmember, created.Space.ID))
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, VerifiedAuthority{}, space))
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, owner, ""))
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, owner, "missing-space"))
	broken := observedReader{ReadSession: db, before: func(rec record.Record) error {
		if rec.Key().Collection() == "spaces" {
			return errFixtureFailure
		}
		return nil
	}}
	require.Equal(t, ErrUnavailable, s.VerifySpaceRealmInSession(context.Background(), broken, owner, space))
	for _, change := range []func(){func() { s.config.AuthorityRealm = "https://other.example/product-delegation/v1" }, func() { s.config.FirebaseProject = "other-project" }} {
		original := s.config
		change()
		require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, owner, space))
		s.config = original
	}

	stored := dbo4spaceus.NewSpaceEntry(space)
	require.NoError(t, db.Get(context.Background(), stored.Record))
	for _, configChange := range []func(*Config){func(c *Config) { c.AuthorityRealm = "https://wrong.example/product-delegation/v1" }, func(c *Config) { c.FirebaseProject = "wrong-project" }} {
		configuration := s.config
		configChange(&configuration)
		other, err := New(configuration)
		require.NoError(t, err)
		stored.Data.InviteGate = other.InviteGate()
		put(t, db, stored.Key, stored.Data)
		require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, owner, space))
	}
	stored.Data.InviteGate = s.InviteGate()
	put(t, db, stored.Key, stored.Data)
	bound := loadBinding(t, s, db, owner.native.Subject)
	bound.Status = "revoked"
	put(t, db, authKey("authorityBindings", s.bindingID(owner.native.Subject)), &bound)
	require.Equal(t, ErrDenied, s.VerifySpaceRealmInSession(context.Background(), db, owner, space))
}

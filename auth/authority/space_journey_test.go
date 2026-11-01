// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

// A recording contract contributor verifies the IDs/roles supplied by Spaceus;
// this is not certification of the external Contactus implementation.
type recordingContributor struct{ records []record.Record }

func (r *recordingContributor) BuildSpaceCreationRecords(space coretypes.SpaceID, contact string, brief briefs4contactus.ContactBrief, _ time.Time, creator string) ([]record.Record, error) {
	k := record.NewKeyWithParentAndID(record.NewKeyWithParentAndID(record.NewKeyWithID("spaces", space), "ext", "contactus"), "contacts", contact)
	v := struct {
		Creator string                        `json:"creator"`
		Brief   briefs4contactus.ContactBrief `json:"brief"`
	}{creator, brief}
	r.records = []record.Record{newRecord(k, &v)}
	return r.records, nil
}
func contributor(t *testing.T) *recordingContributor {
	t.Helper()
	r := new(recordingContributor)
	facade4spaceus.RegisterContactusSpaceContributor(r)
	t.Cleanup(func() { facade4spaceus.RegisterContactusSpaceContributor(nil) })
	return r
}

func TestAuthorityNormalSpaceCreationUsesOnlyMappedIdentity(t *testing.T) {
	s, db, n := fixture(t)
	r := contributor(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	req := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned authority Space", RequestID: "owned-create-1"}
	created, err := s.CreateSpace(context.Background(), a, req)
	require.NoError(t, err)
	require.True(t, created.Created)
	require.Equal(t, s.InviteGate(), created.Space.Data.InviteGate)
	require.Equal(t, []string{a.AuthorityID()}, created.Space.Data.UserIDs)
	require.Equal(t, a.AuthorityID(), created.Space.Data.CreatedBy)
	require.NotContains(t, created.Space.Data.UserIDs, n.FirebaseUID)
	u := dbo4userus.NewUserEntry(a.AuthorityID())
	require.NoError(t, db.Get(context.Background(), u.Record))
	require.Equal(t, []string{string(created.Space.ID)}, u.Data.SpaceIDs)
	brief := u.Data.Spaces[string(created.Space.ID)]
	require.NotNil(t, brief)
	require.Contains(t, brief.Roles, "owner")
	require.NotEmpty(t, brief.UserContactID)
	require.Len(t, r.records, 1)
	payload := r.records[0].Data().(*struct {
		Creator string                        `json:"creator"`
		Brief   briefs4contactus.ContactBrief `json:"brief"`
	})
	require.Equal(t, a.AuthorityID(), payload.Creator)
	require.Equal(t, a.AuthorityID(), payload.Brief.UserID)
	require.Contains(t, payload.Brief.Roles, "owner")
	again, err := s.CreateSpace(context.Background(), a, req)
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, created.Space.ID, again.Space.ID)
	// A generic adapter cannot accidentally create an ungated new-authority Space.
	legacyCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), a.AuthorityID())
	_, err = facade4spaceus.CreateSpace(legacyCtx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Must refuse", RequestID: "alias-create-2"})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestAuthorityNormalRegistrationAndRevocationFence(t *testing.T) {
	s, db, n := fixture(t)
	contributor(t)
	extension.ResetSpaceProfilesForTest()
	t.Cleanup(extension.ResetSpaceProfilesForTest)
	extension.NewExtension("datatug", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany}))
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	response, err := s.RegisterSpace(context.Background(), a, dto4spaceus.RegisterSpaceRequest{ExtensionID: "datatug", Title: "Owned registered Space", RequestID: "owned-register-1"})
	require.NoError(t, err)
	require.NotEmpty(t, response.SpaceID)
	b := loadBinding(t, s, db, n.Subject)
	b.Status = "revoked"
	put(t, db, authKey("authorityBindings", s.bindingID(n.Subject)), &b)
	_, err = s.CreateSpace(context.Background(), a, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Refused after revoke", RequestID: "owned-create-after-revoke"})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestAuthorityDomainContextBoundsWholeTransactionAndCancellation(t *testing.T) {
	s, db, _ := fixture(t)
	contributor(t)
	original, cancelOriginal := context.WithTimeout(context.Background(), time.Minute)
	defer cancelOriginal()
	a, err := s.Enroll(original, "owned.fixture.token")
	require.NoError(t, err)
	bounded, cleanup, err := s.DomainContext(context.Background(), a)
	require.NoError(t, err)
	defer cleanup()
	deadline, ok := bounded.Deadline()
	require.True(t, ok)
	require.Equal(t, a.ValidUntil(), deadline)
	admission, ok := contract4authority.FromContext(bounded)
	require.True(t, ok)
	require.Equal(t, a.AuthorityID(), admission.AuthorityID())
	require.Equal(t, s.InviteGate(), admission.InviteGate())
	require.NoError(t, admission.VerifyCurrent(bounded, db))
	cancelOriginal()
	select {
	case <-bounded.Done():
	case <-time.After(time.Second):
		t.Fatal("original request cancellation did not propagate")
	}
	_, _, err = s.DomainContext(context.Background(), a)
	require.Equal(t, ErrDenied, err)
	var zero VerifiedAuthority
	require.Empty(t, zero.InviteGate())
	require.Equal(t, ErrDenied, zero.VerifyCurrent(context.Background(), db))
	_, _, err = s.DomainContext(context.Background(), zero)
	require.Equal(t, ErrDenied, err)

	s, db, _ = fixture(t)
	a, err = s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	var entered atomic.Bool
	s.config.DB = deadlineDB{DB: db, entered: &entered}
	request, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = s.CreateSpace(request, a, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Deadline fixture", RequestID: "deadline-create"})
	require.Error(t, err)
	require.True(t, entered.Load())
	u := dbo4userus.NewUserEntry(a.AuthorityID())
	require.NoError(t, db.Get(context.Background(), u.Record))
	require.Empty(t, u.Data.SpaceIDs)
}

func TestAuthorityDomainContextPreservesNativeAuthenticationIdentity(t *testing.T) {
	s, _, native := fixture(t)
	original := &struct{ Kind string }{Kind: "owned-native-fixture"}
	token := &sneatauth.Token{UID: native.FirebaseUID, Issuer: "owned-native-issuer", Original: original}
	request := sneatauth.NewContextWithAuthToken(context.Background(), token)
	a, err := s.Enroll(request, "owned.fixture.token")
	require.NoError(t, err)
	bounded, cleanup, err := s.DomainContext(request, a)
	require.NoError(t, err)
	defer cleanup()
	require.Equal(t, a.AuthorityID(), bounded.User().GetUserID())
	require.NotEqual(t, native.FirebaseUID, bounded.User().GetUserID())
	retained := sneatauth.AuthTokenFromContext(bounded)
	require.Same(t, token, retained)
	require.Equal(t, native.FirebaseUID, retained.UID)
	require.Same(t, original, retained.Original)
	require.Equal(t, "owned-native-issuer", retained.Issuer)
	// This mismatch is required by the existing generic bot-link guard. It is
	// not a substitute for excluding product credentials from those routes.
	require.NotEqual(t, bounded.User().GetUserID(), retained.UID)

	withoutToken, withoutCleanup, err := s.DomainContext(context.Background(), a)
	require.NoError(t, err)
	defer withoutCleanup()
	require.Nil(t, sneatauth.AuthTokenFromContext(withoutToken))
}

type deadlineDB struct {
	dal.DB
	entered *atomic.Bool
}

func (d deadlineDB) RunReadwriteTransaction(ctx context.Context, _ dal.RWTxWorker, _ ...dal.TransactionOption) error {
	_, ok := ctx.Deadline()
	if !ok {
		panic("whole transaction has no deadline")
	}
	d.entered.Store(true)
	<-ctx.Done()
	return ctx.Err()
}

func TestAuthorityDomainAdaptersRefuseUnverifiedActors(t *testing.T) {
	s, _, _ := fixture(t)
	_, err := s.CreateSpace(context.Background(), VerifiedAuthority{}, dto4spaceus.CreateSpaceRequest{})
	require.Equal(t, ErrDenied, err)
	_, err = s.RegisterSpace(context.Background(), VerifiedAuthority{}, dto4spaceus.RegisterSpaceRequest{})
	require.Equal(t, ErrDenied, err)
}

func TestAuthorityRandomIDAlphabetSatisfiesPublishedContactContract(t *testing.T) {
	s, _, _ := fixture(t)
	contributor(t)
	s.config.Entropy = bytes.NewReader(bytes.Repeat([]byte{0xfb}, 96))
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	brief := minimalUser("temporary", s.config.Now()).Data.ContactBase
	brief.UserID = a.AuthorityID()
	require.NoError(t, brief.Validate())
	created, err := s.CreateSpace(context.Background(), a, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Alphabet fixture", RequestID: "alphabet-create"})
	require.NoError(t, err)
	require.Equal(t, []string{a.AuthorityID()}, created.Space.Data.UserIDs)
}

func TestAuthorityGatedPersonalAndIdempotentReplayCannotChangeRealm(t *testing.T) {
	s, db, _ := fixture(t)
	contributor(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal}
	first, err := s.CreateSpace(context.Background(), a, request)
	require.NoError(t, err)
	second, err := s.CreateSpace(context.Background(), a, request)
	require.NoError(t, err)
	require.Equal(t, first.Space.ID, second.Space.ID)
	second.Space.Data.InviteGate = "other.authority"
	put(t, db, second.Space.Key, second.Space.Data)
	_, err = s.CreateSpace(context.Background(), a, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	request = dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Idempotence gate fixture", RequestID: "gate-replay"}
	first, err = s.CreateSpace(context.Background(), a, request)
	require.NoError(t, err)
	first.Space.Data.InviteGate = "other.authority"
	put(t, db, first.Space.Key, first.Space.Data)
	_, err = s.CreateSpace(context.Background(), a, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}
func TestAuthorityRegistrationRechecksRevocationBetweenItsTransactions(t *testing.T) {
	s, db, n := fixture(t)
	contributor(t)
	extension.ResetSpaceProfilesForTest()
	t.Cleanup(extension.ResetSpaceProfilesForTest)
	extension.NewExtension("datatug", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany}))
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	var once sync.Once
	s.config.DB = faultDB{DB: db, hook: func() {
		once.Do(func() {
			b := loadBinding(t, s, db, n.Subject)
			b.Status = "revoked"
			put(t, db, authKey("authorityBindings", s.bindingID(n.Subject)), &b)
		})
	}}
	response, err := s.RegisterSpace(context.Background(), a, dto4spaceus.RegisterSpaceRequest{ExtensionID: "datatug", Title: "Revoke between registration transactions", RequestID: "registration-revoke"})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.NotEmpty(t, response.SpaceID)
	space := dbo4spaceus.NewSpaceEntry(response.SpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.Empty(t, space.Data.Modules)
}

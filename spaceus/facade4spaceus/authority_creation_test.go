// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

type testAdmission struct {
	authorityID string
	gate        string
	verifyFunc  func(context.Context, dal.ReadSession) error
}

func (a testAdmission) AuthorityID() string { return a.authorityID }
func (a testAdmission) InviteGate() string  { return a.gate }
func (a testAdmission) VerifyCurrent(ctx context.Context, reader dal.ReadSession) error {
	if a.verifyFunc != nil {
		return a.verifyFunc(ctx, reader)
	}
	return nil
}

type testTrustedPrincipal struct {
	authorityID string
	gate        string
	marker      string
	verifyFunc  func(context.Context, dal.ReadSession) error
}

func (t testTrustedPrincipal) AuthorityID() string { return t.authorityID }
func (t testTrustedPrincipal) Gate() string        { return t.gate }
func (t testTrustedPrincipal) Marker() string      { return t.marker }
func (t testTrustedPrincipal) VerifyCurrent(ctx context.Context, reader dal.ReadSession) error {
	if t.verifyFunc != nil {
		return t.verifyFunc(ctx, reader)
	}
	return nil
}

type errorReadDB struct {
	dal.DB
}

func (e errorReadDB) Get(ctx context.Context, r dalrecord.Record) error {
	if strings.Contains(strings.ToLower(r.Key().String()), "principals") {
		return errors.New("synthetic db claim read failure")
	}
	return e.DB.Get(ctx, r)
}

func (e errorReadDB) RunReadwriteTransaction(ctx context.Context, worker func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return e.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(txCtx, &errorReadTx{ReadwriteTransaction: tx})
	}, options...)
}

type errorReadTx struct {
	dal.ReadwriteTransaction
}

type errorPrincipalReadDB struct {
	dal.DB
}

func (e errorPrincipalReadDB) Get(ctx context.Context, r dalrecord.Record) error {
	if strings.Contains(strings.ToLower(r.Key().String()), "authorityprincipals") {
		return errors.New("synthetic principal claim read failure")
	}
	return e.DB.Get(ctx, r)
}

func (e *errorReadTx) Get(ctx context.Context, r dalrecord.Record) error {
	if strings.Contains(strings.ToLower(r.Key().String()), "principals") {
		return errors.New("synthetic tx claim read failure")
	}
	return e.ReadwriteTransaction.Get(ctx, r)
}

func insertRecord(t *testing.T, db dal.DB, r dalrecord.Record) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, r)
	}))
}

func seedUserForCreateSpace(t *testing.T, db dal.DB, uid string) {
	t.Helper()
	u := dbo4userus.NewUserEntry(uid)
	u.Data.Type = briefs4contactus.ContactTypePerson
	u.Data.Names = &person.NameFields{FirstName: "Test", LastName: "User"}
	u.Data.Gender = "unknown"
	u.Data.AgeGroup = "unknown"
	u.Data.Status = dbmodels.StatusActive
	u.Data.CountryID = with.UnknownCountryID
	u.Data.Created.Client.HostOrApp = "unit-test"
	u.Data.Created.Client.RemoteAddr = "127.0.0.1"
	insertRecord(t, db, u.Record)
}

func TestCreationAuthorityGate(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()

	t.Run("ordinary user has no gate", func(t *testing.T) {
		gate, err := creationAuthorityGate(ctx, db, "ordinary-uid")
		require.NoError(t, err)
		assert.Empty(t, gate)
	})

	t.Run("enrolled principal requires valid admission", func(t *testing.T) {
		const enrolledUID = "da1_enrolled_user"
		claimKey := contract4authority.PrincipalClaimKey(enrolledUID)
		claim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "da1.1234567890123456789012345678901234567890123456789012"}
		insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

		// Without admission in context -> ErrUnauthorized
		_, err := creationAuthorityGate(ctx, db, enrolledUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)

		// With valid admission in context
		validGate := "da1.1234567890123456789012345678901234567890123456789012"
		admission := testAdmission{
			authorityID: enrolledUID,
			gate:        validGate,
		}
		withAdm := contract4authority.WithAdmission(ctx, admission)
		gate, err := creationAuthorityGate(withAdm, db, enrolledUID)
		require.NoError(t, err)
		assert.Equal(t, validGate, gate)

		// With mismatched authority ID in admission
		badAdmission := testAdmission{
			authorityID: "other-user",
			gate:        validGate,
		}
		withBadAdm := contract4authority.WithAdmission(ctx, badAdmission)
		_, err = creationAuthorityGate(withBadAdm, db, enrolledUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)

		// With mismatched gate in admission against claim gate
		mismatchedGateAdmission := testAdmission{
			authorityID: enrolledUID,
			gate:        "da1.9999999999999999999999999999999999999999999999999999",
		}
		withMismatchedGate := contract4authority.WithAdmission(ctx, mismatchedGateAdmission)
		_, err = creationAuthorityGate(withMismatchedGate, db, enrolledUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("reserved principal requires valid trusted principal and dual claims", func(t *testing.T) {
		const reservedUID = "cm_reserved_sys"
		claimKey := contract4authority.PrincipalClaimKey(reservedUID)
		claim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{
			Version: 1,
			Gate:    "cm.reserved_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     reservedUID,
			Gate:    "cm.reserved_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		// Without trusted principal -> ErrUnauthorized (fenced!)
		_, err := creationAuthorityGate(ctx, db, reservedUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)

		// With valid trusted principal -> succeeds
		tp := testTrustedPrincipal{
			authorityID: reservedUID,
			gate:        "cm.reserved_gate",
			marker:      "committed",
		}
		withTP := contract4authority.WithTrustedPrincipal(ctx, tp)
		gate, err := creationAuthorityGate(withTP, db, reservedUID)
		require.NoError(t, err)
		assert.Equal(t, "cm.reserved_gate", gate)

		// With mismatched gate in trusted principal -> ErrUnauthorized
		badTP := testTrustedPrincipal{
			authorityID: reservedUID,
			gate:        "other.gate",
			marker:      "committed",
		}
		withBadTP := contract4authority.WithTrustedPrincipal(ctx, badTP)
		_, err = creationAuthorityGate(withBadTP, db, reservedUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)

		// Attempting legacy admission for reserved principal fails closed (no fallthrough!)
		legacyAdm := testAdmission{
			authorityID: reservedUID,
			gate:        "da1.1234567890123456789012345678901234567890123456789012",
		}
		withLegacyAdm := contract4authority.WithAdmission(ctx, legacyAdm)
		_, err = creationAuthorityGate(withLegacyAdm, db, reservedUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("reserved-only claim fails closed", func(t *testing.T) {
		const reservedOnlyUID = "res_only_uid"
		resClaimKey := contract4authority.ReservedPrincipalClaimKey(reservedOnlyUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     reservedOnlyUID,
			Gate:    "cm.gate",
			Marker:  "marker",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		// Even with valid TP, missing PrincipalClaimKey fails closed
		tp := testTrustedPrincipal{authorityID: reservedOnlyUID, gate: "cm.gate", marker: "marker"}
		withTP := contract4authority.WithTrustedPrincipal(ctx, tp)
		_, err := creationAuthorityGate(withTP, db, reservedOnlyUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("corrupt claim fails closed", func(t *testing.T) {
		const corruptUID = "corrupt_uid"
		resClaimKey := contract4authority.ReservedPrincipalClaimKey(corruptUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 99, // Corrupt version!
			UID:     corruptUID,
			Gate:    "cm.gate",
			Marker:  "marker",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		pClaimKey := contract4authority.PrincipalClaimKey(corruptUID)
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "cm.gate", Marker: "marker"}
		insertRecord(t, db, dalrecord.NewRecordWithData(pClaimKey, &pClaim))

		tp := testTrustedPrincipal{authorityID: corruptUID, gate: "cm.gate", marker: "marker"}
		withTP := contract4authority.WithTrustedPrincipal(ctx, tp)
		_, err := creationAuthorityGate(withTP, db, corruptUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("nil reader returns ErrUnauthorized", func(t *testing.T) {
		_, err := creationAuthorityGate(ctx, nil, "some-uid")
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("legacy admission with invalid claim version fails closed", func(t *testing.T) {
		const badVerUID = "legacy_bad_version_user"
		claimKey := contract4authority.PrincipalClaimKey(badVerUID)
		claim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 2, Gate: "da1.1234567890123456789012345678901234567890123456789012"}
		insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

		admission := testAdmission{
			authorityID: badVerUID,
			gate:        "da1.1234567890123456789012345678901234567890123456789012",
		}
		withAdm := contract4authority.WithAdmission(ctx, admission)
		_, err := creationAuthorityGate(withAdm, db, badVerUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("legacy admission with invalid gate format fails closed", func(t *testing.T) {
		const badGateUID = "legacy_bad_gate_user"
		claimKey := contract4authority.PrincipalClaimKey(badGateUID)
		claim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "da1.invalid_too_short"}
		insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

		admission := testAdmission{
			authorityID: badGateUID,
			gate:        "da1.invalid_too_short",
		}
		withAdm := contract4authority.WithAdmission(ctx, admission)
		_, err := creationAuthorityGate(withAdm, db, badGateUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("legacy admission verify error fails closed", func(t *testing.T) {
		const verifyErrUID = "legacy_verify_err_user"
		const validGate = "da1.1234567890123456789012345678901234567890123456789012"
		claimKey := contract4authority.PrincipalClaimKey(verifyErrUID)
		claim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: validGate}
		insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

		admission := testAdmission{
			authorityID: verifyErrUID,
			gate:        validGate,
			verifyFunc: func(context.Context, dal.ReadSession) error {
				return errors.New("synthetic verification failure")
			},
		}
		withAdm := contract4authority.WithAdmission(ctx, admission)
		_, err := creationAuthorityGate(withAdm, db, verifyErrUID)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("non-NotFound read error fails closed", func(t *testing.T) {
		errDB := errorReadDB{DB: db}
		_, err := creationAuthorityGate(ctx, errDB, "any_uid")
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("principal claim read error fails closed", func(t *testing.T) {
		pErrDB := errorPrincipalReadDB{DB: db}
		_, err := creationAuthorityGate(ctx, pErrDB, "any_uid")
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("unregistered principal with context admission fails closed", func(t *testing.T) {
		admission := testAdmission{
			authorityID: "unregistered_uid",
			gate:        "da1.1234567890123456789012345678901234567890123456789012",
		}
		withAdm := contract4authority.WithAdmission(ctx, admission)
		_, err := creationAuthorityGate(withAdm, db, "unregistered_uid")
		require.ErrorIs(t, err, facade.ErrUnauthorized)
	})
}

func TestCreateSpace_AuthorityGateDiscrimination(t *testing.T) {
	RegisterContactusSpaceContributor(&fakeContactusSpaceContributor{})
	ctx := context.Background()

	t.Run("ordinary absence creates space with zero gate", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const ordinaryUID = "ordinary_creator_1"
		seedUserForCreateSpace(t, db, ordinaryUID)

		userCtx := facade.NewContextWithUser(facade.WithSneatDB(ctx, db), facade.NewUserContext(ordinaryUID))
		req := dto4spaceus.CreateSpaceRequest{
			Type:  coretypes.SpaceTypeCompany,
			Title: "Ordinary Company Space",
		}
		res, err := CreateSpace(userCtx, req)
		require.NoError(t, err)
		assert.True(t, res.Created)
		assert.Empty(t, res.Space.Data.InviteGate)

		// Assert space exists in storage with empty gate
		storedSpace := dbo4spaceus.NewSpaceEntry(res.Space.ID)
		require.NoError(t, db.Get(ctx, storedSpace.Record))
		assert.Empty(t, storedSpace.Data.InviteGate)
	})

	t.Run("reserved-only claim fails CreateSpace and CreateSpaceTxWorker with zero effects", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const resOnlyUID = "res_only_creator"
		seedUserForCreateSpace(t, db, resOnlyUID)

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(resOnlyUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     resOnlyUID,
			Gate:    "cm.res_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		// Vector 1a: With TrustedPrincipal but missing PrincipalClaimKey -> fails closed
		tp := testTrustedPrincipal{authorityID: resOnlyUID, gate: "cm.res_gate", marker: "committed"}
		userCtx := facade.NewContextWithUser(contract4authority.WithTrustedPrincipal(facade.WithSneatDB(ctx, db), tp), facade.NewUserContext(resOnlyUID))

		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Reserved Space Attempt",
			RequestID: "req-reserved-attempt",
		}
		_, err := CreateSpace(userCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		expectedSpaceID := idempotentSpaceID(resOnlyUID, "req-reserved-attempt")
		spaceEntry := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		u := dbo4userus.NewUserEntry(resOnlyUID)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)

		// Vector 1b: No authority context at all (surviving reservation alone) -> fails closed
		noAuthCtx := facade.NewContextWithUser(facade.WithSneatDB(ctx, db), facade.NewUserContext(resOnlyUID))
		reqNoAuth := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "No-Auth Reserved Attempt",
			RequestID: "req-no-auth-attempt",
		}
		_, err = CreateSpace(noAuthCtx, reqNoAuth)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		expectedSpaceIDNoAuth := idempotentSpaceID(resOnlyUID, "req-no-auth-attempt")
		spaceNoAuth := dbo4spaceus.NewSpaceEntry(expectedSpaceIDNoAuth)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceNoAuth.Record)))

		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)

		// Vector 1c: Direct CreateSpaceTxWorker entrypoint with surviving reservation alone
		reqWorker := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "TxWorker Reserved Attempt",
			RequestID: "req-worker-attempt",
		}
		paramsWorker := &CreateSpaceParams{
			User:    u,
			Changes: new(dalrecord.Changes),
		}
		txErr := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return CreateSpaceTxWorker(noAuthCtx, tx, time.Now(), reqWorker, paramsWorker)
		})
		require.Error(t, txErr)
		assert.ErrorIs(t, txErr, facade.ErrUnauthorized)
		assert.False(t, paramsWorker.Created)

		expectedSpaceIDWorker := idempotentSpaceID(resOnlyUID, "req-worker-attempt")
		spaceWorker := dbo4spaceus.NewSpaceEntry(expectedSpaceIDWorker)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceWorker.Record)))

		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)
	})

	t.Run("marker-empty primary claim with surviving reservation refuses legacy admission", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const legacyUID = "legacy_with_surviving_res"
		seedUserForCreateSpace(t, db, legacyUID)

		const gate = "da1.1234567890123456789012345678901234567890123456789012"
		assert.Len(t, gate, 56)

		pClaimKey := contract4authority.PrincipalClaimKey(legacyUID)
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: gate, Marker: ""}
		insertRecord(t, db, dalrecord.NewRecordWithData(pClaimKey, &pClaim))

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(legacyUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     legacyUID,
			Gate:    gate,
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		adm := testAdmission{
			authorityID: legacyUID,
			gate:        gate,
		}
		admCtx := facade.NewContextWithUser(contract4authority.WithAdmission(facade.WithSneatDB(ctx, db), adm), facade.NewUserContext(legacyUID))

		// Vector 2a: CreateSpace fails closed
		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Surviving Reservation Legacy Attempt",
			RequestID: "req-surviving-res-legacy",
		}
		_, err := CreateSpace(admCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		expectedSpaceID := idempotentSpaceID(legacyUID, "req-surviving-res-legacy")
		spaceEntry := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		u := dbo4userus.NewUserEntry(legacyUID)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)

		// Vector 2b: Direct CreateSpaceTxWorker fails closed
		reqWorker := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Surviving Reservation TxWorker Legacy Attempt",
			RequestID: "req-surviving-res-txworker",
		}
		paramsWorker := &CreateSpaceParams{
			User:    u,
			Changes: new(dalrecord.Changes),
		}
		txErr := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return CreateSpaceTxWorker(admCtx, tx, time.Now(), reqWorker, paramsWorker)
		})
		require.Error(t, txErr)
		assert.ErrorIs(t, txErr, facade.ErrUnauthorized)
		assert.False(t, paramsWorker.Created)

		expectedSpaceIDWorker := idempotentSpaceID(legacyUID, "req-surviving-res-txworker")
		spaceWorker := dbo4spaceus.NewSpaceEntry(expectedSpaceIDWorker)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceWorker.Record)))

		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)
	})

	t.Run("corrupt claim fails CreateSpace with zero effects", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const corruptUID = "corrupt_creator"
		seedUserForCreateSpace(t, db, corruptUID)

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(corruptUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 99, // Corrupt version!
			UID:     corruptUID,
			Gate:    "cm.res_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		pClaimKey := contract4authority.PrincipalClaimKey(corruptUID)
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "cm.res_gate", Marker: "committed"}
		insertRecord(t, db, dalrecord.NewRecordWithData(pClaimKey, &pClaim))

		tp := testTrustedPrincipal{authorityID: corruptUID, gate: "cm.res_gate", marker: "committed"}
		userCtx := facade.NewContextWithUser(contract4authority.WithTrustedPrincipal(facade.WithSneatDB(ctx, db), tp), facade.NewUserContext(corruptUID))

		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Corrupt Space Attempt",
			RequestID: "req-corrupt-attempt",
		}
		_, err := CreateSpace(userCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		// Zero effects
		expectedSpaceID := idempotentSpaceID(corruptUID, "req-corrupt-attempt")
		spaceEntry := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		u := dbo4userus.NewUserEntry(corruptUID)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)
	})

	t.Run("wrong admission kind for reserved principal fails CreateSpace with zero effects", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const reservedUID = "reserved_with_wrong_adm"
		seedUserForCreateSpace(t, db, reservedUID)

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     reservedUID,
			Gate:    "cm.res_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		pClaimKey := contract4authority.PrincipalClaimKey(reservedUID)
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "cm.res_gate", Marker: "committed"}
		insertRecord(t, db, dalrecord.NewRecordWithData(pClaimKey, &pClaim))

		// Presenting legacy admission instead of trusted principal
		legacyAdm := testAdmission{
			authorityID: reservedUID,
			gate:        "da1.1234567890123456789012345678901234567890123456789012",
		}
		userCtx := facade.NewContextWithUser(contract4authority.WithAdmission(facade.WithSneatDB(ctx, db), legacyAdm), facade.NewUserContext(reservedUID))

		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Wrong Admission Space Attempt",
			RequestID: "req-wrong-adm-attempt",
		}
		_, err := CreateSpace(userCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		// Zero effects
		expectedSpaceID := idempotentSpaceID(reservedUID, "req-wrong-adm-attempt")
		spaceEntry := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		u := dbo4userus.NewUserEntry(reservedUID)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)
	})

	t.Run("non-NotFound read error fails CreateSpace with zero effects", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const uid = "read_err_uid"
		seedUserForCreateSpace(t, db, uid)

		errDB := errorReadDB{DB: db}
		userCtx := facade.NewContextWithUser(facade.WithSneatDB(ctx, errDB), facade.NewUserContext(uid))

		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Read Error Space Attempt",
			RequestID: "req-read-err-attempt",
		}
		_, err := CreateSpace(userCtx, req)
		require.Error(t, err)

		// Zero effects
		expectedSpaceID := idempotentSpaceID(uid, "req-read-err-attempt")
		spaceEntry := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		u := dbo4userus.NewUserEntry(uid)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)
	})

	t.Run("trusted principal VerifyCurrent validation in CreateSpace", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		const verifiedUID = "verified_tp_uid"
		seedUserForCreateSpace(t, db, verifiedUID)

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(verifiedUID)
		resClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     verifiedUID,
			Gate:    "cm.verified_gate",
			Marker:  "committed",
		}
		insertRecord(t, db, dalrecord.NewRecordWithData(resClaimKey, &resClaim))

		pClaimKey := contract4authority.PrincipalClaimKey(verifiedUID)
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{Version: 1, Gate: "cm.verified_gate", Marker: "committed"}
		insertRecord(t, db, dalrecord.NewRecordWithData(pClaimKey, &pClaim))

		// 1. Failing VerifyCurrent -> refuses with zero effects
		failingTP := testTrustedPrincipal{
			authorityID: verifiedUID,
			gate:        "cm.verified_gate",
			marker:      "committed",
			verifyFunc: func(context.Context, dal.ReadSession) error {
				return errors.New("live authority verification failed")
			},
		}
		failingCtx := facade.NewContextWithUser(contract4authority.WithTrustedPrincipal(facade.WithSneatDB(ctx, db), failingTP), facade.NewUserContext(verifiedUID))
		req := dto4spaceus.CreateSpaceRequest{
			Type:      coretypes.SpaceTypeCompany,
			Title:     "Verified Space Fail",
			RequestID: "req-verify-fail-attempt",
		}
		_, err := CreateSpace(failingCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)

		expectedSpaceID := idempotentSpaceID(verifiedUID, "req-verify-fail-attempt")
		spaceFail := dbo4spaceus.NewSpaceEntry(expectedSpaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceFail.Record)))

		u := dbo4userus.NewUserEntry(verifiedUID)
		require.NoError(t, db.Get(ctx, u.Record))
		assert.Empty(t, u.Data.SpaceIDs)
		assert.Empty(t, u.Data.Spaces)

		// 2. Passing VerifyCurrent -> succeeds and creates space with gate
		passingTP := testTrustedPrincipal{
			authorityID: verifiedUID,
			gate:        "cm.verified_gate",
			marker:      "committed",
			verifyFunc: func(ctx context.Context, reader dal.ReadSession) error {
				u := dbo4userus.NewUserEntry(verifiedUID)
				return reader.Get(ctx, u.Record)
			},
		}
		passingCtx := facade.NewContextWithUser(contract4authority.WithTrustedPrincipal(facade.WithSneatDB(ctx, db), passingTP), facade.NewUserContext(verifiedUID))
		reqPass := dto4spaceus.CreateSpaceRequest{
			Type:  coretypes.SpaceTypeCompany,
			Title: "Verified Space Pass",
		}
		res, err := CreateSpace(passingCtx, reqPass)
		require.NoError(t, err)
		assert.True(t, res.Created)
		assert.Equal(t, "cm.verified_gate", res.Space.Data.InviteGate)
	})
}

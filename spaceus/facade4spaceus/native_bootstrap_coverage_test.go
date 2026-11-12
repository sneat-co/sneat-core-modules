// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"go.uber.org/mock/gomock"
)

type customValidatableRecordData struct {
	err error
}

func (c *customValidatableRecordData) Validate() error {
	return c.err
}

type customRecordsContributor struct {
	records []dalrecord.Record
	err     error
}

func (c *customRecordsContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.records, nil
}

func TestBootstrapReservedSpace_ValidationAndPreconditions(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const gate = "cm.gate.cov_precond"
	const spaceID = coretypes.SpaceID("covprecondspace")

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Precond Space",
		OwnerUserID:     "ownerprecond",
		ReservedUserID:  "sysprecond",
		SystemContactID: "contactprecond",
		SystemRoles:     []string{"cm-system"},
	}

	t.Run("nil DB returns error", func(t *testing.T) {
		_, err := BootstrapReservedSpace(ctx, nil, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "db is nil")
	})

	t.Run("nil contributor returns error in exported entry points", func(t *testing.T) {
		prev := getContactusBootstrapContributor()
		resetContactusBootstrapContributorForTest()
		t.Cleanup(func() {
			if prev != nil {
				RegisterContactusBootstrapContributor(prev)
			}
		})

		_, err := BootstrapReservedSpace(ctx, db, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contactus bootstrap contributor is required")

		err = db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := BootstrapReservedSpaceTx(txCtx, tx, time.Now().UTC(), req)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contactus bootstrap contributor is required")
	})

	t.Run("nil tx and nil contributor in tx worker", func(t *testing.T) {
		contrib := &fakeBootstrapContributor{id: "cov"}
		_, err := bootstrapReservedSpaceTxWorker(ctx, nil, time.Now().UTC(), req, contrib)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tx is nil")

		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		_, err = bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contactus bootstrap contributor is required")
	})

	t.Run("invalid request fails closed", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		contrib := &fakeBootstrapContributor{id: "cov"}

		badReq := req
		badReq.SpaceID = ""
		_, err := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), badReq, contrib)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
	})

	t.Run("space ID not declared in policy", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		contrib := &fakeBootstrapContributor{id: "cov"}

		badReq := req
		badReq.SpaceID = coretypes.SpaceID("undeclaredspace")
		_, err := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), badReq, contrib)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "not declared in policy")
	})

	t.Run("system role not declared in policy", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		contrib := &fakeBootstrapContributor{id: "cov"}

		badReq := req
		badReq.SystemRoles = []string{"undeclared_role"}
		_, err := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), badReq, contrib)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "system role \"undeclared_role\" not declared in policy")
	})
}

func TestBootstrapReservedSpace_ContributorRecordValidation(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const gate = "cm.gate.cov_contrib"
	const spaceID = coretypes.SpaceID("covcontribspace")

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Contrib Space",
		OwnerUserID:     "ownercontrib",
		ReservedUserID:  "syscontrib",
		SystemContactID: "contactcontrib",
		SystemRoles:     []string{"cm-system"},
	}

	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", req.SystemContactID)

	validCanonicalContact := func() *briefs4contactus.ContactBase {
		return &briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Names:    &person.NameFields{FirstName: "System"},
				Gender:   "unknown",
				AgeGroup: "unknown",
				UserID:   req.ReservedUserID,
				Roles:    []string{"cm-system"},
			},
			Status:               dbmodels.StatusActive,
			MembershipGeneration: "gen_m_12345678901234567890123456",
			BindingGeneration:    "gen_b_12345678901234567890123456",
		}
	}

	t.Run("zero records returned", func(t *testing.T) {
		contrib := &customRecordsContributor{records: []dalrecord.Record{}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "contributor returned zero records")
	})

	t.Run("nil record in records slice", func(t *testing.T) {
		contrib := &customRecordsContributor{records: []dalrecord.Record{nil}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "nil contact record returned by contributor")
	})

	t.Run("record with invalid data Validate() failure", func(t *testing.T) {
		badRec := dalrecord.NewRecordWithData(contactKey, &customValidatableRecordData{err: errors.New("synthetic data validation failure")})
		contrib := &customRecordsContributor{records: []dalrecord.Record{badRec}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid contact record data")
	})

	t.Run("canonical contact user ID mismatch", func(t *testing.T) {
		cb := validCanonicalContact()
		cb.UserID = "otheruser"
		rec := dalrecord.NewRecordWithData(contactKey, cb)
		contrib := &customRecordsContributor{records: []dalrecord.Record{rec}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "canonical contact user ID mismatch")
	})

	t.Run("canonical contact status is not active", func(t *testing.T) {
		cb := validCanonicalContact()
		cb.Status = dbmodels.StatusArchived
		rec := dalrecord.NewRecordWithData(contactKey, cb)
		contrib := &customRecordsContributor{records: []dalrecord.Record{rec}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "canonical contact status is not active")
	})

	t.Run("canonical contact missing generation proof", func(t *testing.T) {
		cb := validCanonicalContact()
		cb.MembershipGeneration = ""
		rec := dalrecord.NewRecordWithData(contactKey, cb)
		contrib := &customRecordsContributor{records: []dalrecord.Record{rec}}
		err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing required membership or binding generation proof")
	})
}

func TestBootstrapReservedSpace_ReplayFailures(t *testing.T) {
	const gate = "cm.gate.cov_replay"
	const spaceID = coretypes.SpaceID("covreplayspace")
	const ownerUID = "ownerreplay"
	const reservedUID = "sysreplay"
	const contactID = "contactreplay"
	const marker = "committed"

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    marker,
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          marker,
		Title:           "Replay Space",
		OwnerUserID:     ownerUID,
		ReservedUserID:  reservedUID,
		SystemContactID: contactID,
		SystemRoles:     []string{"cm-system"},
	}

	seedValidFirstBootstrap := func(t *testing.T) dal.DB {
		t.Helper()
		db := sneatcoretesting.NewMemoryDB()
		contrib := &fakeBootstrapContributor{id: "replay-seed"}
		err := db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.NoError(t, err)
		return db
	}

	t.Run("reserved user missing on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		// Delete the user record
		userKey := dalrecord.NewKeyWithID(dbo4userus.UsersCollection, reservedUID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, userKey)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "reserved user missing on replay")
	})

	t.Run("reserved user unmarked on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		user := dbo4userus.NewUserEntry(reservedUID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			user.Data.BootstrapMarker = "" // Unmark!
			return tx.Set(ctx, user.Record)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "reserved user record is unmarked on replay")
	})

	t.Run("reserved principal claim missing on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		claimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, claimKey)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "reserved principal claim missing on replay")
	})

	t.Run("principal claim missing on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		pClaimKey := contract4authority.PrincipalClaimKey(reservedUID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, pClaimKey)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "principal claim missing on replay")
	})

	t.Run("principal claim mismatched on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		pClaimKey := contract4authority.PrincipalClaimKey(reservedUID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			pClaim := struct {
				Version int    `firestore:"version" json:"version"`
				Gate    string `firestore:"gate" json:"gate"`
				Marker  string `firestore:"marker" json:"marker"`
			}{Version: 1, Gate: "mismatched.gate", Marker: marker}
			return tx.Set(ctx, dalrecord.NewRecordWithData(pClaimKey, &pClaim))
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "principal claim mismatched on replay")
	})

	t.Run("system contact missing on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", contactID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, contactKey)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "system contact missing on replay")
	})

	t.Run("system contact user ID or status mismatch on replay", func(t *testing.T) {
		db := seedValidFirstBootstrap(t)
		contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", contactID)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			var contact briefs4contactus.ContactBase
			rec := dalrecord.NewRecordWithData(contactKey, &contact)
			if err := tx.Get(ctx, rec); err != nil {
				return err
			}
			contact.Status = dbmodels.StatusArchived
			return tx.Set(ctx, rec)
		}))

		contrib := &fakeBootstrapContributor{id: "replay"}
		err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, txErr := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
			return txErr
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)
		assert.Contains(t, err.Error(), "system contact user ID or status mismatch on replay")
	})
}

func TestBootstrapReservedSpace_DBReadErrors(t *testing.T) {
	ctx := context.Background()
	const gate = "cm.gate.cov_dberr"
	const spaceID = coretypes.SpaceID("covdberrspace")

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "DB Err Space",
		OwnerUserID:     "ownerdberr",
		ReservedUserID:  "sysdberr",
		SystemContactID: "contactdberr",
		SystemRoles:     []string{"cm-system"},
	}

	contrib := &fakeBootstrapContributor{id: "dberr"}

	t.Run("failed to read space error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if r.Key().Collection() == dbo4spaceus.SpacesCollection {
				return errors.New("synthetic db error on space")
			}
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()

		_, err := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read space")
	})

	t.Run("failed to read user error", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if r.Key().Collection() == dbo4spaceus.SpacesCollection {
				return dalrecord.ErrRecordNotFound
			}
			if r.Key().Collection() == dbo4userus.UsersCollection {
				return errors.New("synthetic db error on user")
			}
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()

		_, err := bootstrapReservedSpaceTxWorker(ctx, tx, time.Now().UTC(), req, contrib)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read user")
	})
}

func TestVerifySystemPrincipalInTransaction_Branches(t *testing.T) {
	ctx := context.Background()
	const gate = "cm.gate.cov_verify"
	const spaceID = coretypes.SpaceID("covverifyspace")
	const contactID = "cov_contact_verify"
	const reservedUID = "cov_sys_uid"
	const marker = "committed"

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    marker,
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	validParams := func() contract4spaceus.VerifySystemPrincipalParams {
		return contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               reservedUID,
			Gate:                         gate,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: "gen_m_12345678901234567890123456",
			ExpectedBindingGeneration:    "gen_b_12345678901234567890123456",
		}
	}

	t.Run("nil read session", func(t *testing.T) {
		err := VerifySystemPrincipalInTransaction(ctx, nil, validParams())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read session is nil")
	})

	t.Run("missing required parameters", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		readSession := mock_dal.NewMockReadSession(ctrl)
		emptyParams := contract4spaceus.VerifySystemPrincipalParams{}
		err := VerifySystemPrincipalInTransaction(ctx, readSession, emptyParams)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing required principal parameters")
	})

	t.Run("policy missing or undeclared role/space", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		readSession := mock_dal.NewMockReadSession(ctrl)

		p := validParams()
		p.Gate = "nonexistent_gate"
		err := VerifySystemPrincipalInTransaction(ctx, readSession, p)
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)

		p = validParams()
		p.RequiredRole = "nonexistent_role"
		err = VerifySystemPrincipalInTransaction(ctx, readSession, p)
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)
	})

	t.Run("read space error or gate/marker mismatch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		readSession := mock_dal.NewMockReadSession(ctrl)
		readSession.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db error reading space")).Times(1)

		err := VerifySystemPrincipalInTransaction(ctx, readSession, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)

		// Space exists but gate mismatch
		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			InviteGate:      "other_gate",
			BootstrapMarker: marker,
			SpaceBrief:      dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Status: dbmodels.StatusActive},
		})
		rs2 := mock_dal.NewMockReadSession(ctrl)
		rs2.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			return dalrecord.ErrRecordNotFound
		}).Times(1)
		err = VerifySystemPrincipalInTransaction(ctx, rs2, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)
	})

	t.Run("read reserved claim error or mismatch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		readSession := mock_dal.NewMockReadSession(ctrl)

		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			InviteGate:      gate,
			BootstrapMarker: marker,
			SpaceBrief:      dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Status: dbmodels.StatusActive},
		})

		// Space read succeeds, claim read fails with DB error
		readSession.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			return errors.New("db error reading claim")
		}).Times(2)

		err := VerifySystemPrincipalInTransaction(ctx, readSession, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)

		// Claim read succeeds but claim has Version != 1
		rs2 := mock_dal.NewMockReadSession(ctrl)
		badClaim := contract4authority.ReservedPrincipalClaim{
			Version: 99, // Bad version
			UID:     reservedUID,
			SpaceID: string(spaceID),
			Gate:    gate,
			Marker:  marker,
		}
		rs2.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			if c, ok := r.Data().(*contract4authority.ReservedPrincipalClaim); ok {
				*c = badClaim
				return nil
			}
			return dalrecord.ErrRecordNotFound
		}).Times(2)

		err = VerifySystemPrincipalInTransaction(ctx, rs2, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)
	})

	t.Run("read contact NotFound vs unexpected error vs user ID mismatch", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			InviteGate:      gate,
			BootstrapMarker: marker,
			SpaceBrief:      dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Status: dbmodels.StatusActive},
		})
		validClaim := contract4authority.ReservedPrincipalClaim{
			Version:   1,
			UID:       reservedUID,
			SpaceID:   string(spaceID),
			Gate:      gate,
			Marker:    marker,
			ContactID: contactID,
			Roles:     []string{"cm-system"},
		}

		// 1. Contact NotFound -> ErrSystemRoleLossUnexplained
		rsNotFound := mock_dal.NewMockReadSession(ctrl)
		rsNotFound.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			if c, ok := r.Data().(*contract4authority.ReservedPrincipalClaim); ok {
				*c = validClaim
				return nil
			}
			return dalrecord.ErrRecordNotFound
		}).Times(3)

		err := VerifySystemPrincipalInTransaction(ctx, rsNotFound, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)

		// 2. Contact unexpected DB error -> returns that error directly
		unexpectedErr := errors.New("synthetic low-level contact read network error")
		rsErr := mock_dal.NewMockReadSession(ctrl)
		rsErr.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			if c, ok := r.Data().(*contract4authority.ReservedPrincipalClaim); ok {
				*c = validClaim
				return nil
			}
			return unexpectedErr
		}).Times(3)

		err = VerifySystemPrincipalInTransaction(ctx, rsErr, validParams())
		require.ErrorIs(t, err, unexpectedErr)

		// 3. Contact has status not active or user ID mismatch -> ErrSystemRoleLossUnexplained
		rsMismatch := mock_dal.NewMockReadSession(ctrl)
		badContact := briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				UserID: "other-user",
				Roles:  []string{"cm-system"},
			},
			Status: dbmodels.StatusActive,
		}
		rsMismatch.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, r dalrecord.Record) error {
			if s, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
				*s = *space.Data
				return nil
			}
			if c, ok := r.Data().(*contract4authority.ReservedPrincipalClaim); ok {
				*c = validClaim
				return nil
			}
			if cb, ok := r.Data().(*briefs4contactus.ContactBase); ok {
				*cb = badContact
				return nil
			}
			return dalrecord.ErrRecordNotFound
		}).Times(3)

		err = VerifySystemPrincipalInTransaction(ctx, rsMismatch, validParams())
		require.ErrorIs(t, err, contract4spaceus.ErrSystemRoleLossUnexplained)
	})
}

func TestBootstrapReservedSpace_InvalidSpaceData(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const gate = "GateWithUppercaseInvalid"
	const spaceID = coretypes.SpaceID("covbadspacedata")

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Bad Space Gate",
		OwnerUserID:     "ownerbadgate",
		ReservedUserID:  "sysbadgate",
		SystemContactID: "contactbadgate",
		SystemRoles:     []string{"cm-system"},
	}

	contrib := &fakeBootstrapContributor{id: "bad-gate"}
	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
		return txErr
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid space data")
}

func TestBootstrapReservedSpace_InvalidUserData(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const validGate = "da1.unique_gate_invalid_user_data_test_1234567890"
	const spaceID = coretypes.SpaceID("covbaduserdata")

	const unknownRole = "custom_unknown_system_role"
	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              validGate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{unknownRole},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            validGate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Bad User Data ",
		OwnerUserID:     "ownerbaduser",
		ReservedUserID:  "sysbaduser",
		SystemContactID: "contactbaduser",
		SystemRoles:     []string{unknownRole},
	}

	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", req.SystemContactID)
	rec := dalrecord.NewRecordWithData(contactKey, &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "System"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   req.ReservedUserID,
			Roles:    []string{unknownRole},
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "gen_m_12345678901234567890123456",
		BindingGeneration:    "gen_b_12345678901234567890123456",
	})
	contrib := &customRecordsContributor{records: []dalrecord.Record{rec}}

	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, txErr := bootstrapReservedSpaceTxWorker(txCtx, tx, time.Now().UTC(), req, contrib)
		return txErr
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid user data")
}

func TestBootstrapReservedSpace_EpochFactoryError(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const gate = "da1.unique_gate_for_epoch_factory_error_test_12345678"
	const spaceID = coretypes.SpaceID("covepocherrspace")

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Valid Title",
		OwnerUserID:     "ownervaliduser",
		ReservedUserID:  "sysvaliduser",
		SystemContactID: "contactvaliduser",
		SystemRoles:     []string{"cm-system"},
	}

	contrib := &fakeBootstrapContributor{id: "epoch-err"}
	sentinelErr := errors.New("sentinel entropy failure")
	failingEpochFactory := func() (string, error) {
		return "", sentinelErr
	}

	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, txErr := bootstrapReservedSpaceTxWorkerWithEpochFactory(txCtx, tx, time.Now().UTC(), req, contrib, failingEpochFactory)
		return txErr
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, sentinelErr)
	assert.Contains(t, err.Error(), "failed to mint space epoch")

	// Prove no persistent writes occurred
	spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))
	userEntry := dbo4userus.NewUserEntry(req.ReservedUserID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, userEntry.Record)))
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", req.SystemContactID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(contactKey, nil))))
	claimKey := contract4authority.ReservedPrincipalClaimKey(req.ReservedUserID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(claimKey, nil))))
}

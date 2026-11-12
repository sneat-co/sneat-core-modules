// Copyright 2026 Sneat.app
package facade4spaceus

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

// Neutral owning-record interface DOUBLE; real ContactDbo production proof is
// in Contactus and is deliberately not imported into Core.
type bootstrapShapeContact struct {
	briefs4contactus.ContactBase
	with.CreatedFields
	nilBase bool `json:"-"`
}

func (v *bootstrapShapeContact) GetContactBase() *briefs4contactus.ContactBase {
	if v.nilBase {
		return nil
	}
	return &v.ContactBase
}
func (v *bootstrapShapeContact) Validate() error {
	if e := v.ContactBase.Validate(); e != nil {
		return e
	}
	return v.CreatedFields.Validate()
}

type bootstrapShapeRecord struct {
	record.Record
	value any
}

func (r bootstrapShapeRecord) Data() any { return r.value }

type bootstrapNoValidateContact struct{ base *briefs4contactus.ContactBase }

func (v bootstrapNoValidateContact) GetContactBase() *briefs4contactus.ContactBase { return v.base }

type bootstrapShapeContributor struct{ kind string }

func (s bootstrapShapeContributor) BuildBootstrapContactRecords(spaceID coretypes.SpaceID, ownerUID, systemUID, id string, roles []string, now time.Time) ([]record.Record, error) {
	data := &bootstrapShapeContact{}
	data.ContactBase = briefs4contactus.ContactBase{ContactBrief: briefs4contactus.ContactBrief{Type: "person", Title: "System", Gender: dbmodels.GenderUnknown, AgeGroup: dbmodels.AgeGroupUnknown, UserID: systemUID, Roles: slices.Clone(roles)}, Status: dbmodels.StatusActive, MembershipGeneration: strings.Repeat("a", 32), BindingGeneration: strings.Repeat("b", 32)}
	data.CreatedAt = now
	data.CreatedBy = ownerUID
	key := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", id)
	var value any = data
	switch s.kind {
	case "legacy":
		value = &data.ContactBase
	case "nil-record":
		return []record.Record{nil}, nil
	case "nil-data":
		value = nil
	case "typednil-data":
		value = (*bootstrapShapeContact)(nil)
	case "typednil-base":
		value = (*briefs4contactus.ContactBase)(nil)
	case "nil-getter":
		data.nilBase = true
	case "invalid-full-record":
		data.CreatedAt = time.Time{}
	case "invalid-base":
		data.Type = "invalid"
	case "wrong-role":
		data.Roles = []string{"foreign"}
	case "missing-generation":
		data.BindingGeneration = ""
	case "wrong-uid":
		data.UserID = "foreign"
	case "wrong-key":
		key = dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "foreign")
	case "getter-without-validation":
		value = bootstrapNoValidateContact{base: &data.ContactBase}
	case "no-shape":
		value = map[string]string{"userID": systemUID}
	}
	valid := record.NewRecordWithData(key, data)
	return []record.Record{bootstrapShapeRecord{Record: valid, value: value}}, nil
}
func TestBootstrapReservedSpaceOwningRecordShape(t *testing.T) {
	request := c.BootstrapReservedSpaceRequest{SpaceID: "bootstrap_shape_company", Gate: "shape.bootstrap", SpaceType: coretypes.SpaceTypeCompany, Marker: "shape", Title: "Shape company", OwnerUserID: "shape_owner", ReservedUserID: "shape_system", SystemContactID: "system", SystemRoles: []string{"shape-system"}}
	require.NoError(t, c.RegisterSpaceRolePolicy(c.SpaceRolePolicy{Gate: request.Gate, ReservedSpaceIDs: []coretypes.SpaceID{request.SpaceID}, RequiredSpaceType: coretypes.SpaceTypeCompany, RequiredMarker: request.Marker, ReservedRoles: request.SystemRoles}))
	for _, kind := range []string{"owning", "legacy", "nil-record", "nil-data", "typednil-data", "typednil-base", "nil-getter", "invalid-full-record", "invalid-base", "wrong-role", "missing-generation", "wrong-uid", "wrong-key", "getter-without-validation", "no-shape"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			db := setupTestDB(t)
			now := time.Now().UTC().Truncate(time.Microsecond)
			var result c.BootstrapReservedSpaceResult
			var err error
			require.NotPanics(t, func() {
				err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					var e error
					result, e = bootstrapReservedSpaceTxWorker(ctx, tx, now, request, bootstrapShapeContributor{kind})
					return e
				})
			})
			if kind != "owning" && kind != "legacy" {
				require.Error(t, err)
				require.True(t, record.IsNotFound(db.Get(ctx, dbo4spaceus.NewSpaceEntry(request.SpaceID).Record)))
				require.True(t, record.IsNotFound(db.Get(ctx, dbo4userus.NewUserEntry(request.ReservedUserID).Record)))
				return
			}
			require.NoError(t, err)
			require.True(t, result.Created)
			key := dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, "contactus", "contacts", request.SystemContactID)
			saved := new(bootstrapShapeContact)
			require.NoError(t, db.Get(ctx, record.NewRecordWithData(key, saved)))
			require.Equal(t, request.ReservedUserID, saved.UserID)
			require.Equal(t, request.SystemRoles, saved.Roles)
			if kind == "owning" {
				require.NoError(t, saved.Validate())
				require.Equal(t, now, saved.CreatedAt)
				require.Equal(t, request.OwnerUserID, saved.CreatedBy)
			}
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				replay, e := bootstrapReservedSpaceTxWorker(ctx, tx, now.Add(time.Hour), request, bootstrapShapeContributor{kind})
				require.NoError(t, e)
				require.True(t, replay.Replayed)
				require.False(t, replay.Created)
				return VerifySystemPrincipalInTransaction(ctx, tx, c.VerifySystemPrincipalParams{SpaceID: request.SpaceID, ContactID: request.SystemContactID, ExpectedUserID: request.ReservedUserID, Gate: request.Gate, RequiredRole: request.SystemRoles[0], ExpectedMembershipGeneration: saved.MembershipGeneration, ExpectedBindingGeneration: saved.BindingGeneration})
			}))
		})
	}
}

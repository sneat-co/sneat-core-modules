package facade4spaceus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/gosimple/slug"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/random"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// CreateSpaceParams is a result of CreateSpace
type CreateSpaceParams struct {
	Created     bool
	UserUpdates []update.Update
	User        dbo4userus.UserEntry
	Space       dbo4spaceus.SpaceEntry
	*dalrecord.Changes
}

var generateMemberContactID = person.GenerateIDFromNameOrRandom

// newSpaceLifecycleEpoch is a seam for tests. Every native Space creation and
// recreation must mint a fresh epoch; no request or caller-supplied record can
// provide one.
var newSpaceLifecycleEpoch = dbo4spaceus.NewSpaceLifecycleEpoch

// CreateSpace creates SpaceIDs record
func CreateSpace(
	ctx facade.ContextWithUser,
	request dto4spaceus.CreateSpaceRequest,
) (CreateSpaceParams, error) {
	return createSpaceWithCreatorRoles(ctx, request, nil)
}

// Extra roles come only from the server's extension profile, never a request.
func createSpaceWithCreatorRoles(
	ctx facade.ContextWithUser,
	request dto4spaceus.CreateSpaceRequest,
	creatorRoles []string,
) (
	createSpaceParams CreateSpaceParams,
	err error,
) {
	if err = request.Validate(); err != nil {
		return
	}
	for _, role := range creatorRoles {
		if !isStandardSpaceRole(role) {
			return createSpaceParams, fmt.Errorf("invalid registration creator role %q", role)
		}
	}
	err = dal4userus.RunUserWorker(ctx, true,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) (err error) {
			createSpaceParams = CreateSpaceParams{
				User:    params.User,
				Changes: new(dalrecord.Changes),
			}
			now := time.Now()
			if err = createSpaceTxWithCreatorRoles(ctx, tx, now, request, &createSpaceParams, creatorRoles); err != nil {
				return
			}
			if err = dal.ApplyChanges(ctx, tx, createSpaceParams.Changes); err != nil {
				err = fmt.Errorf("failed to apply changes returned by CreateSpaceTxWorker(): %w", err)
			}
			params.UserUpdates = append(params.UserUpdates, createSpaceParams.UserUpdates...)
			return
		})
	return
}

func CreateSpaceTxWorker(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	createdAt time.Time,
	request dto4spaceus.CreateSpaceRequest,
	params *CreateSpaceParams,
) error {
	return createSpaceTxWithCreatorRoles(ctx, tx, createdAt, request, params, nil)
}

func createSpaceTxWithCreatorRoles(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	createdAt time.Time,
	request dto4spaceus.CreateSpaceRequest,
	params *CreateSpaceParams,
	creatorRoles []string,
) (
	err error,
) {
	gate, err := creationAuthorityGate(ctx, tx, params.User.ID)
	if err != nil {
		return err
	}
	if request.Title == "" && (request.Type == coretypes.SpaceTypeFamily || request.Type == coretypes.SpaceTypePersonal) {
		params.Space.ID, _ = params.User.Data.GetFirstSpaceBriefBySpaceType(request.Type)
		if params.Space.ID != "" {
			params.Space = dbo4spaceus.NewSpaceEntry(params.Space.ID)
			err = tx.Get(ctx, params.Space.Record)
			if err == nil && params.Space.Data.InviteGate != gate {
				return facade.ErrUnauthorized
			}
			return
		}
	}

	var spaceID coretypes.SpaceID
	if request.RequestID != "" {
		spaceID = idempotentSpaceID(params.User.ID, request.RequestID)
		existingSpace := dbo4spaceus.NewSpaceEntry(spaceID)
		if err = tx.Get(ctx, existingSpace.Record); err == nil {
			if existingSpace.Data.InviteGate != gate {
				return facade.ErrUnauthorized
			}
			if err = validateIdempotentSpaceReplay(request, params.User, existingSpace); err != nil {
				return err
			}
			params.Space = existingSpace
			return nil
		} else if !dalrecord.IsNotFound(err) {
			return fmt.Errorf("failed to resolve create-space request %q: %w", request.RequestID, err)
		}
	}

	var userSpaceContactID string

	if userSpaceContactID, err = generateMemberContactID(params.User.Data.Names, nil); err != nil {
		err = fmt.Errorf("failed to generate  member ContactID: %w", err)
		return
	}

	lifecycleEpoch, err := newSpaceLifecycleEpoch()
	if err != nil {
		return fmt.Errorf("failed to mint space lifecycle epoch: %w", err)
	}

	//if request.Type == "family" && request.Title == "" {
	//	request.Title = "Family"
	//}
	params.Space.Data = &dbo4spaceus.SpaceDbo{
		LifecycleEpoch: lifecycleEpoch,
		InviteGate:     gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:      request.Type,
			GroupKind: request.GroupKind,
			Title:     request.Title,
			Status:    dbmodels.StatusActive,
		},
		WithUserIDs: dbmodels.WithUserIDs{
			UserIDs: []string{params.User.ID},
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{
				CreatedAt: createdAt,
			},
			CreatedByField: with.CreatedByField{
				CreatedBy: params.User.ID,
			},
		},
		//WithUpdated: dbmodels.WithUpdated{}, // This is updated by IncreaseVersion()
		//WithMembers: models4memberus.WithMembers{}, // Moved to contactus module
		//NumberOf: map[string]int{
		//	"members": 1,
		//},
	}
	params.Space.Data.IncreaseVersion(createdAt, params.User.ID)
	params.Space.Data.CountryID = params.User.Data.CountryID

	if request.Type == "work" {
		zero := 0
		hundred := 100
		params.Space.Data.Metrics = []*dbo4spaceus.SpaceMetric{
			{ID: "cc", Title: "Code coverage", Type: "int", Mode: "SpaceIDs", Min: &zero, Max: &hundred},
			{ID: "bb", Title: "Build is broken", Type: "bool", Mode: "SpaceIDs", Bool: &dbo4spaceus.BoolMetric{
				True:  &dbo4spaceus.BoolMetricVal{Label: "Yes", Color: "danger"},
				False: &dbo4spaceus.BoolMetricVal{Label: "No", Color: "success"},
			}},
			{ID: "wfh", Title: "Working From Home", Type: "bool", Mode: "personal", Bool: &dbo4spaceus.BoolMetric{
				True:  &dbo4spaceus.BoolMetricVal{Label: "Yes", Color: "tertiary"},
				False: &dbo4spaceus.BoolMetricVal{Label: "No", Color: "secondary"},
			}},
		}
	}

	if err = params.Space.Data.Validate(); err != nil {
		err = fmt.Errorf("spaceDbo reacord is not valid: %w", err)
		return
	}

	if spaceID == "" {
		title := request.Title
		if request.Type == "family" {
			title = ""
		}
		spaceID, err = getUniqueSpaceID(ctx, tx, title)
		if err != nil {
			err = fmt.Errorf("failed to get an unique spaceID for a new spaceDbo: %w", err)
			return
		}
	}

	params.Space = dbo4spaceus.NewSpaceEntryWithDbo(spaceID, params.Space.Data)

	spaceContactBrief := params.User.Data.ContactBrief // This should copy data from user's contact brief as it's not a pointer
	spaceContactBrief.Joined = true

	spaceContactBrief.UserID = params.User.ID

	roles := []string{
		const4contactus.SpaceMemberRoleMember,
		const4contactus.SpaceMemberRoleCreator,
		const4contactus.SpaceMemberRoleOwner,
		const4contactus.SpaceMemberRoleContributor,
	}
	if request.Type == coretypes.SpaceTypeFamily {
		roles = append(roles, const4contactus.SpaceMemberRoleAdult)
	}
	for _, role := range creatorRoles {
		if !slices.Contains(roles, role) {
			roles = append(roles, role)
		}
	}
	spaceContactBrief.Roles = roles

	if spaceContactBrief.Gender == "" {
		spaceContactBrief.Gender = "unknown"
		params.User.Data.Gender = "unknown"
	}
	if params.User.Data.Defaults != nil && len(params.User.Data.Defaults.ShortNames) > 0 {
		spaceContactBrief.ShortTitle = params.User.Data.Defaults.ShortNames[0].Name
	}
	params.UserUpdates = append(params.UserUpdates, updateUserWithSpaceBrief(params.User, spaceID, userSpaceContactID, params.Space.Data.SpaceBrief, roles)...)

	if err = params.User.Data.Validate(); err != nil {
		err = dbo4userus.InvalidRecordError("user record is not valid after adding new space info", params.User.ID, err)
		return
	}
	params.User.Record.MarkAsChanged()

	if contactusSpaceContributor == nil {
		return errors.New("contactus space contributor is not registered")
	}
	contactusRecords, err := contactusSpaceContributor.BuildSpaceCreationRecords(spaceID, userSpaceContactID, spaceContactBrief, createdAt, params.User.ID)
	if err != nil {
		return fmt.Errorf("failed to build contactus records for new space: %w", err)
	}
	for _, rec := range contactusRecords {
		params.QueueForInsert(rec)
	}

	params.QueueForInsert(params.Space.Record)
	params.Created = true

	return
}

func idempotentSpaceID(userID, requestID string) coretypes.SpaceID {
	sum := sha256.Sum256([]byte(userID + "\x00" + requestID))
	return coretypes.SpaceID("sp" + hex.EncodeToString(sum[:10]))
}

func validateIdempotentSpaceReplay(
	request dto4spaceus.CreateSpaceRequest,
	user dbo4userus.UserEntry,
	space dbo4spaceus.SpaceEntry,
) error {
	if err := space.Data.Validate(); err != nil {
		return fmt.Errorf("space resolved by requestID is invalid: %w", err)
	}
	// A Space that was changed after it was created may have been renamed, so
	// its title no longer shows what the request asked for.
	unchanged := space.Data.Version <= 1
	if space.Data.CreatedBy != user.ID ||
		space.Data.Type != request.Type ||
		space.Data.GroupKind != request.GroupKind ||
		unchanged && space.Data.Title != request.Title {
		return NewCreateSpaceRequestIDReusedError(request.RequestID)
	}
	if !space.Data.HasUserID(user.ID) {
		return fmt.Errorf(
			"create-space request %q resolved to space %s but the creator is absent from space userIDs",
			request.RequestID,
			space.ID,
		)
	}
	userSpaceBrief := user.Data.GetUserSpaceInfoByID(space.ID)
	if userSpaceBrief == nil || userSpaceBrief.UserContactID == "" {
		return fmt.Errorf(
			"create-space request %q resolved to space %s but the creator's membership is incomplete",
			request.RequestID,
			space.ID,
		)
	}
	return nil
}

func updateUserWithSpaceBrief(user dbo4userus.UserEntry, spaceID coretypes.SpaceID, userSpaceContactID string, spaceBrief dbo4spaceus.SpaceBrief, spaceUserRoles []string) (updates []update.Update) {
	userSpaceBrief := dbo4userus.UserSpaceBrief{
		SpaceBrief:    spaceBrief,
		UserContactID: userSpaceContactID,
		Roles:         spaceUserRoles,
	}
	updates = append(updates, user.Data.SetSpaceBrief(spaceID, &userSpaceBrief)...)
	//updates = append(updates, dbo4linkage.UpdateRelatedIDs(spaceID, &user.Data.WithRelated, &user.Data.WithRelatedIDs)...)
	return
}

func getUniqueSpaceID(ctx context.Context, getter dal.ReadSession, title string) (spaceID coretypes.SpaceID, err error) {
	if title == "" || const4contactus.IsKnownSpaceMemberRole(title, []string{}) {
		spaceID = randomSpaceID()
	} else {
		spaceID = validSpaceIDPrefix(strings.ReplaceAll(slug.Make(title), "-", ""))
		if spaceID == "" {
			spaceID = randomSpaceID()
		}
	}
	baseSpaceID := spaceID
	collisionSuffix := ""
	const maxAttemptsCount = 9
	for i := 0; i < maxAttemptsCount; i++ {
		// Every candidate is valid by construction: randomSpaceID is always valid,
		// validSpaceIDPrefix returns only validated prefixes, and
		// spaceIDWithRandomSuffix returns only validated candidates. Short
		// historical IDs remain unchanged; long slugs are shortened to the
		// longest valid prefix.
		spaceKey := dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, spaceID)
		// Firestore unmarshals a found document into the data and refuses a nil target.
		spaceRecord := dalrecord.NewRecordWithData(spaceKey, new(dbo4spaceus.SpaceDbo))
		if err = getter.Get(ctx, spaceRecord); dalrecord.IsNotFound(err) {
			return spaceID, nil
		} else if err != nil {
			return spaceID, err
		}
		if i == 0 && title != "" {
			collisionSuffix = "_"
		}
		collisionSuffix += strings.ToLower(random.ID(1))
		spaceID = spaceIDWithRandomSuffix(string(baseSpaceID), collisionSuffix)
	}
	return "", errors.New("too many attempts to get an unique space ContactID")
}

func validSpaceIDPrefix(candidate string) coretypes.SpaceID {
	candidate = strings.ToLower(candidate)
	for candidate != "" {
		spaceID := coretypes.SpaceID(candidate)
		if coretypes.ValidateSpaceID(spaceID) == nil {
			return spaceID
		}
		candidate = candidate[:len(candidate)-1]
	}
	return ""
}

func spaceIDWithRandomSuffix(prefix, suffix string) coretypes.SpaceID {
	for {
		candidate := coretypes.SpaceID(prefix + suffix)
		if coretypes.ValidateSpaceID(candidate) == nil {
			return candidate
		}
		if prefix == "" {
			return randomSpaceID()
		}
		prefix = prefix[:len(prefix)-1]
	}
}

// randomSpaceID cannot fail: random.ID(5) draws only from [a-zA-Z0-9], so the
// lowercased result is exactly 5 alphanumeric characters, which always
// satisfies coretypes.ValidateSpaceID (non-empty, at most 30 characters,
// letters, digits or underscore; there are no reserved words).
func randomSpaceID() coretypes.SpaceID {
	return coretypes.SpaceID(strings.ToLower(random.ID(5)))
}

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
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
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
	"github.com/strongo/validation"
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
var newSpaceLineageID = dbo4spaceus.NewSpaceLineageID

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
	return createSpaceTxWithCreatorRolesAndLineageFactory(ctx, tx, createdAt, request, params, creatorRoles, newSpaceLineageID)
}

func createSpaceTxWithCreatorRolesAndLineageFactory(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	createdAt time.Time,
	request dto4spaceus.CreateSpaceRequest,
	params *CreateSpaceParams,
	creatorRoles []string,
	lineageFactory func() (string, error),
) (err error) {
	intendedParent, err := contract4spaceus.ResolveIntendedParentSpaceID(ctx, "")
	if err != nil {
		return err
	}
	gate, err := creationAuthorityGateForChild(ctx, tx, params.User.ID, intendedParent)
	if err != nil {
		return err
	}
	for _, role := range creatorRoles {
		if contract4spaceus.IsReservedRoleForGate(gate, role) || contract4spaceus.IsRoleOnlyInviteRoleForGate(gate, role) {
			return fmt.Errorf("%w: unauthorized reserved creator role %q", facade.ErrForbidden, role)
		}
	}

	gateOwner, hasGateOwner := contract4spaceus.GateOwnerFromContext(ctx)
	if hasGateOwner {
		if gateOwner.OperationID() == "" {
			return contract4spaceus.ErrMismatchedOperation
		}
		if request.RequestID == "" {
			return fmt.Errorf("%w: requestId is required for gate owner creation", facade.ErrBadRequest)
		}
	}

	var inheritedModules []string
	if intendedParent != "" {
		parentEntry := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(intendedParent))
		if pErr := tx.Get(ctx, parentEntry.Record); pErr != nil {
			return fmt.Errorf("failed to load intended parent space %s: %w", intendedParent, pErr)
		}
		if !parentEntry.Record.Exists() {
			return dal.NewErrNotFoundByKey(parentEntry.Record.Key(), errors.New("intended parent space not found"))
		}
		if parentEntry.Data.ParentSpaceID != "" {
			return validation.NewErrBadRequestFieldValue("intendedParent",
				"cannot create a child space under a space that is itself a child")
		}
		if !parentEntry.Data.HasUserID(params.User.ID) {
			return fmt.Errorf("%w: creator does not belong to intended parent space", facade.ErrUnauthorized)
		}
		parentGate := parentEntry.Data.InviteGate
		if parentGate == "" && gate != "" {
			parentGate = gate
		}
		if parentGate != "" {
			if gErr := checkChildCreationPolicy(ctx, tx, GatedWriteParams{
				SpaceID:      coretypes.SpaceID(intendedParent),
				Gate:         parentGate,
				Action:       WriteActionCreateChildSpace,
				ActorUserID:  params.User.ID,
				TargetUserID: params.User.ID,
				Payload:      request,
			}, gate); gErr != nil {
				return gErr
			}
		}
		// Stage the verified relationship before contributors prepare the child.
		inheritedModules = slices.Clone(parentEntry.Data.Modules)
	}

	if request.Title == "" && (request.Type == coretypes.SpaceTypeFamily || request.Type == coretypes.SpaceTypePersonal) {
		firstSpaceID, _ := params.User.Data.GetFirstSpaceBriefBySpaceType(request.Type)
		if firstSpaceID != "" {
			if !hasGateOwner {
				params.Space.ID = firstSpaceID
				params.Space = dbo4spaceus.NewSpaceEntry(params.Space.ID)
				err = tx.Get(ctx, params.Space.Record)
				if err == nil && params.Space.Data.InviteGate != gate {
					return facade.ErrUnauthorized
				}
				return
			}
			// When GateOwner is supplied, owner path must NOT take legacy shortcut:
			// route through complete receipt and contact verification
			existingSpace := dbo4spaceus.NewSpaceEntry(firstSpaceID)
			if err = tx.Get(ctx, existingSpace.Record); err != nil {
				return err
			}
			if existingSpace.Data.InviteGate != gate {
				return contract4spaceus.ErrMismatchedGate
			}
			module := gateOwner.Module()
			op := gateOwner.OperationID()
			_, err = ValidateSystemChildReceiptReplay(ctx, tx, existingSpace, gate, module, params.User.ID, op, request.RequestID)
			if err != nil {
				return err
			}
			params.Space = existingSpace
			return nil
		}
	}

	var spaceID coretypes.SpaceID
	if request.RequestID != "" {
		spaceID = idempotentSpaceID(params.User.ID, request.RequestID)
		if contract4spaceus.IsReservedSpaceID(spaceID) {
			return fmt.Errorf("%w: space ID is reserved", facade.ErrForbidden)
		}
		existingSpace := dbo4spaceus.NewSpaceEntry(spaceID)
		if err = tx.Get(ctx, existingSpace.Record); err == nil {
			if existingSpace.Data.InviteGate != gate {
				return contract4spaceus.ErrMismatchedGate
			}
			if hasGateOwner {
				module := gateOwner.Module()
				op := gateOwner.OperationID()
				_, err = ValidateSystemChildReceiptReplay(ctx, tx, existingSpace, gate, module, params.User.ID, op, request.RequestID)
				if err != nil {
					return err
				}
				if existingSpace.Data.Type != request.Type ||
					existingSpace.Data.GroupKind != request.GroupKind ||
					existingSpace.Data.Title != request.Title {
					return fmt.Errorf(
						"%w: requestID %q was already used for a different space creation request",
						facade.ErrBadRequest,
						request.RequestID,
					)
				}
				if !gateOwner.IsSystemCreator() {
					if err = validateIdempotentSpaceReplay(request, params.User, existingSpace); err != nil {
						return err
					}
				}
				params.Space = existingSpace
				return nil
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
	lineageID, err := lineageFactory()
	if err != nil {
		return fmt.Errorf("failed to mint space lineage ID: %w", err)
	}

	//if request.Type == "family" && request.Title == "" {
	//	request.Title = "Family"
	//}
	var createdByContinuity string
	if params.User.Data != nil {
		createdByContinuity = params.User.Data.AccountContinuityID
	}
	params.Space.Data = &dbo4spaceus.SpaceDbo{
		LifecycleEpoch:               lifecycleEpoch,
		LineageID:                    lineageID,
		CreatedByAccountContinuityID: createdByContinuity,
		InviteGate:                   gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			ParentSpaceID: intendedParent,
			Modules:       inheritedModules,
			Type:          request.Type,
			GroupKind:     request.GroupKind,
			Title:         request.Title,
			Status:        dbmodels.StatusActive,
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
	if contract4spaceus.IsReservedSpaceID(spaceID) {
		return fmt.Errorf("%w: space ID is reserved", facade.ErrForbidden)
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
	if hasGateOwner {
		module := gateOwner.Module()
		op := gateOwner.OperationID()
		receipt := &SystemChildReceipt{
			Version:          1,
			SpaceID:          string(spaceID),
			Module:           module,
			Gate:             gate,
			CreatorUserID:    params.User.ID,
			CreatorContactID: userSpaceContactID,
			OperationID:      op,
			RequestID:        request.RequestID,
			ParentSpaceID:    intendedParent,
			CreatedAt:        createdAt,
		}
		if err = receipt.Validate(); err != nil {
			return fmt.Errorf("invalid system child receipt: %w", err)
		}
		receiptRec := dalrecord.NewRecordWithData(SystemChildReceiptKey(spaceID), receipt)
		params.QueueForInsert(receiptRec)
	}

	isSystem := hasGateOwner && gateOwner.IsSystemCreator()
	if !isSystem {
		params.UserUpdates = append(params.UserUpdates, updateUserWithSpaceBrief(params.User, spaceID, userSpaceContactID, params.Space.Data.SpaceBrief, roles)...)

		if err = params.User.Data.Validate(); err != nil {
			err = fmt.Errorf("user record is not valid after adding new space info: %v", err)
			return
		}
		params.User.Record.MarkAsChanged()
	}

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
	if space.Data.CreatedBy != user.ID ||
		space.Data.Type != request.Type ||
		space.Data.GroupKind != request.GroupKind ||
		space.Data.Title != request.Title {
		return fmt.Errorf(
			"%w: requestID %q was already used for a different space creation request",
			facade.ErrBadRequest,
			request.RequestID,
		)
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
	return getUniqueSpaceIDWithSuffixGenerator(ctx, getter, title, spaceIDWithRandomSuffix)
}

func getUniqueSpaceIDWithSuffixGenerator(
	ctx context.Context,
	getter dal.ReadSession,
	title string,
	suffixGen func(prefix, suffix string) (coretypes.SpaceID, error),
) (spaceID coretypes.SpaceID, err error) {
	if title == "" || const4contactus.IsKnownSpaceMemberRole(title, []string{}) {
		spaceID, err = randomSpaceID()
		if err != nil {
			return "", err
		}
	} else {
		spaceID = validSpaceIDPrefix(strings.ReplaceAll(slug.Make(title), "-", ""))
		if spaceID == "" {
			spaceID, err = randomSpaceID()
			if err != nil {
				return "", err
			}
		}
	}
	baseSpaceID := spaceID
	collisionSuffix := ""
	const maxAttemptsCount = 9
	for i := 0; i < maxAttemptsCount; i++ {
		// Validate every candidate before it can reach a key constructor or DAL
		// lookup. Short historical IDs remain unchanged; long slugs are shortened
		// to the longest valid prefix.
		if err := coretypes.ValidateSpaceID(spaceID); err != nil {
			return "", fmt.Errorf("generated invalid space ID candidate: %w", err)
		}
		if contract4spaceus.IsReservedSpaceID(spaceID) {
			if i == 0 && title != "" {
				collisionSuffix = "_"
			}
			collisionSuffix += strings.ToLower(random.ID(1))
			spaceID, err = suffixGen(string(baseSpaceID), collisionSuffix)
			if err != nil {
				return "", err
			}
			continue
		}
		spaceKey := dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, spaceID)
		spaceRecord := dalrecord.NewRecordWithData(spaceKey, nil)
		if err = getter.Get(ctx, spaceRecord); dalrecord.IsNotFound(err) {
			return spaceID, nil
		} else if err != nil {
			return spaceID, err
		}
		if i == 0 && title != "" {
			collisionSuffix = "_"
		}
		collisionSuffix += strings.ToLower(random.ID(1))
		spaceID, err = suffixGen(string(baseSpaceID), collisionSuffix)
		if err != nil {
			return "", err
		}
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

func spaceIDWithRandomSuffix(prefix, suffix string) (coretypes.SpaceID, error) {
	for {
		candidate := coretypes.SpaceID(prefix + suffix)
		if coretypes.ValidateSpaceID(candidate) == nil {
			return candidate, nil
		}
		if prefix == "" {
			return randomSpaceID()
		}
		prefix = prefix[:len(prefix)-1]
	}
}

func randomSpaceID() (coretypes.SpaceID, error) {
	spaceID := coretypes.SpaceID(strings.ToLower(random.ID(5)))
	if err := coretypes.ValidateSpaceID(spaceID); err != nil {
		return "", fmt.Errorf("generated invalid random space ID: %w", err)
	}
	return spaceID, nil
}

package facade4linkage

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// SpaceLinkAuthorizationRequest is the complete context an owner module must
// bind to when authorizing a Space link. A proof may represent either direct
// authority over both Spaces or an external, one-use claim; the policy and
// storage for both stay with the injected owner module.
type SpaceLinkAuthorizationRequest struct {
	ActorID       string
	SourceSpaceID coretypes.SpaceID
	TargetSpaceID coretypes.SpaceID
	Action        dto4linkage.SpaceLinkAction
	Roles         dto4linkage.SpaceLinkRolePair
	Proof         dto4linkage.SpaceLinkProof
	Now           time.Time
}

// SpaceLinkAuthorizer is the sole authorization boundary for Space links.
//
// It is called after Linkage has read both endpoint records but before it has
// mutated either one. This ordering lets a claim owner read and consume a
// one-use proof using tx without violating Firestore's read-before-write rule.
// The implementation must make its direct-dual-Space or external-claim policy
// decision atomically in tx; Linkage does not inspect or trust the proof.
type SpaceLinkAuthorizer interface {
	AuthorizeSpaceLink(ctx context.Context, tx dal.ReadwriteTransaction, request SpaceLinkAuthorizationRequest) error
}

// SpaceLinkFacade owns the generic persistence mechanics for directed
// Space-to-Space Linkage edges. Construct it in the module that owns the
// authorization policy; Linkage deliberately has no global policy registration.
type SpaceLinkFacade struct {
	authorizer SpaceLinkAuthorizer
	now        func() time.Time
}

func NewSpaceLinkFacade(authorizer SpaceLinkAuthorizer) SpaceLinkFacade {
	if authorizer == nil {
		panic("SpaceLinkAuthorizer is nil")
	}
	return SpaceLinkFacade{
		authorizer: authorizer,
		now:        time.Now,
	}
}

// Apply opens one transaction for the authorization decision and both endpoint
// Linkage records. Owners already inside a larger transaction should use
// ApplyTx so their claim consumption and other work remain atomic.
func (v SpaceLinkFacade) Apply(ctx facade.ContextWithUser, command dto4linkage.SpaceLinkCommand) error {
	if err := command.Validate(); err != nil {
		return err
	}
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return fmt.Errorf("%w: Space link mutations require an actor", facade.ErrUnauthorized)
	}
	userCtx := ctx.User()
	return facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return v.ApplyTx(facade.NewContextWithUser(txCtx, userCtx), tx, command)
	})
}

// ApplyTx changes both endpoint Linkage records in the supplied transaction.
// It never reads, updates, or deletes the Space records themselves.
func (v SpaceLinkFacade) ApplyTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	command dto4linkage.SpaceLinkCommand,
) error {
	if err := command.Validate(); err != nil {
		return err
	}
	if v.authorizer == nil {
		return fmt.Errorf("SpaceLinkFacade has no SpaceLinkAuthorizer")
	}
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return fmt.Errorf("%w: Space link mutations require an actor", facade.ErrUnauthorized)
	}
	if tx == nil {
		return fmt.Errorf("space link transaction is nil")
	}

	source, err := loadSpaceLinkageRecord(ctx, tx, command.SourceSpaceID)
	if err != nil {
		return fmt.Errorf("failed to load source Space Linkage record: %w", err)
	}
	target, err := loadSpaceLinkageRecord(ctx, tx, command.TargetSpaceID)
	if err != nil {
		return fmt.Errorf("failed to load target Space Linkage record: %w", err)
	}
	if err = source.validateRolePair(command.Roles.Source, command.Roles.Target, command.TargetSpaceID); err != nil {
		return fmt.Errorf("invalid source Space Linkage role pair: %w", err)
	}
	if err = target.validateRolePair(command.Roles.Target, command.Roles.Source, command.SourceSpaceID); err != nil {
		return fmt.Errorf("invalid target Space Linkage role pair: %w", err)
	}

	now := v.now().UTC()
	if err = v.authorizer.AuthorizeSpaceLink(ctx, tx, SpaceLinkAuthorizationRequest{
		ActorID:       ctx.User().GetUserID(),
		SourceSpaceID: command.SourceSpaceID,
		TargetSpaceID: command.TargetSpaceID,
		Action:        command.Action,
		Roles:         command.Roles,
		Proof:         command.Proof,
		Now:           now,
	}); err != nil {
		return fmt.Errorf("space link authorization denied: %w", err)
	}

	if err = source.apply(ctx, tx, now, ctx.User().GetUserID(), command.Action,
		command.Roles.Source, command.Roles.Target, command.TargetSpaceID); err != nil {
		return fmt.Errorf("failed to update source Space Linkage record: %w", err)
	}
	if err = target.apply(ctx, tx, now, ctx.User().GetUserID(), command.Action,
		command.Roles.Target, command.Roles.Source, command.SourceSpaceID); err != nil {
		return fmt.Errorf("failed to update target Space Linkage record: %w", err)
	}
	return nil
}

// NewLinkedSpaceItemRef returns the graph reference used for a Space endpoint.
// The explicit suffix makes the target Space scope unambiguous in relatedIDs.
func NewLinkedSpaceItemRef(spaceID coretypes.SpaceID) dbo4linkage.ItemRef {
	return dbo4linkage.NewFullItemRef(
		const4spaceus.ExtensionID,
		dbo4spaceus.SpacesCollection,
		spaceID,
		string(spaceID),
	)
}

type spaceLinkageRecord struct {
	spaceID coretypes.SpaceID
	record  dalrecord.Record
	data    *dbo4linkage.WithRelatedAndIDs
	exists  bool
}

// validateRolePair permits only one exact directed role pair on an edge.
// WithRelatedAndIDs stores independent role sets rather than pair instances,
// so even disjoint pairs lose their identity: a later cross pair can appear to
// exist and removal can corrupt both original pairs. Exact replays and removals
// remain safe because each endpoint role set has exactly one matching role.
func (v spaceLinkageRecord) validateRolePair(
	thisRole, relatedRole dbo4linkage.RelationshipRoleID,
	relatedSpaceID coretypes.SpaceID,
) error {
	edge := dbo4linkage.GetRelatedItemByRef(v.data.Related, NewLinkedSpaceItemRef(relatedSpaceID), false)
	if edge == nil {
		return nil
	}
	if len(edge.RolesToItem) == 1 && len(edge.RolesOfItem) == 1 &&
		edge.RolesToItem[thisRole] != nil && edge.RolesOfItem[relatedRole] != nil {
		return nil
	}
	return fmt.Errorf(
		"role pair %q/%q is a different directed role pair; only one role pair per Space edge is representable",
		thisRole, relatedRole)
}

func loadSpaceLinkageRecord(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
) (spaceLinkageRecord, error) {
	key := dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID)
	data := new(dbo4linkage.WithRelatedAndIDs)
	record := dalrecord.NewRecordWithData(key, data)
	if err := tx.Get(ctx, record); err != nil {
		if dalrecord.IsNotFound(err) {
			return spaceLinkageRecord{spaceID: spaceID, record: record, data: data}, nil
		}
		return spaceLinkageRecord{}, err
	}
	if err := data.Validate(); err != nil {
		return spaceLinkageRecord{}, fmt.Errorf("invalid persisted Linkage record: %w", err)
	}
	return spaceLinkageRecord{spaceID: spaceID, record: record, data: data, exists: true}, nil
}

func (v spaceLinkageRecord) apply(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	actorID string,
	action dto4linkage.SpaceLinkAction,
	thisRole, relatedRole dbo4linkage.RelationshipRoleID,
	relatedSpaceID coretypes.SpaceID,
) error {
	// Removing an absent edge must not materialize an otherwise-invalid empty
	// Linkage record merely because relatedIDs would normalize to ["-"].
	if !v.exists && action == dto4linkage.SpaceLinkActionRemove {
		return nil
	}
	command := dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewLinkedSpaceItemRef(relatedSpaceID),
	}
	roles := dbo4linkage.RolesCommand{
		RolesOfItem: []dbo4linkage.RelationshipRoleID{relatedRole},
		RolesToItem: []dbo4linkage.RelationshipRoleID{thisRole},
	}
	switch action {
	case dto4linkage.SpaceLinkActionAdd:
		command.Add = &roles
	case dto4linkage.SpaceLinkActionRemove:
		command.Remove = &roles
	default:
		return validation.NewErrBadRequestFieldValue("action", string(action))
	}

	updates, err := v.data.ApplyDirectedRelationshipAndID(now, actorID, v.spaceID, command)
	if err != nil {
		return err
	}
	if !v.exists {
		// A remove of a nonexistent edge must stay a no-op: never create an
		// empty Linkage document just to represent its absence.
		if len(updates) == 0 {
			return nil
		}
		if err = v.data.Validate(); err != nil {
			return fmt.Errorf("invalid new Linkage record: %w", err)
		}
		return tx.Insert(ctx, v.record)
	}
	if len(updates) == 0 {
		return nil
	}
	if err = v.data.Validate(); err != nil {
		return fmt.Errorf("invalid updated Linkage record: %w", err)
	}
	return tx.Update(ctx, v.record.Key(), updates)
}

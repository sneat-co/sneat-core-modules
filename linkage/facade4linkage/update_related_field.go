package facade4linkage

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

func UpdateRelatedFields(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	objectRef dbo4linkage.ItemRef,
	request dto4linkage.UpdateRelatedFieldRequest,
	item *dbo4linkage.WithRelatedAndIDsAndUserID,
	addUpdatesToParams func(updates []update.Update),
) (
	recordsUpdates []record.Updates, err error,
) {
	if ctx == nil || tx == nil || item == nil || item.WithRelatedAndIDs == nil || addUpdatesToParams == nil {
		return nil, fmt.Errorf("relationship mutation context, transaction, graph and callback are required")
	}
	if err = request.Validate(); err != nil {
		return nil, err
	}
	objectRef, err = normalizeRelationshipRef(spaceID, objectRef)
	if err != nil {
		return nil, fmt.Errorf("invalid source relationship reference: %w", err)
	}
	commands := cloneRelationshipCommands(request.Related)
	refs := []dbo4linkage.ItemRef{objectRef}
	for i := range commands {
		commands[i].ItemRef, err = normalizeRelationshipRef(spaceID, commands[i].ItemRef)
		if err != nil {
			return nil, err
		}
		if commands[i].ItemRef == objectRef {
			return nil, validation.NewErrBadRequestFieldValue(fmt.Sprintf("related[%d].itemRef", i), "same as source")
		}
		refs = append(refs, commands[i].ItemRef)
	}
	policies, err := requireRelationshipPolicies(ctx, refs)
	if err != nil {
		return nil, err
	}
	if len(policies) > 0 {
		if userID == "" || authenticatedRelationshipActor(ctx) != userID {
			return nil, fmt.Errorf("%w: relationship actor is not authenticated", facade.ErrUnauthorized)
		}
		for _, ref := range refs {
			if ref.SubPath != "" {
				return nil, fmt.Errorf("%w: protected batch cannot include embedded relationships", facade.ErrUnauthorized)
			}
		}
	}
	// Each target is read once before applying any command. Repeated targets share
	// one proposed graph so two additions cannot each authorize against count N.
	if err = requireNoNestedSubPaths(item.Related); err != nil {
		return nil, err
	}
	source := item.Clone()
	batch := contract4linkage.RelationshipMutationBatch{
		// Validation time is a fresh server observation on EACH owning transaction
		// attempt. The legacy `now` argument remains relationship audit time only;
		// it cannot elect paid/access eligibility or survive as stale authority.
		ActorUserID: userID, ObservedAt: time.Now().UTC(),
		Source: relationshipEntityRef(spaceID, objectRef), Commands: commands,
		Entities: []contract4linkage.RelationshipEntityMutation{{Ref: relationshipEntityRef(spaceID, objectRef), Before: source, Proposed: source}},
	}
	// Before and Proposed never share maps, including with the caller's source.
	batch.Entities[0].Proposed = source.Clone()
	targets := make(map[dbo4linkage.ItemRef]int)
	var targetRecords []record.Record
	for _, command := range commands {
		ref := command.ItemRef
		if ref.SubPath != "" {
			continue // existing owner resolver plans these below without writing
		}
		if _, exists := targets[ref]; exists {
			continue
		}
		key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, ref)
		dbo := dbo4linkage.NewWithRelatedAndIDsAndUserID()
		r := record.NewRecordWithData(key, dbo)
		if err = tx.Get(ctx, r); err != nil {
			return nil, err
		}
		if err = dbo.Validate(); err != nil {
			return nil, err
		}
		spaceless, _ := classifyRelatedItemRef(spaceID, ref)
		if spaceless {
			if err = authorizeSpacelessRelatedWrite(userID, dbo.ACL); err != nil {
				return nil, err
			}
		}
		before := dbo.Clone()
		proposed := before.Clone()
		targets[ref] = len(batch.Entities)
		batch.Entities = append(batch.Entities, contract4linkage.RelationshipEntityMutation{Ref: relationshipEntityRef(spaceID, ref), Before: before, Proposed: proposed})
		targetRecords = append(targetRecords, r)
	}
	for _, command := range commands {
		if command.ItemRef.SubPath != "" {
			if _, err = batch.Entities[0].Proposed.AddRelationshipAndID(now, userID, spaceID, command); err != nil {
				return nil, err
			}
			updates, planErr := UpdateRelatedItemTx(ctx, tx, now, userID, spaceID, objectRef, command)
			if planErr != nil {
				return nil, planErr
			}
			recordsUpdates = append(recordsUpdates, updates...)
			continue
		}
		// One validation covers the forward command and its reverse.
		target := &batch.Entities[targets[command.ItemRef]].Proposed
		if _, _, err = batch.Entities[0].Proposed.AddReciprocalRelationshipAndID(now, userID, spaceID, objectRef, target, command); err != nil {
			return nil, err
		}
	}
	if err = authorizeRelationshipBatch(ctx, tx, policies, batch); err != nil {
		return nil, err
	}
	// Policy copies cannot affect this plan. No callback is published until ALL
	// reads, reciprocal planning and whole-batch policies have succeeded.
	for i, r := range targetRecords {
		mutation := batch.Entities[i+1]
		if updates := relationshipGraphUpdates(mutation.Before, mutation.Proposed); len(updates) != 0 {
			recordsUpdates = append(recordsUpdates, record.Updates{Record: r, Updates: updates})
		}
	}
	*item.WithRelatedAndIDs = batch.Entities[0].Proposed
	addUpdatesToParams(relationshipGraphUpdates(batch.Entities[0].Before, batch.Entities[0].Proposed))
	return recordsUpdates, nil
}

// requireNoNestedSubPaths refuses a graph whose embedded items carry further
// SubPaths, which RelatedItem.Validate forbids. It also keeps a graph that
// reaches itself out of the mutation.
func requireNoNestedSubPaths(related dbo4linkage.RelatedModules) error {
	for _, collections := range related {
		for _, items := range collections {
			for itemID, item := range items {
				if item == nil {
					continue
				}
				for path, child := range item.SubPaths {
					if child != nil && len(child.SubPaths) != 0 {
						return fmt.Errorf("invalid nested relationship at %q of related item %q", path, itemID)
					}
				}
			}
		}
	}
	return nil
}

// cloneRelationshipCommands deep-copies commands. A nil slice stays nil and an
// empty one stays empty, as the JSON round trip it replaces did.
func cloneRelationshipCommands(commands []dbo4linkage.RelationshipItemRolesCommand) []dbo4linkage.RelationshipItemRolesCommand {
	if commands == nil {
		return nil
	}
	cloned := make([]dbo4linkage.RelationshipItemRolesCommand, len(commands))
	for i, command := range commands {
		cloned[i] = command.Clone()
	}
	return cloned
}

func relationshipGraphUpdates(before, proposed dbo4linkage.WithRelatedAndIDs) []update.Update {
	var updates []update.Update
	if !reflect.DeepEqual(before.Related, proposed.Related) {
		updates = append(updates, update.ByFieldName("related", proposed.Related))
	}
	if !reflect.DeepEqual(before.RelatedIDs, proposed.RelatedIDs) {
		updates = append(updates, update.ByFieldName("relatedIDs", proposed.RelatedIDs))
	}
	return updates
}

func normalizeRelationshipRef(spaceID coretypes.SpaceID, ref dbo4linkage.ItemRef) (dbo4linkage.ItemRef, error) {
	if err := ref.Validate(); err != nil {
		return ref, err
	}
	if _, err := classifyRelatedItemRef(spaceID, ref); err != nil {
		return ref, err
	}
	// Explicit spaceless targets retain their namespace marker for key/ACL
	// resolution. Only an explicit same-Space suffix may become a bare ID.
	if !strings.HasSuffix(ref.ItemID, dbo4linkage.SpaceItemIDSeparator) {
		ref.ItemID = ref.DocID()
	}
	return ref, nil
}

func relationshipEntityRef(spaceID coretypes.SpaceID, ref dbo4linkage.ItemRef) contract4linkage.RelationshipEntityRef {
	if strings.HasSuffix(ref.ItemID, dbo4linkage.SpaceItemIDSeparator) {
		spaceID = ""
	}
	ref.ItemID = ref.DocID()
	return contract4linkage.RelationshipEntityRef{SpaceID: spaceID, ItemRef: ref}
}

func authenticatedRelationshipActor(ctx context.Context) (actor string) {
	// Core's getter panics for a context with no user binding. Protected mutation
	// treats that absence as refusal, never as caller-supplied identity authority.
	defer func() {
		if recover() != nil {
			actor = ""
		}
	}()
	user := facade.GetUserContext(ctx)
	return user.GetUserID()
}

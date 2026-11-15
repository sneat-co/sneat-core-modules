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

// Unexported seams for UpdateRelatedFields. The JSON clone of these plain
// graphs and the re-application of an already validated command cannot fail
// with real data; tests replace them to prove each failure aborts the batch
// before any callback or write.
var (
	cloneRelationshipCommands = cloneRelationshipValue[[]dbo4linkage.RelationshipItemRolesCommand]
	cloneRelationshipGraph    = cloneRelationshipValue[dbo4linkage.WithRelatedAndIDs]
	applyRelationshipCommand  = (*dbo4linkage.WithRelatedAndIDs).AddRelationshipAndID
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
	commands, err := cloneRelationshipCommands(request.Related)
	if err != nil {
		return nil, err
	}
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
	source, err := cloneRelationshipGraph(*item.WithRelatedAndIDs)
	if err != nil {
		return nil, err
	}
	batch := contract4linkage.RelationshipMutationBatch{
		// Validation time is a fresh server observation on EACH owning transaction
		// attempt. The legacy `now` argument remains relationship audit time only;
		// it cannot elect paid/access eligibility or survive as stale authority.
		ActorUserID: userID, ObservedAt: time.Now().UTC(),
		Source: relationshipEntityRef(spaceID, objectRef), Commands: commands,
		Entities: []contract4linkage.RelationshipEntityMutation{{Ref: relationshipEntityRef(spaceID, objectRef), Before: source, Proposed: source}},
	}
	// Before and Proposed never share maps, including with the caller's source.
	batch.Entities[0].Proposed, err = cloneRelationshipGraph(source)
	if err != nil {
		return nil, err
	}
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
		before, cloneErr := cloneRelationshipGraph(*dbo.WithRelatedAndIDs)
		if cloneErr != nil {
			return nil, cloneErr
		}
		proposed, cloneErr := cloneRelationshipGraph(before)
		if cloneErr != nil {
			return nil, cloneErr
		}
		targets[ref] = len(batch.Entities)
		batch.Entities = append(batch.Entities, contract4linkage.RelationshipEntityMutation{Ref: relationshipEntityRef(spaceID, ref), Before: before, Proposed: proposed})
		targetRecords = append(targetRecords, r)
	}
	for _, command := range commands {
		if _, err = applyRelationshipCommand(&batch.Entities[0].Proposed, now, userID, spaceID, command); err != nil {
			return nil, err
		}
		if command.ItemRef.SubPath != "" {
			updates, planErr := UpdateRelatedItemTx(ctx, tx, now, userID, spaceID, objectRef, command)
			if planErr != nil {
				return nil, planErr
			}
			recordsUpdates = append(recordsUpdates, updates...)
			continue
		}
		index := targets[command.ItemRef]
		if _, err = applyRelationshipCommand(&batch.Entities[index].Proposed, now, userID, spaceID, reverseRelationshipCommand(objectRef, command)); err != nil {
			return nil, err
		}
	}
	// Every record this batch writes must still pass its own relationship rules
	// after the change; otherwise a stored graph fails every later Validate()
	// (sneat-co/backstage#709). Checked before policies and before any write.
	for _, entity := range batch.Entities {
		if err = validateProposedRelationshipGraph(entity.Before, entity.Proposed); err != nil {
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

// errInvalidProposedRelationships names only the field: the underlying record
// error would echo caller-supplied extension, collection, item and role IDs.
var errInvalidProposedRelationships = validation.NewErrBadRequestFieldValue("related", "the change would make the record fail its relationship validation")

// validateProposedRelationshipGraph refuses a change whose resulting graph
// fails the record's own relationship validation.
//
// A graph that was already invalid before the change (written before
// sneat-co/backstage#709 was fixed) is not refused for its old defects: that
// would deny every later change to the record. For such a graph only what the
// change touches or creates is checked: each related item that differs from
// its stored version must be valid, unless it was already invalid before. The
// relatedIDs index is regenerated from the graph on every change.
func validateProposedRelationshipGraph(before, proposed dbo4linkage.WithRelatedAndIDs) error {
	if proposed.Validate() == nil {
		return nil
	}
	if before.Validate() == nil {
		return errInvalidProposedRelationships
	}
	for extID, collections := range proposed.Related {
		for collection, items := range collections {
			for itemID, item := range items {
				prior := before.Related[extID][collection][itemID]
				if reflect.DeepEqual(prior, item) {
					continue // untouched legacy data is left for a repair
				}
				if singleRelatedItemGraph(extID, collection, itemID, item).Validate() != nil &&
					(prior == nil || singleRelatedItemGraph(extID, collection, itemID, prior).Validate() == nil) {
					return errInvalidProposedRelationships
				}
			}
		}
	}
	return nil
}

func singleRelatedItemGraph(extID, collection, itemID string, item *dbo4linkage.RelatedItem) *dbo4linkage.WithRelated {
	return &dbo4linkage.WithRelated{Related: dbo4linkage.RelatedModules{extID: {collection: {itemID: item}}}}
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

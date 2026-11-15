package facade4linkage

import (
	"context"
	"errors"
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
		// The target's relationship graph is judged after the change, exactly
		// like the source's, so a target corrupted before #709 stays repairable.
		// Its owner and ACL are checked now; neither error echoes stored data.
		if err = validateRelationshipTargetAuthority(dbo); err != nil {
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
		if err = validateProposedRelationshipGraph(entity.Ref.SpaceID, entity.Before, entity.Proposed); err != nil {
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

// errInvalidRelationshipTarget reports a stored target whose owner or ACL is
// invalid. That is a data fault, not the caller's, and the detailed error
// would echo stored third-party identifiers.
var errInvalidRelationshipTarget = errors.New("a related record has an invalid owner or access list")

func validateRelationshipTargetAuthority(dbo *dbo4linkage.WithRelatedAndIDsAndUserID) error {
	if dbo.WithUserID.Validate() != nil {
		return errInvalidRelationshipTarget
	}
	if dbo.ACL != nil && dbo.ACL.Validate() != nil {
		return errInvalidRelationshipTarget
	}
	return nil
}

// validateProposedRelationshipGraph refuses a change whose resulting graph
// fails the record's own relationship validation.
//
// A graph that was already invalid before the change (written before
// sneat-co/backstage#709 was fixed) is not refused for its old defects: that
// would deny every later change to the record, including its repair. For such
// a graph only what the change touches or creates must be valid: for each
// related item that differs from its stored version, the roles and sub-paths
// that are new or changed, together with the relatedIDs entries they produce.
// A change can therefore leave a legacy record valid or less invalid, never
// more invalid.
func validateProposedRelationshipGraph(spaceID coretypes.SpaceID, before, proposed dbo4linkage.WithRelatedAndIDs) error {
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
				if changedRelationshipGraph(spaceID, extID, collection, itemID, changedRelatedItemPart(item, prior)).Validate() != nil {
					return errInvalidProposedRelationships
				}
			}
		}
	}
	return nil
}

// changedRelationshipGraph is a one-item graph with its relatedIDs rebuilt, so
// validating it also checks the index entries the item produces.
func changedRelationshipGraph(spaceID coretypes.SpaceID, extID, collection, itemID string, item *dbo4linkage.RelatedItem) *dbo4linkage.WithRelatedAndIDs {
	graph := &dbo4linkage.WithRelatedAndIDs{WithRelated: dbo4linkage.WithRelated{Related: dbo4linkage.RelatedModules{extID: {collection: {itemID: item}}}}}
	dbo4linkage.UpdateRelatedIDs(spaceID, &graph.WithRelated, &graph.WithRelatedIDs)
	return graph
}

// changedRelatedItemPart keeps what differs from prior: new or changed roles
// and sub-paths. Unchanged legacy roles and sub-paths are left out.
func changedRelatedItemPart(item, prior *dbo4linkage.RelatedItem) *dbo4linkage.RelatedItem {
	if item == nil || prior == nil {
		return item
	}
	part := &dbo4linkage.RelatedItem{
		Associated:  item.Associated,
		Note:        item.Note,
		RolesOfItem: changedRelationshipRoles(item.RolesOfItem, prior.RolesOfItem),
		RolesToItem: changedRelationshipRoles(item.RolesToItem, prior.RolesToItem),
	}
	for path, child := range item.SubPaths {
		priorChild := prior.SubPaths[path]
		if reflect.DeepEqual(priorChild, child) {
			continue
		}
		if part.SubPaths == nil {
			part.SubPaths = make(map[string]*dbo4linkage.RelatedItem)
		}
		part.SubPaths[path] = changedRelatedItemPart(child, priorChild)
	}
	return part
}

func changedRelationshipRoles(roles, prior dbo4linkage.RelationshipRoles) (changed dbo4linkage.RelationshipRoles) {
	for roleID, role := range roles {
		if priorRole, stored := prior[roleID]; stored && reflect.DeepEqual(priorRole, role) {
			continue
		}
		if changed == nil {
			changed = make(dbo4linkage.RelationshipRoles)
		}
		changed[roleID] = role
	}
	return changed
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

package facade4linkage

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

var ErrProjectSpaceConflict = errors.New("project Space linkage conflict")

// ProjectSpaceFacade is an explicitly composed trusted capability. It does not
// bind or weaken any generic caller-supplied foreign-Space reference guard.
type ProjectSpaceFacade struct {
	adapter contract4linkage.ProjectSpaceEndpointAdapter
	policy  contract4linkage.RelationshipMutationPolicy
}

func NewProjectSpaceFacade(adapter contract4linkage.ProjectSpaceEndpointAdapter, policy contract4linkage.RelationshipMutationPolicy) (ProjectSpaceFacade, error) {
	if adapter == nil || (reflect.ValueOf(adapter).Kind() == reflect.Pointer && reflect.ValueOf(adapter).IsNil()) || nilRelationshipPolicy(policy) {
		return ProjectSpaceFacade{}, errors.New("project Space adapter and policy are required")
	}
	return ProjectSpaceFacade{adapter: adapter, policy: policy}, nil
}

// RootSpaceRelationshipRef identifies a root Space logically; its physical graph
// is spaces/{id}/ext/linkage. It is not a generic spaceus/spaces item document.
func RootSpaceRelationshipRef(id coretypes.SpaceID) contract4linkage.RelationshipEntityRef {
	return contract4linkage.RelationshipEntityRef{SpaceID: id, ItemRef: coretypes.ItemRef{ExtID: "spaceus", Collection: "spaces", ItemID: string(id)}}
}

func projectSpaceID(id string) bool {
	return id != "" && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "/@.\\")
}

// ApplyTx must run inside the host's original transaction together with its
// admission, replay and audit writes. The product policy sees detached BEFORE
// and PROPOSED graphs for BOTH directions before either endpoint is updated.
func (v ProjectSpaceFacade) ApplyTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, command contract4linkage.ProjectSpaceCommand) error {
	if tx == nil || v.adapter == nil || nilRelationshipPolicy(v.policy) || ctx.User() == nil || ctx.User().GetUserID() == "" {
		return facade.ErrUnauthorized
	}
	p := command.Project
	if !projectSpaceID(string(p.SpaceID)) || !projectSpaceID(p.ItemRef.ItemID) || !projectSpaceID(string(p.ItemRef.ExtID)) || !projectSpaceID(p.ItemRef.Collection) || p.ItemRef.SubPath != "" || !projectSpaceID(string(command.SpaceID)) || p.ItemRef.ExtID == "spaceus" || (command.Unlink && len(command.Roles) > 0) {
		return errors.New("invalid project Space command")
	}
	roles := slices.Clone(command.Roles)
	slices.Sort(roles)
	roles = slices.Compact(roles)
	for _, role := range roles {
		if !projectSpaceID(role) {
			return errors.New("invalid relationship role")
		}
	}
	spaceRef := RootSpaceRelationshipRef(command.SpaceID)
	project, err := v.adapter.LoadProjectSpaceEndpoint(ctx, relationshipReadTransaction{tx}, p)
	if err != nil {
		return err
	}
	space, err := v.adapter.LoadProjectSpaceEndpoint(ctx, relationshipReadTransaction{tx}, spaceRef)
	if err != nil {
		return err
	}
	projectPath := fmt.Sprintf("spaces/%s/ext/%s/%s/%s", p.SpaceID, p.ItemRef.ExtID, p.ItemRef.Collection, p.ItemRef.ItemID)
	spacePath := fmt.Sprintf("spaces/%s/ext/linkage", command.SpaceID)
	if project.Ref != p || space.Ref != spaceRef || project.RecordPath != projectPath || space.RecordPath != spacePath || project.Version != command.ExpectedProjectVersion || space.Version != command.ExpectedSpaceVersion {
		return ErrProjectSpaceConflict
	}
	if err = project.Linkage.Validate(); err != nil {
		return err
	}
	if err = space.Linkage.Validate(); err != nil {
		return err
	}
	beforeProject, beforeSpace := cloneLinks(project.Linkage), cloneLinks(space.Linkage)
	nextProject, nextSpace := cloneLinks(project.Linkage), cloneLinks(space.Linkage)
	toSpace := spaceRef.ItemRef
	toSpace.ItemID = string(command.SpaceID) + "@" + string(command.SpaceID)
	toProject := p.ItemRef
	toProject.ItemID = p.ItemRef.ItemID + "@" + string(p.SpaceID)
	oldProject := dbo4linkage.GetRelatedItemByRef(nextProject.Related, toSpace, false)
	oldSpace := dbo4linkage.GetRelatedItemByRef(nextSpace.Related, toProject, false)
	if (oldProject == nil) != (oldSpace == nil) {
		return ErrProjectSpaceConflict
	}
	if oldProject != nil && (!reflect.DeepEqual(oldProject.RolesOfItem, oldSpace.RolesToItem) || !reflect.DeepEqual(oldProject.RolesToItem, oldSpace.RolesOfItem) || oldProject.Associated != oldSpace.Associated || len(oldProject.SubPaths) > 0 || len(oldSpace.SubPaths) > 0) {
		return ErrProjectSpaceConflict
	}
	set := func(graph *dbo4linkage.WithRelatedAndIDs, ref dbo4linkage.ItemRef, ownSpace coretypes.SpaceID, of bool) {
		if command.Unlink {
			graph.RemoveRelatedItem(ref)
		} else {
			if graph.Related == nil {
				graph.Related = make(dbo4linkage.RelatedModules)
			}
			edge := dbo4linkage.GetRelatedItemByRef(graph.Related, ref, true)
			edge.Associated = true
			values := make(dbo4linkage.RelationshipRoles, len(roles))
			for _, role := range roles {
				values[role] = &dbo4linkage.RelationshipRole{}
			}
			if of {
				edge.RolesOfItem = values
			} else {
				edge.RolesToItem = values
			}
		}
		dbo4linkage.UpdateRelatedIDs(ownSpace, &graph.WithRelated, &graph.WithRelatedIDs)
	}
	set(&nextProject, toSpace, p.SpaceID, true)
	set(&nextSpace, toProject, command.SpaceID, false)
	if err = nextProject.Validate(); err != nil {
		return err
	}
	if err = nextSpace.Validate(); err != nil {
		return err
	}
	batch := contract4linkage.RelationshipMutationBatch{ActorUserID: ctx.User().GetUserID(), ObservedAt: time.Now().UTC(), Source: p, Entities: []contract4linkage.RelationshipEntityMutation{{Ref: p, Before: beforeProject, Proposed: nextProject}, {Ref: spaceRef, Before: beforeSpace, Proposed: nextSpace}}}
	if err = authorizeRelationshipBatch(ctx, tx, []contract4linkage.RelationshipMutationPolicy{v.policy}, batch); err != nil {
		return err
	}
	if err = v.adapter.UpdateProjectSpaceEndpoint(ctx, tx, project, command.ExpectedProjectVersion, nextProject); err != nil {
		return err
	}
	return v.adapter.UpdateProjectSpaceEndpoint(ctx, tx, space, command.ExpectedSpaceVersion, nextSpace)
}

package dto4linkage

import (
	"fmt"
	"strings"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// SpaceLinkAction is the mutation requested for one directed Space-to-Space
// relationship. It deliberately has no domain-specific meanings: the owner
// module chooses role names and authorization policy.
type SpaceLinkAction string

const (
	SpaceLinkActionAdd    SpaceLinkAction = "add"
	SpaceLinkActionRemove SpaceLinkAction = "remove"
)

// SpaceLinkRolePair describes the two ends of a directed relationship. Source
// is the role of SourceSpaceID and Target is the role of TargetSpaceID.
//
// The Linkage primitive persists exactly this pair; it does not infer an
// opposite role from Linkage's person-relationship catalogue. A second pair on
// the same Space edge is unsupported: WithRelatedAndIDs stores role sets rather
// than pair instances, so multiple pairs cannot be removed safely.
type SpaceLinkRolePair struct {
	Source dbo4linkage.RelationshipRoleID `json:"sourceRole"`
	Target dbo4linkage.RelationshipRoleID `json:"targetRole"`
}

func (v SpaceLinkRolePair) Validate() error {
	if strings.TrimSpace(v.Source) == "" {
		return validation.NewErrRequestIsMissingRequiredField("sourceRole")
	}
	if strings.TrimSpace(v.Source) != string(v.Source) {
		return validation.NewErrBadRequestFieldValue("sourceRole", "must not have leading or trailing whitespace")
	}
	if strings.TrimSpace(v.Target) == "" {
		return validation.NewErrRequestIsMissingRequiredField("targetRole")
	}
	if strings.TrimSpace(v.Target) != string(v.Target) {
		return validation.NewErrBadRequestFieldValue("targetRole", "must not have leading or trailing whitespace")
	}
	return nil
}

// SpaceLinkProof is an opaque identifier understood only by the injected
// authorization owner. An empty ID means that the owner must establish direct
// authority over both Spaces. Linkage never interprets the proof or treats a
// caller supplied boolean as authority.
type SpaceLinkProof struct {
	ID string `json:"id,omitempty"`
}

// SpaceLinkCommand is the typed backend command for an idempotent directed
// Space-to-Space Linkage mutation.
type SpaceLinkCommand struct {
	SourceSpaceID coretypes.SpaceID `json:"sourceSpaceID"`
	TargetSpaceID coretypes.SpaceID `json:"targetSpaceID"`
	Action        SpaceLinkAction   `json:"action"`
	Roles         SpaceLinkRolePair `json:"roles"`
	Proof         SpaceLinkProof    `json:"proof,omitempty"`
}

func (v SpaceLinkCommand) Validate() error {
	if strings.TrimSpace(string(v.SourceSpaceID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("sourceSpaceID")
	}
	if err := dbo4spaceus.ValidateSpaceID(v.SourceSpaceID); err != nil {
		return validation.NewErrBadRequestFieldValue("sourceSpaceID", err.Error())
	}
	if strings.TrimSpace(string(v.TargetSpaceID)) == "" {
		return validation.NewErrRequestIsMissingRequiredField("targetSpaceID")
	}
	if err := dbo4spaceus.ValidateSpaceID(v.TargetSpaceID); err != nil {
		return validation.NewErrBadRequestFieldValue("targetSpaceID", err.Error())
	}
	if v.SourceSpaceID == v.TargetSpaceID {
		return validation.NewErrBadRequestFieldValue("targetSpaceID", "must differ from sourceSpaceID")
	}
	switch v.Action {
	case SpaceLinkActionAdd, SpaceLinkActionRemove:
	default:
		return validation.NewErrBadRequestFieldValue("action", fmt.Sprintf("unsupported Space link action: %q", v.Action))
	}
	return v.Roles.Validate()
}

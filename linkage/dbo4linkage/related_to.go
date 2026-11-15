package dbo4linkage

import (
	"fmt"
	"slices"
	"strings"

	"github.com/strongo/validation"
)

type RolesCommand struct {
	RolesOfItem []RelationshipRoleID `json:"rolesOfItem,omitempty" firestore:"rolesOfItem,omitempty"`
	RolesToItem []RelationshipRoleID `json:"rolesToItem,omitempty" firestore:"rolesToItem,omitempty"`
}

type RelationshipItemRolesCommand struct {
	ItemRef ItemRef       `json:"itemRef"`
	Add     *RolesCommand `json:"add,omitempty"`
	Remove  *RolesCommand `json:"remove,omitempty"`
}

func (v RelationshipItemRolesCommand) Validate() error {
	// Validate the (untrusted) related ItemRef: rejects a malformed "@" suffix
	// such as a trailing "@" (empty spaceID) or an embedded "@" in the document
	// id (sneat-specs Decision 0002 — "@" is the reserved space separator).
	if err := v.ItemRef.Validate(); err != nil {
		return validation.NewErrBadRequestFieldValue("itemRef", err.Error())
	}
	if err := v.Add.Validate(); err != nil {
		return validation.NewErrBadRequestFieldValue("add", err.Error())
	}
	if err := v.Remove.validateRemove(); err != nil {
		return validation.NewErrBadRequestFieldValue("remove", err.Error())
	}
	if v.Add != nil && v.Remove != nil {
		for _, role := range v.Add.RolesOfItem {
			if slices.Contains(v.Remove.RolesOfItem, role) {
				return validation.NewErrBadRequestFieldValue("add.rolesOfItem", "cannot add and remove the same role")
			}
		}
		for _, role := range v.Add.RolesToItem {
			if slices.Contains(v.Remove.RolesToItem, role) {
				return validation.NewErrBadRequestFieldValue("add.rolesToItem", "cannot add and remove the same role")
			}
		}
	}
	return nil
}

// Validate checks roles that will be ADDED. An empty or blank role ID would be
// stored as a key the record's own validation refuses (sneat-co/backstage#709).
func (v *RolesCommand) Validate() error {
	return v.validate(true)
}

// validateRemove checks roles that will be REMOVED. Removing can only delete a
// key that is already stored, so the role IDs are not checked: a request that
// names an empty or blank key written before #709 is not refused here.
// Duplicates are refused.
func (v *RolesCommand) validateRemove() error {
	return v.validate(false)
}

func (v *RolesCommand) validate(adding bool) error {
	if v == nil {
		return nil
	}
	if v.RolesToItem == nil && v.RolesOfItem == nil {
		return validation.NewErrRequestIsMissingRequiredField("rolesOfItem|rolesToItem")
	}
	if err := validateRoleIDs("rolesOfItem", v.RolesOfItem, adding); err != nil {
		return err
	}
	return validateRoleIDs("rolesToItem", v.RolesToItem, adding)
}

func validateRoleIDs(field string, roles []RelationshipRoleID, adding bool) error {
	for i, role := range roles {
		if adding && strings.TrimSpace(role) == "" {
			return validation.NewErrBadRequestFieldValue(fmt.Sprintf("%s[%d]", field, i), "must not be empty or blank")
		}
		if adding && strings.TrimSpace(role) != role {
			return validation.NewErrBadRequestFieldValue(fmt.Sprintf("%s[%d]", field, i), "must not have leading or trailing spaces")
		}
		if slices.Contains(roles[:i], role) {
			return validation.NewErrBadRequestFieldValue(fmt.Sprintf("%s[%d]", field, i), "duplicate relationship role value")
		}
	}
	return nil
}

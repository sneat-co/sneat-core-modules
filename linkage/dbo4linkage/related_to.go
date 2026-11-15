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
	if err := v.Remove.Validate(); err != nil {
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
func (v *RolesCommand) Validate() error {
	if v == nil {
		return nil
	}
	validateRelationIDs := func(field string, relations []string) error {
		for i, s := range relations {
			// An empty or blank role ID would be stored as a relationship key
			// that the record's own validation refuses (sneat-co/backstage#709).
			if strings.TrimSpace(s) == "" {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("%s[%d]", field, i),
					"must not be empty or blank")
			}
			if strings.TrimSpace(s) != s {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("%s[%d]", field, i),
					"must not have leading or trailing spaces")
			}
			if slices.Contains(relations[:i], s) {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("%s[%d]", field, i),
					"duplicate relationship role value")
			}
		}
		return nil
	}
	if v.RolesToItem == nil && v.RolesOfItem == nil {
		return validation.NewErrRecordIsMissingRequiredField("rolesOfItem|rolesToItem")
	}
	if v.RolesOfItem != nil {
		if err := validateRelationIDs("rolesOfItem", v.RolesOfItem); err != nil {
			return err
		}
	}
	if v.RolesToItem != nil {
		if err := validateRelationIDs("rolesToItem", v.RolesToItem); err != nil {
			return err
		}
	}
	return nil
}

package dbo4windowus

import "github.com/strongo/validation"

// WindowRelation says WHY the holder may see the subject. It is not a role: a
// role says what someone IS in a Space, a window says what one specific person
// may see about one specific other person.
type WindowRelation string

const (
	// WindowRelationSelf is the holder looking at their own data. Holder and
	// subject are then the same contact.
	WindowRelationSelf WindowRelation = "self"

	// WindowRelationParent is a parent looking at their child's data.
	WindowRelationParent WindowRelation = "parent"

	// WindowRelationGuardian is a legal guardian looking at their ward's data.
	WindowRelationGuardian WindowRelation = "guardian"
)

var knownWindowRelations = []WindowRelation{
	WindowRelationSelf,
	WindowRelationParent,
	WindowRelationGuardian,
}

// KnownWindowRelations returns a copy of the closed relation vocabulary.
func KnownWindowRelations() []WindowRelation {
	return append(make([]WindowRelation, 0, len(knownWindowRelations)), knownWindowRelations...)
}

// IsKnownWindowRelation reports whether v is a known relation.
func IsKnownWindowRelation(v WindowRelation) bool {
	for _, known := range knownWindowRelations {
		if v == known {
			return true
		}
	}
	return false
}

// ParseWindowRelation turns an untrusted string into a WindowRelation, failing
// closed on anything else.
func ParseWindowRelation(s string) (WindowRelation, error) {
	relation := WindowRelation(s)
	if !IsKnownWindowRelation(relation) {
		return "", validation.NewErrBadRequestFieldValue("relation", "unknown window relation: "+s)
	}
	return relation, nil
}

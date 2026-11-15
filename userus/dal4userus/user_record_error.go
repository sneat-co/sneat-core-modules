package dal4userus

import (
	"fmt"
	"slices"
	"strings"
)

// userRecordValidationError reports an invalid user record by user ID and failing field names only.
// A validation error's text can carry the record's values (an email used as a map key, a Space title),
// and this error reaches logs, so its text never includes the cause (issue #394). Unwrap still
// returns the cause, so errors.Is and validation.IsBadFieldValueError keep working.
type userRecordValidationError struct {
	what   string
	userID string
	fields []string
	cause  error
}

func (e *userRecordValidationError) Error() string {
	return fmt.Sprintf("%s: userID=%s fields=[%s]", e.what, e.userID, strings.Join(e.fields, ", "))
}

func (e *userRecordValidationError) Unwrap() error {
	return e.cause
}

func invalidUserRecordError(what, userID string, cause error) error {
	return &userRecordValidationError{what: what, userID: userID, fields: failingFieldNames(cause), cause: cause}
}

const badFieldPrefix = "bad value for field ["

// failingFieldNames reads the field names that strongo/validation puts in "bad value for field [name]"
// (nested validators repeat it, one per level) and keeps each name up to its first "[" or "{", so a
// map key or a formatted value in a name such as "emails[<address>]" is dropped.
func failingFieldNames(cause error) (fields []string) {
	text := cause.Error()
	for {
		i := strings.Index(text, badFieldPrefix)
		if i < 0 {
			break
		}
		text = text[i+len(badFieldPrefix):]
		name := text
		if end := strings.IndexAny(name, "[]{"); end >= 0 {
			name = name[:end]
		}
		if name != "" && !slices.Contains(fields, name) {
			fields = append(fields, name)
		}
	}
	if len(fields) == 0 {
		fields = []string{"unknown"}
	}
	return fields
}

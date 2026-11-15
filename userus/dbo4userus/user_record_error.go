package dbo4userus

import (
	"fmt"
	"slices"
	"strings"
)

// InvalidRecordError reports an invalid user record by user ID and failing field names only, for every
// caller of UserDbo.Validate whose error can leave the function (logs, API responses). Validation text
// carries the record's values: the strongoapp validators name entries "emails[<address>]" and
// "phones[<number>]", and net/mail quotes the address it fails to parse. So the error's text never includes
// the cause (issue #394). Unwrap still returns the cause, so errors.Is and validation.IsBadFieldValueError
// keep working.
func InvalidRecordError(what, userID string, cause error) error {
	return &invalidRecordError{what: what, userID: userID, fields: failingFieldNames(cause), cause: cause}
}

type invalidRecordError struct {
	what   string
	userID string
	fields []string
	cause  error
}

func (e *invalidRecordError) Error() string {
	return fmt.Sprintf("%s: userID=%s fields=[%s]", e.what, e.userID, strings.Join(e.fields, ", "))
}

func (e *invalidRecordError) Unwrap() error {
	return e.cause
}

const badFieldPrefix = "bad value for field ["

// failingFieldNames reads the field names strongo/validation writes as "bad value for field [name]" (nested
// validators repeat it, one per level). Each name keeps only its leading [A-Za-z0-9_.] characters, so a map
// key, a quote, a space or a newline ends it whatever a validator puts there; an empty name is "unknown".
func failingFieldNames(cause error) (fields []string) {
	text := cause.Error()
	for {
		i := strings.Index(text, badFieldPrefix)
		if i < 0 {
			break
		}
		text = text[i+len(badFieldPrefix):]
		name := text[:safeFieldNameLen(text)]
		if name == "" {
			name = "unknown"
		}
		if !slices.Contains(fields, name) {
			fields = append(fields, name)
		}
	}
	if len(fields) == 0 {
		fields = []string{"unknown"}
	}
	return fields
}

func safeFieldNameLen(s string) int {
	for i, c := range s {
		if !isSafeFieldNameChar(c) {
			return i
		}
	}
	return len(s)
}

func isSafeFieldNameChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.'
}

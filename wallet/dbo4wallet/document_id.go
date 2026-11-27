package dbo4wallet

import (
	"errors"
	"fmt"
	"strings"

	"github.com/strongo/validation"
)

// MaxDocumentIDLength bounds caller-supplied IDs that become Firestore document
// IDs (Firestore's hard limit is 1500 bytes; 512 bytes keeps keys bounded well
// below it).
const MaxDocumentIDLength = 512

// validateBoundedID checks a required, trimmed, length-bounded identifier.
func validateBoundedID(id string, maxLen int) error {
	switch {
	case id == "":
		return errors.New("is required")
	case strings.TrimSpace(id) != id:
		return errors.New("has leading or trailing spaces")
	case len(id) > maxLen:
		return fmt.Errorf("is longer than %d bytes", maxLen)
	}
	return nil
}

// validateRecordID checks a required, trimmed, length-bounded record field.
func validateRecordID(field, id string, maxLen int) error {
	if id == "" {
		return validation.NewErrRecordIsMissingRequiredField(field)
	}
	if err := validateBoundedID(id, maxLen); err != nil {
		return validation.NewErrBadRecordFieldValue(field, err.Error())
	}
	return nil
}

// ValidateDocumentID validates a caller-supplied ID that becomes a Firestore
// document ID: non-empty, trimmed, at most MaxDocumentIDLength (512) bytes,
// containing no "/", not "." or "..", and not matching "__.*__".
func ValidateDocumentID(field, id string) error {
	if id == "" {
		return validation.NewErrRequestIsMissingRequiredField(field)
	}
	if err := validateBoundedID(id, MaxDocumentIDLength); err != nil {
		return validation.NewErrBadRequestFieldValue(field, err.Error())
	}
	if strings.ContainsRune(id, '/') {
		return validation.NewErrBadRequestFieldValue(field, `must not contain "/"`)
	}
	if id == "." || id == ".." {
		return validation.NewErrBadRequestFieldValue(field, `must not be "." or ".."`)
	}
	if len(id) >= 4 && strings.HasPrefix(id, "__") && strings.HasSuffix(id, "__") {
		return validation.NewErrBadRequestFieldValue(field, `must not match "__.*__"`)
	}
	return nil
}

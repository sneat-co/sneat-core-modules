package facade4spaceus

import (
	"fmt"

	"github.com/sneat-co/sneat-go-core/facade"
)

// Refusal codes of CreateSpace. Each is the prefix of the error message and is
// matched with errors.Is against the exported Err* sentinels below.
const (
	CreateSpaceCodeRequestIDReused = "request_id_reused"
)

// CreateSpaceRefusal is the error CreateSpace returns when a request cannot be
// fulfilled as submitted. It wraps facade.ErrBadRequest so the HTTP layer
// answers 400, and its message starts with the stable Code.
type CreateSpaceRefusal struct {
	Code   string
	Detail string
	class  error
}

// Error returns Code followed by Detail when Detail is non-empty.
func (e *CreateSpaceRefusal) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

// Unwrap exposes the HTTP class (facade.ErrBadRequest).
func (e *CreateSpaceRefusal) Unwrap() error { return e.class }

// Is matches any CreateSpaceRefusal with the same Code.
func (e *CreateSpaceRefusal) Is(target error) bool {
	refusal, ok := target.(*CreateSpaceRefusal)
	return ok && refusal != nil && refusal.Code == e.Code
}

// ErrCreateSpaceRequestIDReused is the sentinel for errors.Is(err, ErrCreateSpaceRequestIDReused).
var ErrCreateSpaceRequestIDReused = &CreateSpaceRefusal{
	Code:  CreateSpaceCodeRequestIDReused,
	class: facade.ErrBadRequest,
}

// NewCreateSpaceRequestIDReusedError builds a CreateSpaceRefusal for a
// replayed requestID whose parameters do not match the existing space.
func NewCreateSpaceRequestIDReusedError(requestID string) error {
	return &CreateSpaceRefusal{
		Code:   CreateSpaceCodeRequestIDReused,
		Detail: fmt.Sprintf("requestID %q was already used for a different space creation request", requestID),
		class:  facade.ErrBadRequest,
	}
}

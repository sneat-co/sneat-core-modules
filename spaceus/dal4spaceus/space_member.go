package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ErrNotSpaceMember is the one refusal a Space-level write route gives a
// signed-in caller who is not in the Space's UserIDs. Its text is the text
// authorizeSpaceAccess gives a non-member of an ordinary Space, so a system
// Space cannot be told apart from any other Space, nor an existing Space from a
// missing one, by the answer.
var ErrNotSpaceMember = fmt.Errorf("%w: user is not a member of the space", facade.ErrUnauthorized)

// RequireSpaceMember refuses, before the worker reads anything but the Space
// record, a caller who is not listed in the Space's UserIDs — WHATEVER the
// Space type.
//
// AuthorizeSpaceAccess (and GetRecords) admit any signed-in user to a system
// Space by design: per-record authorization there belongs to the owning
// extension. A route that writes the Space itself, or writes records of a
// collection no extension guards, has no such owner, so it must call this
// instead.
//
// A caller without a user ID (empty or blank) gets AuthorizeSpaceAccess's refusal, before any
// read. The Space record is read at most once per transaction attempt (see
// loadSpaceRecord), so a later GetRecords call reuses this read. A missing
// Space has no UserIDs and therefore gets ErrNotSpaceMember too.
func (v *SpaceWorkerParams) RequireSpaceMember(ctx context.Context, tx dal.ReadTransaction) error {
	// TrimSpace only detects a blank ID; the match is on the exact raw ID, so a
	// padded " member " is refused, never admitted as "member".
	userID := v.UserID()
	if strings.TrimSpace(userID) == "" {
		return v.AuthorizeSpaceAccess(ctx, tx)
	}
	if err := v.loadSpaceRecord(ctx, tx); err != nil {
		return err
	}
	if !slices.Contains(v.Space.Data.UserIDs, userID) {
		return ErrNotSpaceMember
	}
	return nil
}

// AsSpaceMemberRefusal returns ErrNotSpaceMember itself when err wraps it, and
// err unchanged otherwise. The runners wrap a worker's error with their own
// context ("failed to execute space worker: ..."), which differs by runner, and
// apicore writes err.Error() into the HTTP body; unwrapping keeps the refusal
// byte-identical across every route that uses it.
func AsSpaceMemberRefusal(err error) error {
	if errors.Is(err, ErrNotSpaceMember) {
		return ErrNotSpaceMember
	}
	return err
}

// RunSpaceMemberWorker is RunSpaceWorkerWithUserContext for a route that
// writes the Space: it calls RequireSpaceMember before worker and returns
// ErrNotSpaceMember unwrapped (see AsSpaceMemberRefusal). The worker gets
// params.Space already read transactionally and the caller proven a member,
// so it need not call params.GetRecords for the Space alone.
func RunSpaceMemberWorker(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker spaceWorker) error {
	err := RunSpaceWorkerWithUserContext(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
			if err := params.RequireSpaceMember(ctx, tx); err != nil {
				return err
			}
			return worker(ctx, tx, params)
		})
	return AsSpaceMemberRefusal(err)
}

package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// MaxInvitesRevokedPerTransaction bounds one revoke batch. A Space-wide revoke
// updates at most this many invites in one transaction, which keeps the
// transaction far below Firestore's 500-write limit; RevokeSpaceInvitesResponse
// reports HasMore when further pending invites remain, and the caller repeats
// the request. The contract implementation (SpaceInvites) repeats it for the
// caller, up to maxRevokeBatches batches.
const MaxInvitesRevokedPerTransaction = 100

// maxRevokeBatches bounds SpaceInvites.RevokePendingSpaceInvites to
// maxRevokeBatches*MaxInvitesRevokedPerTransaction invites per call. It is a
// variable only so tests can exercise the exhausted-bound branch.
var maxRevokeBatches = 20

// ErrTooManyPendingInvites is returned by the contract when a Space has more
// pending invites than one call may revoke. Already revoked batches stay
// revoked; calling again continues.
var ErrTooManyPendingInvites = errors.New("space has more pending invites than one call may revoke")

// RevokeSpaceInvitesRequest revokes one invite (InviteID set) or every
// pending-like invite (InviteID empty) of a Space.
type RevokeSpaceInvitesRequest struct {
	dto4spaceus.SpaceRequest
	InviteID string `json:"inviteID,omitempty"`
}

// Validate validates the request.
func (v RevokeSpaceInvitesRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if v.InviteID != "" && strings.TrimSpace(v.InviteID) != v.InviteID {
		return validation.NewErrBadRequestFieldValue("inviteID", "must not have leading or trailing spaces")
	}
	return nil
}

// RevokeSpaceInvitesResponse reports the outcome of one revoke batch.
type RevokeSpaceInvitesResponse struct {
	RevokedCount int  `json:"revokedCount"`
	HasMore      bool `json:"hasMore"`
}

// RevokeSpaceInvites revokes pending invites of a Space on behalf of an owner.
func RevokeSpaceInvites(ctx facade.ContextWithUser, request RevokeSpaceInvitesRequest) (RevokeSpaceInvitesResponse, error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return RevokeSpaceInvitesResponse{}, err
	}
	return service.RevokeSpaceInvites(ctx, request)
}

// RevokeSpaceInvites revokes pending-like invites (pending, sending, sent) of a
// Space. Only a current Space owner may call it (dal4spaceus.ReadSpaceOwnerInSession);
// a missing Space answers the same 403 as a non-owner. Invites are marked revoked, never
// deleted (see revokeInvite). Invites in any other state are left untouched;
// naming such an invite by ID is a no-op that reports RevokedCount 0.
func (s *Service) RevokeSpaceInvites(ctx facade.ContextWithUser, request RevokeSpaceInvitesRequest) (response RevokeSpaceInvitesResponse, err error) {
	if err = request.Validate(); err != nil {
		return response, err
	}
	actorID := ctx.User().GetUserID()
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		response = RevokeSpaceInvitesResponse{} // reset on transaction retry
		// All reads come before the first write (Firestore transaction rule).
		space, _, readErr := dal4spaceus.ReadSpaceOwnerInSession(ctx, tx, request.SpaceID, actorID)
		if readErr != nil {
			return readErr
		}
		if space.Data.InviteGate != "" {
			if err = contract4spaceus.CheckGatedWrite(ctx, tx, contract4spaceus.GatedWriteParams{
				SpaceID:      request.SpaceID,
				Gate:         space.Data.InviteGate,
				Action:       contract4spaceus.WriteActionRevokeInvites,
				ActorUserID:  actorID,
				TargetUserID: actorID,
				Payload:      request.InviteID,
			}); err != nil {
				return err
			}
		}
		var invites []InviteEntry
		var err error
		if request.InviteID != "" {
			invites, err = getRevocableSpaceInvite(ctx, tx, request.SpaceID, request.InviteID)
		} else {
			invites, err = queryPendingSpaceInvites(ctx, tx, request.SpaceID, MaxInvitesRevokedPerTransaction+1)
			if len(invites) > MaxInvitesRevokedPerTransaction {
				invites = invites[:MaxInvitesRevokedPerTransaction]
				response.HasMore = true
			}
		}
		if err != nil {
			return err
		}
		for _, invite := range invites {
			if err = revokeInvite(ctx, tx, invite); err != nil {
				return fmt.Errorf("failed to revoke invite %s: %w", invite.ID, err)
			}
		}
		response.RevokedCount = len(invites)
		return nil
	})
	return response, err
}

// getRevocableSpaceInvite loads one invite of the Space. It returns no invite
// (and no error) when the invite exists but is not pending-like.
func getRevocableSpaceInvite(ctx context.Context, session dal.ReadSession, spaceID coretypes.SpaceID, inviteID string) ([]InviteEntry, error) {
	invite := NewInviteEntry(inviteID)
	if err := session.Get(ctx, invite.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil, fmt.Errorf("%w: invite not found: %s", facade.ErrBadRequest, inviteID)
		}
		return nil, fmt.Errorf("failed to load invite: %w", err)
	}
	if invite.Data.SpaceID != spaceID {
		return nil, fmt.Errorf("%w: invite %s does not belong to space %s", facade.ErrBadRequest, inviteID, spaceID)
	}
	if !dbo4invitus.IsPendingLikeInviteStatus(invite.Data.Status) {
		return nil, nil
	}
	return []InviteEntry{invite}, nil
}

// queryPendingSpaceInvites returns at most limit pending-like invites of the
// Space. Invites are `ext/invitus/invites/{id}` records that carry spaceID. It
// filters on spaceID alone and decides pending-like here: old invites may have
// no status field at all, which no Firestore filter can match. The query is
// bounded to one Space and stops reading once it has limit invites.
func queryPendingSpaceInvites(ctx context.Context, session dal.ReadSession, spaceID coretypes.SpaceID, limit int) (invites []InviteEntry, err error) {
	q := dal.From(dal.NewCollectionRef(InvitesCollection, "i", invitesParentKey())).NewQuery().
		WhereField("spaceID", dal.Equal, string(spaceID)).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithData(NewInviteKeyWithoutID(), new(dbo4invitus.InviteDbo))
		})
	reader, err := session.ExecuteQueryToRecordsReader(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("failed to query invites of space: %w", err)
	}
	defer func() { _ = reader.Close() }()
	for len(invites) < limit {
		record, err := reader.Next()
		if errors.Is(err, dal.ErrNoMoreRecords) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read invites of space: %w", err)
		}
		invite := record.Data().(*dbo4invitus.InviteDbo)
		if dbo4invitus.IsPendingLikeInviteStatus(invite.Status) {
			invites = append(invites, NewInviteEntryWithDbo(record.Key().ID.(string), invite))
		}
	}
	return invites, nil
}

// SpaceInvites implements contract4invitus.SpaceInviteRevoker and the
// consumer-owned contract4spaceus.PendingSpaceInvitesReader.
// It resolves the database from the call context.
type SpaceInvites struct{}

var (
	_ contract4invitus.SpaceInviteRevoker        = (*SpaceInvites)(nil)
	_ contract4spaceus.PendingSpaceInvitesReader = (*SpaceInvites)(nil)
)

// NewSpaceInvites returns the invitus implementation of both ports, for the
// host to wire into modules that need them.
func NewSpaceInvites() *SpaceInvites {
	return new(SpaceInvites)
}

// RevokePendingSpaceInvites revokes every pending-like invite of the Space,
// one bounded transaction (MaxInvitesRevokedPerTransaction) at a time, for at
// most maxRevokeBatches transactions. It returns ErrTooManyPendingInvites if
// pending invites still remain after that.
func (*SpaceInvites) RevokePendingSpaceInvites(ctx facade.ContextWithUser, spaceID coretypes.SpaceID) (revoked int, err error) {
	request := RevokeSpaceInvitesRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}}
	for range maxRevokeBatches {
		var response RevokeSpaceInvitesResponse
		if response, err = RevokeSpaceInvites(ctx, request); err != nil {
			return revoked, err
		}
		revoked += response.RevokedCount
		if !response.HasMore {
			return revoked, nil
		}
	}
	return revoked, fmt.Errorf("%w: revoked %d, more remain", ErrTooManyPendingInvites, revoked)
}

// HasPendingSpaceInvitesInSession reports whether the Space has at least one
// pending-like invite, reading only through session.
func (*SpaceInvites) HasPendingSpaceInvitesInSession(ctx context.Context, session dal.ReadSession, spaceID coretypes.SpaceID) (bool, error) {
	invites, err := queryPendingSpaceInvites(ctx, session, spaceID, 1)
	return len(invites) > 0, err
}

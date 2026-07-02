package facade4invitus

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// ClaimSpaceFriendshipInviteRequest holds parameters for claiming a space
// friendship invite. Unlike ClaimPersonalInviteRequest it does not identify
// a space to join but the claimer's own space that accepts the friendship.
type ClaimSpaceFriendshipInviteRequest struct {
	ClaimInviteRequest

	// ToSpaceID is the claimer's own space that accepts the friendship.
	// The claimer does NOT join the inviting space
	// and nobody from the inviting space joins this space.
	ToSpaceID coretypes.SpaceID `json:"toSpaceID,omitempty"`
}

// Validate validates request
func (v *ClaimSpaceFriendshipInviteRequest) Validate() error {
	if err := v.ClaimInviteRequest.Validate(); err != nil {
		return err
	}
	if v.Operation == InviteClaimOperationAccept && v.ToSpaceID == "" {
		return validation.NewErrRequestIsMissingRequiredField("toSpaceID")
	}
	return nil
}

type ClaimSpaceFriendshipInviteResponse struct {
	Invite InviteEntry
}

// ClaimSpaceFriendshipInvite claims a space friendship invite. This is a
// NON-JOINING accept: on success a symmetric "friend" (or "neighbour") edge
// is written between the inviting space and the claimer's space, and NO
// membership records are changed - the claimer is not added to the inviting
// space and no one from the inviting space joins the claimer's space.
// Joining invite types keep their own claim paths
// (ClaimPersonalInvite, JoinSpace) untouched.
func ClaimSpaceFriendshipInvite(
	ctx facade.ContextWithUser, request ClaimSpaceFriendshipInviteRequest,
) (
	response ClaimSpaceFriendshipInviteResponse, err error,
) {
	if err = request.Validate(); err != nil {
		return
	}
	uid := ctx.User().GetUserID()

	var db dal.DB
	if db, err = facade.GetSneatDB(ctx); err != nil {
		return
	}
	now := time.Now()
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		response.Invite, err = claimSpaceFriendshipInviteTx(ctx, tx, now, uid, request)
		return err
	})
	return
}

func claimSpaceFriendshipInviteTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	uid string,
	request ClaimSpaceFriendshipInviteRequest,
) (invite InviteEntry, err error) {
	invite = NewInviteEntry(request.InviteID)
	if err = tx.Get(ctx, invite.Record); err != nil {
		return invite, fmt.Errorf("failed to get invite record: %w", err)
	}
	if invite.Data.Type != dbo4invitus.InviteTypeSpaceFriendship {
		return invite, fmt.Errorf("%w: invite type expected to be '%s', got: '%s'",
			facade.ErrBadRequest, dbo4invitus.InviteTypeSpaceFriendship, invite.Data.Type)
	}
	if invite.Data.Pin != request.Pin {
		return invite, ErrInvitePinDoesNotMatch
	}
	if !invite.Data.Expires.IsZero() && invite.Data.Expires.Before(now) {
		return invite, fmt.Errorf("%w: expired at: %s", ErrInviteExpired, invite.Data.Expires)
	}
	switch invite.Data.Status {
	case dbo4invitus.InviteStatusAccepted:
		return invite, ErrInviteAlreadyAccepted
	case dbo4invitus.InviteStatusRevoked:
		return invite, ErrInviteIsRevoked
	case dbo4invitus.InviteStatusExpired:
		return invite, ErrInviteExpired
	}

	var newStatus dbo4invitus.InviteStatus
	switch request.Operation {
	case InviteClaimOperationAccept:
		if err = acceptSpaceFriendshipInviteTx(ctx, tx, now, uid, request, invite); err != nil {
			return invite, err
		}
		newStatus = dbo4invitus.InviteStatusAccepted
	case InviteClaimOperationDecline:
		if invite.Data.Status == dbo4invitus.InviteStatusDeclined {
			return invite, nil // Nothing to do
		}
		newStatus = dbo4invitus.InviteStatusDeclined
	default:
		return invite, validation.NewErrBadRequestFieldValue("operation", "invalid value: "+string(request.Operation))
	}

	invite.Data.Status = newStatus
	invite.Data.Claimed = now
	invite.Data.ToUserID = uid
	if err = invite.Data.Validate(); err != nil {
		return invite, fmt.Errorf("invite record prepared for update is not valid: %w", err)
	}
	inviteUpdates := []update.Update{
		update.ByFieldName("status", newStatus),
		update.ByFieldName("claimed", now),
		update.ByFieldName("toUserID", uid),
	}
	if err = tx.Update(ctx, invite.Key, inviteUpdates); err != nil {
		return invite, fmt.Errorf("failed to update invite record: %w", err)
	}
	return invite, nil
}

// acceptSpaceFriendshipInviteTx writes the symmetric friendship edge between
// the inviting space and the space the claimer accepts the friendship for.
// It intentionally performs NO join: no user, space membership or contactus
// records are touched.
func acceptSpaceFriendshipInviteTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	uid string,
	request ClaimSpaceFriendshipInviteRequest,
	invite InviteEntry,
) (err error) {
	if request.ToSpaceID == invite.Data.SpaceID {
		return fmt.Errorf("%w: toSpaceID is the same as the inviting space: %s",
			facade.ErrBadRequest, request.ToSpaceID)
	}

	// The claimer must be a member of the space that accepts the friendship.
	user := dbo4userus.NewUserEntry(uid)
	if err = dal4userus.GetUser(ctx, tx, user); err != nil {
		return fmt.Errorf("failed to get user record: %w", err)
	}
	if user.Data.GetUserSpaceInfoByID(request.ToSpaceID) == nil {
		return fmt.Errorf("%w: current user is not a member of space '%s'",
			facade.ErrForbidden, request.ToSpaceID)
	}

	// For a friendship invite the Roles field holds the space↔space
	// relationship role to establish, defaulting to "friend".
	role := dbo4linkage.RelationshipRoleID(dbo4linkage.RelationshipRoleFriend)
	if len(invite.Data.Roles) > 0 {
		role = invite.Data.Roles[0]
	}
	return facade4linkage.CreateSpaceFriendshipTx(ctx, tx, now, uid, invite.Data.SpaceID, request.ToSpaceID, role)
}

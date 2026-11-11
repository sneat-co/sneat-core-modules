package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// InviteContactRequest is a request DTO
type InviteContactRequest struct {
	ContactRequest
	//RemoteClient dbmodels.RemoteClientInfo `json:"remoteClient"`

	To    dbo4invitus.InviteTo `json:"to"`
	Roles []string             `json:"roles,omitempty"`
	//
	Send    bool   `json:"send,omitempty"`
	Message string `json:"message,omitempty"`

	// MemberRole is the const4contactus.SpaceMemberRole the invitee's
	// contact-in-space record is granted when this invite is claimed (see
	// dbo4invitus.InviteDbo.MemberRole). Leave empty to keep today's
	// behaviour (grants const4contactus.SpaceMemberRoleMember). A caller
	// inviting a player sets this to "customer" so the invitee is added as a
	// customer, never a member (founder ruling, 2026-08-19).
	MemberRole string `json:"memberRole,omitempty"`
}

const maxMessageSize = 1000

// Validate returns error if not valid
func (v InviteContactRequest) Validate() error {
	if err := v.ContactRequest.Validate(); err != nil {
		return err
	}
	if v.To.ContactID != v.ContactID {
		return fmt.Errorf("contact ID in request does not match contact ID in 'to' field: %s != %s", v.ContactID, v.To.ContactID)
	}
	//if err := v.From.Validate(); err != nil {
	//	return validation.NewErrBadRequestFieldValue("from", err.Error())
	//}
	if err := v.To.Validate(); err != nil {
		return validation.NewErrBadRequestFieldValue("to", err.Error())
	}
	if len(v.Message) > maxMessageSize {
		return validation.NewErrBadRequestFieldValue("message", fmt.Sprintf("message length limit is %d characters max", maxMessageSize))
	}
	// Fable refactoring (invitus SMS adoption): invites can now be SENT over email
	// OR sms (was email-only). Other channels (link/telegram) still cannot be
	// auto-sent here. Additive — the email path is unchanged.
	if v.Send && v.To.Channel != "email" && v.To.Channel != "sms" {
		return fmt.Errorf("%w: invites can be sent only by email or sms, channel='%s'", facade.ErrBadRequest, v.To.Channel)
	}
	return nil
}

// CreateOrReuseInviteToContact creates or reuses an invitation for a member
func CreateOrReuseInviteToContact(
	ctx facade.ContextWithUser,
	request InviteContactRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (
	response CreateInviteResponse,
	err error,
) {
	if err = validateCreateOrReuseInviteToContactArgs(ctx, request, getRemoteClientInfo); err != nil {
		return
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return response, err
	}
	return service.createOrReuseInviteToContact(ctx, request, getRemoteClientInfo)
}

// CreateOrReuseInviteToContact creates or reuses an invitation using the
// service's explicit DB and delivery dependencies.
func (s *Service) CreateOrReuseInviteToContact(
	ctx facade.ContextWithUser,
	request InviteContactRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (
	response CreateInviteResponse,
	err error,
) {
	if err = validateCreateOrReuseInviteToContactArgs(ctx, request, getRemoteClientInfo); err != nil {
		return
	}
	return s.createOrReuseInviteToContact(ctx, request, getRemoteClientInfo)
}

func validateCreateOrReuseInviteToContactArgs(
	ctx facade.ContextWithUser,
	request InviteContactRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) error {
	if ctx == nil {
		panic("argument 'ctx' cannot be nil")
	}
	if getRemoteClientInfo == nil {
		panic("argument 'getRemoteClientInfo' cannot be nil")
	}
	if err := request.Validate(); err != nil {
		return validation.NewErrBadRequestFieldValue("request", fmt.Sprintf("invalid InviteContactRequest: %v", err))
	}
	return nil
}

func (s *Service) createOrReuseInviteToContact(
	ctx facade.ContextWithUser,
	request InviteContactRequest,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (
	response CreateInviteResponse,
	err error,
) {
	if s.contactusAccess == nil {
		return response, errors.New("facade4invitus: contactus access is not registered")
	}

	userID := ctx.User().GetUserID()
	ctx = s.context(ctx)

	// created tracks whether a NEW personal invite was created in the transaction
	// below (vs. an existing active invite being reused). Notification delivery
	// happens AFTER the transaction commits because the host EmailSender persists
	// the queued email in its own transaction, which cannot be nested inside this
	// contactus transaction (notifications-convergence Phase 4).
	var created bool

	err = s.contactusAccess.RunContactTx(ctx, request.ContactRequest,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) (err error) {
			// Reset per attempt: dalgo retries an aborted transaction by
			// re-invoking this SAME closure, so `created` must not carry a
			// value left over from a dead earlier attempt (see the doc comment
			// on `created` above).
			created = false
			response.Space = session.Space()
			if err = session.GetRecords(ctx, tx); err != nil {
				return
			}
			if coretypes.CanonicalSpaceType(session.Space().Data.Type) == coretypes.SpaceTypePersonal {
				return errors.New("personal space does not support invites")
			}
			if session.Space().Data.InviteGate != "" {
				if err = contract4spaceus.CheckGatedWrite(ctx, tx, contract4spaceus.GatedWriteParams{
					SpaceID:      session.Space().ID,
					Gate:         session.Space().Data.InviteGate,
					Action:       contract4spaceus.WriteActionCreateInvite,
					ActorUserID:  userID,
					TargetUserID: userID,
					Payload:      request,
				}); err != nil {
					return err
				}
			}
			// Deterministic, least-authority-first: the cap below is an
			// authority check, and a caller with a stale elevated duplicate
			// brief must not pass it by luck of map order.
			_, fromContactBrief := contactBriefByUserID(session, userID)
			if fromContactBrief == nil {
				return fmt.Errorf(
					"%w: current user does not belong to the space: user={id=%s}, space={id=%s,type=%s}",
					facade.ErrUnauthorized, userID, session.Space().ID, session.Space().Data.Type)
			}

			// Belonging to the space is NOT enough to decide what an invite may
			// grant: request.MemberRole arrives verbatim from the caller's JSON
			// body. Cap it by the caller's own role before anything is written.
			if err = validateGrantableMemberRoleForGate(spaceInviteGate(session.Space()), fromContactBrief, request.MemberRole); err != nil {
				return err
			}

			var invite InviteEntry

			//var inviteToContactBrief *dbo4contactus.InviteToContactBrief
			invite.ID = session.GetContactInviteBriefByChannelAndInviterUserID(request.To.Channel, userID)
			if invite.ID != "" {
				invite, err = GetPersonalInviteByID(ctx, tx, invite.ID)
				if err != nil {
					return err
				}
				// Capping the REQUESTED role is not enough: reuse hands back the
				// STORED invite, whose MemberRole was capped against whatever the
				// inviter's role was when it was minted, and which the current
				// request never sees. Two live consequences if reused blindly:
				//
				//   - an inviter who minted memberRole="owner" while an owner and
				//     was since demoted could request memberRole="" and be handed
				//     that stored owner invite plus its pin (time-of-check gap);
				//   - a caller asking for "customer" could be handed a stored
				//     "member" invite, re-opening the founder ruling of 2026-08-19
				//     with no demotion involved at all.
				//
				// So an invite is only reusable when its stored grant BOTH still
				// passes the cap for the caller as they are now AND matches what
				// this request asked for. A gated invite must also carry a long
				// PIN. Otherwise it is REVOKED and replaced.
				if isReusablePersonalInviteStatus(invite.Data.Status) &&
					isReusableForRequestedRoleForGate(spaceInviteGate(session.Space()), fromContactBrief, invite.Data.MemberRole, request.MemberRole) &&
					isInvitePinStrongEnough(invite.Data.Pin, effectiveInviteGate(invite.Data.Gate, spaceInviteGate(session.Space()))) {
					response.Invite = invite
					return
				}
				// Deleting the contact's invite BRIEF does not revoke anything:
				// ClaimPersonalInvite loads the invite by ID, never via the
				// brief, so the document would keep its pending status and its
				// pin and stay claimable by anyone still holding the old link.
				// The status must actually change.
				if err = revokeInvite(ctx, tx, invite); err != nil {
					return fmt.Errorf("failed to revoke the replaced invite: %w", err)
				}
				invite.Data = nil
				session.AppendContactDeleteInviteBrief(invite.ID)
			}

			if invite.Data == nil {
				if invite, err = createPersonalInvite(ctx, tx, userID, request, session, getRemoteClientInfo); err != nil {
					return fmt.Errorf("failed to create personal invite: %w", err)
				}
				created = true
			}
			response.Invite = invite
			return
		},
	)
	if err != nil {
		return
	}

	// Send the invite notification AFTER the transaction commits. A reused invite
	// with no queue receipt represents a previous delivery attempt that did not
	// complete, so resubmitting the same request retries delivery without creating
	// another contact or invite. Routed through the injectable
	// SendInviteEmail port so production (sneat-go) delivers via the converged,
	// queued notificator EmailSender instead of a bare synchronous send. This is
	// at-least-once recovery: if enqueue succeeds but persisting its queue receipt
	// in MessageID fails, a later resubmit can enqueue a duplicate because the
	// delivery port has no idempotency key. The persisted invite remains reusable
	// and claimable.
	if request.Send && (created || response.Invite.Data.MessageID == "") {
		var messageID string
		// Route by the invite's channel: SMS invites go through the injectable
		// SendInviteSms port (converged notificator SMS ChannelSender in prod);
		// everything else keeps the existing email path. Additive.
		if response.Invite.Data.Channel == "sms" {
			messageID, err = s.sendInviteSMS(ctx, inviteToSendFromEntry(response.Invite))
		} else {
			messageID, err = s.sendInviteEmail(ctx, inviteToSendFromEntry(response.Invite))
		}
		if err != nil {
			err = fmt.Errorf("%s: %w", FailedToSendEmail, err)
			return
		}
		response.Invite.Data.MessageID = messageID
		if err = s.setInviteMessageID(ctx, response.Invite, messageID); err != nil {
			err = fmt.Errorf("failed to persist invite messageID: %w", err)
			return
		}
	}
	return
}

// isReusablePersonalInviteStatus reports whether an existing personal invite
// can still be delivered or claimed. "active" and an empty status were emitted
// by older versions and remain readable during migration; new records always use
// the canonical pending/sending/sent lifecycle.
func isReusablePersonalInviteStatus(status dbo4invitus.InviteStatus) bool {
	switch status {
	case dbo4invitus.InviteStatusPending,
		dbo4invitus.InviteStatusSending,
		dbo4invitus.InviteStatusSent,
		"active",
		"":
		return true
	default:
		return false
	}
}

func (s *Service) setInviteMessageID(ctx context.Context, invite InviteEntry, messageID string) error {
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, invite.Key, []update.Update{update.ByFieldName("messageID", messageID)})
	})
}

func createPersonalInvite(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	userID string,
	request InviteContactRequest,
	session ContactSession,
	getRemoteClientInfo func() dbmodels.RemoteClientInfo,
) (
	invite InviteEntry, err error,
) {
	if ctx == nil {
		panic("argument 'ctx' cannot be nil")
	}
	if tx == nil {
		panic("argument 'tx' cannot be nil")
	}
	if uid := strings.TrimSpace(userID); uid == "" {
		err = validation.NewErrRequestIsMissingRequiredField("userID")
		return
	} else if uid != userID {
		err = validation.NewErrBadRecordFieldValue("userID", "leading or trailing spaces")
		return
	}
	if session == nil {
		panic("argument 'session' cannot be nil")
	}
	if getRemoteClientInfo == nil {
		panic("argument 'getRemoteClientInfo' cannot be nil")
	}
	if request.SpaceID == "" {
		err = validation.NewErrRequestIsMissingRequiredField("spaceID")
		return
	}
	if request.To.ContactID == "" {
		err = validation.NewErrRequestIsMissingRequiredField("contactID")
		return
	}
	toContactID := session.Contacts()[request.To.ContactID]
	if toContactID == nil {
		err = errors.New("space has no 'to' contact with id=" + request.To.ContactID)
		return
	}
	request.To.Title = toContactID.GetTitle()

	// Deterministic: this pair is STAMPED onto the invite record
	// (InviteFrom.ContactID/Title), so a coin toss here would mint invites whose
	// recorded author differs between two otherwise identical requests.
	fromContactID, fromBrief := contactBriefByUserID(session, userID)

	from := dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{
			UserID:    userID,
			ContactID: fromContactID,
			Title:     fromBrief.GetTitle(),
		},
	}
	to := request.To
	to.Title = toContactID.GetTitle()
	if !session.Space().Record.Exists() {
		err = fmt.Errorf("space record should not exist before creating a personal invite")
		return
	}
	inviteSpace := &dbo4invitus.InviteSpace{
		Type:  session.Space().Data.Type,
		Title: session.Space().Data.Title,
		// Capture the space's REAL preferred locale so the invite message is
		// localised to it rather than the previous en-UK hardcoded default. Empty
		// when the space has no preferred locale, in which case the renderer falls
		// back to en-UK (unchanged behaviour).
		Locale: session.Space().Data.GetPreferredLocale(),
	}
	remoteClientInfo := getRemoteClientInfo()
	invite, err = createInviteToContactTx(
		ctx,
		tx,
		userID,
		remoteClientInfo,
		request.SpaceID,
		inviteSpace,
		from,
		to,
		!request.Send,
		request.Message,
		toContactID.Avatar,
		request.MemberRole,
		// Every personal invite into a gated Space carries the Space's gate,
		// whichever route minted it -- including the public create routes.
		spaceInviteGate(session.Space()),
	)
	if err != nil {
		err = fmt.Errorf("failed to create an invite record for a member: %w", err)
		return
	}
	// Fable refactoring (notifications-convergence Phase 4): the invite email is no
	// longer sent HERE, inside the invite-creation transaction. It is sent by
	// CreateOrReuseInviteToContact AFTER this transaction commits, so delivery can
	// route through the converged, queued notificator EmailSender (which uses its
	// own transaction and cannot be nested inside this one). Preserved (commented,
	// not deleted) to document the previous in-transaction synchronous behaviour:
	//
	// if request.Send {
	// 	if invite.Data.MessageID, err = sendInviteEmail(ctx, invite); err != nil {
	// 		err = fmt.Errorf("%s: %w", FailedToSendEmail, err)
	// 		return invite, err
	// 	}
	// 	if err = tx.Update(ctx, invite.Key,
	// 		[]update.Update{update.ByFieldName("messageId", invite.Data.MessageID)}); err != nil {
	// 		err = fmt.Errorf("failed to update invite record with message ContactID: %w", err)
	// 		return
	// 	}
	// }

	session.AppendContactAddInviteBrief(invite.ID, userID, request.To.Channel, invite.Data.CreatedAt)
	return
}

// revokeInvite makes a replaced invite genuinely unusable.
//
// isReusablePersonalInviteStatus does not list "revoked", so a revoked invite
// is neither reusable by this route nor claimable: ClaimPersonalInvite reaches
// updateInviteStatus, and the record no longer presents a live pending grant.
//
// Setting the status is deliberate rather than deleting the record or blanking
// MemberRole. Deleting loses the audit trail, and blanking MemberRole would
// silently DOWNGRADE a refused elevated invite into a working ordinary one --
// an empty MemberRole resolves to SpaceMemberRoleMember on claim. Same rule as
// the audit/revoke recipe for the pre-cap window.
//
// It also stamps the existing `revoked` time so the audit trail records when.
// InviteDbo has no revokedBy field; who revoked is not recorded.
func revokeInvite(ctx context.Context, tx dal.ReadwriteTransaction, invite InviteEntry) error {
	now := time.Now()
	invite.Data.Status = dbo4invitus.InviteStatusRevoked
	invite.Data.Revoked = now
	return tx.Update(ctx, invite.Key, []update.Update{
		update.ByFieldName("status", dbo4invitus.InviteStatusRevoked),
		update.ByFieldName("revoked", now),
	})
}

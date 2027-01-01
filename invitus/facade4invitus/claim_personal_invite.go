package facade4invitus

import (
	"context"
	"crypto/subtle"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contract4contactus"
	eventdal "github.com/sneat-co/sneat-ext-contracts/contactus/dal4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

type InviteClaimOperation string

const (
	InviteClaimOperationAccept  InviteClaimOperation = "accept"
	InviteClaimOperationDecline InviteClaimOperation = "decline"
)

var (
	ErrInvitePinDoesNotMatch   = fmt.Errorf("%w: pin code does not match", facade.ErrBadRequest)
	ErrInviteSpaceDoesNotMatch = fmt.Errorf("%w: invite does not belong to the requested space", facade.ErrBadRequest)
	ErrInviteClaimedByAnother  = fmt.Errorf("%w: invite was claimed by another user", facade.ErrForbidden)
	ErrInviteAlreadyAccepted   = fmt.Errorf("invite is already accepted")
	ErrInviteIsRevoked         = fmt.Errorf("invite is revoked")
	ErrInviteExpired           = fmt.Errorf("invite is expired")
	ErrInviteIsDeclined        = fmt.Errorf("invite is declined")
)

// ClaimPersonalInviteRequest holds parameters for accepting a personal invite
type ClaimPersonalInviteRequest struct { // TODO: Should we have just a ClaimInviteRequest?
	dto4spaceus.SpaceRequest
	ClaimInviteRequest
}

func (v *ClaimPersonalInviteRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	return v.ClaimInviteRequest.Validate()
}

type ClaimPersonalInviteResponse struct {
	Invite InviteEntry
	Space  dbo4spaceus.SpaceEntry
}

// ClaimPersonalInvite accepts personal invite and joins user to a space.
// If needed, a user record should be created.
//
// It refuses a product-gated invite (dbo4spaceus.SpaceDbo.InviteGate) with
// ErrInviteGated; the owning product claims those through
// ClaimPersonalInviteWithOptions with AllowGate.
func ClaimPersonalInvite(
	ctx facade.ContextWithUser, request ClaimPersonalInviteRequest,
) (
	response ClaimPersonalInviteResponse, err error,
) {
	return ClaimPersonalInviteWithOptions(ctx, request)
}

// ClaimPersonalInviteWithOptions is ClaimPersonalInvite with claim options.
// Pass AllowGate(gate) to claim an invite gated by `gate` -- the gate stamped
// on the invite, else its Space's InviteGate; without it a gated invite is
// refused with ErrInviteGated before anything is written.
func ClaimPersonalInviteWithOptions(
	ctx facade.ContextWithUser, request ClaimPersonalInviteRequest, opts ...ClaimOption,
) (
	response ClaimPersonalInviteResponse, err error,
) {
	options := newClaimOptions(opts)
	if err = request.Validate(); err != nil {
		return
	}
	uid := ctx.User().GetUserID()
	try, err := inviteTries.Begin(ctx, request.InviteID, request.Pin)
	if err != nil {
		return
	}
	defer settle(try, &err, request.InviteID)

	// The invitee is not a space member yet, so the ordinary contactus worker's
	// membership gate must not run before the invite proof is checked (see
	// facade.SpaceAccessAuthorizedByCaller for the general contract). The
	// authenticated UID above is retained and still used for business logic;
	// this flow authorises the mutation by the invite ID + PIN inside the same
	// transaction.
	claimTxCtx := facade.SpaceAccessAuthorizedByCaller(ctx)
	err = contactusAccess.RunSpaceContactsTx(claimTxCtx, request.SpaceRequest,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session SpaceContactsSession) error {
			response.Space = session.Space()

			var member MemberContact
			if response.Invite, member, err = getPersonalInviteRecords(ctx, tx, session, request.SpaceID, request.InviteID); err != nil {
				return err
			}
			if err = validatePersonalInviteClaimProof(response.Invite, request.SpaceID, request.Pin, uid); err != nil {
				return err
			}
			// After the pin check, so the refusal reveals nothing to a caller
			// without the invite's proof; before any write, for both accept
			// and decline. "Wrong pin" and "gated" do differ, but a gated PIN
			// is too long to find that way (see gatedInvitePinDigits), while
			// checking the gate first would tell every caller it is gated.
			gate := effectiveInviteGate(response.Invite.Data.Gate, spaceInviteGate(response.Space))
			if err = validateInviteGate(gate, options); err != nil {
				return err
			}
			if options.authorityRequired {
				if options.currentAuthority == nil {
					return facade.ErrUnauthorized
				}
				var targetUserID string
				if brief := member.ContactBase(); brief != nil {
					targetUserID = brief.UserID
				}
				facts := ClaimAuthorityFacts{ClaimantID: uid, SpaceGate: spaceInviteGate(response.Space), InviteGate: response.Invite.Data.Gate, TargetUserID: targetUserID}
				if err = options.currentAuthority(ctx, tx, facts); err != nil {
					return err
				}
			}

			user := dbo4userus.NewUserEntry(uid)
			if err = dal4userus.GetUser(ctx, tx, user); err != nil {
				if !record.IsNotFound(err) {
					return err
				}
			}

			now := time.Now()

			var oldInviteStatus = response.Invite.Data.Status
			var newInviteStatus dbo4invitus.InviteStatus
			// A first acceptance may make the inviter the person's referrer.
			// Read now, before any write; the candidate is written last.
			var writeReferral JoinInviteReferralWriter
			if request.Operation == InviteClaimOperationAccept && oldInviteStatus != dbo4invitus.InviteStatusAccepted {
				if writeReferral, err = prepareJoinInviteReferral(ctx, tx, *response.Invite.Data, uid, now); err != nil {
					return err
				}
			}
			switch request.Operation {
			case InviteClaimOperationAccept:
				if newInviteStatus = dbo4invitus.InviteStatusAccepted; oldInviteStatus != newInviteStatus {
					var spaceMember *briefs4contactus.ContactBase
					grantedRole := response.Invite.Data.MemberRole
					if grantedRole == "" {
						// Every invite pending before InviteDbo.MemberRole existed --
						// and any invite that intentionally omits it -- keeps
						// granting exactly what it always granted.
						grantedRole = const4contactus.SpaceMemberRoleMember
					}
					// An invite may only be claimed onto a contact that is free to
					// receive it. Without this the claim silently TAKES OVER an
					// existing contact -- see validateClaimTargetIsClaimable.
					if err = validateClaimTargetIsClaimable(
						session, uid, response.Invite.Data.ToSpaceContactID); err != nil {
						return err
					}
					// The creation-side cap cannot reach invites minted before it
					// existed (MemberRole has been accepted verbatim since v0.63.0
					// and the deployed pin carries it), nor an inviter demoted
					// since minting. Re-check against the inviter's CURRENT roles.
					//
					// The role set checked is what the claimant will actually END
					// UP with -- the target contact's existing roles plus the
					// granted one -- not merely what the invite says it grants. An
					// invite granting nothing still confers `owner` when it points
					// at a contact that already carries `owner`.
					targetRoles := claimTargetContactRoles(session, response.Invite.Data.ToSpaceContactID)
					if err = CheckClientAssignedSpaceRoles(request.SpaceID, grantedRole); err != nil {
						return err
					}
					if err = CheckClientAssignedSpaceRoles(request.SpaceID, targetRoles...); err != nil {
						return err
					}
					if err = validateClaimedRoleSetStillGrantable(
						session, response.Invite.Data.FromUserID,
						targetRoles,
						grantedRole); err != nil {
						return err
					}
					// Nobody adds an authority-conferring role to their own contact:
					// the rule of a direct role edit (ValidateSpaceMemberRoleWrite)
					// holds for an inviter who claims their own invite.
					if response.Invite.Data.FromUserID == uid &&
						IsAuthorityConferringSpaceMemberRole(grantedRole) && !slices.Contains(targetRoles, grantedRole) {
						return ErrCannotElevateOwnContact
					}
					userSpaceBrief := user.Data.GetUserSpaceInfoByID(request.SpaceID)
					if grantsSpaceUserID(ctx, grantedRole) && userSpaceBrief != nil && userSpaceBrief.UserContactID != member.ID() {
						return fmt.Errorf("%w: user Space brief has another contact binding", facade.ErrForbidden)
					}
					// A repeated claim adds no role, so it can not give back one
					// that was taken away since.
					addsRoleToMember := userSpaceBrief != nil && grantsSpaceUserID(ctx, grantedRole) && !slices.Contains(targetRoles, grantedRole)
					membershipTransition := grantsSpaceUserID(ctx, grantedRole) && inviteRepairsMembership(session.Space().Data, user.Data, request.SpaceID, uid, member.ID())
					if spaceMember, err = updateContactusSpaceRecord(ctx, uid, response.Invite.Data.ToSpaceContactID, grantedRole, session, member); err != nil {
						return fmt.Errorf("failed to update space record: %w", err)
					}

					// Reuse the loaded native record: a fresh default wrapper loses the
					// prior binding/epochs and would misclassify a same-user replay.
					if err = updateMemberRecord(ctx, tx, request.SpaceID, uid, member, member.ContactBase(), spaceMember, membershipTransition); err != nil {
						return fmt.Errorf("failed to update space member record: %w", err)
					}

					if err = createOrUpdateUserRecord(ctx, tx, now, user, request, member, session, spaceMember, response.Invite, grantedRole); err != nil {
						return fmt.Errorf("failed to create or update user record: %w", err)
					}
					if addsRoleToMember {
						if err = updateUserSpaceRoles(ctx, tx, user, request.SpaceID, userSpaceBrief, spaceMember.Roles); err != nil {
							return err
						}
					}
				}
			case InviteClaimOperationDecline:
				newInviteStatus = dbo4invitus.InviteStatusDeclined
			}
			if newInviteStatus != oldInviteStatus {
				if err = updateInviteStatus(ctx, tx, uid, now, response.Invite, newInviteStatus); err != nil {
					return fmt.Errorf("failed to update invite record: %w", err)
				}
			}
			if err = runJoinInviteReferral(ctx, tx, writeReferral); err != nil {
				return fmt.Errorf("failed to record referral candidate: %w", err)
			}
			return err
		})
	return
}

// invitePinMatches compares PINs in constant time, so response timing does not
// help guess one digit at a time.
func invitePinMatches(stored, given string) bool {
	return subtle.ConstantTimeCompare([]byte(stored), []byte(given)) == 1
}

func validatePersonalInviteClaimProof(
	invite InviteEntry,
	spaceID coretypes.SpaceID,
	pin, userID string,
) error {
	if err := validatePersonalInviteClaimTarget(invite, spaceID); err != nil {
		return err
	}
	if !invitePinMatches(invite.Data.Pin, pin) {
		return ErrInvitePinDoesNotMatch
	}
	if (invite.Data.Status == dbo4invitus.InviteStatusAccepted ||
		invite.Data.Status == dbo4invitus.InviteStatusDeclined) &&
		invite.Data.To.UserID != userID {
		return ErrInviteClaimedByAnother
	}
	return nil
}

// contactIDFromSpaceContactID strips the "<spaceID>:" prefix that
// briefs4contactus.GetFullContactID adds, yielding the id used to key the
// space module's contacts map.
func contactIDFromSpaceContactID(toSpaceContactID string) string {
	return toSpaceContactID[strings.Index(toSpaceContactID, ":")+1:]
}

// claimTargetContactRoles returns the roles the invite's target contact ALREADY
// carries, which the claimant inherits wholesale on a successful claim
// (updateContactusSpaceRecord only ever adds to that set).
func claimTargetContactRoles(session SpaceContactsSession, toSpaceContactID string) []const4contactus.SpaceMemberRole {
	brief := session.Contacts()[contactIDFromSpaceContactID(toSpaceContactID)]
	if brief == nil {
		return nil
	}
	return brief.Roles
}

// validateClaimTargetIsClaimable refuses a claim that would TAKE OVER an
// existing contact rather than fill an empty one.
//
// updateContactusSpaceRecord writes the claimant's uid onto whatever contact
// the invite names, unconditionally, and keeps that contact's roles. Nothing
// upstream required the target to be unbound: the mint path only checks the
// contact EXISTS. So an ordinary member could mint a link invite naming the
// space OWNER's contact, claim it from a second account, and inherit the
// owner's contact -- roles and all -- while de-linking the real owner.
//
// contactus's own ensureSpaceMemberTx applies exactly these guards before
// binding a user to a contact; the invite claim path had none of them. The
// refusals here wrap ErrForbidden rather than ensureSpaceMemberTx's
// ErrBadRequest, because on this path they are authorisation decisions and
// should answer 403.
func validateClaimTargetIsClaimable(session SpaceContactsSession, uid, toSpaceContactID string) error {
	contactID := contactIDFromSpaceContactID(toSpaceContactID)
	brief := session.Contacts()[contactID]
	if brief == nil {
		// Not this guard's business: updateContactusSpaceRecord reports a
		// missing target contact with its own error.
		return nil
	}
	if brief.UserID != "" && brief.UserID != uid {
		return fmt.Errorf(
			"%w: the invited contact is already bound to another user", facade.ErrForbidden)
	}
	// "ANOTHER contact" is a question about the whole set, so ask it of the whole
	// set. session.GetContactBriefByUserID returns ONE map-random match, so a
	// claimant already bound to two contacts -- one of them the target -- was
	// admitted or refused by coin toss. Any binding other than the target is
	// disqualifying, whichever order the map happens to yield.
	for _, existingContactID := range contactIDsBoundToUserID(session, uid) {
		if existingContactID != contactID {
			return fmt.Errorf(
				"%w: the claiming user is already represented by another contact in this space",
				facade.ErrForbidden)
		}
	}
	return nil
}

func validatePersonalInviteClaimTarget(invite InviteEntry, spaceID coretypes.SpaceID) error {
	if invite.Data == nil || invite.Data.To == nil || invite.Data.SpaceID != spaceID {
		return ErrInviteSpaceDoesNotMatch
	}
	// The mass-invite type gate added on the CREATION side is not a gate at all
	// unless the claim side agrees: this path never looked at the type, so a
	// record of any type that happened to carry personal-claim proof was
	// claimable here. sneat-go's sportius adapter already checks the type on its
	// own claim path; this path was the outlier.
	//
	// "" is tolerated for records written before the field became mandatory.
	switch invite.Data.Type {
	case dbo4invitus.InviteTypePersonal, dbo4invitus.InviteTypePrivate, "":
		// claimable here
	default:
		return fmt.Errorf(
			"%w: invite of type %q cannot be claimed as a personal invite",
			facade.ErrForbidden, invite.Data.Type)
	}
	expectedContactID := briefs4contactus.GetFullContactID(spaceID, invite.Data.To.ContactID)
	if invite.Data.ToSpaceContactID != expectedContactID {
		return ErrInviteSpaceDoesNotMatch
	}
	return nil
}

func updateMemberRecord(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	uid string,
	member MemberContact,
	requestMember *briefs4contactus.ContactBase,
	spaceMember *briefs4contactus.ContactBase,
	membershipTransition ...bool,
) (err error) {
	// Native authority epochs change only for actual binding/membership
	// transitions. Reaccepting another invite for the same unchanged member
	// must not bypass a generation-scoped explicit admission revocation.
	base := member.ContactBase()
	// Capture provenance from scalar facts BEFORE any mutation. Epochs, time and
	// inviteRepairsMembership (which also covers root/user/module index repairs)
	// are write causes or observation metadata, never proof of a transition.
	before := contract4contactus.ContactAuthorityState{
		UserID: base.UserID,
		Status: string(base.Status),
		Member: slices.Contains(base.Roles, const4contactus.SpaceMemberRoleMember),
	}
	changed := (len(membershipTransition) > 0 && membershipTransition[0]) || base.UserID != uid || slices.Contains(base.Roles, const4contactus.SpaceMemberRoleMember) != slices.Contains(spaceMember.Roles, const4contactus.SpaceMemberRoleMember)
	updates := []update.Update{update.ByFieldName("userID", uid)}
	if changed {
		base.RotateAuthorityGenerations()
		updates = append(updates, update.ByFieldName("membershipGeneration", base.MembershipGeneration), update.ByFieldName("bindingGeneration", base.BindingGeneration))
	}
	base.UserID = uid

	member.ContactBase().Roles = slices.Clone(spaceMember.Roles)
	updates = append(updates, update.ByFieldName("roles", member.ContactBase().Roles))
	updates = updatePersonDetails(member.ContactBase(), requestMember, spaceMember, updates)
	if err = tx.Update(ctx, member.Key(), updates); err != nil {
		return err
	}
	if changed {
		after := contract4contactus.ContactAuthorityState{
			UserID: base.UserID,
			Status: string(base.Status),
			Member: slices.Contains(base.Roles, const4contactus.SpaceMemberRoleMember),
		}
		event, e := eventdal.NewAuthorityEventRecord(contract4contactus.ContactAuthorityEvent{V: 1, SpaceID: string(spaceID), ContactID: member.ID(), UserID: base.UserID, MembershipGeneration: base.MembershipGeneration, BindingGeneration: base.BindingGeneration, Status: string(base.Status), Member: after.Member, TransitionKind: contract4contactus.ClassifyContactAuthorityTransition(&before, after), ObservedAt: time.Now().UTC()})
		if e != nil {
			return e
		}
		if err = tx.Insert(ctx, event); err != nil {
			return err
		}
	}
	return err
}

// nonSpaceMemberRoles enumerates the const4contactus.SpaceMemberRole values a
// personal invite may grant WITHOUT making the claimant a user OF THE SPACE --
// that is, without appending their uid to space.userIDs.
//
// space.userIDs is not a display-only membership list, it is the fleet's
// Firestore read gate. The deployed rule (sneat-firebase/firebase/firestore.rules)
// is
//
//	match /spaces/{space}/{document=**} {
//	    allow list, read: if isSpaceItemGrantedToUser(database, space);
//	}
//
// and isSpaceItemGrantedToUser is satisfied by
// `request.auth.uid in get(/databases/$(database)/documents/spaces/$(space)).data.userIDs`.
// So every uid in space.userIDs can read the ENTIRE space subtree: every module
// document, every contact, every child collection. The backend applies the same
// list as its own authorisation gate (dal4spaceus.authorizeSpaceAccess).
//
// That is precisely what the founder ruling of 2026-08-19 forbids for a
// customer: "the invitee is added as a customer, never a member" -- on a venue
// Space, member means employee and can manage venue content, so a player
// invited to a venue must not be handed read of the venue's whole subtree.
//
// This list is deliberately minimal. Every other role -- member, owner, admin,
// creator, contributor, adult, child, ex-member, spectator, excluded -- keeps
// today's behaviour, and so does any value not in const4contactus's well-known
// set (see grantsSpaceUserID). Widening authorisation is a founder decision;
// narrowing it by guessing at a role's semantics is not.
var nonSpaceMemberRoles = []const4contactus.SpaceMemberRole{
	const4contactus.SpaceMemberRoleCustomer,
}

// grantsSpaceUserID reports whether claiming an invite that grants `role`
// should append the claimant to space.userIDs (see nonSpaceMemberRoles for
// what that field actually authorises).
//
// It fails SAFE towards the historical behaviour: anything not explicitly
// listed in nonSpaceMemberRoles is added exactly as it was before this
// function existed. A role that is not even a well-known const4contactus role
// is ambiguous by definition, so it too keeps the old behaviour -- but it is
// logged, because silently widening OR silently narrowing access on a value
// nobody has reasoned about is how this defect happened in the first place.
func grantsSpaceUserID(ctx context.Context, role const4contactus.SpaceMemberRole) bool {
	if slices.Contains(nonSpaceMemberRoles, role) {
		return false
	}
	if !slices.Contains(const4contactus.SpaceMemberWellKnownRoles, role) {
		logus.Warningf(ctx,
			"invite grants space member role %q which is not a well-known const4contactus role;"+
				" keeping the historical behaviour and adding the claimant to space.userIDs"+
				" (which grants read of the whole space subtree)."+
				" If this role must not grant that, add it to facade4invitus.nonSpaceMemberRoles.",
			role)
	}
	return true
}

// appendSpaceModuleUserID lists the claimant on the contactus MODULE document's
// own userIDs, when the granted role says they may be listed there.
//
// # Why this is gated
//
// The module document's userIDs is a SECOND read gate, independent of the
// space's. firestore.rules:95-96 is
//
//	match /spaces/{space}/{document=**} {
//	    allow list, read: if isUserListedOnDoc() || isSpaceMember(database, space);
//	}
//
// and isUserListedOnDoc() is satisfied by `"userIDs" in resource.data &&
// request.auth.uid in resource.data.userIDs` -- the userIDs of the document
// BEING READ. So a uid listed on /spaces/{S}/ext/contactus can read that
// document, which holds the space's entire contact roster: every member's
// names, dates of birth, avatars, roles, and Firebase UIDs.
//
// That is the same exposure the founder ruling of 2026-08-19 withholds from a
// customer at the space level, so it is decided by the same predicate. Using
// grantsSpaceUserID here rather than a second table is the point: a role that
// is "not a space user" for one read gate and "a space user" for the other is
// the drift this package exists to prevent.
//
// Before the fix below, the update was silently dropped for EVERY role, so a
// customer was never listed. Gating keeps that true for customers -- their
// exposure is unchanged from production -- while members, the actual defect,
// start being persisted.
//
// # Why the update is derived from STATE, not from the return value
//
// AddSpaceModuleUserID is IDEMPOTENT. The adapter forwards to
// dbmodels.WithUserIDs.AddUserID (sneat-go-core@v0.67.4
// models/dbmodels/with_user_ids.go:39-45), which returns nil when the uid is
// ALREADY in the list and otherwise mutates the list and returns the update.
//
// The original defect was calling it twice and appending only the second
// result: call 1 mutated and threw its update away, call 2 returned nil, and
// the userIDs field update was NEVER queued.
//
// Appending the FIRST call's result fixes the single-attempt case but not a
// retried transaction, because the DBO outlives the attempt. dal4spaceus
// rebuilds ModuleSpaceWorkerParams -- and so a fresh SpaceModuleUpdates slice --
// inside the transaction callback, but the DBO it wraps is the `data` argument,
// evaluated ONCE outside the transaction by the caller
// (dal4contactus.RunContactusSpaceWorker passes new(ContactusSpaceDbo)) and
// reused for every attempt (spaceus/dal4spaceus/module_space_worker.go:144-147
// and :59-71). So on attempt 2 the uid is still in the in-memory slice from
// attempt 1, AddUserID returns nil, and the update is dropped again -- the
// original defect, reappearing under contention.
//
// The re-read does not rescue it: dalgo2firestore's getter is ds.DataTo(p),
// which only sets fields PRESENT in the stored document, and UserIDs carries
// `firestore:"userIDs,omitempty"`. Documents missing the field are exactly the
// population this repair exists for.
//
// So the mutation is taken from the call and the WRITE is taken from the
// resulting state. Discarding the return value is deliberate here and is the
// opposite of the original defect: it is a change INDICATOR, and this code must
// not depend on whether the change happened during this attempt or an earlier
// one. Writing the whole array when it is already correct is a harmless
// same-value write; not writing it is the bug.
//
// # Invariant: CALL THIS AT MOST ONCE PER TRANSACTION ATTEMPT
//
// The trade for retry-safety is that the write is now unconditional, so two
// calls in one attempt queue "userIDs" twice, and Firestore refuses a duplicate
// field path in one update set (DocumentRef.Update -> checkNoDupOrPrefix)
// before any RPC. The old result-derived form was self-suppressing on a second
// call and hid this; it also hid the retry drop, which is the worse of the two.
// TestAppendSpaceModuleUserIDIsOnceCallPerAttempt makes the invariant
// executable rather than merely stated.
func appendSpaceModuleUserID(
	ctx context.Context,
	session SpaceContactsSession,
	uid string,
	role const4contactus.SpaceMemberRole,
) {
	if !grantsSpaceUserID(ctx, role) {
		return
	}
	session.AddSpaceModuleUserID(uid)
	session.AppendSpaceModuleUpdates(
		update.ByFieldName("userIDs", session.SpaceModuleUserIDs()))
}

// updateContactusSpaceRecord grants `role` to the invitee's contact-in-space
// record. Callers MUST pass an explicit role -- there is no implicit default
// here -- so the "unspecified invite still grants member" fallback stays a
// single, visible decision at the call site (ClaimPersonalInvite) rather than
// being duplicated or silently re-decided inside this function.
//
// The role also decides whether the claimant joins space.userIDs at all: see
// grantsSpaceUserID and nonSpaceMemberRoles. A non-member role still gets the
// full contact linkage (contact.userID on both the document and the brief), so
// the claim completes and clients show the invitee as joined rather than
// pending -- it just does not get space-wide read.
func updateContactusSpaceRecord(
	ctx context.Context,
	uid, memberID, role string,
	session SpaceContactsSession,
	requestMember MemberContact,
) (spaceMember *briefs4contactus.ContactBase, err error) {
	if uid == "" {
		panic("required parameter `uid` is empty string")
	}
	if role == "" {
		panic("required parameter `role` is empty string")
	}

	inviteToMemberID := memberID[strings.Index(memberID, ":")+1:]
	for contactID, m := range session.Contacts() {
		if contactID == inviteToMemberID {
			m.UserID = uid
			session.AddContact(contactID, m)
			//request.ContactID.Roles = m.Roles
			//m = request.ContactID
			m.UserID = uid
			spaceMember = &briefs4contactus.ContactBase{
				ContactBrief: *m,
			}
			//space.Members[i] = m
			updatePersonDetails(spaceMember, requestMember.ContactBase(), spaceMember, nil)
			appendSpaceModuleUserID(ctx, session, uid, role)
			// The brief in the module document is what clients watch: without
			// this field update the invitee stayed "not joined yet" in every
			// members list even though the claim succeeded (the contact DOC
			// got its userID via updateMemberRecord, the BRIEF did not).
			session.AppendSpaceModuleUpdates(
				update.ByFieldPath([]string{"contacts", contactID, "userID"}, uid))
			if m.AddRole(role) {
				session.AppendSpaceModuleUpdates(
					update.ByFieldPath([]string{"contacts", contactID, "roles"}, m.Roles))
			}
			// The returned value was copied before AddRole could grow the slice.
			spaceMember.Roles = slices.Clone(m.Roles)
			break
		}
	}
	if spaceMember == nil {
		return spaceMember, fmt.Errorf("space member is not found by inviteToMemberID=%s", inviteToMemberID)
	}

	if grantsSpaceUserID(ctx, role) && !session.Space().Data.HasUserID(uid) {
		session.AppendSpaceUpdates(session.Space().Data.AddUserID(uid)...)
	}
	return spaceMember, err
}

func createOrUpdateUserRecord(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	user dbo4userus.UserEntry,
	request ClaimPersonalInviteRequest,
	member MemberContact,
	session SpaceContactsSession,
	spaceMember *briefs4contactus.ContactBase,
	invite InviteEntry,
	grantedRole const4contactus.SpaceMemberRole,
) (err error) {
	if spaceMember == nil {
		panic("spaceMember == nil")
	}

	// READ GATE 2. The claimant's user record is the SUBJECT side of the
	// deployed Firestore catch-all rule
	//
	//	match /{document=**} { allow list, read: if isGrantedToSpaceUser(db); }
	//
	// which grants read whenever a document's own spaceIDs intersects
	// users/{uid}.spaceIDs. Firestore ORs across every matching rule, so
	// keeping a non-member out of spaces/{S}.userIDs (gate 1, PR #186) does NOT
	// close this one -- and the two gates cover different data, since schoolus's
	// Enrolment/Class/Attendance/Grade carry their own spaceIDs while
	// contactus's ContactDbo does not.
	//
	// So a non-member role must leave NO trace on the user record.
	// SetSpaceBrief is skipped ENTIRELY rather than suppressing just its
	// spaceIDs append: it writes spaces.{S} and spaceIDs together and
	// validateSpaces() requires their cardinality to match, so a partial
	// suppression would fail Validate() and error the whole claim. (Relaxing
	// that invariant fleet-wide was considered and rejected -- it is
	// load-bearing in five other readers.)
	//
	// grantsSpaceUserID is deliberately the SAME predicate gate 1 uses, so the
	// two cannot drift: a role that does not make you a user OF the space must
	// not put the space on your user record either.
	//
	// Consequence, accepted by design: the holder does not get
	// users/{uid}.spaces.{S}, so they do not appear in a member-space switcher
	// -- correct, they are not a member -- and the home-Space mirror becomes the
	// authoritative record that the grant exists.
	registersSpaceOnUser := grantsSpaceUserID(ctx, grantedRole)

	existingUser := user.Record.Exists()
	if existingUser && registersSpaceOnUser {
		// Idempotence for a MEMBER re-claim. A non-member claim writes no
		// brief, so this key does not exist for it; its idempotence comes from
		// the invite's own status instead -- ClaimPersonalInvite skips this
		// whole block once the invite is `accepted` -- and from every write
		// below being individually idempotent.
		spaceInfo := user.Data.GetUserSpaceInfoByID(request.SpaceID)
		if spaceInfo != nil {
			return nil
		}
	}

	var spaceBriefUpdates []update.Update
	if registersSpaceOnUser {
		userSpaceInfo := dbo4userus.UserSpaceBrief{
			SpaceBrief:    session.Space().Data.SpaceBrief,
			UserContactID: member.ID(),
			Roles:         slices.Clone(spaceMember.Roles),
		}
		if err = userSpaceInfo.Validate(); err != nil {
			return fmt.Errorf("invalid user space info: %w", err)
		}
		spaceBriefUpdates = user.Data.SetSpaceBrief(request.SpaceID, &userSpaceInfo)
	}
	if existingUser {
		userUpdates := spaceBriefUpdates
		userUpdates = updatePersonDetails(&user.Data.ContactBase, member.ContactBase(), spaceMember, userUpdates)
		if err = user.Data.Validate(); err != nil {
			return dbo4userus.InvalidRecordError("user record prepared for update is not valid", user.ID, err)
		}
		if len(userUpdates) == 0 {
			// A non-member claim onto a user whose person details are already
			// complete leaves nothing to write. dal rejects an empty update.
			return nil
		}
		if err = tx.Update(ctx, user.Key, userUpdates); err != nil {
			return fmt.Errorf("failed to update user record: %w", err)
		}
	} else { // New user record
		user.Data.CreatedAt = now
		user.Data.Created.Client = request.RemoteClient
		user.Data.Type = briefs4contactus.ContactTypePerson
		user.Data.Names = member.ContactBase().Names
		if user.Data.Names.IsEmpty() {
			user.Data.Names = spaceMember.Names
		}
		updatePersonDetails(&user.Data.ContactBase, member.ContactBase(), spaceMember, nil)
		if user.Data.Gender == "" {
			user.Data.Gender = "unknown"
		}
		if user.Data.CountryID == "" {
			user.Data.CountryID = with.UnknownCountryID
		}
		if len(member.Emails()) > 0 {
			user.Data.Emails = member.Emails()
		}
		if len(member.Phones()) > 0 {
			user.Data.Phones = member.Phones()
		}
		if err = user.Data.Validate(); err != nil {
			return dbo4userus.InvalidRecordError("user record prepared for insert is not valid", user.ID, err)
		}
		if err = tx.Insert(ctx, user.Record); err != nil {
			return fmt.Errorf("failed to insert user record: %w", err)
		}
	}
	return err
}

// updateUserSpaceRoles copies the roles of a member's contact, which an invite
// has just extended, to their brief of the Space in the user record. Commands
// such as archiving and deleting a Space read the caller's authority there, so
// a member whom an invite makes an owner needs the role in both places.
func updateUserSpaceRoles(
	ctx context.Context, tx dal.ReadwriteTransaction,
	user dbo4userus.UserEntry, spaceID coretypes.SpaceID, spaceBrief *dbo4userus.UserSpaceBrief, roles []string,
) error {
	spaceBrief.Roles = slices.Clone(roles)
	if err := user.Data.Validate(); err != nil {
		return dbo4userus.InvalidRecordError("user record prepared for update is not valid", user.ID, err)
	}
	if err := tx.Update(ctx, user.Key, []update.Update{
		update.ByFieldPath([]string{"spaces", string(spaceID), "roles"}, spaceBrief.Roles),
	}); err != nil {
		return fmt.Errorf("failed to update the member's roles in the user record: %w", err)
	}
	return nil
}

func updatePersonDetails(personContact *briefs4contactus.ContactBase, member *briefs4contactus.ContactBase, spaceMember *briefs4contactus.ContactBase, updates []update.Update) []update.Update {
	if member.Names != nil {
		if personContact.Names == nil {
			personContact.Names = new(person.NameFields)
		}
		if personContact.Names.FirstName == "" {
			name := member.Names.FirstName
			if name == "" {
				name = spaceMember.Names.FirstName
			}
			if name != "" {
				personContact.Names.FirstName = name
				if updates != nil {
					updates = append(updates, update.ByFieldName("name.first", name))
				}
			}
		}
		if personContact.Names.LastName == "" {
			name := member.Names.LastName
			if name == "" {
				name = spaceMember.Names.LastName
			}
			if name != "" {
				personContact.Names.LastName = name
				if updates != nil {
					updates = append(updates, update.ByFieldName("name.last", name))
				}
			}
		}
		if personContact.Names.FullName == "" {
			name := member.Names.FullName
			if name == "" {
				name = spaceMember.Names.FullName
			}
			if name != "" {
				personContact.Names.FullName = name
				if updates != nil {
					updates = append(updates, update.ByFieldName("name.full", name))
				}
			}
		}
	}
	if personContact.Gender == "" || personContact.Gender == "unknown" {
		gender := member.Gender
		if gender == "" || gender == "unknown" {
			gender = spaceMember.Gender
		}
		if gender == "" {
			gender = "unknown"
		}
		if personContact.Gender == "" || gender != "unknown" {
			personContact.Gender = member.Gender
			if updates != nil {
				updates = append(updates, update.ByFieldName("gender", gender))
			}
		}
	}
	return updates
}

// validateInviteIsClaimableAsPersonal reports whether a loaded invite record may
// be claimed through the PERSONAL claim path at all.
//
// It is deliberately cheap and total: it inspects only the record's own shape,
// so it can run before any related record is loaded and before any field of
// `To` is touched. See getPersonalInviteRecords for why that ordering is the
// whole point.
//
// "" is tolerated for records written before the type field became mandatory.
func validateInviteIsClaimableAsPersonal(invite InviteEntry) error {
	if invite.Data == nil {
		return ErrInviteSpaceDoesNotMatch
	}
	switch invite.Data.Type {
	case dbo4invitus.InviteTypePersonal, dbo4invitus.InviteTypePrivate, "":
		// claimable here
	default:
		return fmt.Errorf(
			"%w: invite of type %q cannot be claimed as a personal invite",
			facade.ErrForbidden, invite.Data.Type)
	}
	if invite.Data.To == nil {
		// A personal invite always carries `to`; a record without it is not a
		// claim target, and saying so is better than dereferencing it.
		return ErrInviteSpaceDoesNotMatch
	}
	return nil
}

// inviteRepairsMembership checks every reciprocal proof the native claim may
// restore. Matching ID arrays alone do not prove the user-to-contact binding.
func inviteRepairsMembership(space *dbo4spaceus.SpaceDbo, user *dbo4userus.UserDbo, spaceID coretypes.SpaceID, uid, contactID string) bool {
	brief := user.GetUserSpaceInfoByID(spaceID)
	return !slices.Contains(space.UserIDs, uid) || !slices.Contains(user.SpaceIDs, string(spaceID)) || brief == nil || brief.UserContactID != contactID
}

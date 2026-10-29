package facade4invitus

import (
	"context"
	"fmt"
	"net/mail"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/models/dbprofile"
	"github.com/strongo/random"
	"github.com/strongo/validation"
)

func invitesParentKey() *record.Key { return record.NewKeyWithID("ext", "invitus") }

func NewInviteKey(inviteID string) *record.Key {
	return record.NewKeyWithParentAndID(invitesParentKey(), InvitesCollection, inviteID)
}

func NewInviteKeyWithoutID() *record.Key {
	return record.NewIncompleteKey(InvitesCollection, reflect.String, invitesParentKey())
}

var randomPinCode = func() string {
	return random.Digits(4)
}

// FailedToSendEmail error message
const FailedToSendEmail = "failed to send email"

func createInviteToContactTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	uid string,
	remoteClient dbmodels.RemoteClientInfo,
	spaceID coretypes.SpaceID,
	space *dbo4invitus.InviteSpace,
	from dbo4invitus.InviteFrom,
	to dbo4invitus.InviteTo,
	composeOnly bool,
	message string,
	toAvatar *dbprofile.Avatar,
	// memberRole is the const4contactus.SpaceMemberRole granted to the
	// invitee's contact-in-space record when this invite is claimed (see
	// facade4invitus.updateContactusSpaceRecord). Empty preserves today's
	// behaviour (a claim grants const4contactus.SpaceMemberRoleMember). A
	// caller inviting a player passes "customer" so the invitee is added as
	// a customer, never a member (founder ruling, 2026-08-19).
	memberRole string,
	// gate is the Space's invite gate (dbo4spaceus.SpaceDbo.InviteGate),
	// stamped on the invite. Empty keeps it claimable by every claim path.
	gate string,
) (invite InviteEntry, err error) {
	if space != nil {
		if err = space.Validate(); err != nil {
			err = fmt.Errorf("parameter 'space' is not valid: %w", err)
			return
		}
	}
	if err = to.Validate(); err != nil {
		err = fmt.Errorf("parameter 'to' is not valid: %w", err)
		return
	}
	if err = from.Validate(); err != nil {
		err = fmt.Errorf("parameter 'from' is not valid: %w", err)
		return
	}
	if spaceID == "" {
		err = validation.NewErrRecordIsMissingRequiredField("space.InviteID")
		return
	}
	if space != nil {
		canonicalSpaceType := coretypes.CanonicalSpaceType(space.Type)
		if space.Title != "" && (canonicalSpaceType == coretypes.SpaceTypeFamily || canonicalSpaceType == coretypes.SpaceTypePersonal) {
			space.Title = ""
		}
	}

	var toAddress *mail.Address
	if to.Address != "" {
		toAddress, err = mail.ParseAddress(to.Address)
		if err != nil {
			err = fmt.Errorf("failed to parse to.Address: %w", err)
			return
		}
	}
	var toAddressLower string
	if toAddress != nil {
		toAddressLower = strings.ToLower(toAddress.Address)
	}
	from.UserID = uid
	inviteDbo := &dbo4invitus.InviteDbo{
		Status:     dbo4invitus.InviteStatusPending,
		Pin:        randomPinCode(),
		SpaceID:    spaceID,
		FromUserID: uid,
		InviteBase: dbo4invitus.InviteBase{
			Type:    "personal",
			Channel: to.Channel,
			From:    from, // TODO: get user email
			To: &dbo4invitus.InviteTo{
				InviteContact: to.InviteContact,
			},
			ComposeOnly: composeOnly,
		},
		CreatedAt: time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: remoteClient,
		},
		Space:   space,
		Message: message,
		Roles:   []string{"contributor"}, Address: toAddressLower,
		ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, to.ContactID),
		ToAvatar:         toAvatar,
		MemberRole:       memberRole,
		Gate:             gate,
	}
	if err = inviteDbo.Validate(); err != nil {
		err = fmt.Errorf("personal invite record data are not valid: %w", err)
		return
	}

	var inviteKey *record.Key
	inviteKey, _ = record.NewKeyWithOptions(InvitesCollection, record.WithParentKey(invitesParentKey()), dal.WithRandomStringID(dal.RandomLength(6)))
	inviteRecord := record.NewRecordWithData(inviteKey, inviteDbo)
	//invite.ID = randomInviteID()
	//inviteKey := NewInviteKey(invite.ID)
	//inviteRecord := record.NewRecordWithData(inviteKey, personalInvite)

	if err = tx.Insert(ctx, inviteRecord); err != nil {
		err = fmt.Errorf("failed to insert a new invite record into database: %w", err)
		return
	}
	invite = NewInviteEntryWithDbo(inviteKey.ID.(string), inviteDbo)
	return
}

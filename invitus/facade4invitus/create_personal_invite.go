package facade4invitus

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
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
	"github.com/strongo/validation"
)

func invitesParentKey() *record.Key { return record.NewKeyWithID("ext", "invitus") }

func NewInviteKey(inviteID string) *record.Key {
	return record.NewKeyWithParentAndID(invitesParentKey(), InvitesCollection, inviteID)
}

func NewInviteKeyWithoutID() *record.Key {
	return record.NewIncompleteKey(InvitesCollection, reflect.String, invitesParentKey())
}

// typedInvitePinDigits is the PIN length of an invite whose PIN a person may read
// from an email or SMS and type in.
const typedInvitePinDigits = 4

// longInvitePinDigits is the PIN length of an invite that is opened from a link,
// never typed, so its PIN can be long enough that guessing it through an
// unauthenticated route is hopeless: 10^18 values, where 4 digits fall to 10,000
// requests. It stays within what join_info's strconv.Atoi parses on 64-bit (19
// digits can overflow int64).
const longInvitePinDigits = 18

// invitePinEntropy is crypto/rand, a seam for tests. PINs must not come from
// strongo/random: it is math/rand seeded with the start time, so an inviter who
// sees their own PIN could recover the seed and predict the next ones.
var invitePinEntropy io.Reader = rand.Reader

func randomInvitePin(digits int) (string, error) {
	n, err := rand.Int(invitePinEntropy, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(digits)), nil))
	if err != nil {
		return "", fmt.Errorf("failed to generate an invite PIN: %w", err)
	}
	return fmt.Sprintf("%0*d", digits, n), nil
}

// NewLinkInvitePin mints a long PIN for an invite that is opened from a link.
// Code outside this package that mints invites must use it rather than
// strongo/random.
func NewLinkInvitePin() (string, error) {
	return randomInvitePin(longInvitePinDigits)
}

// requiresLongInvitePin reports whether an invite must carry a long PIN. Only an
// ungated email or SMS invite shows a PIN somebody may type; a gated invite and
// every link channel are opened from the link.
func requiresLongInvitePin(gate string, channel dbo4invitus.InviteChannel) bool {
	return gate != "" || (channel != "email" && channel != "sms")
}

// newInvitePin mints the PIN for an invite carrying `gate`, sent over `channel`.
func newInvitePin(gate string, channel dbo4invitus.InviteChannel) (string, error) {
	if requiresLongInvitePin(gate, channel) {
		return NewLinkInvitePin()
	}
	return randomInvitePin(typedInvitePinDigits)
}

// isInvitePinStrongEnough reports whether an existing invite's PIN meets what
// `gate` and `channel` require, so a short PIN minted before its Space was gated
// (or before these PINs were long) is not handed out again.
func isInvitePinStrongEnough(pin, gate string, channel dbo4invitus.InviteChannel) bool {
	return !requiresLongInvitePin(gate, channel) || isLongInvitePin(pin)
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
	var pin string
	if pin, err = newInvitePin(gate, to.Channel); err != nil {
		return
	}
	inviteDbo := &dbo4invitus.InviteDbo{
		Status:     dbo4invitus.InviteStatusPending,
		Pin:        pin,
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

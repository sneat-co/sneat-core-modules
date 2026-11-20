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
	"github.com/strongo/random"
	"github.com/strongo/validation"
)

func invitesParentKey() *record.Key { return record.NewKeyWithID("ext", "invitus") }

// NewInvitesRef is the invites collection, ext/invitus/invites.
func NewInvitesRef() dal.CollectionRef {
	return dal.NewCollectionRef(InvitesCollection, "i", invitesParentKey())
}

func NewInviteKey(inviteID string) *record.Key {
	return record.NewKeyWithParentAndID(invitesParentKey(), InvitesCollection, inviteID)
}

func NewInviteKeyWithoutID() *record.Key {
	return record.NewIncompleteKey(InvitesCollection, reflect.String, invitesParentKey())
}

var randomPinCode = func() string {
	return random.Digits(4)
}

// gatedInvitePinDigits is the PIN length of a product-gated invite. A gated
// invite is opened from a link, never typed, so its PIN can be long enough that
// guessing it through an unauthenticated route is hopeless: 10^18 values, where
// 4 digits fall to 10,000 requests. It stays within what join_info's strconv.Atoi
// parses on 64-bit (19 digits can overflow int64).
const gatedInvitePinDigits = 18

// gatedInvitePinValues is the number of distinct gated PINs, 10^18.
var gatedInvitePinValues = new(big.Int).Exp(big.NewInt(10), big.NewInt(gatedInvitePinDigits), nil)

// gatedInvitePinEntropy is crypto/rand, a seam for tests. Gated PINs must not
// come from strongo/random: it is math/rand seeded with the start time, so an
// inviter who sees their own PIN could recover the seed and predict the next ones.
var gatedInvitePinEntropy io.Reader = rand.Reader

// newInvitePin mints the PIN for an invite carrying `gate`. Ungated invites keep
// the short PIN that a person can type.
func newInvitePin(gate string) (string, error) {
	if gate == "" {
		return randomPinCode(), nil
	}
	n, err := rand.Int(gatedInvitePinEntropy, gatedInvitePinValues)
	if err != nil {
		return "", fmt.Errorf("failed to generate a gated invite PIN: %w", err)
	}
	return fmt.Sprintf("%0*d", gatedInvitePinDigits, n), nil
}

// isInvitePinStrongEnough reports whether an existing invite's PIN meets what
// `gate` requires, so a short PIN minted before its Space was gated (or before
// gated PINs were long) is not handed out again.
func isInvitePinStrongEnough(pin, gate string) bool {
	return gate == "" || len(pin) >= gatedInvitePinDigits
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
	if pin, err = newInvitePin(gate); err != nil {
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

package referral4invitus

import (
	"fmt"
	"strconv"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// ErrReferralLinkVoided is returned for a referral link an administrator
// revoked (or that expired): its stable ID cannot be minted again.
var ErrReferralLinkVoided = fmt.Errorf("%w: this referral link is no longer active", facade.ErrForbidden)

// Mint returns the signed-in person's referral code for productID: a stable,
// PIN-less Invitus mass invite of type "referral". It needs no new storage:
// the invite lives in ext/invitus/invites/{code}, and minting again replays
// the same record (1 write only the first time). dbo4invitus.CodeRules has the
// length of the code for each product. A person who already has a link keeps it,
// also when it has another length. When it was ended, there is no new one in its
// place, so ending the one link ends them all.
type Mint = func(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (code string, err error)

// referralCodes bounds the codes of one link. Only the first is used, unless
// another invite already has it.
const referralCodes = 5

// linkCodes are the codes of the link of a person. There is one long ID.
func linkCodes(key []byte, productID, uid string) facade4invitus.InviteCodes {
	return facade4invitus.InviteCodes{
		Rule: codeRuleOf(productID, dbo4invitus.TargetTypeReferral), Max: referralCodes,
		Of: func(length, n int) string {
			switch {
			case length != dbo4invitus.LongInviteIDLength:
				return dbo4invitus.DerivedCode(key, length, dbo4invitus.TargetTypeReferral, productID, uid, strconv.Itoa(n))
			case n == 0:
				return InviteID(key, productID, uid)
			}
			return ""
		},
	}
}

// codeRuleOf is a seam for tests.
var codeRuleOf = dbo4invitus.CodeRuleOf

// NewMint builds the mint over cfg (only the key and products are used).
func NewMint(cfg Config) (Mint, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return func(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (string, error) {
		if !cfg.hasProduct(productID) {
			return "", fmt.Errorf("%w: unknown referral product", facade.ErrBadRequest)
		}
		uid := ctx.User().GetUserID()
		invite := dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{
				Type: dbo4invitus.InviteTypeMass, Channel: "link",
				From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: uid}},
			},
			FromUserID: uid,
			Status:     dbo4invitus.InviteStatusPending,
			TargetType: dbo4invitus.TargetTypeReferral,
			TargetIDs:  []string{productID, uid},
			CreatedAt:  time.Now().UTC().Truncate(time.Microsecond),
		}
		resp, err := facade4invitus.CreateMassInviteOnce(ctx, linkCodes(cfg.IDKey, productID, uid), facade4invitus.CreateMassInviteRequest{Invite: invite}, remote)
		if err != nil {
			return "", err
		}
		if facade4invitus.InviteEnded(*resp.Invite.Data, time.Now()) {
			return "", ErrReferralLinkVoided
		}
		return resp.Invite.ID, nil
	}, nil
}

package referral4invitus

import (
	"fmt"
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
// the same record (1 read; 1 write only the first time).
type Mint = func(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (code string, err error)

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
		code := InviteID(cfg.IDKey, productID, uid)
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
		resp, err := facade4invitus.CreateMassInviteWithID(ctx, code, facade4invitus.CreateMassInviteRequest{Invite: invite}, remote)
		if err != nil {
			return "", err
		}
		switch resp.Invite.Data.Status {
		case dbo4invitus.InviteStatusRevoked, dbo4invitus.InviteStatusExpired:
			return "", ErrReferralLinkVoided
		}
		return code, nil
	}, nil
}

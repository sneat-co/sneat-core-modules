package facade4wallet

import (
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// GrantInviteGiftTx grants an Invitus invite's money gift as a promo credit
// inside the caller's claim transaction. It satisfies
// facade4invitus.InviteGiftGranter.
//
// A replay (the user already received this invite's gift) is a successful
// no-op returning (nil, nil). Otherwise it returns an after-commit callback
// that logs any expired promo credits pruned during the grant.
func GrantInviteGiftTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	grant contract4invitus.InviteGiftGrant,
) (afterCommit func(), err error) {
	if grant.UserID != "" && grant.UserID != ctx.User().GetUserID() {
		return nil, fmt.Errorf("invite gift user %q does not match context user %q", grant.UserID, ctx.User().GetUserID())
	}
	var (
		userID string
		result GrantPromoCreditResult
	)
	err = dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		userID = params.User.ID
		var grantErr error
		result, grantErr = GrantPromoCreditTx(ctx, tx, params, GrantPromoCreditRequest{
			Product:        dbo4wallet.ProductSneat, // invite gifts are general Sneat money
			Currency:       grant.Currency,
			Amount:         grant.AmountMinor,
			Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: grant.InviteID},
			ExpiresAt:      grant.ExpiresAt,
			IdempotencyKey: grant.IdempotencyKey(),
		})
		return grantErr
	})
	if errors.Is(err, ErrAlreadyProcessed) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return func() {
		logPrunedPromoCredits(ctx, userID, result.PrunedPromoCredits)
	}, nil
}

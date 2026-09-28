package facade4userus

import (
	"github.com/crediterra/money"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func SetLastCurrency(ctx facade.ContextWithUser, currencyCode money.CurrencyCode) (err error) {
	return dal4userus.RunUserWorker(ctx, true,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
			return setLastCurrency(userWorkerParams, currencyCode)
		})
}

func setLastCurrency(params *dal4userus.UserWorkerParams, currencyCode money.CurrencyCode) (err error) {
	if params.UserUpdates, err = params.User.Data.SetLastCurrency(currencyCode); err != nil {
		return err
	}
	if len(params.UserUpdates) > 0 {
		params.User.Record.MarkAsChanged()
	}
	return
}

package facade4userus

import (
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func SetUserPreferredLocale(ctx facade.ContextWithUser, localeCode5 string) (err error) {
	return dal4userus.RunUserWorker(ctx, true,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *dal4userus.UserWorkerParams) (err error) {
			user := userWorkerParams.User
			if user.Data.PreferredLocale != localeCode5 {
				if userWorkerParams.UserUpdates, err = user.Data.SetPreferredLocale(localeCode5); err != nil {
					return err
				}
				if len(userWorkerParams.UserUpdates) > 0 {
					user.Record.MarkAsChanged()
				}
			}
			return err
		})
}

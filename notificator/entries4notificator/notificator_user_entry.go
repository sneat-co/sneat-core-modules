package entries4notificator

import (
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
)

type NotificatorUserEntry = dalrecord.DataWithID[string, *models4notificator.NotificatorUserDbo]

func newNotificatorUserKey(userID string) *dalrecord.Key {
	extKey := dalrecord.NewKeyWithID("ext", const4notificator.ExtensionID)
	return dalrecord.NewKeyWithParentAndID(extKey, models4notificator.NotificatorUsersCollection, userID)
}

func NewNotificatorUserEntry(userID string) dalrecord.DataWithID[string, *models4notificator.NotificatorUserDbo] {
	key := newNotificatorUserKey(userID)
	return dalrecord.NewDataWithID(key.ID.(string), key, new(models4notificator.NotificatorUserDbo))
}

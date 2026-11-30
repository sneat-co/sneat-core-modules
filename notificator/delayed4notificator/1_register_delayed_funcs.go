package delayed4notificator

import (
	"github.com/sneat-co/sneat-core-modules/notificator/delayers4notificator"
	"github.com/strongo/delaying"
)

func InitDelaying(mustRegisterFunc func(key string, i any) delaying.Delayer) {
	delayers4notificator.SendUserNotificationsDelayer = mustRegisterFunc("SendUserNotifications", delayedSendUserNotifications)
	delayers4notificator.SendUserNotificationDelayer = mustRegisterFunc("SendUserNotification", delayedSendUserNotification)
	delayers4notificator.SetNotificationEventStatusDelayer = mustRegisterFunc("SetNotificationEventStatus", delayedSetNotificationEventStatus)
}

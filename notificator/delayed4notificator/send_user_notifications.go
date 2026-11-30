package delayed4notificator

import (
	"context"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/strongo/logus"
)

// seam vars for testing
var (
	sendUserNotifications = func(ctx context.Context, userID string) (entries4notificator.NotificatorUserEntry, error) {
		return facade4notificator.SendUserNotifications(ctx, userID)
	}
	sendUserNotification = func(ctx context.Context, userID string, args extensions4notificator.UserNotificationArgs) (entries4notificator.NotificatorUserEntry, error) {
		return facade4notificator.SendUserNotification(ctx, userID, args)
	}
	setNotificationEventStatus = func(ctx context.Context, userID string, args extensions4notificator.UserNotificationArgs, status, expectedStatus const4notificator.NotificationStatus, attempt int, notificationErr *models4notificator.NotificationError) (entries4notificator.NotificatorUserEntry, error) {
		return facade4notificator.SetNotificationEventStatus(ctx, userID, args, status, expectedStatus, attempt, notificationErr)
	}
)

func delayedSendUserNotifications(ctx context.Context, userID string) (err error) {
	logus.Infof(ctx, "delayedSendUserNotifications(userID=%s)", userID)
	_, err = sendUserNotifications(ctx, userID)
	return
}

func delayedSendUserNotification(ctx context.Context, userID, extID, subjType, subjID, eventID string) (err error) {
	args := extensions4notificator.UserNotificationArgs{
		ExtID:    extID,
		SubjType: subjType,
		SubjID:   subjID,
		EventID:  eventID,
	}
	logus.Infof(ctx, "delayedSendUserNotification(userID=%s, args=%+v)", userID, args.String())
	_, err = sendUserNotification(ctx, userID, args)
	return
}

func delayedSetNotificationEventStatus(
	ctx context.Context,
	userID, extID, subjType, subjID, eventID string,
	status, expectedStatus const4notificator.NotificationStatus,
	attempt int,
	notificationErr *models4notificator.NotificationError,
) (err error) {
	logus.Infof(ctx,
		"delayedSetNotificationEventStatus(userID=%s, extID=%s, subjType=%s, subjID=%s, eventID=%s, status=%s, expectedStatuts=%s, attempt=%d, notificationErr=%+v)",
		userID, extID, subjType, subjID, eventID, status, expectedStatus, attempt, notificationErr)
	_, err = setNotificationEventStatus(ctx, userID, extensions4notificator.UserNotificationArgs{
		ExtID:    extID,
		SubjType: subjType,
		SubjID:   subjID,
		EventID:  eventID,
	}, status, expectedStatus, attempt, notificationErr)
	return err
}

package delayers4notificator

import (
	"context"
	"fmt"
	"time"

	"github.com/sneat-co/sneat-core-modules/core/queues"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/strongo/delaying"
	"github.com/strongo/validation"
)

var SendUserNotificationsDelayer delaying.Delayer
var SendUserNotificationDelayer delaying.Delayer
var SetNotificationEventStatusDelayer delaying.Delayer

func DelaySendUserNotifications(ctx context.Context, userID string, delay time.Duration) (err error) {
	if SendUserNotificationsDelayer == nil {
		panic("delayers4notificator.SendUserNotificationsDelayer is not initialized")
	}
	if err = SendUserNotificationsDelayer.EnqueueWork(ctx,
		delaying.With(queues.QueueNotifications, "SendUserNotifications", delay),
		userID,
	); err != nil {
		err = fmt.Errorf("failed to delay 'SendUserNotificationsDelayer' with userID=%s: %w", userID, err)
	}
	return
}

func DelaySendUserNotification(ctx context.Context, delay time.Duration, userID, extID, subjType, subjID, eventID string) (err error) {
	if userID == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID")
	}
	if extID == "" {
		return validation.NewErrRecordIsMissingRequiredField("extID")
	}
	if subjType == "" {
		return validation.NewErrRecordIsMissingRequiredField("subjType")
	}
	if subjID == "" {
		return validation.NewErrRecordIsMissingRequiredField("subjID")
	}
	if eventID == "" {
		return validation.NewErrRecordIsMissingRequiredField("eventID")
	}
	if SendUserNotificationDelayer == nil {
		panic("delayers4notificator.SendUserNotificationDelayer is not initialized")
	}
	if err = SendUserNotificationDelayer.EnqueueWork(ctx,
		delaying.With(queues.QueueNotifications, "SendUserNotification", delay),
		userID, extID, subjType, subjID, eventID,
	); err != nil {
		err = fmt.Errorf("failed to delay SendUserNotificationDelayer(userID=%s, extID=%s, subjType=%s, subjID=%s, eventID=%s): %w", userID, extID, subjType, subjID, eventID, err)
		return
	}
	return
}

func DelaySetUserNotificationEventStatus(
	ctx context.Context,
	delay time.Duration,
	userID string,
	args extensions4notificator.UserNotificationArgs,
	status, expectedStatus const4notificator.NotificationStatus,
	notificationErr *models4notificator.NotificationError,
) (err error) {
	if userID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID")
	}
	if err = args.Validate(); err != nil {
		return
	}
	if status == "" {
		return validation.NewErrRequestIsMissingRequiredField("status")
	}
	if expectedStatus == "" {
		return validation.NewErrRequestIsMissingRequiredField("expectedStatus")
	}
	if notificationErr != nil {
		if err = notificationErr.Validate(); err != nil {
			return
		}
	}
	if SetNotificationEventStatusDelayer == nil {
		panic("delayers4notificator.SetNotificationEventStatusDelayer is not initialized")
	}
	if err = SetNotificationEventStatusDelayer.EnqueueWork(ctx, delaying.With(queues.QueueNotifications, "SetUserNotificationEventStatus", delay), userID, args.ExtID, args.SubjType, args.SubjID, args.EventID, status, expectedStatus, notificationErr); err != nil {
		err = fmt.Errorf("failed to delay SendUserNotificationDelayer(userID=%s, extID=%s, subjType=%s, subjID=%s, eventID=%s, status=%s, expectedStatus=%s, notificationErr=%+v): %w", userID, args.ExtID, args.SubjType, args.SubjID, args.EventID, status, expectedStatus, notificationErr, err)
		return
	}
	return
}

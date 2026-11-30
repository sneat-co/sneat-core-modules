package const4notificator

type NotificationStatus string

const IntentNotificationsCollection = "intentNotifications"

const (
	// NotificationStatusDelayed is an initial status for notifications that await for NotBefore moment
	NotificationStatusDelayed NotificationStatus = "delayed"

	// NotificationStatusQueued is set when NotBefore met and a work task has been queued
	NotificationStatusQueued NotificationStatus = "queued"

	// NotificationStatusSending indicates that the notification is currently being sent by a notificator worker
	NotificationStatusSending NotificationStatus = "sending"

	// NotificationStatusSent represents a completed status indicating the notification has been successfully sent.
	NotificationStatusSent NotificationStatus = "sent"

	// NotificationStatusError represents a status where an error occurred during the notification process.
	NotificationStatusError NotificationStatus = "error"

	// NotificationStatusMuted is a terminal status meaning the recipient's
	// NotificationPreferences suppressed this notification (the type was muted, or
	// every channel in its delivery chain was opted out). It is NOT an error and
	// must not be retried — it records a deliberate user choice (design §2.3).
	NotificationStatusMuted NotificationStatus = "muted"
)

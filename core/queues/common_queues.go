package queues

const (
	QueueSupport = "support"
	QueueChats   = "chats"

	QueueNotifications = "notifications"

	// Fable refactoring: notifications-convergence Phase 5(e) — reminders/emailing/invites
	// are folded onto the shared "notifications" Cloud Tasks queue to consolidate throughput
	// and drop per-module queue isolation (owner-accepted tradeoff). The constant NAMES are
	// preserved so every existing enqueue call site keeps compiling; only their VALUES now
	// resolve to "notifications". The old GAE queues ("reminders"/"emailing"/"invites") stay
	// DEFINED in sneat-go/queue.yaml (draining) so in-flight tasks are not lost.
	QueueReminders = QueueNotifications // was "reminders"
	QueueEmails    = QueueNotifications // was "emailing"
	QueueInvites   = QueueNotifications // was "invites"
)

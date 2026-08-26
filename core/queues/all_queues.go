package queues

import (
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
)

var KnownQueues = []string{

	// Common queues
	QueueChats,
	QueueSupport,
	// Fable refactoring: notifications-convergence Phase 5(e) — QueueReminders/QueueEmails/QueueInvites
	// now all resolve to "notifications" (see common_queues.go), so listing them here would only add
	// duplicate "notifications" entries. QueueNotifications below already covers them.
	//QueueReminders,
	//QueueEmails,
	//QueueInvites,
	QueueNotifications,

	const4userus.QueueUsers,
	const4contactus.QueueContacts,

	// Debtus module
	//const4debtus.QueueDebtus,
	//const4debtus.QueueTransfers,
	//const4debtus.QueueReceipts,

	// Splitus module
	//const4splitus.QueueSplitus,
}

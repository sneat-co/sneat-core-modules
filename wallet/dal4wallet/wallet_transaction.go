package dal4wallet

import (
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/strongo/random"
)

// TransactionEntry is the strongly-typed wallet transaction record — dalgo's
// DataWithID wrapper over a STRING id and the typed DBO. String ids replace the
// former raw UnixMicro int64 key, which collided within a microsecond (forcing a
// sleep) and mismatched the string transactionID the facade already returns.
type TransactionEntry = record.DataWithID[string, *dbo4wallet.WalletTransactionDbo]

// NewTransactionID returns a time-sortable, collision-resistant transaction id:
// a zero-padded UnixNano prefix (so ids sort lexically in chronological order) +
// a random suffix (so two transactions in the same nanosecond never collide).
func NewTransactionID(now time.Time) string {
	return fmt.Sprintf("%019d-%s", now.UnixNano(), random.ID(8))
}

func newTransactionKey(userID, id string) *dal.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return dal.NewKeyWithParentAndID(userWalletKey, const4wallet.TransactionsCollection, id)
}

// NewTransactionEntry builds a typed transaction entry for userID with the given
// string id and dbo. Insert it via entry.Record; read its typed data via entry.Data.
func NewTransactionEntry(userID, id string, dbo *dbo4wallet.WalletTransactionDbo) TransactionEntry {
	return record.NewDataWithID(id, newTransactionKey(userID, id), dbo)
}

// NewTransactionEntryFromRecord adapts a loaded dal.Record into a typed entry.
func NewTransactionEntryFromRecord(r dal.Record) TransactionEntry {
	key := r.Key()
	id := key.ID.(string)
	return record.NewDataWithID(id, key, r.Data().(*dbo4wallet.WalletTransactionDbo))
}

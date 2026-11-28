package dal4wallet

import (
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// EarningEntry is the typed earning record: one per earning, keyed by the
// reporting product's earning ID, beside the wallet's transactions.
type EarningEntry = dalrecord.DataWithID[string, *dbo4wallet.EarningDbo]

// NewEarningEntry builds the earning entry at users/{userID}/ext/wallet/earnings/{id}.
func NewEarningEntry(userID, id string, dbo *dbo4wallet.EarningDbo) EarningEntry {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	key := dalrecord.NewKeyWithParentAndID(userWalletKey, const4wallet.EarningsCollection, id)
	return dalrecord.NewDataWithID(id, key, dbo)
}

// NewEarningEntryFromRecord adapts a loaded record.Record into a typed entry.
func NewEarningEntryFromRecord(r dalrecord.Record) EarningEntry {
	key := r.Key()
	return dalrecord.NewDataWithID(key.ID.(string), key, r.Data().(*dbo4wallet.EarningDbo))
}

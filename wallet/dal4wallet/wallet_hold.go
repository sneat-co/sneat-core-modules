package dal4wallet

import (
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// HoldsCollection is the subcollection under users/{uid}/ext/wallet/holds
const HoldsCollection = "holds"

// HoldEntry is the strongly-typed wallet hold record.
type HoldEntry = dalrecord.DataWithID[string, *dbo4wallet.WalletHoldDbo]

func NewHoldKey(userID, holdKey string) *dalrecord.Key {
	userWalletKey := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	return dalrecord.NewKeyWithParentAndID(userWalletKey, HoldsCollection, holdKey)
}

// NewHoldEntry builds a typed hold entry for userID with the given holdKey and dbo.
func NewHoldEntry(userID, holdKey string, dbo *dbo4wallet.WalletHoldDbo) HoldEntry {
	return dalrecord.NewDataWithID(holdKey, NewHoldKey(userID, holdKey), dbo)
}

// NewHoldEntryFromRecord adapts a loaded record.Record into a typed HoldEntry.
func NewHoldEntryFromRecord(r dalrecord.Record) HoldEntry {
	key := r.Key()
	id := key.ID.(string)
	return dalrecord.NewDataWithID(id, key, r.Data().(*dbo4wallet.WalletHoldDbo))
}

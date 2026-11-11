package dal4wallet

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
)

// NewProviderWalletStateKey addresses one native original-withdrawal lock.
func NewProviderWalletStateKey(userID, outflowKey string) *record.Key {
	return providerWalletKey(userID, "walletProviderSources", outflowKey)
}

// NewProviderWalletEventKey addresses a canonical financial event, not a raw
// webhook delivery ID. Hashing keeps the physical document key bounded.
func NewProviderWalletEventKey(userID, eventKey string) *record.Key {
	return providerWalletKey(userID, "walletProviderEvents", eventKey)
}

func providerWalletKey(userID, collection, identity string) *record.Key {
	sum := sha256.Sum256([]byte(identity))
	return record.NewKeyWithParentAndID(dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID), collection, hex.EncodeToString(sum[:]))
}

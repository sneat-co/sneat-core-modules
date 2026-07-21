package dal4userus

import (
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/core/coremodels"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
)

const UserExtCollection = coremodels.ExtCollection

func NewUserExtKey(userID string, extID coretypes.ExtID) *dalrecord.Key {
	userKey := dbo4userus.NewUserKey(userID)
	return dalrecord.NewKeyWithParentAndID(userKey, UserExtCollection, extID)
}

func NewUserExtEntry[D any](userID string, extID coretypes.ExtID, data D) dalrecord.DataWithID[coretypes.ExtID, D] {
	key := NewUserExtKey(userID, extID)
	return dalrecord.NewDataWithID(extID, key, data)
}

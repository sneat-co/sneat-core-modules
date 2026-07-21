package models4auth

import (
	dalrecord "github.com/dal-go/record"
	"github.com/strongo/strongoapp/appuser"
)

const UserGoogleCollection = "UserAccountEntry"
const UserFacebookCollection = "UserFb"

// UserAccountEntry - TODO: consider migrating to https://github.com/dal-go/dalgo4auth
type UserAccountEntry = dalrecord.DataWithID[string, *appuser.AccountDataBase]

func GetUserAccountKey(ua UserAccountEntry) appuser.AccountKey {
	return ua.Data.AccountKey
}

func NewUserAccountEntry(id string) UserAccountEntry {
	key := dalrecord.NewKeyWithID(UserGoogleCollection, id)
	data := new(appuser.AccountDataBase)
	return dalrecord.NewDataWithID(id, key, data)
}

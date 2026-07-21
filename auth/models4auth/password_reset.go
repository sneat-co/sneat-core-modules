package models4auth

import (
	dalrecord "github.com/dal-go/record"
	"github.com/strongo/strongoapp/appuser"
	"reflect"
)

const PasswordResetKind = "PwdRst"

type PasswordReset struct {
	dalrecord.WithID[int]
	Data *PasswordResetData
}

//var _ db.EntityHolder = (*PasswordReset)(nil)

type PasswordResetData struct {
	Email  string
	Status string
	appuser.OwnedByUserWithID
}

func NewPasswordReset(id int, data *PasswordResetData) PasswordReset {
	var key *dalrecord.Key
	if id == 0 {
		key = NewPasswordResetIncompleteKey()
	} else {
		key = NewPasswordResetKey(id)
	}
	if data == nil {
		data = new(PasswordResetData)
	}
	return PasswordReset{
		WithID: dalrecord.NewWithID(id, key, data),
		Data:   data,
	}
}

func NewPasswordResetKey(id int) *dalrecord.Key {
	return dalrecord.NewKeyWithID(PasswordResetKind, id)
}

func NewPasswordResetIncompleteKey() *dalrecord.Key {
	return dalrecord.NewIncompleteKey(PasswordResetKind, reflect.Int, nil)
}

//func (PasswordReset) Kind() string {
//	return PasswordResetKind
//}
//
////func (record PasswordReset) IntID() int64 {
////	return record.ContactID
////}
//
//func (record PasswordReset) Entity() any {
//	return record.PasswordResetData
//}
//
//func (PasswordReset) NewEntity() any {
//	return new(PasswordResetData)
//}
//
//func (record *PasswordReset) SetEntity(entity any) {
//	if entity == nil {
//		record.PasswordResetData = nil
//	} else {
//		record.PasswordResetData = entity.(*PasswordResetData)
//	}
//}

//func (entity *PasswordResetData) Save() (properties []datastore.Property, err error) {
//	if properties, err = datastore.SaveStruct(entity); err != nil {
//		return
//	}
//	return gaedb.CleanProperties(properties, map[string]gaedb.IsOkToRemove{
//		"DtUpdated": gaedb.IsZeroTime,
//		"EmailAddress":     gaedb.IsEmptyString,
//	})
//}

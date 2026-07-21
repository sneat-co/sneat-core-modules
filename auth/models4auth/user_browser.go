package models4auth

import (
	dalrecord "github.com/dal-go/record"
	"reflect"
	"time"
)

const UserBrowserKind = "UserBrowser"

type UserBrowserData struct {
	UserID      string
	UserAgent   string
	LastUpdated time.Time `firestore:",omitempty"`
}

type UserBrowser struct {
	dalrecord.WithID[int]
	Data *UserBrowserData
}

func NewUserBrowserRecord() dalrecord.Record {
	return dalrecord.NewRecordWithIncompleteKey(UserBrowserKind, reflect.Int, new(UserBrowserData))
}

func NewUserBrowserWithIncompleteKey(data *UserBrowserData) UserBrowser {
	return UserBrowser{
		WithID: dalrecord.NewWithID[int](0, dalrecord.NewIncompleteKey(UserBrowserKind, reflect.Int, nil), data),
		Data:   data,
	}
}
